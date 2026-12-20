package api

import (
	"net/http"
	"strings"

	"github.com/alpkeskin/makegood/internal/notify"
	"github.com/alpkeskin/makegood/internal/service"
)

// people adds the routes for accounts, the audit log and notifications.
func (a *api) people(m *http.ServeMux) {
	names := func() []string { return a.svc.Catalog().Names() }

	m.HandleFunc("GET /v1/users", func(w http.ResponseWriter, r *http.Request) {
		users, err := a.auth.Users(identity(r))
		a.reply(w, http.StatusOK, map[string]any{"users": users, "operations": names()}, err)
	})
	m.HandleFunc("POST /v1/users", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name string `json:"name"`
			service.UserChange
		}
		if !a.read(w, r, &in) {
			return
		}
		user, password, err := a.auth.CreateUser(identity(r), in.Name, in.UserChange, names())
		a.reply(w, http.StatusCreated, map[string]any{"user": user, "password": password}, err)
	})
	m.HandleFunc("PATCH /v1/users/{name}", func(w http.ResponseWriter, r *http.Request) {
		var in service.UserChange
		if !a.read(w, r, &in) {
			return
		}
		user, err := a.auth.ChangeUser(identity(r), r.PathValue("name"), in, names())
		a.reply(w, http.StatusOK, user, err)
	})
	m.HandleFunc("POST /v1/users/{name}/password", func(w http.ResponseWriter, r *http.Request) {
		password, err := a.auth.ResetPassword(identity(r), r.PathValue("name"))
		a.reply(w, http.StatusOK, map[string]string{"password": password}, err)
	})

	m.HandleFunc("GET /v1/audit", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		req := service.AuditRequest{By: q.Get("by"), Search: strings.TrimSpace(q.Get("q"))}
		if list := q.Get("type"); list != "" {
			req.Types = strings.Split(list, ",")
		}
		var err error
		if req.Since, req.Until, req.Limit, req.Offset, err = window(r); err != nil {
			a.fail(w, err)
			return
		}
		page, err := a.svc.Audit(identity(r), req)
		a.reply(w, http.StatusOK, page, err)
	})

	m.HandleFunc("GET /v1/channels", func(w http.ResponseWriter, r *http.Request) {
		a.reply(w, http.StatusOK, map[string]any{"channels": a.notify.Status(), "operations": names()}, service.OnlyAdmins(identity(r)))
	})
	m.HandleFunc("POST /v1/channels", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name string `json:"name"`
			notify.SlackChange
		}
		if !a.read(w, r, &in) {
			return
		}
		c, err := a.notify.AddSlack(identity(r), in.Name, in.SlackChange, names())
		a.reply(w, http.StatusCreated, c, err)
	})
	m.HandleFunc("PATCH /v1/channels/{name}", func(w http.ResponseWriter, r *http.Request) {
		var in notify.SlackChange
		if !a.read(w, r, &in) {
			return
		}
		c, err := a.notify.ChangeSlack(identity(r), r.PathValue("name"), in, names())
		a.reply(w, http.StatusOK, c, err)
	})
	m.HandleFunc("DELETE /v1/channels/{name}", func(w http.ResponseWriter, r *http.Request) {
		a.reply(w, http.StatusOK, map[string]any{}, a.notify.RemoveSlack(identity(r), r.PathValue("name")))
	})
	m.HandleFunc("POST /v1/channels/{name}/test", func(w http.ResponseWriter, r *http.Request) {
		a.reply(w, http.StatusOK, map[string]any{}, a.notify.Test(r.Context(), identity(r), r.PathValue("name")))
	})
}
