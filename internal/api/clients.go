package api

import (
	"net/http"

	"github.com/alpkeskin/makegood/internal/service"
)

// clients adds the routes to see, stop and start clients.
func (a *api) clients(m *http.ServeMux) {
	m.HandleFunc("GET /v1/clients", func(w http.ResponseWriter, r *http.Request) {
		page, err := a.svc.ListClients(identity(r))
		a.reply(w, http.StatusOK, page, err)
	})
	m.HandleFunc("POST /v1/clients/{name}/stop", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Reason string `json:"reason"`
		}
		if !a.read(w, r, &in) {
			return
		}
		n, err := a.svc.StopClient(identity(r), r.PathValue("name"), in.Reason)
		a.reply(w, http.StatusOK, service.Stopped{InProgress: n}, err)
	})
	m.HandleFunc("POST /v1/clients/{name}/start", func(w http.ResponseWriter, r *http.Request) {
		if !a.read(w, r, &struct{}{}) {
			return
		}
		a.reply(w, http.StatusOK, struct{}{}, a.svc.StartClient(identity(r), r.PathValue("name")))
	})
}
