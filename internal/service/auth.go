package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"strings"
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

// Auth knows the clients by the hash of their token, so looking one up takes
// the same time however close a guess is.
type Auth struct{ clients map[[32]byte]Identity }

func NewAuth(tokens map[string]Identity) *Auth {
	a := &Auth{map[[32]byte]Identity{}}
	for t, who := range tokens {
		a.clients[sha256.Sum256([]byte(t))] = who
	}
	return a
}

// Require lets only known clients through.
func (a *Auth) Require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, isBearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		who, known := a.clients[sha256.Sum256([]byte(token))]
		if !isBearer || !known {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("WWW-Authenticate", "Bearer")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{
				"code": "unauthorized", "message": "send a valid token as Authorization: Bearer TOKEN"}})
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), identityKey{}, who)))
	})
}
