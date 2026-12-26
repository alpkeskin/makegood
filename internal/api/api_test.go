package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alpkeskin/makegood/internal/catalog"
	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/executor"
	"github.com/alpkeskin/makegood/internal/notify"
	"github.com/alpkeskin/makegood/internal/runner"
	"github.com/alpkeskin/makegood/internal/service"
	"github.com/alpkeskin/makegood/internal/store"
	"github.com/alpkeskin/makegood/internal/testpg"
)

type server struct {
	t     *testing.T
	url   string
	svc   *service.Service
	st    *store.Store
	calls atomic.Int32
	reply atomic.Pointer[func(catalog.Call) engine.Result]
}

func (s *server) answer(f func(catalog.Call) engine.Result) { s.reply.Store(&f) }

func yes(catalog.Call) engine.Result {
	return engine.Result{Outcome: engine.Applied, Output: json.RawMessage(`{"id":"T1","secret":"hunter2"}`)}
}

func lost(catalog.Call) engine.Result {
	return engine.Result{Outcome: engine.Unknown, Error: "timeout"}
}

func newServer(t *testing.T) *server { t.Helper(); return newServerWith(t, "testdata/catalog.yaml") }

func newServerWith(t *testing.T, catalogPath string, wrap ...func(runner.Store) runner.Store) *server {
	t.Helper()
	return newLimitedServer(t, catalogPath, nil, wrap...)
}

func newLimitedServer(t *testing.T, catalogPath string, limits map[string][]engine.Limit, wrap ...func(runner.Store) runner.Store) *server {
	t.Helper()
	c, err := catalog.Load(catalogPath)
	if err != nil {
		t.Fatal(err)
	}
	database := testpg.Database(t)
	st, err := store.Open(database)
	if err != nil {
		t.Fatal(err)
	}
	s := &server{t: t, st: st}
	s.answer(yes)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	var saved runner.Store = st
	for _, w := range wrap {
		saved = w(saved)
	}
	run, err := runner.New(saved, executor.Func(func(_ context.Context, call catalog.Call) engine.Result {
		s.calls.Add(1)
		return (*s.reply.Load())(call)
	}), time.Now, log)
	if err != nil {
		t.Fatal(err)
	}
	run.Limits = limits
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { run.Run(ctx); close(done) }()
	s.svc = service.New(st, run, c, time.Now)
	s.svc.Limits = limits
	s.svc.Clients = []service.Client{{Name: "agent-a", Role: service.Agent}, {Name: "agent-b", Role: service.Agent},
		{Name: "ops", Role: service.Operator}, {Name: "eve", Role: service.Viewer},
		{Name: "ticker", Role: service.Agent, Operations: []string{"ticket.create"}}}
	auth := service.NewAuth(map[string]service.Identity{
		"tok-a": {Name: "agent-a", Role: service.Agent}, "tok-b": {Name: "agent-b", Role: service.Agent}, "tok-op": {Name: "ops", Role: service.Operator},
		"tok-view": {Name: "eve", Role: service.Viewer}, "tok-pay": {Name: "pat", Role: service.Approver, Operations: []string{"tick*"}},
		"tok-any":  {Name: "ann", Role: service.Approver},
		"tok-tick": {Name: "ticker", Role: service.Agent, Operations: []string{"ticket.create"}},
	}, st, log)
	n, err := notify.New(st, nil, time.Now, log)
	if err != nil {
		t.Fatal(err)
	}
	h := httptest.NewServer(auth.Require(New(s.svc, auth, n, log)))
	s.url = h.URL
	t.Cleanup(func() { h.Close(); cancel(); <-done; st.Close() })
	return s
}

type reply struct {
	Status int
	Body   string
	V      map[string]any
}

func (r reply) get(path string) any {
	var cur any = r.V
	for k := range strings.SplitSeq(path, ".") {
		switch c := cur.(type) {
		case map[string]any:
			cur = c[k]
		case []any:
			if k != "0" || len(c) == 0 {
				return nil
			}
			cur = c[0]
		default:
			return nil
		}
	}
	return cur
}

func (s *server) do(token, method, path, body string) reply {
	s.t.Helper()
	req, _ := http.NewRequest(method, s.url+path, bytes.NewReader([]byte(body)))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	r := reply{Status: resp.StatusCode, Body: string(b)}
	if err := json.Unmarshal(b, &r.V); err != nil {
		s.t.Fatalf("%s %s: not JSON: %s", method, path, b)
	}
	return r
}

func (s *server) want(r reply, status int, code string) reply {
	s.t.Helper()
	if r.Status != status || code != "" && r.get("error.code") != code {
		s.t.Fatalf("got %d %s, want %d %s", r.Status, r.Body, status, code)
	}
	return r
}

func (s *server) begin(token, body string) string {
	s.t.Helper()
	return s.want(s.do(token, "POST", "/v1/transactions", body), 201, "").get("id").(string)
}

func (s *server) until(id string, state engine.TxState) reply {
	s.t.Helper()
	for range 500 {
		r := s.do("tok-op", "GET", "/v1/transactions/"+id, "")
		if r.get("state") == string(state) {
			return r
		}
		time.Sleep(10 * time.Millisecond)
	}
	s.t.Fatalf("never became %s: %s", state, s.do("tok-op", "GET", "/v1/transactions/"+id, "").Body)
	return reply{}
}

const ticket = `{"operation":"ticket.create","input":{"title":"t","email":"a@b.test"}}`

func TestInteractive(t *testing.T) {
	s := newServer(t)
	id := s.begin("tok-a", `{"metadata":{"case":"7"}}`)
	r := s.want(s.do("tok-a", "POST", "/v1/transactions/"+id+"/operations", ticket), 200, "")
	if r.get("operation.state") != "SUCCEEDED" || r.get("operation.output.id") != "T1" || r.get("operation.id") != "op1" {
		t.Fatal(r.Body)
	}
	s.want(s.do("tok-a", "POST", "/v1/transactions/"+id+"/commit", `{}`), 200, "")
	r = s.until(id, engine.Completed)
	if r.get("metadata.case") != "7" || r.get("operations.0.attempts.0.outcome") != "applied" {
		t.Fatal(r.Body)
	}
	if strings.Contains(r.Body, "a@b.test") || strings.Contains(r.Body, "hunter2") {
		t.Fatalf("sensitive value shown: %s", r.Body)
	}
	ev := s.want(s.do("tok-a", "GET", "/v1/transactions/"+id+"/events", ""), 200, "")
	if strings.Contains(ev.Body, "a@b.test") || strings.Contains(ev.Body, "hunter2") || ev.get("events.0.type") != "transaction.created" {
		t.Fatal(ev.Body)
	}
}

func TestSubmittedWithReferences(t *testing.T) {
	s := newServer(t)
	id := s.begin("tok-a", `{"operations":[
		{"id":"mk","operation":"ticket.create","input":{"title":"t"}},
		{"id":"cl","operation":"ticket.close","input":{"id":"${operations.mk.output.id}"},"depends_on":["mk"]}]}`)
	r := s.until(id, engine.Completed)
	if !strings.Contains(r.Body, `"input":{"id":"T1"}`) {
		t.Fatal(r.Body)
	}
}

func TestCancelCompensates(t *testing.T) {
	s := newServer(t)
	id := s.begin("tok-a", `{}`)
	s.do("tok-a", "POST", "/v1/transactions/"+id+"/operations", ticket)
	s.want(s.do("tok-a", "POST", "/v1/transactions/"+id+"/cancel", ""), 200, "")
	s.until(id, engine.Compensated)
}

func TestAgentOperations(t *testing.T) {
	s := newServer(t)
	const refund = `{"operation":"payment.refund","input":{"payment":"p1","amount":1}}`
	refused := func(r reply) {
		t.Helper()
		if s.want(r, 403, "forbidden"); !strings.Contains(r.Body, "payment.refund") {
			t.Fatal(r.Body)
		}
	}

	// A submission with one operation too many creates nothing.
	refused(s.do("tok-tick", "POST", "/v1/transactions", `{"operations":[`+ticket+`,`+refund+`]}`))
	if r := s.want(s.do("tok-tick", "GET", "/v1/transactions", ""), 200, ""); r.get("transactions.0") != nil {
		t.Fatal(r.Body)
	}

	id := s.begin("tok-tick", `{}`)
	refused(s.do("tok-tick", "POST", "/v1/transactions/"+id+"/operations", refund))
	if r := s.want(s.do("tok-tick", "GET", "/v1/transactions/"+id, ""), 200, ""); r.get("operations.0") != nil {
		t.Fatal(r.Body)
	}

	// What it did is undone, also by an operation that is not in its list.
	s.want(s.do("tok-tick", "POST", "/v1/transactions/"+id+"/operations", ticket), 200, "")
	s.want(s.do("tok-tick", "POST", "/v1/transactions/"+id+"/cancel", ""), 200, "")
	s.until(id, engine.Compensated)

	// Without a list an agent runs everything.
	id = s.begin("tok-a", `{}`)
	s.want(s.do("tok-a", "POST", "/v1/transactions/"+id+"/operations", ticket), 200, "")
	s.want(s.do("tok-a", "POST", "/v1/transactions/"+id+"/operations", refund), 200, "")
}

// An agent finds earlier work by its key, also when it may no longer run it.
func TestNarrowedAgentFindsItsWork(t *testing.T) {
	s := newServer(t)
	r := service.BeginRequest{Key: "k", Operations: []service.OperationRequest{{Operation: "ticket.create", Input: json.RawMessage(`{"title":"t"}`)}}}
	before := service.Identity{Name: "ticker", Role: service.Agent}
	tx, _, err := s.svc.Begin(before, r)
	if err != nil {
		t.Fatal(err)
	}
	s.until(tx.ID, engine.Completed)
	after := service.Identity{Name: "ticker", Role: service.Agent, Operations: []string{"payment.*"}}
	if back, created, err := s.svc.Begin(after, r); err != nil || created || back.ID != tx.ID {
		t.Fatal(back, created, err)
	}
}

func TestAccess(t *testing.T) {
	s := newServer(t)
	s.want(s.do("", "GET", "/v1/transactions", ""), 401, "unauthorized")
	s.want(s.do("wrong", "GET", "/v1/transactions", ""), 401, "unauthorized")

	id := s.begin("tok-a", `{}`)
	refund := `{"id":"r","operation":"payment.refund","input":{"payment":"p1","amount":500}}`
	r := s.want(s.do("tok-a", "POST", "/v1/transactions/"+id+"/operations", refund), 200, "")
	if r.get("operation.state") != "AWAITING_APPROVAL" || s.calls.Load() != 0 {
		t.Fatal(r.Body)
	}
	for _, action := range []string{"approve", "reject", "retry", "resolve"} {
		s.want(s.do("tok-a", "POST", "/v1/transactions/"+id+"/operations/r/"+action, `{}`), 403, "forbidden")
	}
	for _, action := range []string{"pause", "resume"} {
		s.want(s.do("tok-a", "POST", "/v1/transactions/"+id+"/"+action, `{}`), 403, "forbidden")
	}

	// Another agent cannot tell that the transaction exists.
	for _, p := range []string{"", "/events"} {
		s.want(s.do("tok-b", "GET", "/v1/transactions/"+id+p, ""), 404, "transaction_not_found")
	}
	for _, p := range []string{"/operations", "/commit", "/cancel", "/compensate"} {
		body := `{}`
		if p == "/operations" {
			body = ticket
		}
		s.want(s.do("tok-b", "POST", "/v1/transactions/"+id+p, body), 404, "transaction_not_found")
	}
	if r := s.do("tok-b", "GET", "/v1/transactions", ""); strings.Contains(r.Body, id) {
		t.Fatal(r.Body)
	}
	if r := s.do("tok-b", "GET", "/v1/events", ""); strings.Contains(r.Body, id) {
		t.Fatal(r.Body)
	}
	if r := s.do("tok-op", "GET", "/v1/events", ""); !strings.Contains(r.Body, id) {
		t.Fatal(r.Body)
	}

	s.want(s.do("tok-op", "POST", "/v1/transactions/"+id+"/operations/r/approve", ""), 200, "")
	for range 500 {
		if r = s.do("tok-a", "GET", "/v1/transactions/"+id, ""); r.get("operations.0.state") == "SUCCEEDED" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	s.want(s.do("tok-a", "POST", "/v1/transactions/"+id+"/commit", ""), 200, "")
}

// An agent that forgot its key and starts again under a new one is led back.
func TestUniqueConflictShowsTheEarlierWork(t *testing.T) {
	s := newServer(t)
	first := s.begin("tok-a", `{"key":"refund","operations":[{"id":"a","operation":"payment.refund","input":{"payment":"p1","amount":5}}]}`)
	s.until(first, engine.Completed)

	again := `{"id":"b","operation":"payment.refund","input":{"payment":"p1","amount":7}}`
	id := s.begin("tok-a", `{"key":"refund-v2"}`)
	for _, r := range []reply{
		s.do("tok-a", "POST", "/v1/transactions/"+id+"/operations", again),
		s.do("tok-a", "POST", "/v1/transactions", `{"key":"refund-v3","operations":[`+again+`]}`),
	} {
		s.want(r, 409, "unique_conflict")
		for path, want := range map[string]any{"operation_id": "b", "transaction_id": first, "key": "refund",
			"operation.id": "a", "operation.state": "SUCCEEDED", "operation.output.id": "T1"} {
			if got := r.get("error." + path); got != want {
				t.Errorf("%s is %v, want %v", path, got, want)
			}
		}
	}
	if s.calls.Load() != 1 {
		t.Fatalf("%d calls", s.calls.Load())
	}

	// Two steps of one refused request: there is no saved transaction to point to.
	r := s.want(s.do("tok-a", "POST", "/v1/transactions", `{"operations":[
		{"id":"a","operation":"payment.refund","input":{"payment":"p2","amount":5}},
		{"id":"b","operation":"payment.refund","input":{"payment":"p2","amount":7}}]}`), 409, "unique_conflict")
	if r.get("error.transaction_id") != nil {
		t.Fatalf("points to a transaction that was not saved: %s", r.Body)
	}

	// The details are erased, but the way back stays.
	later := time.Now().Add(time.Hour)
	if n, err := s.st.Erase(later, later, 10); n != 1 || err != nil {
		t.Fatalf("erased %d, %v", n, err)
	}
	r = s.want(s.do("tok-a", "POST", "/v1/transactions/"+id+"/operations", again), 409, "unique_conflict")
	if r.get("error.transaction_id") != first || r.get("error.key") != "refund" || r.get("error.operation") != nil {
		t.Fatalf("after erasing: %s", r.Body)
	}
}

func TestApprovalAfterTheTransactionEnded(t *testing.T) {
	s := newServer(t)
	id := s.begin("tok-a", `{"operations":[{"id":"r","operation":"payment.refund","input":{"payment":"p1","amount":500}}]}`)
	s.until(id, engine.Waiting)
	s.want(s.do("tok-a", "POST", "/v1/transactions/"+id+"/cancel", ""), 200, "")
	s.until(id, engine.Cancelled)
	s.want(s.do("tok-op", "POST", "/v1/transactions/"+id+"/operations/r/approve", ""), 409, "not_awaiting_approval")
	if s.calls.Load() != 0 {
		t.Fatal("a call was made")
	}
}

func TestDuplicates(t *testing.T) {
	s := newServer(t)
	body := `{"key":"k","operations":[{"id":"a","operation":"payment.refund","input":{"payment":"p1","amount":5}}]}`
	ids := make([]string, 8)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Go(func() { ids[i], _ = s.do("tok-a", "POST", "/v1/transactions", body).get("id").(string) })
	}
	wg.Wait()
	for _, id := range ids {
		if id == "" || id != ids[0] {
			t.Fatalf("%v", ids)
		}
	}
	s.until(ids[0], engine.Completed)
	if s.calls.Load() != 1 {
		t.Fatalf("%d calls", s.calls.Load())
	}
	s.want(s.do("tok-a", "POST", "/v1/transactions", `{"operations":[{"input":{"amount":5,"payment":"p1"},"operation":"payment.refund","id":"a"}],"key":"k"}`), 200, "")
	s.want(s.do("tok-a", "POST", "/v1/transactions", strings.Replace(body, "5}", "6}", 1)), 409, "key_conflict")
	s.want(s.do("tok-a", "POST", "/v1/transactions", `{"key":"k"}`), 409, "key_conflict")

	// Another session tries to refund the same payment.
	id := s.begin("tok-b", `{}`)
	r := s.want(s.do("tok-b", "POST", "/v1/transactions/"+id+"/operations", `{"operation":"payment.refund","input":{"payment":"p1","amount":7}}`), 409, "unique_conflict")
	if strings.Contains(r.Body, ids[0]) || r.get("error.key") != nil || r.get("error.operation") != nil {
		t.Fatalf("another client's transaction is revealed: %s", r.Body)
	}
	if r := s.do("tok-b", "GET", "/v1/transactions/"+id, ""); r.get("operations.0") != nil {
		t.Fatalf("refused operation was kept: %s", r.Body)
	}

	// The same action under a new ID comes back with the earlier result.
	s.do("tok-b", "POST", "/v1/transactions/"+id+"/operations", ticket)
	r = s.want(s.do("tok-b", "POST", "/v1/transactions/"+id+"/operations", `{"id":"again",`+ticket[1:]), 409, "duplicate_operation")
	if r.get("error.operation.output.id") != "T1" || r.get("error.operation.output.secret") != "***" {
		t.Fatal(r.Body)
	}
	s.want(s.do("tok-b", "POST", "/v1/transactions/"+id+"/operations", `{"id":"again","allow_repeat":true,`+ticket[1:]), 200, "")
}

func TestUnknownOutcomeGivesGuidanceThenAPersonResolves(t *testing.T) {
	s := newServer(t)
	s.answer(lost)
	id := s.begin("tok-a", `{}`)
	r := s.want(s.do("tok-a", "POST", "/v1/transactions/"+id+"/operations", ticket), 200, "")
	if r.get("operation.state") != "UNKNOWN" || !strings.Contains(r.get("operation.guidance").(string), "Do not retry") || r.get("state") != "REQUIRES_ATTENTION" {
		t.Fatal(r.Body)
	}
	p := "/v1/transactions/" + id + "/operations/op1/"
	s.want(s.do("tok-op", "POST", p+"retry", ""), 409, "outcome_unknown")
	s.want(s.do("tok-op", "POST", p+"resolve", `{"outcome":"maybe"}`), 400, "invalid_resolution")
	s.want(s.do("tok-op", "POST", p+"resolve", `{"outcome":"applied","output":{"id":"T7","secret":null}}`), 200, "")
	if r := s.do("tok-a", "GET", "/v1/transactions/"+id, ""); r.get("operations.0.output.id") != "T7" || r.get("state") != "RUNNING" {
		t.Fatal(r.Body)
	}
}

func TestWaitingIsLimited(t *testing.T) {
	s := newServer(t)
	if s.svc.MaxWait != 30*time.Second {
		t.Fatalf("default wait is %v", s.svc.MaxWait)
	}
	s.svc.MaxWait = 50 * time.Millisecond
	release := make(chan struct{})
	s.answer(func(c catalog.Call) engine.Result { <-release; return yes(c) })
	defer close(release)
	id := s.begin("tok-a", `{}`)
	r := s.want(s.do("tok-a", "POST", "/v1/transactions/"+id+"/operations", ticket), 200, "")
	if r.get("operation.state") != "RUNNING" || r.get("operation.guidance") == nil {
		t.Fatal(r.Body)
	}
}

func TestBadRequests(t *testing.T) {
	s := newServer(t)
	id := s.begin("tok-a", `{}`)
	ops := "/v1/transactions/" + id + "/operations"
	for _, tc := range []struct {
		path, body string
		status     int
		code       string
	}{
		{"/v1/transactions", `{"kee":"x"}`, 400, "invalid_request"},
		{"/v1/transactions", `{} {}`, 400, "invalid_request"},
		{"/v1/transactions", `{"on_failure":"explode","operations":[` + ticket + `]}`, 400, "invalid_request"},
		{"/v1/transactions", `{"on_failure":"keep"}`, 400, "invalid_request"},
		{"/v1/transactions", `{"idle_timeout":"-5m"}`, 400, "invalid_request"},
		{"/v1/transactions", `{"operations":[{"id":"a","operation":"nope"}]}`, 400, "unknown_operation"},
		{"/v1/transactions", `{"operations":[{"id":"a","operation":"ticket.close","input":{"id":"${x}"}}]}`, 400, "invalid_input"},
		{"/v1/transactions", `{"key":"` + strings.Repeat("x", 256) + `"}`, 400, "invalid_request"},
		{"/v1/transactions", `{"metadata":{"a":"` + strings.Repeat("x", 2<<20) + `"}}`, 413, "too_large"},
		{ops, `{"operation":"ticket.create","input":{}}`, 400, "invalid_input"},
		{ops, `{"operation":"ticket.create","input":{"title":5}}`, 400, "invalid_input"},
		{ops, `{"operation":"ticket.create","input":"x"}`, 400, "invalid_input"},
		{ops, `{"operation":"ticket.create","depends_on":["a"],"input":{"title":"t"}}`, 400, "invalid_operation"},
		{"/v1/transactions/nope/commit", ``, 404, "transaction_not_found"},
	} {
		s.want(s.do("tok-a", "POST", tc.path, tc.body), tc.status, tc.code)
	}
	s.want(s.do("tok-a", "GET", "/v1/nope", ""), 404, "not_found")
	s.want(s.do("tok-a", "GET", "/v1/events?after=x", ""), 400, "invalid_request")
	s.want(s.do("tok-a", "GET", "/v1/transactions?state=nope", ""), 400, "invalid_request")
	if s.calls.Load() != 0 {
		t.Fatal("a refused request made a call")
	}
}

func TestListAndEventPages(t *testing.T) {
	s := newServer(t)
	first := s.begin("tok-a", `{}`)
	time.Sleep(2 * time.Millisecond)
	second := s.begin("tok-a", `{}`)
	r := s.do("tok-a", "GET", "/v1/transactions?limit=1", "")
	if r.get("transactions.0.id") != second {
		t.Fatal(r.Body)
	}
	if r = s.do("tok-a", "GET", "/v1/transactions?before="+second, ""); r.get("transactions.0.id") != first {
		t.Fatal(r.Body)
	}
	r = s.do("tok-op", "GET", "/v1/events?limit=1", "")
	if r.get("events.0.transaction_id") != first || r.get("next") != float64(1) {
		t.Fatal(r.Body)
	}
	if r = s.do("tok-op", "GET", "/v1/events?after=1", ""); r.get("events.0.transaction_id") != second {
		t.Fatal(r.Body)
	}
}

func TestListFilters(t *testing.T) {
	s := newServer(t)
	old := s.begin("tok-a", `{"key":"old"}`)
	time.Sleep(5 * time.Millisecond)
	split := url.QueryEscape(time.Now().Format(time.RFC3339Nano))
	time.Sleep(5 * time.Millisecond)
	recent := s.begin("tok-a", `{"key":"recent"}`)
	s.begin("tok-b", `{"key":"old too"}`)
	for path, want := range map[string]any{
		"?q=old&client=agent-a":                   old,
		"?sort=created":                           old,
		"?client=agent-a":                         recent,
		"?client=agent-a&offset=1":                old,
		"?client=agent-a&until=" + split:          old,
		"?sort=created&since=" + split:            recent,
		"?until=" + split + "&before=" + old:      nil,
		"?state=created,running&client=agent-a":   recent,
		"?state=completed,running&client=agent-a": nil,
	} {
		if r := s.do("tok-op", "GET", "/v1/transactions"+path, ""); r.get("transactions.0.id") != want {
			t.Errorf("%s: want %v, got %s", path, want, r.Body)
		}
	}
	// The counts ignore the state filter, and never tell an agent about others.
	const counts = "/v1/transactions?counts=true&state=completed"
	if r := s.do("tok-op", "GET", counts, ""); r.get("counts.CREATED") != float64(3) {
		t.Error(r.Body)
	}
	if r := s.do("tok-b", "GET", counts+"&client=agent-a", ""); r.get("counts.CREATED") != float64(1) {
		t.Error(r.Body)
	}
	for _, bad := range []string{"sort=state", "since=yesterday", "until=1", "offset=-1", "state=created,nope", "state=,"} {
		s.want(s.do("tok-op", "GET", "/v1/transactions?"+bad, ""), 400, "invalid_request")
	}
}

func TestDecisionsAreForOperators(t *testing.T) {
	s := newServer(t)
	id := s.begin("tok-a", `{"operations":[{"id":"r","operation":"payment.refund","input":{"payment":"p1","amount":900}}]}`)
	s.until(id, engine.Waiting)
	const path = "/v1/transactions?state=waiting&operations=true"
	r := s.do("tok-op", "GET", path, "")
	if r.get("transactions.0.operations.0.decisions.0") != "approve" || r.get("transactions.0.decisions.0") != "pause" {
		t.Errorf("an operator sees %s", r.Body)
	}
	if r := s.do("tok-a", "GET", path, ""); r.get("transactions.0.operations.0.id") != "r" || strings.Contains(r.Body, "decisions") {
		t.Errorf("an agent sees %s", r.Body)
	}
	if r := s.do("tok-op", "GET", "/v1/transactions?state=waiting", ""); r.get("transactions.0.id") != id || strings.Contains(r.Body, "decisions") {
		t.Errorf("without operations: %s", r.Body)
	}
	if r := s.do("tok-op", "GET", path+"&client=agent-b", ""); r.get("transactions.0") != nil {
		t.Errorf("another client: %s", r.Body)
	}
	if r := s.do("tok-b", "GET", path+"&client=agent-a", ""); r.get("transactions.0") != nil {
		t.Errorf("an agent reached another: %s", r.Body)
	}
}

func TestRepeatedWorkIsMarkedButRuns(t *testing.T) {
	s := newServer(t)
	body := `{"key":"%s","operations":[{"id":"a","operation":"ticket.create","input":{"title":"late"}}]}`
	first := s.begin("tok-a", fmt.Sprintf(body, "monday"))
	s.until(first, engine.Completed)
	second := s.begin("tok-a", fmt.Sprintf(body, "tuesday"))
	r := s.until(second, engine.Completed)
	for path, want := range map[string]any{"transaction_id": first, "key": "monday", "operation_id": "a", "state": "SUCCEEDED"} {
		if got := r.get("operations.0.repeats." + path); got != want {
			t.Errorf("%s is %v, want %v", path, got, want)
		}
	}
	if g, _ := r.get("operations.0.guidance").(string); !strings.Contains(g, first) {
		t.Errorf("the agent is not told: %q", g)
	}
	other := s.begin("tok-b", fmt.Sprintf(body, "monday"))
	if r := s.until(other, engine.Completed); r.get("operations.0.repeats") != nil {
		t.Errorf("shows another client's work: %s", r.Body)
	}
}
