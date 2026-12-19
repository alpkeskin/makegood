package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// Identity is who sent a request. Agents see only their own transactions.
// Operators see everything and make the decisions meant for people.
type Identity struct {
	Name     string
	Operator bool
}

type identityKey struct{}

func IdentityFrom(ctx context.Context) (Identity, bool) {
	who, ok := ctx.Value(identityKey{}).(Identity)
	return who, ok
}

const (
	cookieName    = "makegood_session"
	sessionLength = 12 * time.Hour
)

type session struct {
	who  Identity
	ends time.Time
}

// Auth knows the clients by the hash of their token, so looking one up takes
// the same time however close a guess is. Browser sessions live in memory.
type Auth struct {
	clients map[[32]byte]Identity
	origin  *http.CrossOriginProtection

	mu       sync.Mutex
	sessions map[string]session
}

func NewAuth(tokens map[string]Identity) *Auth {
	a := &Auth{clients: map[[32]byte]Identity{}, origin: http.NewCrossOriginProtection(), sessions: map[string]session{}}
	for t, who := range tokens {
		a.clients[sha256.Sum256([]byte(t))] = who
	}
	return a
}

// Names lists all clients.
func (a *Auth) Names() []string {
	var out []string
	for _, who := range a.clients {
		out = append(out, who.Name)
	}
	slices.Sort(out)
	return out
}

func (a *Auth) byToken(r *http.Request) (Identity, bool) {
	token, isBearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	who, known := a.clients[sha256.Sum256([]byte(token))]
	return who, isBearer && known
}

func (a *Auth) bySession(r *http.Request) (Identity, bool) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return Identity{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.sessions[c.Value]
	return s.who, ok && time.Now().Before(s.ends)
}

// Require lets only clients with a token through.
func (a *Auth) Require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who, ok := a.byToken(r)
		a.enter(w, r, next, who, ok)
	})
}

// RequireAny also accepts a browser session. The browser adds its cookie by
// itself, so a request that another site started is refused.
func (a *Auth) RequireAny(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who, ok := a.byToken(r)
		if !ok && r.Header.Get("Authorization") == "" {
			if who, ok = a.bySession(r); ok && a.origin.Check(r) != nil {
				refuseHTTP(w, http.StatusForbidden, "forbidden", "this request came from another site")
				return
			}
		}
		a.enter(w, r, next, who, ok)
	})
}

func (a *Auth) enter(w http.ResponseWriter, r *http.Request, next http.Handler, who Identity, ok bool) {
	if !ok {
		w.Header().Set("WWW-Authenticate", "Bearer")
		refuseHTTP(w, http.StatusUnauthorized, "unauthorized", "send a valid token as Authorization: Bearer TOKEN")
		return
	}
	next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), identityKey{}, who)))
}

func refuseHTTP(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": message}})
}

// SignIn exchanges an operator's token for a session cookie.
func (a *Auth) SignIn(w http.ResponseWriter, r *http.Request) {
	var in struct{ Token string }
	switch err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); {
	case a.origin.Check(r) != nil:
		refuseHTTP(w, http.StatusForbidden, "forbidden", "this request came from another site")
		return
	case err != nil:
		refuseHTTP(w, http.StatusBadRequest, "invalid_request", "the body is not valid")
		return
	}
	who, known := a.clients[sha256.Sum256([]byte(strings.TrimSpace(in.Token)))]
	if !known {
		refuseHTTP(w, http.StatusUnauthorized, "unauthorized", "no client has this token")
		return
	}
	if !who.Operator {
		refuseHTTP(w, http.StatusForbidden, "forbidden", "this token belongs to an agent; sign in with an operator's token")
		return
	}
	now, id := time.Now(), rand.Text()
	a.mu.Lock()
	maps.DeleteFunc(a.sessions, func(_ string, s session) bool { return now.After(s.ends) })
	a.sessions[id] = session{who, now.Add(sessionLength)}
	a.mu.Unlock()
	a.setCookie(w, r, id, int(sessionLength.Seconds()))
}

// SignOut ends the session, also for anyone who copied its cookie.
func (a *Auth) SignOut(w http.ResponseWriter, r *http.Request) {
	if a.origin.Check(r) != nil {
		refuseHTTP(w, http.StatusForbidden, "forbidden", "this request came from another site")
		return
	}
	if c, err := r.Cookie(cookieName); err == nil {
		a.mu.Lock()
		delete(a.sessions, c.Value)
		a.mu.Unlock()
	}
	a.setCookie(w, r, "", -1)
}

func (a *Auth) setCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"})
	w.WriteHeader(http.StatusNoContent)
}
