package api

import (
	"strings"
	"testing"

	"github.com/alpkeskin/makegood/internal/engine"
)

const refund = `{"key":"K-1","operations":[{"id":"r","operation":"payment.refund","input":{"payment":"p1","amount":500}}]}`

func TestRoles(t *testing.T) {
	s := newServer(t)
	for _, token := range []string{"tok-view", "tok-pay", "tok-any"} {
		s.want(s.do(token, "POST", "/v1/transactions", refund), 403, "forbidden")
	}
	id := s.begin("tok-a", refund)
	s.until(id, engine.Waiting)
	tx := "/v1/transactions/" + id

	// All people see it, but it asks only those who may answer.
	for token, asked := range map[string]bool{"tok-view": false, "tok-pay": false, "tok-any": true, "tok-op": true} {
		r := s.want(s.do(token, "GET", tx, ""), 200, "")
		if got := r.get("operations.0.decisions") != nil; got != asked {
			t.Errorf("%s sees %s", token, r.Body)
		}
		if got := r.get("decisions") != nil; got != asked {
			t.Errorf("%s sees %s", token, r.Body)
		}
	}
	for _, token := range []string{"tok-view", "tok-pay"} {
		for _, action := range []string{"/operations/r/approve", "/operations/r/reject", "/operations/r/retry", "/operations/r/resolve",
			"/pause", "/resume", "/commit", "/cancel", "/compensate"} {
			s.want(s.do(token, "POST", tx+action, ""), 403, "forbidden")
		}
		s.want(s.do(token, "POST", tx+"/operations", `{"operation":"ticket.create","input":{"title":"x"}}`), 403, "forbidden")
		s.want(s.do(token, "GET", "/v1/users", ""), 403, "forbidden")
		s.want(s.do(token, "GET", "/v1/channels", ""), 403, "forbidden")
	}
	if s.calls.Load() != 0 {
		t.Fatal("something ran")
	}
	s.want(s.do("tok-any", "POST", tx+"/operations/r/approve", ""), 200, "")
	s.until(id, engine.Completed)
}

func TestQuestionsForMe(t *testing.T) {
	s := newServer(t)
	s.answer(lost)
	mine := s.begin("tok-a", `{"operations":[{"id":"t","operation":"ticket.create","input":{"title":"x"}}]}`)
	s.until(mine, engine.RequiresAttention)
	for _, p := range []string{"p1", "p2", "p3"} { // newer ones that pat cannot answer, more than fit in a page
		id := s.begin("tok-a", strings.NewReplacer(`"key":"K-1",`, "", "p1", p).Replace(refund))
		s.until(id, engine.Waiting)
	}
	const list = "/v1/transactions?for_me=true&state=WAITING,REQUIRES_ATTENTION&limit=2"
	if r := s.want(s.do("tok-pay", "GET", list, ""), 200, ""); r.get("transactions.0.id") != mine || len(r.get("transactions").([]any)) != 1 {
		t.Errorf("pat: %s", r.Body)
	}
	if r := s.want(s.do("tok-any", "GET", list+"&offset=2", ""), 200, ""); len(r.get("transactions").([]any)) != 2 {
		t.Errorf("ann: %s", r.Body)
	}
	for _, token := range []string{"tok-view", "tok-a"} {
		if r := s.want(s.do(token, "GET", list, ""), 200, ""); len(r.get("transactions").([]any)) != 0 {
			t.Errorf("%s: %s", token, r.Body)
		}
	}
}

func TestLimitedApproverLeavesEmptyTransactions(t *testing.T) {
	s := newServer(t)
	tx := "/v1/transactions/" + s.begin("tok-a", `{}`)
	s.want(s.do("tok-pay", "POST", tx+"/compensate", ""), 403, "forbidden")
	s.want(s.do("tok-any", "POST", tx+"/compensate", ""), 200, "")
}

func TestTwoPeopleApprove(t *testing.T) {
	s := newServer(t)
	id := s.begin("tok-a", strings.Replace(refund, "500", "1000.01", 1))
	s.until(id, engine.Waiting)
	tx := "/v1/transactions/" + id
	r := s.want(s.do("tok-any", "POST", tx+"/operations/r/approve", ""), 200, "")
	if r.get("state") != "WAITING" || r.get("operations.0.approved_by.0") != "ann" || r.get("operations.0.approvals") != 2.0 {
		t.Fatal(r.Body)
	}
	if r.get("operations.0.decisions") != nil {
		t.Errorf("ann is asked again: %s", r.Body)
	}
	s.want(s.do("tok-any", "POST", tx+"/operations/r/approve", ""), 409, "already_approved")
	if s.calls.Load() != 0 {
		t.Fatal("it ran after one approval")
	}
	s.want(s.do("tok-op", "POST", tx+"/operations/r/approve", ""), 200, "")
	s.until(id, engine.Completed)

	r = s.want(s.do("tok-view", "GET", "/v1/audit", ""), 200, "")
	if r.get("total") != 2.0 || r.get("entries.0.by") != "ops" || r.get("entries.0.type") != "operation.approved" ||
		r.get("entries.0.task") != "K-1" || r.get("entries.0.operation") != "payment.refund" {
		t.Errorf("audit %s", r.Body)
	}
	for query, total := range map[string]float64{"by=ann": 1, "type=operation.approved": 1, "type=operation.approved,operation.approval_added": 2,
		"q=k-1": 2, "q=nothing": 0, "until=2020-01-01T00:00:00Z": 0, "since=2020-01-01T00:00:00Z": 2, "limit=1&offset=1": 2} {
		if r := s.want(s.do("tok-view", "GET", "/v1/audit?"+query, ""), 200, ""); r.get("total") != total {
			t.Errorf("%s: %s", query, r.Body)
		}
	}
	s.want(s.do("tok-a", "GET", "/v1/audit", ""), 403, "forbidden")
	s.want(s.do("tok-view", "GET", "/v1/audit?since=today", ""), 400, "invalid_request")
}

func TestManagePeople(t *testing.T) {
	s := newServer(t)
	s.want(s.do("tok-op", "POST", "/v1/users", `{"name":"Fin@Example.com","role":"approver","operations":["payment.*"]}`), 201, "")
	for body, code := range map[string]string{
		`{"name":"fin@example.com"}`:                               "name_taken",
		`{"name":"AGENT-A"}`:                                       "name_taken",
		`{"name":"a b"}`:                                           "invalid_request",
		`{"name":"x","role":"agent"}`:                              "invalid_request",
		`{"name":"x","role":"operator"}`:                           "invalid_request",
		`{"name":"x","role":"approver","operations":["paymnt.*"]}`: "invalid_request",
		`{"name":"x","rol":"admin"}`:                               "invalid_request",
	} {
		if r := s.do("tok-op", "POST", "/v1/users", body); r.get("error.code") != code {
			t.Errorf("%s: %s", body, r.Body)
		}
	}
	r := s.want(s.do("tok-op", "GET", "/v1/users", ""), 200, "")
	if r.get("users.0.name") != "fin@example.com" || strings.Contains(r.Body, "pbkdf2") {
		t.Errorf("users %s", r.Body)
	}
	// An admin has no limits, so old ones do not come back by surprise.
	if r := s.want(s.do("tok-op", "PATCH", "/v1/users/fin@example.com", `{"role":"admin"}`), 200, ""); r.get("operations") != nil {
		t.Error(r.Body)
	}
	s.want(s.do("tok-op", "PATCH", "/v1/users/nobody", `{"role":"admin"}`), 404, "user_not_found")
	if r := s.want(s.do("tok-op", "GET", "/v1/audit", ""), 200, ""); r.get("total") != 2.0 || r.get("entries.0.type") != "user.changed" {
		t.Error(r.Body)
	}
	if r := s.want(s.do("tok-view", "GET", "/v1/audit", ""), 200, ""); r.get("total") != 0.0 {
		t.Errorf("a viewer sees changes to accounts: %s", r.Body)
	}
}

func TestManageChannels(t *testing.T) {
	s := newServer(t)
	const slack = `{"name":"#refunds","url":"https://hooks.slack.com/services/T0/B0/topsecret","link":"https://mg.test","operations":["payment.*"],"remind_after":"4h"}`
	s.want(s.do("tok-any", "POST", "/v1/channels", slack), 403, "forbidden")
	s.want(s.do("tok-op", "POST", "/v1/channels", strings.Replace(slack, "hooks.slack.com", "10.0.0.1", 1)), 400, "invalid_request")
	s.want(s.do("tok-op", "POST", "/v1/channels", slack), 201, "")
	s.want(s.do("tok-op", "POST", "/v1/channels", slack), 409, "name_taken")
	r := s.want(s.do("tok-op", "GET", "/v1/channels", ""), 200, "")
	if r.get("channels.0.address_end") != "cret" || strings.Contains(r.Body, "topsecret") || r.get("operations.0") == nil {
		t.Errorf("channels %s", r.Body)
	}
	s.want(s.do("tok-any", "GET", "/v1/channels", ""), 403, "forbidden")
	if r := s.want(s.do("tok-op", "PATCH", "/v1/channels/%23refunds", `{"operations":[]}`), 200, ""); r.get("operations") != nil || r.get("remind_after") != "4h" {
		t.Error(r.Body)
	}
	s.want(s.do("tok-any", "DELETE", "/v1/channels/%23refunds", ""), 403, "forbidden")
	s.want(s.do("tok-op", "DELETE", "/v1/channels/%23refunds", ""), 200, "")
	s.want(s.do("tok-op", "POST", "/v1/channels/%23refunds/test", "{}"), 404, "channel_not_found")
	if r := s.want(s.do("tok-view", "GET", "/v1/audit", ""), 200, ""); r.get("total") != 0.0 {
		t.Errorf("a viewer sees changes to channels: %s", r.Body)
	}
}
