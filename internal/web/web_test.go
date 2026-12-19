package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/alpkeskin/makegood/internal/service"
)

func start(t *testing.T) (url string, browser *http.Client) {
	t.Helper()
	auth := service.NewAuth(map[string]service.Identity{
		"operator-token": {Name: "alice", Operator: true}, "agent-token": {Name: "bot"}})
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
	return s.URL, &http.Client{Jar: jar}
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

func TestSession(t *testing.T) {
	url, c := start(t)
	status := func(want int, method, path, body string, headers ...string) (*http.Response, string) {
		t.Helper()
		resp, got := send(t, c, method, url+path, body, headers...)
		if resp.StatusCode != want {
			t.Fatalf("%s %s: %d %s, want %d", method, path, resp.StatusCode, got, want)
		}
		return resp, got
	}
	status(401, "GET", "/v1/x", "")
	status(401, "GET", "/session", "")
	status(401, "POST", "/session", `{"token":"wrong"}`)
	status(403, "POST", "/session", `{"token":"agent-token"}`)
	status(403, "POST", "/session", `{"token":"operator-token"}`, "Sec-Fetch-Site", "cross-site")
	status(401, "GET", "/v1/x", "")

	resp, _ := status(204, "POST", "/session", `{"token":"operator-token"}`)
	cookie := resp.Cookies()[0]
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Secure || strings.Contains(cookie.Value, "operator") {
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
		Name    string
		Clients []string
	}
	if _, body := status(200, "GET", "/session", ""); json.Unmarshal([]byte(body), &session) != nil || session.Name != "alice" || len(session.Clients) != 2 {
		t.Errorf("session %s", body)
	}
	status(204, "DELETE", "/session", "")
	status(401, "GET", "/v1/x", "")
	status(401, "GET", "/v1/x", "", "Cookie", cookie.Name+"="+cookie.Value) // really over, not only forgotten

	resp, _ = status(204, "POST", "/session", `{"token":"operator-token"}`, "X-Forwarded-Proto", "https")
	if !resp.Cookies()[0].Secure {
		t.Error("the cookie could travel without TLS")
	}
}

func TestFiles(t *testing.T) {
	url, c := start(t)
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
	New(service.NewAuth(nil), nil).ServeHTTP(without, httptest.NewRequest("GET", "/", nil))
	if without.Code != 200 || !strings.Contains(without.Body.String(), "without its web page") {
		t.Errorf("%d %s", without.Code, without.Body)
	}
}
