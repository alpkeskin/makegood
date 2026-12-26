package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// standIn is a service that a ready-made catalog runs against.
type standIn struct {
	t     *testing.T
	cfg   string
	mu    sync.Mutex
	calls []string
	mode  string // what goes wrong with the next writes; empty for nothing
}

// serveCatalog runs makegood with a ready-made catalog. change edits it, so that
// a test does not wait for minutes.
func serveCatalog(t *testing.T, file, base, token string, handle func(s *standIn, w http.ResponseWriter, r *http.Request, body string), change ...string) *standIn {
	t.Helper()
	s := &standIn{t: t}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		s.calls = append(s.calls, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handle(s, w, r, string(body))
	}))
	t.Cleanup(srv.Close)
	raw, err := os.ReadFile("../../catalogs/" + file)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(token, "test")
	yaml := strings.ReplaceAll(string(raw), base, srv.URL)
	for i := 0; i < len(change); i += 2 {
		if !strings.Contains(yaml, change[i]) {
			t.Fatalf("%s has no %q", file, change[i])
		}
		yaml = strings.ReplaceAll(yaml, change[i], change[i+1])
	}
	s.cfg, _, _ = live(t, yaml)
	return s
}

// settle runs operations with the service in a mode, until the transaction
// shows want. It returns the calls made and what makegood shows.
func (s *standIn) settle(mode, operations, want string) ([]string, string) {
	s.t.Helper()
	s.mu.Lock()
	s.calls, s.mode = nil, mode
	s.mu.Unlock()
	reply := post(s.t, s.cfg, "/v1/transactions", `{"operations":`+operations+`}`)
	id, _ := reply["id"].(string)
	if id == "" {
		s.t.Fatalf("not accepted: %v", reply)
	}
	out := ""
	for range 1500 {
		var tx struct{ State string }
		_, out, _ = run(s.t, "show", id, "--json", "--config", s.cfg)
		if json.Unmarshal([]byte(out), &tx) == nil && tx.State == want {
			s.mu.Lock()
			defer s.mu.Unlock()
			return slices.Clone(s.calls), out
		}
		time.Sleep(10 * time.Millisecond)
	}
	s.t.Fatalf("never %s: %s", want, out)
	return nil, ""
}

func (s *standIn) wantCalls(got []string, want ...string) {
	s.t.Helper()
	if !slices.Equal(got, want) {
		s.t.Errorf("calls %q, want %q", got, want)
	}
}

const page = "<html>We are down for maintenance</html>"

var quick = []string{"    effect: compensatable\n", "    effect: compensatable\n    retry: { initial: 10ms }\n"}

func TestSlackCatalog(t *testing.T) {
	type posting struct{ ts, ref string }
	var posted []posting
	busy := false
	s := serveCatalog(t, "slack.yaml", "https://slack.com", "SLACK_BOT_TOKEN", func(s *standIn, w http.ResponseWriter, r *http.Request, body string) {
		switch r.Method + " " + r.URL.Path {
		case "POST /api/chat.postMessage":
			var in struct {
				Channel, Text string
				Metadata      struct {
					EventType    string            `json:"event_type"`
					EventPayload map[string]string `json:"event_payload"`
				}
			}
			if err := json.Unmarshal([]byte(body), &in); err != nil || in.Metadata.EventType != "makegood_message" {
				t.Errorf("%v: %s", err, body)
			}
			switch s.mode {
			case "refuse":
				io.WriteString(w, `{"ok":false,"error":"not_in_channel"}`)
				return
			case "request lost":
				s.mode = ""
				panic(http.ErrAbortHandler)
			}
			m := posting{fmt.Sprintf("%d.%06d", time.Now().Unix(), len(posted)), in.Metadata.EventPayload["ref"]}
			posted = append(posted, m)
			switch s.mode {
			case "reply lost":
				panic(http.ErrAbortHandler)
			case "half done":
				io.WriteString(w, `{"ok":false,"error":"internal_error"}`)
				return
			}
			fmt.Fprintf(w, `{"ok":true,"channel":%q,"ts":%q}`, in.Channel, m.ts)
		case "GET /api/conversations.history":
			q := r.URL.Query()
			if q.Get("include_all_metadata") != "true" || !strings.HasSuffix(q.Get("oldest"), ".000000") {
				t.Errorf("history without metadata or times: %s", r.URL.RawQuery)
			}
			items := []string{`{"type":"message","ts":"1.0","text":"from a person"}`}
			for _, m := range slices.Backward(posted) {
				if m.ts > q.Get("oldest") && m.ts < q.Get("latest") && !busy {
					items = append(items, fmt.Sprintf(`{"ts":%q,"metadata":{"event_type":"makegood_message","event_payload":{"ref":%q}}}`, m.ts, m.ref))
				}
			}
			fmt.Fprintf(w, `{"ok":true,"messages":[%s],"has_more":%v}`, strings.Join(items, ","), busy)
		case "POST /api/chat.delete":
			var in struct{ Channel, Ts string }
			_ = json.Unmarshal([]byte(body), &in)
			i := slices.IndexFunc(posted, func(m posting) bool { return m.ts == in.Ts })
			if i < 0 {
				io.WriteString(w, `{"ok":false,"error":"message_not_found"}`)
				return
			}
			posted = slices.Delete(posted, i, i+1)
			fmt.Fprintf(w, `{"ok":true,"channel":%q,"ts":%q}`, in.Channel, in.Ts)
		default:
			t.Errorf("Slack has no such call: %s", r.URL)
		}
	}, append(slices.Clone(quick), "settle: 1m", "settle: 50ms")...)
	const send, look = "POST /api/chat.postMessage", "GET /api/conversations.history"
	message := func(ref string) string {
		return `{"id":"` + ref + `","operation":"slack.message.post","input":{"channel":"C01","ref":"` + ref + `","text":"hi"}}`
	}
	count := func(ref string) (n int) {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, m := range posted {
			if m.ref == ref {
				n++
			}
		}
		return n
	}

	calls, _ := s.settle("", `[`+message("a")+`]`, "COMPLETED")
	s.wantCalls(calls, send)
	for _, mode := range []string{"reply lost", "half done"} {
		ref := strings.ReplaceAll(mode, " ", "-")
		calls, _ = s.settle(mode, `[`+message(ref)+`]`, "COMPLETED")
		if s.wantCalls(calls, send, look); count(ref) != 1 {
			t.Errorf("%s: posted %d times", mode, count(ref))
		}
	}
	calls, _ = s.settle("request lost", `[`+message("b")+`]`, "COMPLETED")
	if calls[0] != send || calls[len(calls)-1] != send || !slices.Contains(calls, look) || count("b") != 1 {
		t.Errorf("a lost request: %q, posted %d times", calls, count("b"))
	}
	calls, _ = s.settle("refuse", `[`+message("c")+`]`, "FAILED")
	s.wantCalls(calls, send)

	// Undone when the task is given up.
	s.mu.Lock()
	before := len(posted)
	s.mu.Unlock()
	tx := post(t, s.cfg, "/v1/transactions", `{"key":"undo"}`)["id"].(string)
	post(t, s.cfg, "/v1/transactions/"+tx+"/operations", message("d"))
	s.mu.Lock()
	s.mode, s.calls = "", nil
	s.mu.Unlock()
	post(t, s.cfg, "/v1/transactions/"+tx+"/compensate", ``)
	for range 300 {
		if _, out, _ := run(t, "show", tx, "--config", s.cfg); strings.Contains(out, "COMPENSATED") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if count("d") != 0 || len(posted) != before {
		t.Errorf("not deleted: %v", posted)
	}

	// A channel with more messages than one page cannot answer.
	s.mu.Lock()
	busy = true
	s.mu.Unlock()
	calls, out := s.settle("reply lost", `[`+message("e")+`]`, "REQUIRES_ATTENTION")
	if slices.Contains(calls[1:], send) || count("e") != 1 || !strings.Contains(out, "cut off") {
		t.Errorf("%q %s", calls, out)
	}
}

func TestStripeCatalog(t *testing.T) {
	type refund struct{ id, payment, ref, status string }
	var refunds []refund
	byKey := map[string]string{} // the reply that Stripe remembers, with its status
	s := serveCatalog(t, "stripe.yaml", "https://api.stripe.com", "STRIPE_SECRET_KEY", func(s *standIn, w http.ResponseWriter, r *http.Request, body string) {
		switch r.Method {
		case "POST":
			form, _ := url.ParseQuery(body)
			key := r.Header.Get("Idempotency-Key")
			if form.Get("amount") != "500" || form.Get("metadata[ref]") == "" || key == "" {
				t.Errorf("refund: %s, key %q", body, key)
			}
			if s.mode == "request lost" {
				s.mode = ""
				panic(http.ErrAbortHandler)
			}
			if old, ok := byKey[key]; ok {
				if strings.HasPrefix(old, "500") {
					w.WriteHeader(500)
				}
				io.WriteString(w, old[3:])
				return
			}
			status := "succeeded"
			if s.mode == "fails" || s.mode == "500, and it failed" {
				status = "failed"
			}
			made := refund{fmt.Sprint("re_", len(refunds)), form.Get("payment_intent"), form.Get("metadata[ref]"), status}
			if s.mode != "500, nothing done" {
				refunds = append(refunds, made)
			}
			reply := fmt.Sprintf(`{"id":%q,"object":"refund","status":%q}`, made.id, made.status)
			if strings.HasPrefix(s.mode, "500") {
				byKey[key] = `500{"error":{"type":"api_error"}}`
				w.WriteHeader(500)
				io.WriteString(w, byKey[key][3:])
				return
			}
			byKey[key] = "200" + reply
			if s.mode == "reply lost" {
				s.mode = ""
				panic(http.ErrAbortHandler)
			}
			io.WriteString(w, reply)
		case "GET":
			items := []string{}
			for _, x := range slices.Backward(refunds) {
				if x.payment == r.URL.Query().Get("payment_intent") {
					items = append(items, fmt.Sprintf(`{"id":%q,"status":%q,"metadata":{"ref":%q}}`, x.id, x.status, x.ref))
				}
			}
			fmt.Fprintf(w, `{"object":"list","data":[%s],"has_more":false}`, strings.Join(items, ","))
		}
	}, "settle: 1h", "settle: 50ms", "    effect: irreversible\n", "    effect: irreversible\n    retry: { initial: 10ms }\n")
	const send, look = "POST /v1/refunds", "GET /v1/refunds"
	op := func(ref string) string {
		return `[{"id":"r","operation":"stripe.refund.create","input":{"payment_intent":"pi_1","amount":500,"ref":"` + ref + `"}}]`
	}
	count := func(ref string) (n int) {
		for _, x := range refunds {
			if x.ref == ref {
				n++
			}
		}
		return n
	}
	for _, c := range []struct {
		mode, want string
		made       int
		calls      []string
	}{
		{"", "COMPLETED", 1, []string{send}},
		{"reply lost", "COMPLETED", 1, []string{send, send}},
		{"request lost", "COMPLETED", 1, []string{send, send}},
		{"500, but done", "COMPLETED", 1, []string{send, send, send, look}},
		{"500, nothing done", "FAILED", 0, nil},
		{"fails", "FAILED", 1, []string{send}},
		{"500, and it failed", "REQUIRES_ATTENTION", 1, nil},
	} {
		ref := "x" + strings.NewReplacer(" ", "-", ",", "").Replace(c.mode)
		calls, _ := s.settle(c.mode, op(ref), c.want)
		if n := count(ref); n != c.made || c.calls != nil && !slices.Equal(calls, c.calls) {
			t.Errorf("%q: %d refunds, calls %q", c.mode, n, calls)
		}
	}
	// An earlier refund with this reference failed. It says nothing about the new one.
	s.settle("500, nothing done", op("xfails"), "REQUIRES_ATTENTION")
	if r := post(t, s.cfg, "/v1/transactions", `{"operations":`+op("x")+`}`); !strings.Contains(fmt.Sprint(r["error"]), "unique_conflict") {
		t.Errorf("the same reference again: %v", r)
	}
}

func TestHetznerCatalog(t *testing.T) {
	type server struct {
		id        int
		name, ref string
	}
	servers := []server{{1, "taken", ""}} // made by somebody else
	locked := 0                           // how often a server is still being made when it is deleted
	s := serveCatalog(t, "hetzner.yaml", "https://api.hetzner.cloud", "HCLOUD_TOKEN", func(s *standIn, w http.ResponseWriter, r *http.Request, body string) {
		switch {
		case r.Method == "POST":
			var in struct {
				Name    string
				SSHKeys []string `json:"ssh_keys"`
				Labels  map[string]string
			}
			if err := json.Unmarshal([]byte(body), &in); err != nil || len(in.SSHKeys) != 1 {
				t.Errorf("%v: %s", err, body)
			}
			if slices.ContainsFunc(servers, func(x server) bool { return x.name == in.Name }) {
				if s.mode == "reply lost" {
					panic(http.ErrAbortHandler)
				}
				w.WriteHeader(409)
				io.WriteString(w, `{"error":{"code":"uniqueness_error"}}`)
				return
			}
			x := server{100 + len(servers), in.Name, in.Labels["makegood-ref"]}
			servers = append(servers, x)
			if s.mode == "reply lost" {
				panic(http.ErrAbortHandler)
			}
			w.WriteHeader(201)
			fmt.Fprintf(w, `{"server":{"id":%d,"name":%q,"public_net":{"ipv4":{"ip":"192.0.2.1"}}},"action":{"id":5},"root_password":"hunter2"}`, x.id, x.name)
		case r.Method == "GET":
			key, ref, exact := strings.Cut(r.URL.Query().Get("label_selector"), "==")
			if key != "makegood-ref" {
				t.Errorf("selector %q", r.URL.RawQuery)
			}
			items := []string{}
			for _, x := range servers {
				if x.ref != "" && (!exact || x.ref == ref) {
					items = append(items, fmt.Sprintf(`{"id":%d,"name":%q,"labels":{"makegood-ref":%q},"public_net":{"ipv4":{"ip":"192.0.2.1"}}}`, x.id, x.name, x.ref))
				}
			}
			fmt.Fprintf(w, `{"servers":[%s],"meta":{"pagination":{"next_page":null}}}`, strings.Join(items, ","))
		case r.Method == "DELETE":
			if s.mode == "maintenance" {
				io.WriteString(w, page)
				return
			}
			if locked > 0 {
				locked--
				w.WriteHeader(423)
				io.WriteString(w, `{"error":{"code":"locked"}}`)
				return
			}
			i := slices.IndexFunc(servers, func(x server) bool { return r.URL.Path == fmt.Sprint("/v1/servers/", x.id) })
			if i < 0 {
				w.WriteHeader(404)
				io.WriteString(w, `{"error":{"code":"not_found"}}`)
				return
			}
			servers = slices.Delete(servers, i, i+1)
			if s.mode == "delete lost" {
				s.mode = ""
				panic(http.ErrAbortHandler)
			}
			io.WriteString(w, `{"action":{"id":6}}`)
		}
	}, "settle: 2m", "settle: 50ms", quick[0], quick[1], "initial: 2s, max: 30s", "initial: 10ms, max: 20ms")
	const send, look = "POST /v1/servers", "GET /v1/servers"
	op := func(name string) string {
		return `{"id":"` + name + `","operation":"hetzner.server.create","input":{"name":"` + name + `","server_type":"cpx22","image":"ubuntu-24.04","ssh_keys":["k"],"ref":"ref-` + name + `"}}`
	}
	calls, out := s.settle("", `[`+op("a")+`]`, "COMPLETED")
	if s.wantCalls(calls, send); strings.Contains(out, "hunter2") {
		t.Error("the root password is kept")
	}
	calls, _ = s.settle("reply lost", `[`+op("b")+`]`, "COMPLETED")
	s.wantCalls(calls, send, look)
	calls, _ = s.settle("", `[`+op("taken")+`]`, "FAILED")
	s.wantCalls(calls, send)

	// The next step fails, so the server is deleted, also when that reply is lost.
	taken := func(name string) string {
		return strings.Replace(strings.Replace(op("taken"), `"input"`, `"depends_on":["`+name+`"],"input"`, 1), "ref-taken", "ref-taken-"+name, 1)
	}
	s.settle("", `[`+op("c")+`,`+taken("c")+`]`, "COMPENSATED")
	calls, _ = s.settle("delete lost", `[`+op("d")+`,`+taken("d")+`]`, "COMPENSATED")
	if n := len(calls); n != 4 || calls[2] != calls[3] {
		t.Errorf("%q", calls)
	}
	s.mu.Lock()
	locked = 5
	s.mu.Unlock()
	s.settle("", `[`+op("f")+`,`+taken("f")+`]`, "COMPENSATED")
	// A page in place of a reply deletes nothing, and nobody is told that it did.
	s.settle("maintenance", `[`+op("e")+`,`+taken("e")+`]`, "REQUIRES_ATTENTION")

	// Somebody else has the name, and the refusal is lost. Their server is not ours.
	s.settle("reply lost", `[`+strings.Replace(op("taken"), "ref-taken", "ref-lost", 1)+`]`, "FAILED")
	s.mu.Lock()
	defer s.mu.Unlock()
	if servers[0].id != 1 {
		t.Error("deleted somebody else's server")
	}
}

// During maintenance many sites answer 200 with a page. That undoes nothing.
func TestMaintenanceIsNotUndone(t *testing.T) {
	for _, c := range []struct{ file, base, token, op, input, made, undo string }{
		{"github.yaml", "https://api.github.com", "GITHUB_TOKEN", "github.issue.create", `{"owner":"o","repo":"r","title":"t"}`, `{"number":7,"html_url":"u"}`, "PATCH"},
		{"wordpress.yaml", "https://wordpress.example.com", "WORDPRESS_AUTHORIZATION", "wordpress.post.create", `{"title":"t","content":"c","slug":"s"}`, `{"id":7,"link":"u"}`, "DELETE"},
	} {
		t.Run(c.file, func(t *testing.T) {
			change := []string{"    safe_to_repeat: true\n", "    safe_to_repeat: true\n    retry: { initial: 10ms }\n"}
			s := serveCatalog(t, c.file, c.base, c.token, func(s *standIn, w http.ResponseWriter, r *http.Request, _ string) {
				switch r.Method {
				case "POST":
					w.WriteHeader(201)
					io.WriteString(w, c.made)
				case c.undo:
					io.WriteString(w, page)
				}
			}, change...)
			if c.token == "WORDPRESS_AUTHORIZATION" {
				t.Setenv(c.token, "Bearer test")
			}
			tx := post(t, s.cfg, "/v1/transactions", `{"key":"k"}`)["id"].(string)
			post(t, s.cfg, "/v1/transactions/"+tx+"/operations", `{"id":"a","operation":"`+c.op+`","input":`+c.input+`}`)
			post(t, s.cfg, "/v1/transactions/"+tx+"/compensate", ``)
			out := ""
			for range 500 {
				if _, out, _ = run(t, "show", tx, "--config", s.cfg); strings.Contains(out, "REQUIRES_ATTENTION") {
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
			t.Errorf("nobody is asked: %s", out)
		})
	}
}
