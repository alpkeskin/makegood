package api

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/alpkeskin/makegood/internal/engine"
)

func previewServer(t *testing.T) *server {
	t.Helper()
	for _, name := range []string{"PAY_TOKEN", "EXTRA_TOKEN", "CRM_TOKEN"} {
		t.Setenv(name, "s3cret-"+name)
	}
	return newLimitedServer(t, "testdata/preview.yaml", map[string][]engine.Limit{"agent-a": {
		{Operations: []string{"payment.*"}, Sum: map[string]float64{"input.amount": 5000}}}})
}

func pay(id, payment string, amount int, more string) string {
	return fmt.Sprintf(`{"id":%q,"operation":"payment.refund","input":{"payment":%q,"amount":%d,"card":{"number":"4111"}}%s}`, id, payment, amount, more)
}

func ops(list ...string) string { return `{"operations":[` + strings.Join(list, ",") + `]}` }

// problems lists "code operation" of a preview.
func (r reply) problems() []string {
	out := []string{}
	list, _ := r.V["problems"].([]any)
	for _, p := range list {
		m := p.(map[string]any)
		id, _ := m["operation_id"].(string)
		out = append(out, strings.TrimSpace(fmt.Sprint(m["code"], " ", id)))
	}
	return out
}

func TestPreviewSaysWhatWouldHappen(t *testing.T) {
	s := previewServer(t)
	r := s.want(s.do("tok-op", "POST", "/v1/preview", ops(
		pay("a", "p1", 2000, ""),
		`{"id":"t","operation":"ticket.create","input":{"title":"x"}}`,
		`{"id":"c","operation":"ticket.close","depends_on":["t"],"input":{"id":"${operations.t.output.id}"}}`,
		`{"id":"n","operation":"crm.note","input":{"text":"hi"}}`,
		`{"id":"f","operation":"payment.find","input":{"p":"x"}}`,
	)), 200, "")
	want := `{"ok":true,"problems":[],"operations":[` +
		`{"id":"a","operation":"payment.refund","effect":"irreversible","input":{"amount":2000,"card":{"number":"***"},"note":"none","payment":"p1"},"input_known":true,"approvals":2,` +
		`"request":{"method":"POST","url":"https://api.test/refunds?card=***","headers":{"Accept":"application/json","Authorization":"Bearer env:PAY_TOKEN","Content-Type":"application/x-www-form-urlencoded","Idempotency-Key":"TRANSACTION.a","User-Agent":"makegood","X-Extra":"env:EXTRA_TOKEN"},"body":"a=2000\u0026c=***\u0026p=p1"},` +
		`"lost_reply":["key","check","person"],"undo":""},` +
		`{"id":"t","operation":"ticket.create","effect":"compensatable","input":{"title":"x"},"input_known":true,"approvals":0,` +
		`"request":{"method":"POST","url":"https://api.test/tickets","headers":{"Accept":"application/json","Content-Type":"application/json","User-Agent":"makegood"},"body":{"big":12345678901234567890,"title":"x"}},"lost_reply":["person"],"undo":"ticket.close"},` +
		`{"id":"c","operation":"ticket.close","effect":"irreversible","input":{"id":"${operations.t.output.id}"},"input_known":false,"lost_reply":["repeat","person"],"undo":""},` +
		`{"id":"n","operation":"crm.note","effect":"irreversible","input":{"text":"hi"},"input_known":true,"approvals":0,"request":{"server":"crm","tool":"add_note","arguments":{"body":"hi"}},"lost_reply":["person"],"undo":""},` +
		`{"id":"f","operation":"payment.find","effect":"none","input":{"p":"x"},"input_known":true,"approvals":0,"request":{"method":"GET","url":"https://api.test/refunds/x","headers":{"Accept":"application/json","User-Agent":"makegood"}},"lost_reply":["repeat"],"undo":""}]}`
	if got := strings.TrimSpace(r.Body); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestPreviewListsEveryProblem(t *testing.T) {
	s := previewServer(t)
	s.want(s.do("tok-op", "POST", "/v1/clients/agent-a/stop", `{}`), 200, "")
	r := s.want(s.do("tok-a", "POST", "/v1/preview", ops(
		`{"id":"u","operation":"nope"}`,
		`{"id":"i","operation":"ticket.create","input":{}}`,
		pay("a", "p1", 3000, ""), pay("b", "p2", 3000, ""), pay("c", "p1", 10, ""),
		`{"id":"r","operation":"ticket.close","input":{"id":"${operations.a.output.id}"}}`,
		`{"id":"d","operation":"ticket.close","depends_on":["gone"],"input":{"id":"1"}}`,
	)), 200, "")
	got, want := r.problems(), []string{"stopped", "unknown_operation u", "invalid_input i", "limit_reached b", "unique_conflict c", "invalid_input r", "invalid_operation d"}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) || r.V["ok"] != false {
		t.Errorf("%q\n%s", got, r.Body)
	}
}

// What cannot be sent is only noticed when it is sent. Preview can tell before.
func TestPreviewTriesToBuildTheRequest(t *testing.T) {
	s := previewServer(t)
	r := s.do("tok-a", "POST", "/v1/preview", ops(`{"id":"x","operation":"ticket.close","input":{"id":"a\nb"}}`))
	if got := r.problems(); !slices.Equal(got, []string{"invalid_input x"}) {
		t.Error(r.Body)
	}
}

func TestPreviewAccess(t *testing.T) {
	s := previewServer(t)
	body := func(client, op string) string { return `{"client":"` + client + `","operations":[` + op + `]}` }
	refund := pay("a", "p1", 10, "")
	for _, c := range []struct {
		token, body string
		status      int
		code        string
	}{
		{"", ops(refund), 401, ""},
		{"tok-view", ops(refund), 403, "forbidden"},
		{"tok-view", body("agent-a", refund), 403, "forbidden"},
		{"tok-a", body("agent-b", refund), 403, "forbidden"},
		{"tok-op", body("nobody", refund), 404, "client_not_found"},
		{"tok-op", body("eve", refund), 403, "forbidden"},
		{"tok-a", `{"key":"k"}`, 400, "invalid_request"},
		{"tok-a", `{"operations":[],"nope":1}`, 400, "invalid_request"},
	} {
		s.want(s.do(c.token, "POST", "/v1/preview", c.body), c.status, c.code)
	}
	r := s.want(s.do("tok-a", "POST", "/v1/preview", body("agent-a", refund)), 200, "")
	if r.V["ok"] != true || strings.Contains(r.Body, "api.test") || strings.Contains(r.Body, "env:") || strings.Contains(r.Body, "4111") {
		t.Errorf("an agent sees %s", r.Body)
	}
	// As the client, with its limits and rights, but with the request.
	r = s.do("tok-op", "POST", "/v1/preview", body("agent-a", pay("a", "p1", 6000, "")))
	if !slices.Equal(r.problems(), []string{"limit_reached a"}) || !strings.Contains(r.Body, "api.test") {
		t.Error(r.Body)
	}
	r = s.do("tok-op", "POST", "/v1/preview", body("ticker", refund))
	if !slices.Equal(r.problems(), []string{"forbidden a"}) || strings.Contains(r.Body, "api.test") {
		t.Error(r.Body)
	}
	if strings.Contains(r.Body, "s3cret") {
		t.Error("a credential is shown")
	}
}

// What does not fit the schema may hold a secret in a place where it is not masked.
func TestPreviewDoesNotRepeatWrongInput(t *testing.T) {
	s := previewServer(t)
	r := s.do("tok-op", "POST", "/v1/preview", ops(`{"id":"a","operation":"payment.refund","input":{"payment":"p1","amount":1,"card":["4111"]}}`))
	if strings.Contains(r.Body, "4111") || !slices.Equal(r.problems(), []string{"invalid_input a"}) {
		t.Error(r.Body)
	}
}

// The same requests, first to preview and then for real.
func TestPreviewAgreesWithTheRealRequest(t *testing.T) {
	s := previewServer(t)
	for i, c := range []struct {
		token, body string
		before      func()
	}{
		{token: "tok-a", body: ops(pay("a", "p1", 10, ""))},
		{token: "tok-a", body: ops(pay("a", "p1", 10, ""))},
		{token: "tok-b", body: ops(pay("a", "p1", 10, ""))},
		{token: "tok-a", body: ops(pay("a", "p2", 90, ""), pay("b", "p2", 80, ""))},
		{token: "tok-a", body: ops(pay("a", "p3", 6000, ""))},
		{token: "tok-a", body: ops(pay("a", "p3", 5000, ""))},
		{token: "tok-b", body: ops(pay("a", "p4", 6000, ""))},
		{token: "tok-a", body: ops(pay("a", "p5", -1, ""))},
		{token: "tok-a", body: ops(pay("a", "p5", 1, `,"depends_on":["a"]`))},
		{token: "tok-a", body: ops(pay("a.b", "p5", 1, ""))},
		{token: "tok-a", body: ops(pay("a", "p5", 1, ""), pay("a", "p6", 1, ""))},
		{token: "tok-a", body: ops(`{"operation":"ticket.create","input":{"title":"x"}}`, `{"operation":"ticket.create","input":{"title":"x"}}`)},
		{token: "tok-a", body: ops(`{"operation":"ticket.create","input":{"title":"x"}}`, `{"operation":"ticket.create","input":{"title":"x"},"allow_repeat":true}`)},
		{token: "tok-a", body: ops(`{"operation":"ticket.create","input":[1]}`)},
		{token: "tok-a", body: ops(`{"operation":"ticket.create"}`, `{"operation":"ticket.close","depends_on":["op1"],"input":{"id":"${operations.op1.output.nope}"}}`)},
		{token: "tok-a", body: ops(`{"operation":"gone.away"}`)},
		{token: "tok-tick", body: ops(`{"operation":"gone.away"}`)},
		{token: "tok-tick", body: ops(pay("a", "p7", 1, ""))},
		{token: "tok-a", body: `{"on_failure":"x","operations":[` + pay("a", "p8", 1, "") + `]}`},
		{token: "tok-a", body: `{"key":"k","operations":[` + pay("a", "p8", 1, "") + `]}`},
		{token: "tok-a", body: `{"key":"k","operations":[` + pay("a", "p8", 1, "") + `]}`},
		{token: "tok-a", body: `{"key":"k","operations":[` + pay("a", "p9", 1, "") + `]}`},
		{token: "tok-view", body: ops(pay("a", "p9", 1, ""))},
		{token: "tok-op", body: ops(pay("a", "p10", 9000, ""))},
		{token: "tok-a", body: ops(pay("a", "p11", 1, "")), before: func() { s.want(s.do("tok-op", "POST", "/v1/clients/agent-a/stop", `{}`), 200, "") }},
		{token: "tok-b", body: ops(pay("a", "p11", 1, ""))},
		{token: "tok-a", body: `{"key":"k","operations":[` + pay("a", "p8", 1, "") + `]}`},
	} {
		if c.before != nil {
			c.before()
		}
		events := s.do("tok-op", "GET", "/v1/events?limit=500", "").Body
		clients := s.do("tok-op", "GET", "/v1/clients", "").Body
		calls := s.calls.Load()
		codes := []string{}
		s.do(c.token, "POST", "/v1/preview", c.body)
		p := s.do(c.token, "POST", "/v1/preview", c.body)
		if code, _ := p.get("error.code").(string); code != "" {
			codes = append(codes, code)
		}
		for _, x := range p.problems() {
			codes = append(codes, strings.Fields(x)[0])
		}
		if s.calls.Load() != calls || s.do("tok-op", "GET", "/v1/events?limit=500", "").Body != events || s.do("tok-op", "GET", "/v1/clients", "").Body != clients {
			t.Errorf("%d: preview left something behind", i)
		}

		r := s.do(c.token, "POST", "/v1/transactions", c.body)
		code, _ := r.get("error.code").(string)
		if code == "" && (len(codes) > 0 || p.V["ok"] != true) || code != "" && !slices.Contains(codes, code) {
			t.Errorf("%d: preview says %q, the real request %d %q\n%s\n%s", i, codes, r.Status, code, p.Body, r.Body)
		}
		if r.Status == 200 && p.V["transaction_id"] != r.V["id"] {
			t.Errorf("%d: preview does not name the transaction that is there: %s", i, p.Body)
		}
		if r.Status == 201 { // calls of this one must not disturb the next comparison
			id := r.V["id"].(string)
			for range 500 {
				state := s.do("tok-op", "GET", "/v1/transactions/"+id, "").get("state")
				if state == "COMPLETED" || state == "WAITING" || state == "FAILED" {
					break
				}
			}
		}
	}
}

func TestPreviewShowsTheEarlierWork(t *testing.T) {
	s := previewServer(t)
	id := s.begin("tok-a", ops(pay("a", "p1", 10, "")))
	for token, sees := range map[string]bool{"tok-a": true, "tok-b": false} {
		r := s.do(token, "POST", "/v1/preview", ops(pay("z", "p1", 10, "")))
		b, _ := json.Marshal(r.get("problems.0"))
		if strings.Contains(string(b), id) != sees {
			t.Errorf("%s: %s", token, b)
		}
	}
}
