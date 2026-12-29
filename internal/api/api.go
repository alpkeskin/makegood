// Package api serves transactions over HTTP.
package api

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/notify"
	"github.com/alpkeskin/makegood/internal/service"
	"github.com/alpkeskin/makegood/internal/store"
)

const maxRequest = 1 << 20

type api struct {
	svc    *service.Service
	auth   *service.Auth
	notify *notify.Notifier
	log    *slog.Logger
}

// New returns the /v1 routes. It must sit behind service.Auth.
func New(svc *service.Service, auth *service.Auth, n *notify.Notifier, log *slog.Logger) http.Handler {
	a := &api{svc, auth, n, log}
	m := http.NewServeMux()
	m.HandleFunc("POST /v1/transactions", a.begin)
	m.HandleFunc("GET /v1/transactions", a.list)
	m.HandleFunc("POST /v1/preview", a.preview)
	m.HandleFunc("GET /v1/transactions/{id}", a.get)
	m.HandleFunc("GET /v1/transactions/{id}/events", a.events)
	m.HandleFunc("GET /v1/events", a.events)
	m.HandleFunc("POST /v1/transactions/{id}/operations", a.run)
	a.people(m)
	a.clients(m)
	m.HandleFunc("GET /v1/sweep", a.findings)
	m.HandleFunc("POST /v1/sweep/run", func(w http.ResponseWriter, r *http.Request) {
		rep, err := svc.SweepNow(r.Context(), identity(r))
		a.reply(w, http.StatusOK, rep, err)
	})
	m.HandleFunc("POST /v1/sweep/findings/{seq}/{decision}", func(w http.ResponseWriter, r *http.Request) {
		seq, err := strconv.ParseInt(r.PathValue("seq"), 10, 64)
		if err != nil {
			a.fail(w, &service.Error{Code: "finding_not_found", Message: "a finding is a number"})
			return
		}
		f, err := svc.DecideFinding(identity(r), seq, r.PathValue("decision"))
		a.reply(w, http.StatusOK, f, err)
	})

	type body struct {
		AcceptFailed []string        `json:"accept_failed"`
		Reason       string          `json:"reason"`
		Outcome      string          `json:"outcome"`
		Output       json.RawMessage `json:"output"`
	}
	action := func(pattern string, f func(who service.Identity, id, op string, b body) (*service.Transaction, error)) {
		m.HandleFunc("POST /v1/transactions/{id}/"+pattern, func(w http.ResponseWriter, r *http.Request) {
			var b body
			if !a.read(w, r, &b) {
				return
			}
			tx, err := f(identity(r), r.PathValue("id"), r.PathValue("op"), b)
			a.reply(w, http.StatusOK, tx, err)
		})
	}
	action("commit", func(who service.Identity, id, _ string, b body) (*service.Transaction, error) {
		return svc.Commit(who, id, b.AcceptFailed)
	})
	for name, f := range map[string]func(service.Identity, string) (*service.Transaction, error){
		"cancel": svc.Cancel, "compensate": svc.Compensate, "pause": svc.Pause, "resume": svc.Resume,
	} {
		action(name, func(who service.Identity, id, _ string, _ body) (*service.Transaction, error) { return f(who, id) })
	}
	action("operations/{op}/approve", func(who service.Identity, id, op string, _ body) (*service.Transaction, error) {
		return svc.Approve(who, id, op)
	})
	action("operations/{op}/reject", func(who service.Identity, id, op string, b body) (*service.Transaction, error) {
		return svc.Reject(who, id, op, b.Reason)
	})
	action("operations/{op}/retry", func(who service.Identity, id, op string, _ body) (*service.Transaction, error) {
		return svc.Retry(who, id, op)
	})
	action("operations/{op}/resolve", func(who service.Identity, id, op string, b body) (*service.Transaction, error) {
		return svc.Resolve(who, id, op, b.Outcome, b.Output)
	})
	m.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		a.fail(w, &service.Error{Code: "not_found", Message: "there is no " + r.Method + " " + r.URL.Path})
	})
	return m
}

func identity(r *http.Request) service.Identity {
	who, _ := service.IdentityFrom(r.Context())
	return who
}

func (a *api) begin(w http.ResponseWriter, r *http.Request) {
	var req service.BeginRequest
	if !a.read(w, r, &req) {
		return
	}
	tx, created, err := a.svc.Begin(identity(r), req)
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	a.reply(w, status, tx, err)
}

func (a *api) preview(w http.ResponseWriter, r *http.Request) {
	var req service.PreviewRequest
	if !a.read(w, r, &req) {
		return
	}
	p, err := a.svc.Preview(identity(r), req)
	a.reply(w, http.StatusOK, p, err)
}

func (a *api) run(w http.ResponseWriter, r *http.Request) {
	var req service.OperationRequest
	if !a.read(w, r, &req) {
		return
	}
	res, err := a.svc.Run(r.Context(), identity(r), r.PathValue("id"), req)
	a.reply(w, http.StatusOK, res, err)
}

func (a *api) get(w http.ResponseWriter, r *http.Request) {
	tx, err := a.svc.Get(identity(r), r.PathValue("id"))
	a.reply(w, http.StatusOK, tx, err)
}

func (a *api) list(w http.ResponseWriter, r *http.Request) {
	req, err := listRequest(r)
	if err != nil {
		a.fail(w, err)
		return
	}
	txs, err := a.svc.List(identity(r), req)
	page := map[string]any{"transactions": txs}
	if err == nil && r.URL.Query().Get("counts") == "true" {
		page["counts"], err = a.svc.Count(identity(r), req)
	}
	a.reply(w, http.StatusOK, page, err)
}

func listRequest(r *http.Request) (service.ListRequest, error) {
	q := r.URL.Query()
	req := service.ListRequest{Client: q.Get("client"), Search: strings.TrimSpace(q.Get("q")), Before: q.Get("before"),
		Sort: q.Get("sort"), Operations: q.Get("operations") == "true", ForMe: q.Get("for_me") == "true"}
	if !store.CanSort(req.Sort) {
		return req, &service.Error{Code: "invalid_request", Message: "sort must be created, task, client or duration, with a - in front for the reverse"}
	}
	if list := q.Get("state"); list != "" {
		for _, name := range strings.Split(strings.ToUpper(list), ",") {
			state := engine.TxState(name)
			if !state.Valid() {
				return req, &service.Error{Code: "invalid_request", Message: "there is no transaction state " + name}
			}
			req.States = append(req.States, state)
		}
	}
	var err error
	req.Since, req.Until, req.Limit, req.Offset, err = window(r)
	return req, err
}

// window reads what the lists have in common.
func window(r *http.Request) (since, until time.Time, limit, offset int, err error) {
	for name, into := range map[string]*time.Time{"since": &since, "until": &until} {
		if s := r.URL.Query().Get(name); s != "" {
			t, err := time.Parse(time.RFC3339, s)
			if err != nil {
				return since, until, 0, 0, &service.Error{Code: "invalid_request", Message: name + " must be a time such as 2026-01-31T00:00:00Z"}
			}
			*into = t
		}
	}
	l, err := number(r, "limit")
	o, err2 := number(r, "offset")
	return since, until, int(l), int(o), errors.Join(err, err2)
}

func (a *api) events(w http.ResponseWriter, r *http.Request) {
	after, err := number(r, "after")
	limit, err2 := number(r, "limit")
	if err := errors.Join(err, err2); err != nil {
		a.fail(w, err)
		return
	}
	events, err := a.svc.Events(identity(r), r.PathValue("id"), after, int(limit))
	next := after
	if len(events) > 0 {
		next = events[len(events)-1].Seq
	}
	page := map[string]any{"events": events, "next": next}
	if id := r.PathValue("id"); id != "" && err == nil {
		page["intact"] = a.svc.Intact(id)
	}
	a.reply(w, http.StatusOK, page, err)
}

func number(r *http.Request, name string) (int64, error) {
	s := r.URL.Query().Get(name)
	if s == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(s, 10, 32+31)
	if err != nil || n < 0 {
		return 0, &service.Error{Code: "invalid_request", Message: name + " must be a whole number"}
	}
	return n, nil
}

// read parses the body strictly, so a misspelled field is not ignored. An empty
// body is the same as {}.
func (a *api) read(w http.ResponseWriter, r *http.Request, into any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequest))
	d.DisallowUnknownFields()
	err := d.Decode(into)
	if err == io.EOF {
		return true
	}
	if err == nil {
		if _, more := d.Token(); more == io.EOF {
			return true
		} else if err = more; err == nil {
			err = errors.New("unexpected data after the JSON value")
		}
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		a.fail(w, &service.Error{Code: "too_large", Message: "a request can have up to 1 MiB"})
	} else {
		a.fail(w, &service.Error{Code: "invalid_request", Message: "the body is not valid: " + err.Error()})
	}
	return false
}

func (a *api) reply(w http.ResponseWriter, status int, v any, err error) {
	if err != nil {
		a.fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (a *api) fail(w http.ResponseWriter, err error) {
	var e *service.Error
	if !errors.As(err, &e) {
		a.log.Error("request failed", "error", err)
		e = &service.Error{Code: "internal", Message: "something went wrong inside makegood; see its log"}
	}
	a.reply(w, statusOf(e.Code), map[string]any{"error": e}, nil)
}

func statusOf(code string) int {
	switch code {
	case "invalid_request", "invalid_input", "invalid_operation", "invalid_resolution", "unknown_operation", "output_needed", "invalid_password":
		return http.StatusBadRequest
	case "forbidden":
		return http.StatusForbidden
	case "not_found", "sweep_off", "finding_not_found", "transaction_not_found", "operation_not_found", "user_not_found", "channel_not_found", "client_not_found":
		return http.StatusNotFound
	case "too_large":
		return http.StatusRequestEntityTooLarge
	case "delivery_failed":
		return http.StatusBadGateway
	case "internal", "stop_not_saved":
		return http.StatusInternalServerError
	}
	return http.StatusConflict
}

func (a *api) findings(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.FindingFilter{Limit: 100}
	if v := q.Get("state"); v != "" {
		f.States = strings.Split(v, ",")
	}
	if n, err := strconv.Atoi(q.Get("limit")); err == nil {
		f.Limit = n
	}
	if n, err := strconv.Atoi(q.Get("offset")); err == nil && n >= 0 {
		f.Offset = n
	}
	page, err := a.svc.Findings(identity(r), f)
	a.reply(w, http.StatusOK, page, err)
}
