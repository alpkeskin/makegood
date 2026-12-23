package service

import (
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/alpkeskin/makegood/internal/runner"
	"github.com/alpkeskin/makegood/internal/store"
)

// Client is a configured client, and the stop of it if there is one. A stopped
// one that is no longer configured has no role.
type Client struct {
	Name       string      `json:"name"`
	Role       Role        `json:"role,omitempty"`
	Operations []string    `json:"operations,omitempty"`
	Stopped    *store.Stop `json:"stopped,omitempty"`
	Limits     []LimitUse  `json:"limits,omitempty"`
}

// LimitUse is a daily limit and what counts towards it today. What it does not
// limit is left out, but runs_used is always there.
type LimitUse struct {
	Operations []string           `json:"operations"`
	Runs       int                `json:"runs,omitempty"`
	RunsUsed   int                `json:"runs_used"`
	Sum        map[string]float64 `json:"sum,omitempty"`
	SumUsed    map[string]float64 `json:"sum_used,omitempty"`
}

type ClientPage struct {
	Clients  []Client    `json:"clients"`
	Everyone *store.Stop `json:"everyone,omitempty"`
}

// Stopped is the answer to a stop. InProgress is left out when it is not known.
type Stopped struct {
	InProgress *int `json:"in_progress,omitempty"`
}

// stops returns the stops in force by client.
func (s *Service) stops() map[string]*store.Stop {
	out := map[string]*store.Stop{}
	for _, st := range s.runner.Stops() {
		out[st.Client] = &st
	}
	return out
}

func stopped(client, by string) *Error {
	return refuse("stopped", "client %s was stopped by %s; no new work starts for it until a person starts it again", client, by)
}

// ListClients shows the clients and their stops to people who see everything.
func (s *Service) ListClients(who Identity) (*ClientPage, error) {
	if !who.seesAll() {
		return nil, refuse("forbidden", "agents cannot see the clients")
	}
	stops := s.stops()
	page := &ClientPage{Clients: []Client{}, Everyone: stops[store.Everyone]}
	delete(stops, store.Everyone)
	day := s.now().Format(time.DateOnly)
	for _, c := range s.Clients {
		if limits := s.Limits[c.Name]; limits != nil {
			used, err := s.store.Usage(c.Name, day)
			if err != nil {
				return nil, err
			}
			for _, l := range limits {
				u := LimitUse{Operations: l.Operations, Runs: l.Runs, Sum: l.Sum}
				u.RunsUsed, u.SumUsed = l.Used(used)
				c.Limits = append(c.Limits, u)
			}
		}
		c.Stopped = stops[c.Name]
		delete(stops, c.Name)
		page.Clients = append(page.Clients, c)
	}
	for _, name := range slices.Sorted(maps.Keys(stops)) {
		page.Clients = append(page.Clients, Client{Name: name, Stopped: stops[name]})
	}
	return page, nil
}

// stoppable refuses who may not stop and start, and a name for which that means
// nothing.
func (s *Service) stoppable(who Identity, name string) error {
	if !who.manages() {
		return refuse("forbidden", "only an operator or an admin stops and starts clients")
	}
	if name == store.Everyone || s.stops()[name] != nil {
		return nil
	}
	i := slices.IndexFunc(s.Clients, func(c Client) bool { return c.Name == name })
	if i >= 0 && (Identity{Role: s.Clients[i].Role}).starts() {
		return nil
	}
	if name != store.SweepOwner {
		// What it began before the configuration changed goes on, and can be stopped.
		states, err := s.store.Count(store.ListFilter{Owner: name})
		if err != nil {
			return err
		}
		for state := range states {
			if !state.Final() {
				return nil
			}
		}
	}
	if i < 0 {
		return refuse("client_not_found", "there is no client called %s", name)
	}
	return refuse("invalid_request", "%s starts no work, so there is nothing to stop", name)
}

// StopClient holds the forward work of a client, or of everyone. It returns how
// many calls are still in progress, or nil when that is not known.
func (s *Service) StopClient(who Identity, name, reason string) (inProgress *int, err error) {
	if err := s.stoppable(who, name); err != nil {
		return nil, err
	}
	n, err := s.runner.Stop(store.Stop{Client: name, By: who.Name, Reason: reason, At: s.now()})
	counted := !errors.Is(err, runner.ErrNotCounted)
	switch {
	case errors.Is(err, runner.ErrStopNotSaved):
		e := refuse("stop_not_saved", "the stop could not be saved; the client is stopped until makegood restarts")
		if !counted {
			e.Message += ", and the number of calls in progress is not known"
		}
		return nil, e
	case !counted:
		return nil, nil
	case err != nil:
		return nil, err
	}
	return &n, nil
}

// StartClient lifts a stop.
func (s *Service) StartClient(who Identity, name string) error {
	if err := s.stoppable(who, name); err != nil {
		return err
	}
	err := store.ErrNotStopped
	if s.stops()[name] != nil {
		err = s.runner.Start(name, who.Name)
	}
	switch {
	case errors.Is(err, store.ErrNotStopped):
		if name == store.Everyone {
			return refuse("not_stopped", "there is no stop of all clients")
		}
		return refuse("not_stopped", "%s is not stopped", name)
	case err != nil:
		return refuse("internal", "the client could not be started and is still stopped; try again")
	}
	return nil
}
