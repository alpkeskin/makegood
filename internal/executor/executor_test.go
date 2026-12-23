package executor

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alpkeskin/makegood/internal/catalog"
	"github.com/alpkeskin/makegood/internal/engine"
)

func def(url string) *catalog.Definition {
	return &catalog.Definition{Name: "x", Effect: engine.Unspecified, Timeout: catalog.Duration(2 * time.Second),
		Request: catalog.Request{Method: "POST", URL: url}, Output: map[string]string{"id": "${response.id}"}}
}

func do(d *catalog.Definition, input string) engine.Result {
	return NewHTTP().Do(context.Background(), catalog.Call{Def: d, Input: json.RawMessage(input), Key: "tx.op"})
}

func serve(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s.URL
}

func TestStatusCodes(t *testing.T) {
	for code, want := range map[int]engine.Outcome{
		200: engine.Applied, 201: engine.Applied, 204: engine.Applied,
		302: engine.Unknown,
		400: engine.Rejected, 401: engine.Rejected, 404: engine.Rejected, 422: engine.Rejected,
		408: engine.Unknown, 409: engine.Unknown, 429: engine.NotApplied,
		500: engine.Unknown, 502: engine.Unknown, 503: engine.Unknown,
	} {
		url := serve(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) })
		r := do(def(url), `{}`)
		if r.Outcome != want || r.Status != code {
			t.Errorf("%d: got %+v, want %s", code, r, want)
		}
		if want != engine.Applied && !strings.Contains(r.Error, "HTTP") {
			t.Errorf("%d: error %q", code, r.Error)
		}
	}
}

func TestStatusOverride(t *testing.T) {
	url := serve(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(409) })
	d := def(url)
	d.Status = map[int]engine.Outcome{409: engine.Applied}
	if r := do(d, `{}`); r.Outcome != engine.Applied || !r.OutputMissing {
		t.Fatalf("%+v", r)
	}
}

func TestNeverConnected(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	d := def("http://" + addr + "/${input.card}")
	r := do(d, `{"card":"4242"}`)
	if r.Outcome != engine.NotApplied {
		t.Fatalf("%+v", r)
	}
	if strings.Contains(r.Error, "4242") {
		t.Fatalf("input leaked into the error: %s", r.Error)
	}
}

func TestDroppedAfterTheRequestArrived(t *testing.T) {
	var hits atomic.Int32
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body)
		hits.Add(1)
		panic(http.ErrAbortHandler)
	})
	d := def(url)
	d.Request.JSON = map[string]any{"a": 1}
	if r := do(d, `{}`); r.Outcome != engine.Unknown || hits.Load() != 1 {
		t.Fatalf("%+v after %d hits", r, hits.Load())
	}
}

func TestTimeout(t *testing.T) {
	url := serve(t, func(_ http.ResponseWriter, r *http.Request) { io.ReadAll(r.Body); <-r.Context().Done() })
	d := def(url)
	d.Timeout = catalog.Duration(50 * time.Millisecond)
	if r := do(d, `{}`); r.Outcome != engine.Unknown || !strings.Contains(r.Error, "no reply within 50ms") {
		t.Fatalf("%+v", r)
	}
}

// Go resends some requests by itself when a reused connection dies. That would
// be a repeat makegood does not know about.
func TestNoHiddenResend(t *testing.T) {
	var hits atomic.Int32
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body)
		if hits.Add(1) > 1 {
			panic(http.ErrAbortHandler)
		}
		io.WriteString(w, `{"id":"1"}`)
	})
	d := def(url)
	d.Idempotency = &catalog.Idempotency{Header: "Idempotency-Key", TTL: catalog.Duration(time.Hour)}
	h := NewHTTP()
	call := catalog.Call{Def: d, Input: json.RawMessage(`{}`), Key: "k"}
	if r := h.Do(context.Background(), call); r.Outcome != engine.Applied {
		t.Fatalf("%+v", r)
	}
	if r := h.Do(context.Background(), call); r.Outcome != engine.Unknown || hits.Load() != 2 {
		t.Fatalf("%+v after %d hits, want 2", r, hits.Load())
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	var followed atomic.Bool
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/other" {
			followed.Store(true)
		}
		http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
	})
	if r := do(def(url), `{}`); r.Outcome != engine.Unknown || followed.Load() {
		t.Fatalf("%+v followed=%v", r, followed.Load())
	}
}

func TestReplies(t *testing.T) {
	big := `{"id":"1","pad":"` + strings.Repeat("x", maxResponse) + `"}`
	for name, tc := range map[string]struct {
		body    string
		missing bool
	}{
		"ok": {`{"id":"1"}`, false}, "empty": {``, true},
		"null": {`{"id":null}`, true}, "absent": {`{}`, true}, "too big": {big, true},
	} {
		url := serve(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, tc.body) })
		if r := do(def(url), `{}`); r.Outcome != engine.Applied || r.OutputMissing != tc.missing {
			t.Errorf("%s: %+v", name, r)
		}
	}
	url := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"id":9007199254740993,"secret":"s"}`)
	})
	if r := do(def(url), `{}`); string(r.Output) != `{"id":9007199254740993}` {
		t.Errorf("output %s", r.Output)
	}
}

// A proxy's maintenance page can come with a 200. It says nothing about the request.
func TestPageInPlaceOfAReply(t *testing.T) {
	const page = `<html>secret`
	for name, tc := range map[string]struct {
		body    string
		change  func(*catalog.Definition)
		want    engine.Outcome
		missing bool
	}{
		"page":            {page, func(*catalog.Definition) {}, engine.Unknown, false},
		"number first":    {`503 Service Unavailable`, func(*catalog.Definition) {}, engine.Unknown, false},
		"empty":           {``, func(*catalog.Definition) {}, engine.Applied, true},
		"read only":       {page, func(d *catalog.Definition) { d.Effect = engine.None }, engine.Applied, true},
		"declared status": {page, func(d *catalog.Definition) { d.Status = map[int]engine.Outcome{200: engine.Applied} }, engine.Applied, true},
		"no outputs":      {`OK`, func(d *catalog.Definition) { d.Output = nil }, engine.Applied, false},
	} {
		url := serve(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, tc.body) })
		d := def(url)
		tc.change(d)
		r := do(d, `{}`)
		if r.Outcome != tc.want || r.OutputMissing != tc.missing || r.Status != 200 {
			t.Errorf("%s: %+v", name, r)
		}
		if tc.want == engine.Unknown && r.Error != "HTTP 200, but the reply is not JSON" {
			t.Errorf("%s: error %q", name, r.Error)
		}
	}

	// Cut off, but it was the service that answered.
	url := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		io.WriteString(w, `{"id":`)
	})
	if r := do(def(url), `{}`); r.Outcome != engine.Applied || !r.OutputMissing {
		t.Errorf("cut off: %+v", r)
	}
}

func TestRequestIsBuiltFromTheCatalog(t *testing.T) {
	t.Setenv("MG_TOKEN", "tok")
	var got *http.Request
	var body string
	url := serve(t, func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got, body = r, string(b)
	})
	d := def(url + "/t/${input.id}")
	d.Output = nil
	d.Request.Bearer = "env:MG_TOKEN"
	d.Request.Headers = map[string]string{"X-Api-Key": "env:MG_TOKEN", "X-Ref": "r-${input.id}"}
	d.Request.JSON = map[string]any{"n": "${input.n}"}
	d.Idempotency = &catalog.Idempotency{Header: "Idempotency-Key"}
	if r := do(d, `{"id":"a/b","n":5}`); r.Outcome != engine.Applied || r.OutputMissing {
		t.Fatalf("%+v", r)
	}
	if got.RequestURI != "/t/a%2Fb" || body != `{"n":5}` || got.Header.Get("Authorization") != "Bearer tok" ||
		got.Header.Get("X-Api-Key") != "tok" || got.Header.Get("X-Ref") != "r-a/b" ||
		got.Header.Get("Idempotency-Key") != "tx.op" || got.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("%s %s %v", got.RequestURI, body, got.Header)
	}

	d.Request.JSON, d.Request.Form = nil, map[string]any{"amount": "${input.n}", "metadata[id]": "${input.id}", "expand[]": []any{"a", "b"}}
	do(d, `{"id":"a&b","n":5}`)
	if body != "amount=5&expand%5B%5D=a&expand%5B%5D=b&metadata%5Bid%5D=a%26b" || got.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		t.Fatalf("form %s", body)
	}
}

func TestNothingIsSentWhenTheRequestCannotBeBuilt(t *testing.T) {
	var hits atomic.Int32
	url := serve(t, func(http.ResponseWriter, *http.Request) { hits.Add(1) })
	for name, change := range map[string]func(*catalog.Definition){
		"no credential":  func(d *catalog.Definition) { d.Request.Bearer = "env:MG_NOT_SET" },
		"missing value":  func(d *catalog.Definition) { d.Request.JSON = "${input.zz}" },
		"path traversal": func(d *catalog.Definition) { d.Request.URL += "/${input.up}" },
		"header break":   func(d *catalog.Definition) { d.Request.Headers = map[string]string{"X-A": "${input.nl}"} },
	} {
		d := def(url)
		change(d)
		if r := do(d, `{"up":"..","nl":"a\r\nX-B: c"}`); r.Outcome != engine.Rejected || hits.Load() != 0 {
			t.Errorf("%s: %+v, %d hits", name, r, hits.Load())
		}
	}
}

func TestCheckFound(t *testing.T) {
	for body, want := range map[string]bool{`{"items":[{"id":"1"}]}`: true, `{"items":[]}`: false, `{"items":[{"id":null}]}`: false} {
		url := serve(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, body) })
		d := def(url)
		d.Effect, d.Output = engine.None, map[string]string{"id": "${response.items.0.id}"}
		r := NewHTTP().Do(context.Background(), catalog.Call{Def: d, Input: json.RawMessage(`{}`), Found: "output.id"})
		if r.Outcome != engine.Applied || r.Found != want {
			t.Errorf("%s: %+v", body, r)
		}
	}
	// A page that is not the expected API proves nothing.
	for _, page := range []string{`<html>login`, `503 Service Unavailable`} {
		url := serve(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, page) })
		if r := NewHTTP().Do(context.Background(), catalog.Call{Def: def(url), Input: json.RawMessage(`{}`), Found: "output.id"}); r.Outcome != engine.Unknown {
			t.Errorf("unreadable check: %s: %+v", page, r)
		}
	}
}

// A service that answers "no" in its own way has still answered no.
func TestCheckThatAnswersNo(t *testing.T) {
	for value, want := range map[string]bool{`false`: false, `0`: false, `0.0`: false, `""`: false, `[]`: false, `{}`: false, `null`: false,
		`true`: true, `1`: true, `"x"`: true, `[0]`: true} {
		url := serve(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, `{"id":`+value+`}`) })
		r := NewHTTP().Do(context.Background(), catalog.Call{Def: def(url), Input: json.RawMessage(`{}`), Found: "output.id"})
		if r.Outcome != engine.Applied || r.Found != want {
			t.Errorf("%s: %+v", value, r)
		}
	}
}

// Only the outputs of the operation being checked matter.
func TestCheckKeepsTheOutputsOfTheOperation(t *testing.T) {
	url := serve(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, `{"id":"1"}`) })
	d := def(url)
	d.Output["extra"] = "${response.extra}"
	r := NewHTTP().Do(context.Background(), catalog.Call{Def: d, Input: json.RawMessage(`{}`), Found: "output.id", Outputs: []string{"id"}})
	if string(r.Output) != `{"id":"1"}` || r.OutputMissing {
		t.Errorf("%+v", r)
	}
	r = NewHTTP().Do(context.Background(), catalog.Call{Def: d, Input: json.RawMessage(`{}`), Found: "output.id", Outputs: []string{"id", "extra"}})
	if !r.OutputMissing {
		t.Errorf("%+v", r)
	}
}

// "404 means it is not there" also holds when the body is an error page.
func TestCheckWithADeclaredStatus(t *testing.T) {
	url := serve(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) })
	d := def(url)
	d.Status = map[int]engine.Outcome{404: engine.Applied}
	r := NewHTTP().Do(context.Background(), catalog.Call{Def: d, Input: json.RawMessage(`{}`), Found: "output.id"})
	if r.Outcome != engine.Applied || r.Found {
		t.Fatalf("%+v", r)
	}
}

func TestNumbersInAForm(t *testing.T) {
	var body string
	url := serve(t, func(_ http.ResponseWriter, r *http.Request) { b, _ := io.ReadAll(r.Body); body = string(b) })
	d := def(url)
	d.Request.Form = map[string]any{"limit": json.Number("1000000")}
	if do(d, `{}`); body != "limit=1000000" {
		t.Fatal(body)
	}
}

// A service that refuses in the body of a 200 has refused.
func TestReplyRules(t *testing.T) {
	rules := []catalog.ReplyRule{
		{Present: []string{"${response.order_no}", "${response.error}"}, Outcome: engine.Unknown},
		{Present: []string{"${response.error}"}, Outcome: engine.Rejected},
	}
	for _, tc := range []struct {
		code      int
		body, out string
		want      engine.Outcome
		errorHas  string
	}{
		{200, `{"error":"no stock"}`, `{"id":null}`, engine.Rejected, "reply rule 2 matched: response.error"},
		{200, `{"order_no":"A1","error":"partial"}`, `{"id":"A1"}`, engine.Unknown, "reply rule 1 matched: response.order_no, response.error"},
		{200, `{"order_no":"A1","error":""}`, `{"id":"A1"}`, engine.Applied, ""},
		{200, `{"order_no":"A1","error":0}`, `{"id":"A1"}`, engine.Applied, ""},
		{200, `<html>error`, ``, engine.Unknown, "not JSON"},
		{500, `{"error":"x"}`, ``, engine.Unknown, "HTTP 500"},
	} {
		url := serve(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(tc.code); io.WriteString(w, tc.body) })
		d := def(url)
		d.Output, d.Reply = map[string]string{"id": "${response.order_no}"}, rules
		r := do(d, `{}`)
		if r.Outcome != tc.want || string(r.Output) != tc.out || !strings.Contains(r.Error, tc.errorHas) {
			t.Errorf("%d %s: %+v %s", tc.code, tc.body, r, r.Output)
		}
		if strings.Contains(r.Error, "no stock") || strings.Contains(r.Error, "partial") {
			t.Errorf("a value leaked into the error: %s", r.Error)
		}
	}
}

// A check whose own reply is refused found nothing.
func TestReplyRuleOnACheck(t *testing.T) {
	url := serve(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, `{"id":"1","error":"x"}`) })
	d := def(url)
	d.Effect, d.Reply = engine.None, []catalog.ReplyRule{{Present: []string{"${response.error}"}, Outcome: engine.Unknown}}
	r := NewHTTP().Do(context.Background(), catalog.Call{Def: d, Input: json.RawMessage(`{}`), Found: "output.id"})
	if r.Outcome != engine.Unknown || r.Found {
		t.Fatalf("%+v", r)
	}
}

// {"ok": false} in a 200 is a refusal, but only a JSON body can say so.
func TestReplyRuleAbsent(t *testing.T) {
	rules := []catalog.ReplyRule{{Absent: []string{"${response.ok}"}, Present: []string{"${response.error}"}, Outcome: engine.Rejected},
		{Absent: []string{"${response.ok}"}, Outcome: engine.Unknown}}
	for body, want := range map[string]engine.Outcome{
		`{"ok":false,"error":"channel_not_found"}`: engine.Rejected,
		`{"ok":false}`:            engine.Unknown,
		`{}`:                      engine.Unknown,
		`{"ok":true,"error":"x"}`: engine.Applied,
		`<html>ok`:                engine.Unknown,
		`null`:                    engine.Applied,
		`"text"`:                  engine.Applied,
	} {
		url := serve(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, body) })
		d := def(url)
		d.Reply = rules
		if r := do(d, `{}`); r.Outcome != want {
			t.Errorf("%s: %+v", body, r)
		}
	}
}

// {"status": "FAILED"} in a 200 is a refusal; the value has to be exactly it.
func TestReplyRuleEquals(t *testing.T) {
	rules := []catalog.ReplyRule{
		{Equals: map[string]any{"${response.status}": "FAILED"}, Present: []string{"${response.order_no}"}, Outcome: engine.Unknown},
		{Equals: map[string]any{"${response.status}": "FAILED"}, Outcome: engine.Rejected},
		{Equals: map[string]any{"${response.code}": 7, "${response.big}": json.Number("12345678901234567890")}, Outcome: engine.Rejected},
	}
	for body, want := range map[string]engine.Outcome{
		`{"status":"FAILED","order_no":"A1"}`: engine.Unknown,
		`{"status":"FAILED"}`:                 engine.Rejected,
		`{"status":"failed"}`:                 engine.Applied,
		`{"status":"OK"}`:                     engine.Applied,
		`{}`:                                  engine.Applied,
		`{"code":7.0,"big":12345678901234567890}`: engine.Rejected,
		`{"code":7,"big":12345678901234567891}`:   engine.Applied,
		`{"code":"7","big":12345678901234567890}`: engine.Applied,
	} {
		url := serve(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, body) })
		d := def(url)
		d.Reply = rules
		if r := do(d, `{}`); r.Outcome != want {
			t.Errorf("%s: %+v", body, r)
		} else if want == engine.Rejected && strings.Contains(r.Error, "FAILED") {
			t.Errorf("a value leaked into the error: %s", r.Error)
		}
	}
}
