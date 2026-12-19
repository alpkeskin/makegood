package fakeapi

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAPI(t *testing.T) {
	a := New()
	s := httptest.NewServer(a)
	defer s.Close()
	send := func(method, path, body, key string) (int, string) {
		req, _ := http.NewRequest(method, s.URL+path, strings.NewReader(body))
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, strings.TrimSpace(string(b))
	}
	if _, b := send("GET", "/refunds?payment=p1", "", ""); b != `{"items":[]}` {
		t.Fatal(b)
	}
	// Refunds ignore keys, like many real services. A repeat pays twice.
	send("POST", "/refunds", `{"payment":"p1","amount":5}`, "k")
	send("POST", "/refunds", `{"payment":"p1","amount":5}`, "k")
	if a.Count("refund", "p1") != 2 {
		t.Fatal(a.Count("refund", "p1"))
	}
	if _, b := send("GET", "/refunds?payment=p1", "", ""); !strings.Contains(b, `"id":"refund_1"`) {
		t.Fatal(b)
	}
	// Tickets honour keys.
	_, one := send("POST", "/tickets", `{"title":"x"}`, "k1")
	_, two := send("POST", "/tickets", `{"title":"x"}`, "k1")
	if one != two || a.Count("ticket", "x") != 1 {
		t.Fatal(one, two)
	}
	send("POST", "/tickets/ticket_3/close", "", "")
	if a.Count("closed", "ticket_3") != 1 {
		t.Fatal("not closed")
	}
	if code, _ := send("POST", "/tickets/nope/close", "", ""); code != 404 {
		t.Fatal(code)
	}
	if code, _ := send("POST", "/emails", `{"to":"refuse"}`, ""); code != 400 || a.Count("email", "refuse") != 0 {
		t.Fatal(code)
	}
}
