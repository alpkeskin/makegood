package service

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/alpkeskin/makegood/internal/store"
)

// rounds follows the OWASP advice for PBKDF2 with SHA-256. A stored hash keeps
// its own number, so this can be raised.
const rounds = 600_000

func hashPassword(password string) string {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	return hashWith(password, salt, rounds)
}

func hashWith(password string, salt []byte, rounds int) string {
	key, err := pbkdf2.Key(sha256.New, password, salt, rounds, 32)
	if err != nil {
		panic(err) // only for a salt or key that FIPS mode finds too short
	}
	b64 := base64.RawStdEncoding.EncodeToString
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", rounds, b64(salt), b64(key))
}

// noPassword takes as long to check as a real one and fits nothing.
var noPassword = "pbkdf2-sha256$" + strconv.Itoa(rounds) + "$AAAAAAAAAAAAAAAAAAAAAA$"

func samePassword(hash, password string) bool {
	part := strings.Split(hash, "$")
	if len(part) != 4 {
		return false
	}
	n, err := strconv.Atoi(part[1])
	salt, err2 := base64.RawStdEncoding.DecodeString(part[2])
	if err != nil || err2 != nil || n < 1 || len(password) > 1024 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(hash), []byte(hashWith(password, salt, n))) == 1
}

// goodPassword asks for length, which matters more than special characters.
func goodPassword(name, password string) *Error {
	switch {
	case utf8.RuneCountInString(password) < 12:
		return refuse("invalid_password", "a password needs at least 12 characters")
	case len(password) > 1024:
		return refuse("invalid_password", "a password can have up to 1024 bytes")
	case strings.EqualFold(password, name):
		return refuse("invalid_password", "the password must not be the name")
	}
	return nil
}

func cleanName(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

var validName = regexp.MustCompile(`^[a-z0-9][a-z0-9._@+-]{0,63}$`)

// User is a person as admins see them.
type User struct {
	Name       string    `json:"name"`
	Role       Role      `json:"role"`
	Operations []string  `json:"operations,omitempty"`
	Disabled   bool      `json:"disabled,omitempty"`
	MustChange bool      `json:"must_change,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	LastSignIn time.Time `json:"last_sign_in,omitzero"`
}

func viewUser(u *store.User) User {
	return User{u.Name, Role(u.Role), u.Operations, u.Disabled, u.MustChange, u.CreatedAt, u.LastSignIn}
}

// OnlyAdmins refuses everyone else.
func OnlyAdmins(who Identity) error {
	if !who.manages() {
		return refuse("forbidden", "this needs an admin")
	}
	return nil
}

func (a *Auth) Users(who Identity) ([]User, error) {
	if err := OnlyAdmins(who); err != nil {
		return nil, err
	}
	list, err := a.store.Users()
	out := make([]User, 0, len(list))
	for i := range list {
		out = append(out, viewUser(&list[i]))
	}
	return out, err
}

// CheckNames refuses a person with the name of a client. Nobody could tell in
// the records who of the two acted.
func (a *Auth) CheckNames() error {
	list, err := a.store.Users()
	if err != nil {
		return err
	}
	if a.isClient(store.SweepOwner) {
		return fmt.Errorf("%s is a name makegood uses itself, for what sweep undoes; rename the client", store.SweepOwner)
	}
	if a.isClient(store.Everyone) {
		return fmt.Errorf("%s stands for all clients in a stop; rename the client", store.Everyone)
	}
	for _, u := range list {
		if a.isClient(u.Name) {
			return fmt.Errorf("%s is both a client in the configuration and a person; rename the client", u.Name)
		}
	}
	return nil
}

func (a *Auth) isClient(name string) bool {
	return slices.ContainsFunc(a.Names(), func(n string) bool { return strings.EqualFold(n, name) })
}

// UserChange says what to set. What is nil stays as it is.
type UserChange struct {
	Role       *Role     `json:"role"`
	Operations *[]string `json:"operations"`
	Disabled   *bool     `json:"disabled"`
}

func (c UserChange) apply(u *store.User, catalog []string) error {
	if c.Role != nil {
		if !slices.Contains([]Role{Viewer, Approver, Admin}, *c.Role) {
			return refuse("invalid_request", "role must be viewer, approver or admin")
		}
		u.Role = string(*c.Role)
	}
	if c.Operations != nil {
		if err := CheckOperations(*c.Operations, catalog); err != nil {
			return err
		}
		u.Operations = *c.Operations
	}
	if Role(u.Role) != Approver {
		u.Operations = nil
	}
	if c.Disabled != nil {
		u.Disabled = *c.Disabled
	}
	return nil
}

// CheckOperations refuses a pattern that fits nothing, which is mostly a typo.
func CheckOperations(patterns, catalog []string) error {
	for _, p := range patterns {
		if _, err := path.Match(p, ""); err != nil || !slices.ContainsFunc(catalog, func(name string) bool { return Matches([]string{p}, name) }) {
			return refuse("invalid_request", "no operation in the catalog matches %q", p)
		}
	}
	return nil
}

// CreateUser adds a person and returns their first password. They have to
// replace it when they sign in.
func (a *Auth) CreateUser(who Identity, name string, c UserChange, catalog []string) (User, string, error) {
	if err := OnlyAdmins(who); err != nil {
		return User{}, "", err
	}
	if name = cleanName(name); !validName.MatchString(name) {
		return User{}, "", refuse("invalid_request", "a name has 1 to 64 letters, digits or . _ @ + -, such as alice or alice@example.com")
	}
	if a.isClient(name) {
		return User{}, "", refuse("name_taken", "a client in the configuration is called %s", name)
	}
	if name == store.SweepOwner {
		return User{}, "", refuse("name_taken", "%s is a name makegood uses itself", name)
	}
	password, now := rand.Text(), time.Now().UTC().Truncate(time.Second)
	u := &store.User{Name: name, Role: string(Viewer), Password: hashPassword(password), MustChange: true, CreatedAt: now}
	if err := c.apply(u, catalog); err != nil {
		return User{}, "", err
	}
	a.people.Lock()
	defer a.people.Unlock()
	if old, err := a.store.User(name); err != nil {
		return User{}, "", err
	} else if old != nil {
		return User{}, "", refuse("name_taken", "there is already a person called %s", name)
	}
	err := a.store.SaveUser(u, note(who.Name, "user.created", u, "role", u.Role, "operations", u.Operations))
	return viewUser(u), password, err
}

func note(by, typ string, u *store.User, data ...any) *store.AuditEntry {
	d := map[string]any{"user": u.Name}
	for i := 0; i < len(data); i += 2 {
		if list, ok := data[i+1].([]string); !ok || len(list) > 0 {
			d[data[i].(string)] = data[i+1]
		}
	}
	return &store.AuditEntry{Time: time.Now(), By: by, Type: typ, Data: d}
}

// ChangeUser takes effect at the person's next request. Admins cannot take
// their own rights, so there is always one left.
func (a *Auth) ChangeUser(who Identity, name string, c UserChange, catalog []string) (User, error) {
	if err := OnlyAdmins(who); err != nil {
		return User{}, err
	}
	if who.Name == name {
		return User{}, refuse("own_account", "another admin has to change your account")
	}
	a.people.Lock()
	defer a.people.Unlock()
	u, err := a.find(name)
	if err != nil {
		return User{}, err
	}
	before := *u
	if err := c.apply(u, catalog); err != nil {
		return User{}, err
	}
	typ := "user.changed"
	if u.Disabled != before.Disabled {
		typ = map[bool]string{true: "user.disabled", false: "user.enabled"}[u.Disabled]
	} else if u.Role == before.Role && slices.Equal(u.Operations, before.Operations) {
		return viewUser(u), nil
	}
	if err := a.store.SaveUser(u, note(who.Name, typ, u, "role", u.Role, "operations", u.Operations)); err != nil {
		return User{}, err
	}
	if u.Disabled {
		a.endSessions(name)
	}
	return viewUser(u), nil
}

func (a *Auth) find(name string) (*store.User, error) {
	u, err := a.store.User(name)
	if err == nil && u == nil {
		return nil, refuse("user_not_found", "there is no person called %s", name)
	}
	return u, err
}

// ResetPassword replaces a forgotten password and signs the person out.
func (a *Auth) ResetPassword(who Identity, name string) (string, error) {
	if err := OnlyAdmins(who); err != nil {
		return "", err
	}
	if who.Name == name {
		return "", refuse("own_account", "change your own password instead")
	}
	password := rand.Text()
	return password, a.setPassword(who.Name, name, password, true)
}

func (a *Auth) setPassword(by, name, password string, mustChange bool) error {
	hash := hashPassword(password)
	a.people.Lock()
	defer a.people.Unlock()
	u, err := a.find(name)
	if err != nil {
		return err
	}
	u.Password, u.MustChange = hash, mustChange
	if err := a.store.SaveUser(u, note(by, map[bool]string{true: "user.password_reset", false: "user.password_changed"}[mustChange], u)); err != nil {
		return err
	}
	a.endSessions(name)
	return nil
}

// AuditRequest chooses records of what people decided.
type AuditRequest struct {
	By           string
	Types        []string
	Search       string
	Since, Until time.Time
	Limit        int
	Offset       int
}

// AuditPage has the people who appear in the records, for choosing one.
type AuditPage struct {
	Entries []store.AuditEntry `json:"entries"`
	Total   int                `json:"total"`
	People  []string           `json:"people"`
}

// Audit shows decisions to everyone who sees all transactions, and changes to
// accounts to admins only.
func (s *Service) Audit(who Identity, r AuditRequest) (*AuditPage, error) {
	if !who.seesAll() {
		return nil, refuse("forbidden", "agents cannot see the audit log")
	}
	entries, total, err := s.store.AuditLog(store.AuditFilter{By: r.By, Types: r.Types, Search: r.Search, Since: r.Since,
		Until: r.Until, Accounts: who.manages(), Limit: page(r.Limit), Offset: r.Offset})
	if err != nil {
		return nil, err
	}
	people, err := s.store.AuditPeople(who.manages())
	return &AuditPage{entries, total, people}, err
}
