package api

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alpkeskin/makegood/internal/catalog"
	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/runner"
	"github.com/alpkeskin/makegood/internal/service"
	"github.com/alpkeskin/makegood/internal/store"
)

func TestStopAndStartAClient(t *testing.T) {
	s := newServer(t)
	first := s.begin("tok-a", `{"key":"k"}`)
	second := s.begin("tok-a", `{}`)
	other := s.begin("tok-b", `{}`)

	r := s.want(s.do("tok-op", "POST", "/v1/clients/agent-a/stop", `{"reason":"odd refunds"}`), 200, "")
	if r.get("in_progress") != 0.0 {
		t.Fatal(r.Body)
	}
	r = s.want(s.do("tok-a", "POST", "/v1/transactions/"+second+"/operations", ticket), 409, "stopped")
	if !strings.Contains(r.Body, "ops") {
		t.Fatal(r.Body)
	}
	if r = s.do("tok-a", "GET", "/v1/transactions/"+second, ""); r.get("operations.0") != nil || s.calls.Load() != 0 {
		t.Fatalf("a refused operation was added: %s", r.Body)
	}
	s.want(s.do("tok-a", "POST", "/v1/transactions", `{}`), 409, "stopped")
	s.want(s.do("tok-a", "POST", "/v1/transactions", `{"operations":[`+ticket+`]}`), 409, "stopped")
	if r = s.want(s.do("tok-a", "POST", "/v1/transactions", `{"key":"k"}`), 200, ""); r.get("id") != first {
		t.Fatal(r.Body)
	}
	s.want(s.do("tok-a", "POST", "/v1/transactions/"+first+"/cancel", `{}`), 200, "")
	s.until(first, "CANCELLED")
	// A finished transaction is refused for what it is, not for the stop.
	s.want(s.do("tok-a", "POST", "/v1/transactions/"+first+"/operations", ticket), 409, "transaction_finished")
	s.want(s.do("tok-b", "POST", "/v1/transactions/"+other+"/operations", ticket), 200, "")
	// What it may not run is refused for that first.
	s.want(s.do("tok-op", "POST", "/v1/clients/ticker/stop", ""), 200, "")
	s.want(s.do("tok-tick", "POST", "/v1/transactions", `{"operations":[{"operation":"ticket.close","input":{"id":"T1"}}]}`), 403, "forbidden")

	s.want(s.do("tok-op", "POST", "/v1/clients/agent-a/start", ""), 200, "")
	r = s.want(s.do("tok-a", "POST", "/v1/transactions/"+second+"/operations", ticket), 200, "")
	if r.get("operation.state") != "SUCCEEDED" {
		t.Fatal(r.Body)
	}

	// Everyone, and a single stop that outlasts it.
	s.want(s.do("tok-op", "POST", "/v1/clients/agent-a/stop", ""), 200, "")
	s.want(s.do("tok-op", "POST", "/v1/clients/*/stop", ""), 200, "")
	s.want(s.do("tok-b", "POST", "/v1/transactions", `{}`), 409, "stopped")
	s.want(s.do("tok-b", "POST", "/v1/transactions/"+other+"/operations", ticket), 409, "stopped")
	s.want(s.do("tok-op", "POST", "/v1/clients/%2A/start", ""), 200, "")
	s.begin("tok-b", `{}`)
	s.want(s.do("tok-a", "POST", "/v1/transactions", `{}`), 409, "stopped")
}

func TestWhoMayStop(t *testing.T) {
	s := newServer(t)
	for _, token := range []string{"tok-view", "tok-pay", "tok-any", "tok-a"} {
		s.want(s.do(token, "POST", "/v1/clients/agent-a/stop", `{}`), 403, "forbidden")
		s.want(s.do(token, "POST", "/v1/clients/agent-a/start", `{}`), 403, "forbidden")
	}
	s.want(s.do("tok-op", "POST", "/v1/clients/eve/stop", `{}`), 400, "invalid_request")
	s.want(s.do("tok-op", "POST", "/v1/clients/nobody/stop", `{}`), 404, "client_not_found")
	s.want(s.do("tok-op", "POST", "/v1/clients/nobody/start", `{}`), 404, "client_not_found")
	s.want(s.do("tok-op", "POST", "/v1/clients/sweep/stop", `{}`), 404, "client_not_found")
	s.want(s.do("tok-op", "POST", "/v1/clients/agent-a/start", `{}`), 409, "not_stopped")
	s.want(s.do("tok-op", "POST", "/v1/clients/*/start", `{}`), 409, "not_stopped")
	s.want(s.do("tok-op", "POST", "/v1/clients/agent-a/stop", `{"why":"x"}`), 400, "invalid_request")
	s.want(s.do("tok-op", "POST", "/v1/clients/agent-a/stop", `{}`), 200, "")
	s.want(s.do("tok-op", "POST", "/v1/clients/agent-a/start", `{}`), 200, "")
	s.want(s.do("tok-op", "POST", "/v1/clients/agent-a/start", `{}`), 409, "not_stopped")
}

// Work that was accepted goes on after its client was removed or renamed.
func TestStopAClientThatIsNoLongerConfigured(t *testing.T) {
	s := newServer(t)
	open := s.begin("tok-a", `{}`)
	s.want(s.do("tok-b", "POST", "/v1/transactions/"+s.begin("tok-b", `{}`)+"/cancel", `{}`), 200, "")
	s.svc.Clients = nil

	s.want(s.do("tok-op", "POST", "/v1/clients/agent-a/start", `{}`), 409, "not_stopped")
	s.want(s.do("tok-op", "POST", "/v1/clients/agent-a/stop", `{}`), 200, "")
	s.until(open, engine.Waiting)
	if r := s.do("tok-view", "GET", "/v1/clients", ""); !strings.Contains(r.Body, `{"name":"agent-a","stopped":{`) {
		t.Fatal(r.Body)
	}
	s.want(s.do("tok-op", "POST", "/v1/clients/agent-a/start", `{}`), 200, "")

	// Nothing of these is left to stop.
	for _, name := range []string{"agent-b", "nobody", "sweep"} {
		s.want(s.do("tok-op", "POST", "/v1/clients/"+name+"/stop", `{}`), 404, "client_not_found")
	}
	undo, err := engine.New("tx-undo", engine.Options{Owner: store.SweepOwner}, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.st.Create(undo, nil, time.Time{}); err != nil {
		t.Fatal(err)
	}
	s.want(s.do("tok-op", "POST", "/v1/clients/sweep/stop", `{}`), 404, "client_not_found")
}

func TestListClients(t *testing.T) {
	s := newServer(t)
	s.want(s.do("tok-a", "GET", "/v1/clients", ""), 403, "forbidden")
	s.want(s.do("tok-op", "POST", "/v1/clients/agent-b/stop", `{"reason":"odd refunds"}`), 200, "")
	r := s.want(s.do("tok-view", "GET", "/v1/clients", ""), 200, "")
	for _, want := range []string{`{"name":"agent-a","role":"agent"}`, `"operations":["ticket.create"]`,
		`{"name":"agent-b","role":"agent","stopped":{"client":"agent-b","by":"ops","reason":"odd refunds","at":`} {
		if !strings.Contains(r.Body, want) {
			t.Errorf("no %s in %s", want, r.Body)
		}
	}
	if r.get("everyone") != nil {
		t.Fatal(r.Body)
	}

	// A stop outlasts its client in the configuration, and can still be lifted.
	s.svc.Clients = slices.DeleteFunc(s.svc.Clients, func(c service.Client) bool { return c.Name == "agent-b" })
	s.want(s.do("tok-op", "POST", "/v1/clients/*/stop", `{}`), 200, "")
	r = s.want(s.do("tok-view", "GET", "/v1/clients", ""), 200, "")
	if !strings.Contains(r.Body, `{"name":"agent-b","stopped":{`) || r.get("everyone.by") != "ops" || strings.Contains(r.Body, `"name":"*"`) {
		t.Fatal(r.Body)
	}
	s.want(s.do("tok-op", "POST", "/v1/clients/agent-b/start", `{}`), 200, "")
	s.want(s.do("tok-op", "POST", "/v1/clients/agent-b/start", `{}`), 404, "client_not_found")

	s.svc.Clients = nil
	s.want(s.do("tok-op", "POST", "/v1/clients/*/start", `{}`), 200, "")
	if r = s.want(s.do("tok-view", "GET", "/v1/clients", ""), 200, ""); r.Body != `{"clients":[]}`+"\n" {
		t.Fatal(r.Body)
	}
}

// broken is a database that fails when told to.
type broken struct {
	runner.Store
	set, count, lift atomic.Bool
}

var errBroken = errors.New("disk full")

func (b *broken) SetStop(st store.Stop) error {
	if b.set.Load() {
		return errBroken
	}
	return b.Store.SetStop(st)
}

func (b *broken) Active() ([]string, error) {
	if b.count.Load() {
		return nil, errBroken
	}
	return b.Store.Active()
}

func (b *broken) LiftStop(client, by string, now time.Time) error {
	if b.lift.Load() {
		return errBroken
	}
	return b.Store.LiftStop(client, by, now)
}

func TestStopWithABrokenDatabase(t *testing.T) {
	b := &broken{}
	s := newServerWith(t, "testdata/catalog.yaml", func(st runner.Store) runner.Store { b.Store = st; return b })

	// Only the count failed: the stop worked.
	b.count.Store(true)
	if r := s.want(s.do("tok-op", "POST", "/v1/clients/agent-a/stop", `{}`), 200, ""); r.Body != "{}\n" {
		t.Fatal(r.Body)
	}
	b.count.Store(false)

	b.lift.Store(true)
	r := s.want(s.do("tok-op", "POST", "/v1/clients/agent-a/start", `{}`), 500, "internal")
	if !strings.Contains(r.Body, "still stopped") || !strings.Contains(r.Body, "try again") {
		t.Fatal(r.Body)
	}
	s.want(s.do("tok-a", "POST", "/v1/transactions", `{}`), 409, "stopped")
	b.lift.Store(false)

	b.set.Store(true)
	r = s.want(s.do("tok-op", "POST", "/v1/clients/agent-b/stop", `{}`), 500, "stop_not_saved")
	if !strings.Contains(r.Body, "until makegood restarts") || strings.Contains(r.Body, "not known") || strings.Contains(r.Body, "disk full") {
		t.Fatal(r.Body)
	}
	s.want(s.do("tok-b", "POST", "/v1/transactions", `{}`), 409, "stopped")
	b.count.Store(true)
	r = s.want(s.do("tok-op", "POST", "/v1/clients/agent-b/stop", `{}`), 500, "stop_not_saved")
	if !strings.Contains(r.Body, "not known") {
		t.Fatal(r.Body)
	}
}

func TestAStoppedOperatorStartsNoWorkForOthers(t *testing.T) {
	s := newServer(t)
	run := func(token, id, body string) reply {
		t.Helper()
		return s.do(token, "POST", "/v1/transactions/"+id+"/operations", body)
	}
	const refund = `{"operation":"payment.refund","input":{"payment":"p1","amount":200}}`

	open := s.begin("tok-a", `{}`)
	asked := s.begin("tok-a", `{}`)
	s.want(run("tok-a", asked, refund), 200, "")
	done := s.begin("tok-a", `{}`)
	s.want(run("tok-a", done, ticket), 200, "")
	unsure := s.begin("tok-a", `{}`)
	s.answer(lost)
	s.want(run("tok-a", unsure, `{"operation":"payment.refund","input":{"payment":"p2","amount":5}}`), 200, "")
	s.until(unsure, engine.RequiresAttention)
	s.answer(yes)

	refused := func(client string) {
		t.Helper()
		calls := s.calls.Load()
		r := s.want(run("tok-op", open, ticket), 409, "stopped")
		if !strings.Contains(r.Body, "client "+client+" was stopped by ops") {
			t.Fatal(r.Body)
		}
		if r = s.do("tok-op", "GET", "/v1/transactions/"+open, ""); r.get("operations.0") != nil || s.calls.Load() != calls {
			t.Fatalf("a refused operation was added or called: %s", r.Body)
		}
	}
	s.want(s.do("tok-op", "POST", "/v1/clients/ops/stop", `{}`), 200, "")
	refused("ops")

	// Decisions are not new work.
	s.want(s.do("tok-op", "POST", "/v1/transactions/"+asked+"/operations/op1/approve", `{}`), 200, "")
	s.want(s.do("tok-op", "POST", "/v1/transactions/"+unsure+"/operations/op1/resolve", `{"outcome":"not_applied"}`), 200, "")
	s.want(s.do("tok-op", "POST", "/v1/transactions/"+done+"/compensate", `{}`), 200, "")
	s.until(done, engine.Compensated)

	s.want(s.do("tok-op", "POST", "/v1/clients/*/stop", `{}`), 200, "")
	refused("agent-a")
	s.want(s.do("tok-op", "POST", "/v1/clients/ops/start", `{}`), 200, "")
	s.want(run("tok-op", open, ticket), 409, "stopped")
	s.want(s.do("tok-op", "POST", "/v1/clients/*/start", `{}`), 200, "")
	s.want(run("tok-op", open, ticket), 200, "")
}

func TestDailyLimit(t *testing.T) {
	s := newLimitedServer(t, "testdata/catalog.yaml", map[string][]engine.Limit{"agent-a": {
		{Operations: []string{"payment.refund"}, Runs: 2, Sum: map[string]float64{"input.amount": 90}}}})
	refund := func(payment string, amount int) string {
		return fmt.Sprintf(`{"operation":"payment.refund","input":{"payment":%q,"amount":%d}}`, payment, amount)
	}
	run := func(token, id, body string) reply {
		t.Helper()
		return s.do(token, "POST", "/v1/transactions/"+id+"/operations", body)
	}
	over := func(r reply, opID, message string) {
		t.Helper()
		s.want(r, 409, "limit_reached")
		if r.get("error.operation_id") != opID || r.get("error.message") != message+"; it starts again at 00:00 UTC" {
			t.Fatal(r.Body)
		}
	}
	used := func(runs, sum int) {
		t.Helper()
		r := s.want(s.do("tok-view", "GET", "/v1/clients", ""), 200, "")
		want := fmt.Sprintf(`{"name":"agent-a","role":"agent","limits":[{"operations":["payment.refund"],"runs":2,"runs_used":%d,"sum":{"input.amount":90},"sum_used":{"input.amount":%d}}]}`, runs, sum)
		if !strings.Contains(r.Body, want) || !strings.Contains(r.Body, `{"name":"agent-b","role":"agent"}`) {
			t.Fatalf("no %s in %s", want, r.Body)
		}
	}
	used(0, 0)

	over(s.do("tok-a", "POST", "/v1/transactions", `{"operations":[`+refund("b1", 50)+`,`+refund("b2", 50)+`]}`), "op2",
		"the daily limit of 90 for input.amount is reached: 50 used, 50 asked for")
	if r := s.want(s.do("tok-op", "GET", "/v1/transactions", ""), 200, ""); r.get("transactions.0") != nil || s.calls.Load() != 0 {
		t.Fatalf("a refused request left something: %s", r.Body)
	}
	used(0, 0)

	// A refusal gives the amount back, a lost reply keeps it.
	refused := s.begin("tok-a", `{}`)
	s.answer(func(catalog.Call) engine.Result { return engine.Result{Outcome: engine.Rejected, Error: "HTTP 400"} })
	if r := s.want(run("tok-a", refused, refund("p1", 40)), 200, ""); r.get("operation.state") != "FAILED" {
		t.Fatal(r.Body)
	}
	used(0, 0)
	s.answer(lost)
	s.want(run("tok-a", s.begin("tok-a", `{}`), refund("p2", 50)), 200, "")
	used(1, 50)

	s.answer(yes)
	id := s.begin("tok-a", `{}`)
	over(run("tok-a", id, refund("p3", 50)), "op1", "the daily limit of 90 for input.amount is reached: 50 used, 50 asked for")
	if r := s.do("tok-a", "GET", "/v1/transactions/"+id, ""); r.get("operations.0") != nil {
		t.Fatalf("a refused operation was added: %s", r.Body)
	}
	s.want(run("tok-a", id, refund("p4", 40)), 200, "")
	over(run("tok-a", id, refund("p5", 0)), "op2", "the daily limit of 2 runs is reached")
	over(s.do("tok-op", "POST", "/v1/transactions/"+refused+"/operations/op1/retry", `{}`), "op1", "the daily limit of 2 runs is reached")
	if r := s.do("tok-a", "GET", "/v1/transactions/"+refused, ""); r.get("operations.0.state") != "FAILED" {
		t.Fatal(r.Body)
	}
	used(2, 90)

	s.want(run("tok-b", s.begin("tok-b", `{}`), refund("p6", 50)), 200, "")
}

func TestListClientsReadsUsageOnlyForLimits(t *testing.T) {
	s := newLimitedServer(t, "testdata/catalog.yaml", map[string][]engine.Limit{"agent-a": {
		{Operations: []string{"ticket.*"}, Runs: 1}}})
	r := s.want(s.do("tok-view", "GET", "/v1/clients", ""), 200, "")
	if want := `"limits":[{"operations":["ticket.*"],"runs":1,"runs_used":0}]`; !strings.Contains(r.Body, want) {
		t.Fatalf("no %s in %s", want, r.Body)
	}
	s.st.Close()
	s.want(s.do("tok-view", "GET", "/v1/clients", ""), 500, "internal")
	s.svc.Limits = nil
	s.want(s.do("tok-view", "GET", "/v1/clients", ""), 200, "")
}
