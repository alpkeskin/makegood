package web

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/alpkeskin/makegood/internal/service"
	"github.com/alpkeskin/makegood/internal/store"
	"github.com/alpkeskin/makegood/internal/testpg"
)

var operator = service.Identity{Name: "ops", Role: service.Operator}

func start(t *testing.T) (url string, browser *http.Client, auth *service.Auth) {
	t.Helper()
	st, err := store.Open(testpg.Database(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	auth = service.NewAuth(map[string]service.Identity{
		"operator-token": operator, "agent-token": {Name: "bot", Role: service.Agent}}, st, slog.New(slog.DiscardHandler))
	mux := http.NewServeMux()
	mux.Handle("/v1/", auth.RequireAny(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who, _ := service.IdentityFrom(r.Context())
		io.WriteString(w, who.Name)
	})))
	mux.Handle("/mcp", auth.Require(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})))
	mux.Handle("/", New(auth, fstest.MapFS{
		"_shell.html":   {Data: []byte("<html><script>let a=1</script>shell</html>")},
		"assets/a-1.js": {Data: []byte("js")},
		"favicon.svg":   {Data: []byte("<svg/>")},
	}))
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	jar, _ := cookiejar.New(nil)
	return s.URL, &http.Client{Jar: jar}, auth
}

func send(t *testing.T, c *http.Client, method, url, body string, headers ...string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func add(t *testing.T, auth *service.Auth, name string, role service.Role) (password string) {
	t.Helper()
	_, password, err := auth.CreateUser(operator, name, service.UserChange{Role: &role}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return password
}

func creds(name, password string) string {
	b, _ := json.Marshal(map[string]string{"name": name, "password": password})
	return string(b)
}

func TestSession(t *testing.T) {
	url, c, auth := start(t)
	status := func(want int, method, path, body string, headers ...string) (*http.Response, string) {
		t.Helper()
		resp, got := send(t, c, method, url+path, body, headers...)
		if resp.StatusCode != want {
			t.Fatalf("%s %s: %d %s, want %d", method, path, resp.StatusCode, got, want)
		}
		return resp, got
	}
	first := add(t, auth, "alice", service.Admin)
	status(401, "GET", "/v1/x", "")
	status(401, "GET", "/session", "")
	_, wrong := status(401, "POST", "/session", creds("alice", "wrong"))
	if _, unknown := status(401, "POST", "/session", creds("nobody", "wrong")); unknown != wrong {
		t.Errorf("%q tells more than %q", unknown, wrong)
	}
	status(403, "POST", "/session", creds("alice", first), "Sec-Fetch-Site", "cross-site")
	status(401, "GET", "/v1/x", "")

	// The first password is good for choosing another, and nothing else.
	status(204, "POST", "/session", creds(" Alice ", first))
	status(403, "GET", "/v1/x", "")
	if _, body := status(200, "GET", "/session", ""); !strings.Contains(body, `"must_change":true`) {
		t.Errorf("session %s", body)
	}
	const mine = "correct horse battery"
	change := func(current, next string) string {
		b, _ := json.Marshal(map[string]string{"current": current, "new": next})
		return string(b)
	}
	status(400, "POST", "/session/password", change("wrong", mine))
	status(400, "POST", "/session/password", change(first, "short"))
	status(400, "POST", "/session/password", change(first, first))
	status(403, "POST", "/session/password", change(first, mine), "Origin", "https://evil.test")
	status(204, "POST", "/session/password", change(first, mine))
	status(200, "GET", "/v1/x", "")
	status(401, "POST", "/session", creds("alice", first))

	resp, _ := status(204, "POST", "/session", creds("alice", mine))
	cookie := resp.Cookies()[0]
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Secure || strings.Contains(cookie.Value, "alice") {
		t.Errorf("cookie %+v", cookie)
	}
	if _, body := status(200, "POST", "/v1/x", "{}"); body != "alice" {
		t.Errorf("acts as %q", body)
	}
	// Another page, even one on the same machine, cannot decide for this person.
	status(403, "POST", "/v1/x", "{}", "Sec-Fetch-Site", "same-site")
	status(403, "POST", "/v1/x", "{}", "Origin", "https://evil.test")
	status(401, "POST", "/mcp", "{}") // only tokens there
	var session struct {
		Name, Role string
		Clients    []string
	}
	if _, body := status(200, "GET", "/session", ""); json.Unmarshal([]byte(body), &session) != nil || session.Name != "alice" || session.Role != "admin" || len(session.Clients) != 2 {
		t.Errorf("session %s", body)
	}
	status(204, "DELETE", "/session", "")
	status(401, "GET", "/v1/x", "")
	status(401, "GET", "/v1/x", "", "Cookie", cookie.Name+"="+cookie.Value) // really over, not only forgotten

	resp, _ = status(204, "POST", "/session", creds("alice", mine), "X-Forwarded-Proto", "https")
	if !resp.Cookies()[0].Secure {
		t.Error("the cookie could travel without TLS")
	}
}

func TestAccountChangesEndSessions(t *testing.T) {
	url, _, auth := start(t)
	yes, no := true, false
	for name, change := range map[string]func() error{
		"disabled": func() error {
			_, err := auth.ChangeUser(operator, "disabled", service.UserChange{Disabled: &yes}, nil)
			return err
		},
		"reset": func() error { _, err := auth.ResetPassword(operator, "reset"); return err },
	} {
		jar, _ := cookiejar.New(nil)
		c := &http.Client{Jar: jar}
		password := add(t, auth, name, service.Viewer)
		if resp, _ := send(t, c, "POST", url+"/session", creds(name, password)); resp.StatusCode != 204 {
			t.Fatal(resp.Status)
		}
		if err := change(); err != nil {
			t.Fatal(err)
		}
		if resp, _ := send(t, c, "GET", url+"/session", ""); resp.StatusCode != 401 {
			t.Errorf("%s is still signed in: %s", name, resp.Status)
		}
		if resp, _ := send(t, c, "POST", url+"/session", creds(name, password)); resp.StatusCode != 401 {
			t.Errorf("%s can still sign in: %s", name, resp.Status)
		}
		if _, err := auth.ChangeUser(operator, name, service.UserChange{Disabled: &no}, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGuessingTakesTooLong(t *testing.T) {
	url, c, auth := start(t)
	password := add(t, auth, "alice", service.Viewer)
	for range 5 {
		if resp, _ := send(t, c, "POST", url+"/session", creds("alice", "wrong")); resp.StatusCode != 401 {
			t.Fatal(resp.Status)
		}
	}
	resp, _ := send(t, c, "POST", url+"/session", creds("alice", password))
	if resp.StatusCode != 429 || resp.Header.Get("Retry-After") == "" {
		t.Errorf("the sixth try got %s", resp.Status)
	}
	if resp, _ := send(t, c, "POST", url+"/session", creds("bob", "wrong")); resp.StatusCode != 401 {
		t.Errorf("others have to wait too: %s", resp.Status)
	}
}

func TestAProxyTellsAddressesApart(t *testing.T) {
	url, c, auth := start(t)
	password := add(t, auth, "alice", service.Viewer)
	from := func(address, password string) int {
		resp, _ := send(t, c, "POST", url+"/session", creds("alice", password), "X-Forwarded-For", address)
		return resp.StatusCode
	}
	auth.TrustProxy = true
	for i := range 5 { // what the client claims comes first and changes nothing
		if code := from(fmt.Sprintf("10.0.0.%d, 203.0.113.9", i), "wrong"); code != 401 {
			t.Fatal(code)
		}
	}
	if code := from("203.0.113.9", password); code != 429 {
		t.Errorf("the stranger may go on guessing: %d", code)
	}
	if code := from("198.51.100.7", password); code != 204 {
		t.Errorf("a stranger locked alice out: %d", code)
	}

	auth.TrustProxy = false
	for i := range 5 {
		from(fmt.Sprintf("192.0.2.%d", i), "wrong")
	}
	if code := from("192.0.2.99", "wrong"); code != 429 {
		t.Errorf("a made-up address was believed: %d", code)
	}
}

func TestAFloodDoesNotBlockSignIn(t *testing.T) {
	url, c, auth := start(t)
	auth.TrustProxy = true
	password := add(t, auth, "alice", service.Viewer)
	var flood sync.WaitGroup
	var refused atomic.Int32
	for i := range 200 {
		flood.Go(func() {
			req, _ := http.NewRequest("POST", url+"/session", strings.NewReader(creds(fmt.Sprint("x", i), "wrong")))
			req.Header.Set("X-Forwarded-For", "203.0.113.9")
			if resp, err := http.DefaultClient.Do(req); err == nil {
				resp.Body.Close()
				if resp.StatusCode == 429 {
					refused.Add(1)
				}
			}
		})
	}
	resp, _ := send(t, c, "POST", url+"/session", creds("alice", password), "X-Forwarded-For", "198.51.100.7")
	if resp.StatusCode != 204 {
		t.Errorf("alice got %s", resp.Status)
	}
	flood.Wait()
	if refused.Load() == 0 {
		t.Error("one address could queue as many passwords as it liked")
	}
}

func TestFiles(t *testing.T) {
	url, c, _ := start(t)
	for path, want := range map[string]struct {
		code        int
		body, cache string
	}{
		"/":                  {200, "shell", "no-cache"},
		"/transactions/tx_1": {200, "shell", "no-cache"},
		"/assets/a-1.js":     {200, "js", "immutable"},
		"/assets/gone.js":    {404, "", ""},
		"/favicon.svg":       {200, "<svg/>", "no-cache"},
	} {
		resp, body := send(t, c, "GET", url+path, "")
		if resp.StatusCode != want.code || !strings.Contains(body, want.body) || !strings.Contains(resp.Header.Get("Cache-Control"), want.cache) {
			t.Errorf("%s: %d %q %q", path, resp.StatusCode, body, resp.Header.Get("Cache-Control"))
		}
	}
	resp, _ := send(t, c, "GET", url+"/", "")
	csp := resp.Header.Get("Content-Security-Policy")
	// The hash is sha256 of "let a=1".
	for _, want := range []string{"frame-ancestors 'none'", "default-src 'self'", "script-src 'self' 'sha256-"} {
		if !strings.Contains(csp, want) {
			t.Errorf("policy %q lacks %q", csp, want)
		}
	}
	if resp, _ := send(t, c, "POST", url+"/anything", ""); resp.StatusCode != 404 {
		t.Errorf("POST answered %d", resp.StatusCode)
	}
	without := httptest.NewRecorder()
	New(service.NewAuth(nil, nil, nil), nil).ServeHTTP(without, httptest.NewRequest("GET", "/", nil))
	if without.Code != 200 || !strings.Contains(without.Body.String(), "without its web page") {
		t.Errorf("%d %s", without.Code, without.Body)
	}
}
