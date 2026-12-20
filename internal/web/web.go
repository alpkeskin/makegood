// Package web serves the browser UI and lets people sign in to it.
package web

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"

	"github.com/alpkeskin/makegood/internal/service"
)

const missing = `<!doctype html><html lang="en"><title>makegood</title>
<p>makegood is running, but this build came without its web page.
Use a <a href="https://github.com/alpkeskin/makegood/releases">release</a>,
or build it with <code>npm run build</code> in <code>ui/</code> and <code>go build -tags ui ./cmd/makegood</code>.`

var inlineScript = regexp.MustCompile(`(?s)<script(?:\s[^>]*)?>(.*?)</script>`)

// New serves /session and the files of the UI. files is nil in builds without it.
func New(auth *service.Auth, files fs.FS) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /session", auth.SignIn)
	mux.HandleFunc("DELETE /session", auth.SignOut)
	mux.Handle("POST /session/password", auth.RequireSession(http.HandlerFunc(auth.ChangePassword)))
	mux.Handle("GET /session", auth.RequireSession(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who, _ := service.IdentityFrom(r.Context())
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{"name": who.Name, "role": who.Role,
			"operations": who.Operations, "must_change": who.MustChange, "clients": auth.Names()})
	})))

	shell := []byte(missing)
	if files != nil {
		// TestBuilt in package ui makes sure that it is there.
		shell, _ = fs.ReadFile(files, "_shell.html")
	}
	scripts := "'self'"
	for _, m := range inlineScript.FindAllSubmatch(shell, -1) {
		if len(m[1]) > 0 {
			sum := sha256.Sum256(m[1])
			scripts += " 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
		}
	}
	// Nobody may put the page in a frame and trick a person into approving.
	policy := "default-src 'self'; script-src " + scripts + "; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; " +
		"object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", policy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-cache")
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if files != nil && name != "" {
			if info, err := fs.Stat(files, name); err == nil && !info.IsDir() {
				if strings.HasPrefix(name, "assets/") { // their names change with their content
					h.Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				http.ServeFileFS(w, r, files, name)
				return
			}
			if strings.HasPrefix(name, "assets/") {
				http.NotFound(w, r)
				return
			}
		}
		h.Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(shell)
	})
	mux.HandleFunc("/", http.NotFound)
	return mux
}
