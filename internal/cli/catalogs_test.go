package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// The ready-made GitHub catalog, against a stand-in that knows only the calls
// GitHub documents.
func TestGitHubCatalog(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	lose := false
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		call := strings.TrimSpace(r.Method + " " + r.URL.Path + " " + string(body))
		calls = append(calls, call)
		if r.Header.Get("Authorization") != "Bearer test" || r.Header.Get("X-GitHub-Api-Version") != "2022-11-28" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		reply, ok := map[string]struct {
			status int
			body   string
		}{
			`POST /repos/o/r/issues {"body":"","title":"t"}`:                            {201, `{"id":9000000001,"number":7,"html_url":"https://github.com/o/r/issues/7"}`},
			`PATCH /repos/o/r/issues/7 {"state":"closed","state_reason":"not_planned"}`: {200, `{"number":7,"state":"closed"}`},
			`GET /repos/o/r/issues/7`:                                                   {200, `{"number":7,"title":"t","body":null,"state":"open","html_url":"u"}`},
			`POST /repos/o/r/issues/7/comments {"body":"hi"}`:                           {201, `{"id":9000000002,"html_url":"u"}`},
			`DELETE /repos/o/r/issues/comments/9000000002`:                              {204, ``},
			`POST /repos/o/r/issues/404/comments {"body":"hi"}`:                         {404, `{"message":"Not Found"}`},
		}[call]
		if !ok {
			t.Errorf("GitHub has no such call: %s", call)
		}
		if lose {
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(reply.status)
		fmt.Fprint(w, reply.body)
	}))
	defer gh.Close()

	raw, err := os.ReadFile("../../catalogs/github.yaml")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_TOKEN", "test")
	cfg, _, _ := live(t, strings.ReplaceAll(string(raw), "https://api.github.com", gh.URL))

	// settle waits until the transaction shows want, and returns the calls made.
	settle := func(operations, want string) []string {
		t.Helper()
		mu.Lock()
		calls = nil
		mu.Unlock()
		id, _ := post(t, cfg, "/v1/transactions", `{"operations":`+operations+`}`)["id"].(string)
		out := ""
		for range 500 {
			var tx struct{ State string }
			_, out, _ = run(t, "show", id, "--json", "--config", cfg)
			if json.Unmarshal([]byte(out), &tx) == nil && tx.State == want {
				mu.Lock()
				defer mu.Unlock()
				return append([]string{}, calls...)
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("never %s: %s", want, out)
		return nil
	}

	const issue = `{"id":"i","operation":"github.issue.create","input":{"owner":"o","repo":"r","title":"t"}}`
	const comment = `{"id":"c","operation":"github.comment.create","depends_on":["i"],"input":{"owner":"o","repo":"r","number":"${operations.i.output.number}","body":"hi"}}`
	const get = `{"id":"g","operation":"github.issue.get","depends_on":["c"],"input":{"owner":"o","repo":"r","number":7}}`
	if got := settle("["+issue+","+comment+","+get+"]", "COMPLETED"); len(got) != 3 {
		t.Errorf("%q", got)
	}

	fails := `{"id":"f","operation":"github.comment.create","depends_on":["c"],"input":{"owner":"o","repo":"r","number":404,"body":"hi"}}`
	got := settle("["+issue+","+comment+","+fails+"]", "COMPENSATED")
	if len(got) != 5 || !strings.HasPrefix(got[3], "DELETE") || !strings.HasPrefix(got[4], "PATCH") {
		t.Errorf("undone in the wrong order: %q", got)
	}

	mu.Lock()
	lose = true
	mu.Unlock()
	if got := settle("["+issue+"]", "REQUIRES_ATTENTION"); len(got) != 1 {
		t.Errorf("a lost reply was followed by %q", got)
	}
}

// The ready-made WordPress catalog, against a stand-in that knows only the
// calls the WordPress REST API documents.
func TestWordPressCatalog(t *testing.T) {
	const site = "https://wordpress.example.com"
	const statuses = "publish,future,draft,pending,private"
	var mu sync.Mutex
	var calls []string
	posts := map[string]int{} // slug to id
	lose := false
	wp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		body, _ := io.ReadAll(r.Body)
		call := strings.TrimSpace(r.Method + " " + r.URL.RequestURI() + " " + string(body))
		calls = append(calls, call)
		if r.Header.Get("Authorization") != "Basic dXNlcjpwYXNz" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var in struct{ Slug, Status string }
		switch {
		case r.Method == "POST" && r.URL.Path == "/wp-json/wp/v2/posts":
			_ = json.Unmarshal(body, &in)
			if in.Slug == "" || in.Status != "draft" {
				t.Errorf("create without slug or draft status: %s", body)
			}
			id := 100 + len(posts)
			posts[in.Slug] = id
			if lose {
				panic(http.ErrAbortHandler)
			}
			w.WriteHeader(201)
			fmt.Fprintf(w, `{"id":%d,"slug":%q,"link":"%s/?p=%d"}`, id, in.Slug, site, id)
		case r.Method == "POST" && r.URL.Path == "/wp-json/wp/v2/pages":
			w.WriteHeader(400)
			fmt.Fprint(w, `{"code":"rest_invalid_param"}`)
		case r.Method == "GET" && r.URL.Path == "/wp-json/wp/v2/posts":
			if r.URL.Query().Get("status") != statuses {
				t.Errorf("the check must leave out the trash: %s", r.URL.RawQuery)
			}
			id, ok := posts[r.URL.Query().Get("slug")]
			if !ok {
				fmt.Fprint(w, `[]`)
				return
			}
			fmt.Fprintf(w, `[{"id":%d,"link":"%s/?p=%d"}]`, id, site, id)
		case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/wp-json/wp/v2/posts/"):
			if r.URL.Query().Has("force") {
				t.Errorf("undo must move to the trash, not delete: %s", call)
			}
			fmt.Fprint(w, `{"status":"trash"}`)
		default:
			t.Errorf("WordPress has no such call: %s", call)
			w.WriteHeader(404)
		}
	}))
	defer wp.Close()

	raw, err := os.ReadFile("../../catalogs/wordpress.yaml")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("WORDPRESS_AUTHORIZATION", "Basic dXNlcjpwYXNz")
	cfg, _, _ := live(t, strings.ReplaceAll(string(raw), site, wp.URL))

	settle := func(operations, want string) []string {
		t.Helper()
		mu.Lock()
		calls = nil
		mu.Unlock()
		id, _ := post(t, cfg, "/v1/transactions", `{"operations":`+operations+`}`)["id"].(string)
		out := ""
		for range 500 {
			var tx struct{ State string }
			_, out, _ = run(t, "show", id, "--json", "--config", cfg)
			if json.Unmarshal([]byte(out), &tx) == nil && tx.State == want {
				mu.Lock()
				defer mu.Unlock()
				return append([]string{}, calls...)
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("never %s: %s", want, out)
		return nil
	}

	if got := settle(`[{"id":"p","operation":"wordpress.post.create","input":{"title":"t","content":"c","slug":"one"}}]`, "COMPLETED"); len(got) != 1 {
		t.Errorf("%q", got)
	}

	got := settle(`[{"id":"p","operation":"wordpress.post.create","input":{"title":"t","content":"c","slug":"two"}},
		{"id":"q","operation":"wordpress.page.create","depends_on":["p"],"input":{"title":"t","content":"c","slug":"two"}}]`, "COMPENSATED")
	if len(got) != 3 || !strings.HasPrefix(got[2], "DELETE /wp-json/wp/v2/posts/101") {
		t.Errorf("not moved to the trash: %q", got)
	}

	mu.Lock()
	lose = true
	mu.Unlock()
	got = settle(`[{"id":"p","operation":"wordpress.post.create","input":{"title":"t","content":"c","slug":"three"}}]`, "COMPLETED")
	if len(got) != 2 || !strings.HasPrefix(got[1], "GET /wp-json/wp/v2/posts?slug=three") {
		t.Errorf("a lost reply was followed by %q", got)
	}
}
