package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/service"
	"github.com/alpkeskin/makegood/internal/store"
	"github.com/alpkeskin/makegood/internal/testpg"
)

type world struct {
	t     *testing.T
	st    *store.Store
	now   time.Time
	code  int
	got   []Message
	heads []http.Header
	raw   []string
	url   string
}

func newWorld(t *testing.T) *world {
	st, err := store.Open(testpg.Database(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w := &world{t: t, st: st, now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), code: 200}
	s := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if w.code == 200 {
			var m Message
			_ = json.Unmarshal(b, &m)
			w.got, w.raw, w.heads = append(w.got, m), append(w.raw, string(b)), append(w.heads, r.Header)
		}
		rw.WriteHeader(w.code)
	}))
	t.Cleanup(s.Close)
	w.url = s.URL + "/secret-path"
	return w
}

func (w *world) start(c Channel) *Notifier {
	w.t.Helper()
	c.Name, c.URL, c.Link = "ops", w.url, "https://mg.test"
	n, err := New(w.st, []Channel{c}, func() time.Time { return w.now }, slog.New(slog.DiscardHandler))
	if err != nil {
		w.t.Fatal(err)
	}
	return n
}

func (w *world) pass(n *Notifier) {
	w.t.Helper()
	if err := n.pass(context.Background(), n.channels[0]); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) save(tx *engine.Transaction, save func(*engine.Transaction, []engine.Event, time.Time) error) {
	w.t.Helper()
	plan := engine.Decide(tx, w.now, func(_ *engine.Transaction, op *engine.Operation) error { op.NeedsApproval = true; return nil })
	if err := save(tx, tx.TakeEvents(), plan.WakeAt); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) ask(id, operation string) *engine.Transaction {
	w.t.Helper()
	tx, err := engine.New(id, engine.Options{Key: "task-" + id, Owner: "bot"}, []engine.Operation{
		{ID: "r", Name: operation, Input: json.RawMessage(`{"card":"4111"}`), Policy: engine.Policy{Effect: engine.Irreversible}}}, w.now)
	if err != nil {
		w.t.Fatal(err)
	}
	w.save(tx, w.st.Create)
	return tx
}

func TestQuestionsArriveOnce(t *testing.T) {
	w := newWorld(t)
	w.ask("old", "payment.refund") // before the channel existed
	n := w.start(Channel{Type: "webhook", Secret: "s3cret", Operations: []string{"payment.*"}})
	w.pass(n)
	w.ask("a", "payment.refund")
	w.ask("b", "payment.refund")
	w.ask("c", "mail.send") // for someone else
	w.pass(n)
	w.pass(n)
	w.pass(w.start(Channel{Type: "webhook"})) // after a restart
	if len(w.got) != 1 || len(w.got[0].Questions) != 2 {
		t.Fatalf("%+v", w.got)
	}
	q := w.got[0].Questions[0]
	if q.Kind != "approval" || q.Operation != "payment.refund" || q.Client != "bot" || q.Link != "https://mg.test/transactions/"+q.TransactionID {
		t.Errorf("%+v", q)
	}
	if strings.Contains(w.raw[0], "4111") { // the random message ID never has a 1
		t.Error("the input left the machine")
	}
	at, sum, _ := strings.Cut(strings.TrimPrefix(w.heads[0].Get("Makegood-Signature"), "t="), ",v1=")
	mac := hmac.New(sha256.New, []byte("s3cret"))
	mac.Write([]byte(at + "." + w.raw[0]))
	if sum != hex.EncodeToString(mac.Sum(nil)) {
		t.Errorf("signature %v", w.heads[0])
	}
}

func TestFailuresAreTriedAgain(t *testing.T) {
	w := newWorld(t)
	n := w.start(Channel{Type: "webhook"})
	w.code = 500
	a := w.ask("a", "payment.refund")
	w.ask("b", "payment.refund")
	w.pass(n)
	s := n.Status()[0]
	if s.Failures != 1 || !strings.Contains(s.Error, "500") || strings.Contains(s.Error, "secret-path") {
		t.Errorf("%+v", s)
	}
	w.code = 200
	w.pass(n)
	if len(w.got) != 0 {
		t.Fatal("it did not wait")
	}
	// Someone answers in the meantime; makegood restarts.
	if err := engine.Reject(a, "r", "", "alice", w.now); err != nil {
		t.Fatal(err)
	}
	w.save(a, w.st.Save)
	w.now = w.now.Add(time.Minute)
	n = w.start(Channel{Type: "webhook"})
	w.pass(n)
	if len(w.got) != 1 || len(w.got[0].Questions) != 1 || w.got[0].Questions[0].TransactionID != "b" {
		t.Fatalf("%+v", w.got)
	}
	if s := n.Status()[0]; s.Failures != 0 || s.Error != "" || s.DeliveredAt.IsZero() {
		t.Errorf("%+v", s)
	}
}

func TestUnreachableDoesNotShowTheAddress(t *testing.T) {
	w := newWorld(t)
	w.url = "http://127.0.0.1:1/secret-path"
	n := w.start(Channel{Type: "slack"})
	if err := n.Test(context.Background(), boss, "ops"); err == nil || strings.Contains(err.Error(), "secret-path") {
		t.Error(err)
	}
}

func TestReminders(t *testing.T) {
	w := newWorld(t)
	n := w.start(Channel{Type: "webhook", RemindAfter: time.Hour})
	w.ask("a", "payment.refund")
	start := w.now
	count := func(after time.Duration) int {
		t.Helper()
		w.now = start.Add(after)
		w.pass(n)
		return len(w.got)
	}
	for _, step := range []struct {
		after time.Duration
		want  int
	}{{0, 1}, {59 * time.Minute, 1}, {61 * time.Minute, 2}, {90 * time.Minute, 2}, {119 * time.Minute, 2}, {121 * time.Minute, 3}, {5 * time.Hour, 4}} {
		if got := count(step.after); got != step.want {
			t.Fatalf("after %v there are %d messages, want %d", step.after, got, step.want)
		}
	}
	if w.got[1].Type != "reminder" {
		t.Errorf("%+v", w.got[1])
	}
}

var boss = service.Identity{Name: "ann", Role: service.Admin}

type viaTest struct{ to string }

func (v viaTest) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != "hooks.slack.com" {
		return nil, fmt.Errorf("a request to %s", r.URL.Host)
	}
	to, _ := url.Parse(v.to)
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = to.Scheme, to.Host
	return http.DefaultTransport.RoundTrip(r)
}

func TestManageSlack(t *testing.T) {
	w := newWorld(t)
	client.Transport = viaTest{w.url}
	t.Cleanup(func() { client.Transport = nil })
	n, err := New(w.st, []Channel{{Name: "pager", Type: "webhook", URL: w.url}}, func() time.Time { return w.now }, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	p := func(s string) *string { return &s }
	names := []string{"payment.refund", "mail.send"}
	good := SlackChange{URL: p("https://hooks.slack.com/services/T0/B0/abcdefgh"), Link: p("https://mg.test/"), RemindAfter: p("4h"), Operations: &[]string{"payment.*"}}
	with := func(change func(*SlackChange)) SlackChange { c := good; change(&c); return c }
	for what, c := range map[string]SlackChange{
		"no address":      with(func(c *SlackChange) { c.URL = nil }),
		"inner network":   with(func(c *SlackChange) { c.URL = p("http://169.254.169.254/services/T0/B0/abcdefgh") }),
		"lookalike":       with(func(c *SlackChange) { c.URL = p("https://hooks.slack.com.evil.test/services/T0/B0/abcdefgh") }),
		"hidden host":     with(func(c *SlackChange) { c.URL = p("https://hooks.slack.com@evil.test/services/T0/B0/abcdefgh") }),
		"other port":      with(func(c *SlackChange) { c.URL = p("https://hooks.slack.com:8443/services/T0/B0/abcdefgh") }),
		"no link":         with(func(c *SlackChange) { c.Link = nil }),
		"script link":     with(func(c *SlackChange) { c.Link = p("javascript:alert(1)") }),
		"too often":       with(func(c *SlackChange) { c.RemindAfter = p("5s") }),
		"wrong operation": with(func(c *SlackChange) { c.Operations = &[]string{"paymnt.*"} }),
	} {
		if _, err := n.AddSlack(boss, "x", c, names); err == nil {
			t.Errorf("%s was accepted", what)
		}
	}
	for _, name := range []string{"", "../x", "a\nb", "pager"} {
		if _, err := n.AddSlack(boss, name, good, names); err == nil {
			t.Errorf("the name %q was accepted", name)
		}
	}
	if _, err := n.AddSlack(service.Identity{Name: "bob", Role: service.Approver}, "x", good, names); err == nil {
		t.Error("an approver added a channel")
	}

	ctx, cancel := context.WithCancel(context.Background())
	ran := make(chan struct{})
	go func() { n.Run(ctx); close(ran) }()
	s, err := n.AddSlack(boss, "#approvals", good, names)
	if err != nil || s.AddressEnd != "efgh" || s.RemindAfter != "4h" || s.Link != "https://mg.test" {
		t.Fatalf("%+v %v", s, err)
	}
	if err := n.Test(ctx, boss, "#approvals"); err != nil {
		t.Error(err)
	}
	if s, err = n.ChangeSlack(boss, "#approvals", SlackChange{RemindAfter: p(""), Operations: &[]string{}}, names); err != nil || s.RemindAfter != "" || s.AddressEnd != "efgh" || len(s.Operations) != 0 {
		t.Errorf("%+v %v", s, err)
	}
	if _, err := n.ChangeSlack(boss, "#approvals", SlackChange{}, names); err != nil { // not in the audit log, see below
		t.Error(err)
	}
	if _, err := n.ChangeSlack(boss, "pager", SlackChange{}, names); err == nil {
		t.Error("a webhook of the configuration was changed")
	}
	cancel()
	<-ran

	// After a restart it is still there, until someone removes it.
	again := func() *Notifier {
		n, err := New(w.st, nil, func() time.Time { return w.now }, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	n = again()
	if list := n.Status(); len(list) != 1 || list[0].Name != "#approvals" {
		t.Fatalf("%+v", list)
	}
	if _, err := New(w.st, []Channel{{Name: "#approvals", Type: "webhook"}}, time.Now, slog.New(slog.DiscardHandler)); err == nil {
		t.Error("two channels have the same name")
	}
	w.ask("a", "payment.refund")
	if c, _ := w.st.Cursor("#approvals"); c.Seq != 0 {
		t.Fatalf("%+v", c)
	}
	if err := n.RemoveSlack(boss, "#approvals"); err != nil {
		t.Fatal(err)
	}
	if c, err := w.st.Cursor("#approvals"); err != nil || !c.DeliveredAt.IsZero() || c.Seq == 0 {
		t.Errorf("its position was kept: %+v %v", c, err)
	}
	if list := again().Status(); len(list) != 0 {
		t.Errorf("%+v", list)
	}
	entries, _, err := w.st.AuditLog(store.AuditFilter{Accounts: true, Limit: 10})
	if err != nil || len(entries) != 3 || entries[0].Type != "channel.removed" || strings.Contains(fmt.Sprint(entries), "hooks.slack") {
		t.Errorf("%+v %v", entries, err)
	}
}

func TestSlackSaysWhy(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(404)
		fmt.Fprint(w, "no_service")
	}))
	defer s.Close()
	if err := (&Channel{Type: "slack", URL: s.URL}).send(context.Background(), Message{Type: "test"}); err == nil || !strings.Contains(err.Error(), "no_service") {
		t.Error(err)
	}
}

func TestSlackText(t *testing.T) {
	w := newWorld(t)
	n := w.start(Channel{Type: "slack"})
	tx, err := engine.New("a", engine.Options{Key: "<!channel> & \u202ex", Owner: "bot"}, []engine.Operation{{ID: "r", Name: "payment.refund"}}, w.now)
	if err != nil {
		t.Fatal(err)
	}
	w.save(tx, w.st.Create)
	w.pass(n)
	var body struct{ Text string }
	_ = json.Unmarshal([]byte(w.raw[0]), &body)
	if want := "*1 question waits for a person*\n<https://mg.test/transactions/a|Approve payment.refund>: &lt;!channel&gt; &amp; ?x, started by bot"; body.Text != want {
		t.Errorf("%q", body.Text)
	}
}

func (w *world) found(kind, operation, id string, settle time.Duration) {
	w.t.Helper()
	if _, err := w.st.Sighted(store.Finding{Kind: kind, Operation: operation, ResourceID: id, OtherID: "srv_1"}, w.now, settle); err != nil {
		w.t.Fatal(err)
	}
}

func TestFindingsArriveOnce(t *testing.T) {
	w := newWorld(t)
	w.found("missing", "server.create", "before", 0) // before the channel existed
	n := w.start(Channel{Type: "webhook", Operations: []string{"server.*"}})
	w.found("duplicate", "server.create", "srv_2", 0)
	w.found("unknown", "server.create", "srv_3", time.Minute) // not open yet
	w.found("missing", "note.create", "n1", 0)                // for someone else
	w.pass(n)
	w.pass(n)
	if len(w.got) != 1 || w.got[0].Type != "findings" || len(w.got[0].Findings) != 1 {
		t.Fatalf("%+v", w.got)
	}
	f := w.got[0].Findings[0]
	if f.Kind != "duplicate" || f.ResourceID != "srv_2" || f.OtherID != "srv_1" || f.Link != "https://mg.test/sweep" {
		t.Errorf("%+v", f)
	}
	w.now = w.now.Add(time.Minute)
	w.found("unknown", "server.create", "srv_3", time.Minute)
	w.pass(w.start(Channel{Type: "webhook", Operations: []string{"server.*"}})) // after a restart
	if len(w.got) != 2 || w.got[1].Findings[0].ResourceID != "srv_3" {
		t.Fatalf("%+v", w.got)
	}
	text := slackText(w.got[0])
	if !strings.Contains(text, "sweep found 1 difference") || !strings.Contains(text, "srv_2") || !strings.Contains(text, "duplicate of srv_1") {
		t.Errorf("%s", text)
	}
}
