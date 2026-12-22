package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/store"
)

type Role string

const (
	Agent    Role = "agent"    // runs operations, sees only its own transactions
	Operator Role = "operator" // a token with every right, for the command line and scripts
	Viewer   Role = "viewer"   // sees everything, changes nothing
	Approver Role = "approver" // also decides, if set only about some operations
	Admin    Role = "admin"    // decides about everything and manages people
)

// Identity is who sent a request: a client with a token, or a person.
type Identity struct {
	Name       string
	Role       Role
	Operations []string // patterns of what an approver decides about or an agent runs; empty means all
	MustChange bool     // has to choose a new password before anything else
}

func (who Identity) seesAll() bool {
	return slices.Contains([]Role{Operator, Viewer, Approver, Admin}, who.Role)
}

// starts reports whether it may begin work. People may not, so nobody can
// approve what they started themselves.
func (who Identity) starts() bool { return who.Role == Agent || who.Role == Operator }

func (who Identity) manages() bool { return who.Role == Operator || who.Role == Admin }

// may reports whether it decides about an operation with this name.
func (who Identity) may(operation string) bool {
	switch who.Role {
	case Operator, Admin:
		return true
	case Approver:
		return len(who.Operations) == 0 || Matches(who.Operations, operation)
	}
	return false
}

// Runs reports whether it may run an operation with this name.
func (who Identity) Runs(operation string) bool {
	switch who.Role {
	case Operator:
		return true
	case Agent:
		return len(who.Operations) == 0 || Matches(who.Operations, operation)
	}
	return false
}

// mayAll is for decisions about a whole transaction.
func (who Identity) mayAll(tx *engine.Transaction) bool {
	if who.Role == Approver && len(who.Operations) > 0 && len(tx.Operations) == 0 {
		return false // nothing in it is theirs yet
	}
	return (who.manages() || who.Role == Approver) &&
		!slices.ContainsFunc(tx.Operations, func(op engine.Operation) bool { return !who.may(op.Name) })
}

// Matches reports whether a name fits one of the patterns, such as payment.*.
func Matches(patterns []string, name string) bool {
	return slices.ContainsFunc(patterns, func(p string) bool { ok, _ := path.Match(p, name); return ok })
}

type identityKey struct{}

func IdentityFrom(ctx context.Context) (Identity, bool) {
	who, ok := ctx.Value(identityKey{}).(Identity)
	return who, ok
}

const (
	cookieName    = "makegood_session"
	sessionLength = 12 * time.Hour

	freeTries = 5 // wrong passwords before someone has to wait
	firstWait = 30 * time.Second
	longest   = 15 * time.Minute

	perAddress = 4 // passwords of one address that are checked or wait for it
)

type session struct {
	user string
	ends time.Time
}

type tries struct {
	count int
	until time.Time // no further try before this
	last  time.Time
}

// Auth knows the clients by the hash of their token, so looking one up takes
// the same time however close a guess is. Browser sessions live in memory; what
// a person may do is read from the database at every request.
type Auth struct {
	clients map[[32]byte]Identity
	store   *store.Store
	origin  *http.CrossOriginProtection
	log     *slog.Logger

	// TrustProxy takes the address of a client from X-Forwarded-For. Without a
	// proxy that sets it, anyone could claim any address.
	TrustProxy bool

	mu       sync.Mutex
	sessions map[string]session
	tries    map[string]tries
	checking map[string]int // passwords by address, up to perAddress

	people  sync.Mutex    // one change to accounts at a time
	hashing chan struct{} // checking a password is slow on purpose; do not let it take every core
}

func NewAuth(tokens map[string]Identity, st *store.Store, log *slog.Logger) *Auth {
	a := &Auth{clients: map[[32]byte]Identity{}, store: st, log: log, origin: http.NewCrossOriginProtection(),
		sessions: map[string]session{}, tries: map[string]tries{}, checking: map[string]int{}, hashing: make(chan struct{}, 2)}
	for t, who := range tokens {
		a.clients[sha256.Sum256([]byte(t))] = who
	}
	return a
}

// Names lists all clients with a token.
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

func (a *Auth) bySession(r *http.Request) (who Identity, ok bool, err error) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return who, false, nil
	}
	a.mu.Lock()
	s, ok := a.sessions[c.Value]
	a.mu.Unlock()
	if !ok || time.Now().After(s.ends) {
		return who, false, nil
	}
	u, err := a.store.User(s.user)
	if err != nil || u == nil || u.Disabled {
		return who, false, err
	}
	return Identity{Name: u.Name, Role: Role(u.Role), Operations: u.Operations, MustChange: u.MustChange}, true, nil
}

// Require lets only clients with a token through.
func (a *Auth) Require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who, ok := a.byToken(r)
		a.enter(w, r, next, who, ok)
	})
}

// RequireAny also accepts the browser session of a person who has chosen a
// password. The browser adds its cookie by itself, so a request that another
// site started is refused.
func (a *Auth) RequireAny(next http.Handler) http.Handler {
	return a.RequireSession(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if who, _ := IdentityFrom(r.Context()); who.MustChange {
			refuseHTTP(w, http.StatusForbidden, "password_change_needed", "choose a new password first")
			return
		}
		next.ServeHTTP(w, r)
	}))
}

// RequireSession is RequireAny for what people need to choose that password.
func (a *Auth) RequireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who, ok := a.byToken(r)
		if !ok && r.Header.Get("Authorization") == "" {
			var err error
			if who, ok, err = a.bySession(r); err != nil {
				refuseHTTP(w, http.StatusInternalServerError, "internal", "makegood cannot read its database")
				return
			}
			if ok && a.origin.Check(r) != nil {
				refuseHTTP(w, http.StatusForbidden, "forbidden", "this request came from another site")
				return
			}
		}
		a.enter(w, r, next, who, ok)
	})
}

// RequireReader is for what shows all transactions, such as the metrics.
func (a *Auth) RequireReader(next http.Handler) http.Handler {
	return a.RequireAny(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if who, _ := IdentityFrom(r.Context()); !who.seesAll() {
			refuseHTTP(w, http.StatusForbidden, "forbidden", "agents cannot see this")
			return
		}
		next.ServeHTTP(w, r)
	}))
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

// body reads a small JSON body of a request that this site's page sent.
func (a *Auth) body(w http.ResponseWriter, r *http.Request, into any) bool {
	if a.origin.Check(r) != nil {
		refuseHTTP(w, http.StatusForbidden, "forbidden", "this request came from another site")
		return false
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(into) != nil {
		refuseHTTP(w, http.StatusBadRequest, "invalid_request", "the body is not valid")
		return false
	}
	return true
}

// SignIn exchanges a name and a password for a session cookie. It does not tell
// which of the two was wrong, not even by how long the answer takes.
func (a *Auth) SignIn(w http.ResponseWriter, r *http.Request) {
	var in struct{ Name, Password string }
	if !a.body(w, r, &in) {
		return
	}
	name := cleanName(in.Name)
	var ok bool
	var wait time.Duration
	var err error
	if validName.MatchString(name) { // nobody can have another one, so it costs no time or memory
		ok, wait, err = a.checkPassword(r, name, in.Password)
	}
	a.log.Info("sign-in", "name", Clean(name), "address", a.address(r), "accepted", ok)
	switch {
	case err != nil:
		refuseHTTP(w, http.StatusInternalServerError, "internal", "makegood cannot read its database")
	case wait > 0:
		tooMany(w, wait)
	case !ok:
		refuseHTTP(w, http.StatusUnauthorized, "unauthorized", "the name or the password is wrong")
	default:
		a.newSession(w, r, name)
	}
}

func tooMany(w http.ResponseWriter, wait time.Duration) {
	seconds := int(wait.Seconds()) + 1
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	refuseHTTP(w, http.StatusTooManyRequests, "too_many_attempts", "too many attempts; try again in "+strconv.Itoa(seconds)+" seconds")
}

// address is where a request came from.
func (a *Auth) address(r *http.Request) string {
	if a.TrustProxy {
		// The proxy adds the last one. Those before it are what the client claims.
		all := strings.Join(r.Header.Values("X-Forwarded-For"), ",")
		if last := strings.TrimSpace(all[strings.LastIndex(all, ",")+1:]); net.ParseIP(last) != nil {
			return last
		}
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return host
}

// queue takes a place for checking a password, so that one address cannot keep
// everyone else waiting. It returns nil when the address has enough of them.
func (a *Auth) queue(address string) (leave func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.checking[address] >= perAddress {
		return nil
	}
	a.checking[address]++
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.checking[address]--; a.checking[address] == 0 {
			delete(a.checking, address)
		}
	}
}

// checkPassword also notes when the person signed in.
func (a *Auth) checkPassword(r *http.Request, name, password string) (ok bool, wait time.Duration, err error) {
	address := a.address(r)
	leave := a.queue(address)
	if leave == nil {
		return false, time.Second, nil
	}
	defer leave()
	u, err := a.store.User(name)
	if err != nil {
		return false, 0, err
	}
	hash := noPassword
	if u != nil {
		hash = u.Password
	}
	select {
	case a.hashing <- struct{}{}:
	case <-r.Context().Done():
		return false, 0, nil
	}
	// Counted only now, so a flood of names fills the memory no faster than
	// passwords are checked. With the address, so that a stranger elsewhere
	// cannot lock someone out.
	key := name + "\n" + address
	if wait := a.try(key); wait > 0 {
		<-a.hashing
		return false, wait, nil
	}
	ok = samePassword(hash, password)
	<-a.hashing
	if !ok || u == nil || u.Disabled {
		return false, 0, nil
	}
	a.people.Lock()
	defer a.people.Unlock()
	// The account may have changed while the password was checked.
	if u, err = a.store.User(name); err != nil || u == nil || u.Disabled || u.Password != hash {
		return false, 0, err
	}
	u.LastSignIn = time.Now().UTC().Truncate(time.Second)
	if err := a.store.SaveUser(u, nil); err != nil {
		return false, 0, err
	}
	a.mu.Lock()
	delete(a.tries, key)
	a.mu.Unlock()
	return true, 0, nil
}

// try counts an attempt before its password is checked, so many at the same
// moment do not slip through. It returns how long to wait instead.
func (a *Auth) try(key string) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	if len(a.tries) >= 10_000 {
		maps.DeleteFunc(a.tries, func(_ string, t tries) bool { return now.Sub(t.last) > longest })
	}
	t := a.tries[key]
	if now.Sub(t.last) > longest {
		t = tries{}
	}
	if wait := t.until.Sub(now); wait > 0 {
		return wait
	}
	t.count, t.last = t.count+1, now
	if over := t.count - freeTries; over >= 0 {
		t.until = now.Add(min(longest, firstWait<<min(over, 10)))
	}
	a.tries[key] = t
	return 0
}

func (a *Auth) newSession(w http.ResponseWriter, r *http.Request, name string) {
	now, id := time.Now(), rand.Text()
	a.mu.Lock()
	maps.DeleteFunc(a.sessions, func(_ string, s session) bool { return now.After(s.ends) })
	a.sessions[id] = session{name, now.Add(sessionLength)}
	a.mu.Unlock()
	a.setCookie(w, r, id, int(sessionLength.Seconds()))
}

// endSessions signs a person out everywhere.
func (a *Auth) endSessions(name string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	maps.DeleteFunc(a.sessions, func(_ string, s session) bool { return s.user == name })
}

// ChangePassword lets a person choose their own. It ends all their sessions and
// begins a new one here.
func (a *Auth) ChangePassword(w http.ResponseWriter, r *http.Request) {
	var in struct{ Current, New string }
	if !a.body(w, r, &in) {
		return
	}
	who, _ := IdentityFrom(r.Context())
	if who.Role == Agent || who.Role == Operator {
		refuseHTTP(w, http.StatusForbidden, "forbidden", "a client with a token has no password")
		return
	}
	ok, wait, err := a.checkPassword(r, who.Name, in.Current)
	switch {
	case err != nil:
		refuseHTTP(w, http.StatusInternalServerError, "internal", "makegood cannot read its database")
		return
	case wait > 0:
		tooMany(w, wait)
		return
	case !ok:
		// Not 401: the session is still good.
		refuseHTTP(w, http.StatusBadRequest, "wrong_password", "the current password is wrong")
		return
	case in.New == in.Current:
		refuseHTTP(w, http.StatusBadRequest, "invalid_password", "choose a password that differs from the current one")
		return
	}
	if err := goodPassword(who.Name, in.New); err != nil {
		refuseHTTP(w, http.StatusBadRequest, err.Code, err.Message)
		return
	}
	if err := a.setPassword(who.Name, who.Name, in.New, false); err != nil {
		refuseHTTP(w, http.StatusInternalServerError, "internal", "the password could not be saved")
		return
	}
	a.newSession(w, r, who.Name)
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
