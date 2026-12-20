package api

import (
	"errors"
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
		a.reply(w, http.StatusOK, map[string]any{"channels": a.notify.Status()}, service.OnlyAdmins(identity(r)))
	})
	m.HandleFunc("POST /v1/channels/{name}/test", func(w http.ResponseWriter, r *http.Request) {
		err := service.OnlyAdmins(identity(r))
		if err == nil {
			err = a.notify.Test(r.Context(), r.PathValue("name"))
			if errors.Is(err, notify.ErrNoChannel) {
				err = &service.Error{Code: "channel_not_found", Message: err.Error()}
			} else if err != nil {
				err = &service.Error{Code: "delivery_failed", Message: "the test message did not arrive: " + err.Error()}
			}
		}
		a.reply(w, http.StatusOK, map[string]any{}, err)
	})
}
