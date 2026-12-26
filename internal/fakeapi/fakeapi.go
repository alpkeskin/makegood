// Package fakeapi is a small business API for the demo and the crash tests. It
// counts what really happened.
package fakeapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
)

type API struct {
	mux http.ServeMux

	mu      sync.Mutex
	counts  map[string]int
	refunds map[string][]item // by payment
	tickets map[string]bool
	replies map[string]item // by idempotency key
	ids     int

	// Applied is called after an effect happened and before the reply is sent.
	Applied func(kind, target string)
}

type item struct {
	ID string `json:"id"`
}

func New() *API {
	a := &API{counts: map[string]int{}, refunds: map[string][]item{}, tickets: map[string]bool{}, replies: map[string]item{}}
	a.mux.HandleFunc("POST /refunds", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Payment string }
		a.create(w, r, "refund", &in, func() string { return in.Payment }, "", func(it item) {
			a.refunds[in.Payment] = append(a.refunds[in.Payment], it)
		})
	})
	a.mux.HandleFunc("GET /refunds", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		items := append([]item{}, a.refunds[r.URL.Query().Get("payment")]...)
		a.mu.Unlock()
		reply(w, 200, map[string]any{"items": items})
	})
	a.mux.HandleFunc("GET /refunds/all", func(w http.ResponseWriter, _ *http.Request) {
		items := []map[string]string{}
		a.mu.Lock()
		for payment, refunds := range a.refunds {
			for _, it := range refunds {
				items = append(items, map[string]string{"id": it.ID, "payment": payment})
			}
		}
		a.mu.Unlock()
		reply(w, 200, map[string]any{"items": items, "more": false})
	})
	a.mux.HandleFunc("POST /tickets", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Title string }
		a.create(w, r, "ticket", &in, func() string { return in.Title }, r.Header.Get("Idempotency-Key"), func(it item) { a.tickets[it.ID] = true })
	})
	a.mux.HandleFunc("POST /tickets/{id}/close", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		a.mu.Lock()
		known := a.tickets[id]
		if known {
			a.counts["closed/"+id]++
		}
		a.mu.Unlock()
		if !known {
			reply(w, 404, map[string]string{"error": "no such ticket"})
			return
		}
		a.applied("closed", id)
		reply(w, 200, item{id})
	})
	a.mux.HandleFunc("POST /emails", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ To string }
		a.create(w, r, "email", &in, func() string { return in.To }, "", func(item) {})
	})
	return a
}

func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) { a.mux.ServeHTTP(w, r) }

// Count says how often something really happened.
func (a *API) Count(kind, target string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.counts[kind+"/"+target]
}

func (a *API) applied(kind, target string) {
	if a.Applied != nil {
		a.Applied(kind, target)
	}
}

func (a *API) create(w http.ResponseWriter, r *http.Request, kind string, in any, target func() string, key string, keep func(item)) {
	if json.NewDecoder(r.Body).Decode(in) != nil || target() == "" || target() == "refuse" {
		reply(w, 400, map[string]string{"error": "refused"})
		return
	}
	a.mu.Lock()
	it, seen := a.replies[key]
	if !seen || key == "" {
		a.ids++
		it = item{fmt.Sprintf("%s_%d", kind, a.ids)}
		a.counts[kind+"/"+target()]++
		keep(it)
		if key != "" {
			a.replies[key] = it
		}
	}
	a.mu.Unlock()
	a.applied(kind, target())
	reply(w, 201, it)
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
