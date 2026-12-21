// Package sweep compares what makegood's records say exists with what the
// services say, and records the differences for a person. It changes nothing
// at the services.
package sweep

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/alpkeskin/makegood/internal/catalog"
	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/executor"
	"github.com/alpkeskin/makegood/internal/store"
)

type Config struct {
	Every time.Duration
	Limit int // resources re-checked per operation and pass; 500 when 0
}

// Report is what one pass did.
type Report struct {
	At      time.Time `json:"at,omitzero"` // not there before the first pass
	Checked int       `json:"checked"`
	Listed  int       `json:"listed"`
	Opened  int       `json:"opened"`
	Errors  []string  `json:"errors"`
}

type Sweeper struct {
	st  *store.Store
	c   *catalog.Catalog
	e   executor.Executor
	cfg Config
	now func() time.Time
	log *slog.Logger

	pass sync.Mutex // one pass at a time
	mu   sync.Mutex
	last Report
}

const callTimeout = 10 * time.Second

func New(st *store.Store, c *catalog.Catalog, e executor.Executor, cfg Config, now func() time.Time, log *slog.Logger) *Sweeper {
	if cfg.Limit == 0 {
		cfg.Limit = 500
	}
	return &Sweeper{st: st, c: c, e: e, cfg: cfg, now: now, log: log}
}

// Run passes every cfg.Every, the first time after one interval.
func (s *Sweeper) Run(ctx context.Context) {
	t := time.NewTicker(s.cfg.Every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Pass(ctx)
		}
	}
}

func (s *Sweeper) Last() Report {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last
}

// Pass looks at every operation with a check once.
func (s *Sweeper) Pass(ctx context.Context) Report {
	s.pass.Lock()
	defer s.pass.Unlock()
	r := &Report{At: s.now(), Errors: []string{}}
	for _, name := range s.c.Swept() {
		d, _ := s.c.Get(name)
		settle := time.Duration(d.Check.Settle)
		if err := s.recheck(ctx, r, name, settle); err != nil {
			r.Errors = append(r.Errors, fmt.Sprintf("%s: %v", name, err))
		}
		if d.Inventory != nil {
			if err := s.inventory(ctx, r, d, settle); err != nil {
				r.Errors = append(r.Errors, fmt.Sprintf("%s: %v", name, err))
			}
		}
	}
	for _, e := range r.Errors {
		s.log.Warn("sweep", "error", e)
	}
	if r.Opened > 0 {
		s.log.Info("sweep found differences", "new", r.Opened)
	}
	s.mu.Lock()
	s.last = *r
	s.mu.Unlock()
	return *r
}

func (s *Sweeper) do(ctx context.Context, call catalog.Call) engine.Result {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	return s.e.Do(ctx, call)
}

// load returns nil for a transaction that is not there.
func (s *Sweeper) load(id string) (*engine.Transaction, error) {
	tx, err := s.st.Load(id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	return tx, err
}

// recheck looks again at the resources checked longest ago.
func (s *Sweeper) recheck(ctx context.Context, r *Report, name string, settle time.Duration) error {
	rows, err := s.st.Resources(name, s.cfg.Limit)
	if err != nil {
		return err
	}
	failed := 0
	for _, res := range rows {
		now := s.now()
		tx, err := s.load(res.TransactionID)
		if err != nil {
			return err
		}
		if skip(res, tx, now, settle) || tx.Op(res.OperationID) == nil {
			if err := s.st.Checked(res, now); err != nil { // to the back of the line
				return err
			}
			continue
		}
		op := tx.Op(res.OperationID)
		call, err := catalog.CallFor(tx.ID, op, engine.Start{Check: true})
		if err != nil {
			return err
		}
		out := s.do(ctx, call)
		if out.Outcome != engine.Applied {
			failed++
			if err := s.st.Checked(res, now); err != nil {
				return err
			}
			continue
		}
		kind, id, other := recheck(res.State, res.ID, out.Found, catalog.FoundValue(op, out.Output))
		if kind == "" {
			err = s.st.Gone([]string{"missing", "still_there"}, name, res.ID, now)
		} else {
			err = s.sighted(r, store.Finding{Kind: kind, Operation: name, ResourceID: id, OtherID: other, TransactionID: tx.ID, OperationID: op.ID}, now, 0)
		}
		if err == nil {
			err = s.st.Checked(res, now)
		}
		if err != nil {
			return err
		}
		r.Checked++
	}
	if failed > 0 {
		return fmt.Errorf("%d checks failed", failed)
	}
	return nil
}

// inventory lists the service and looks for what the records do not know.
func (s *Sweeper) inventory(ctx context.Context, r *Report, d *catalog.Definition, settle time.Duration) error {
	call, err := catalog.InventoryCall(s.c, d.Name)
	if err != nil {
		return err
	}
	out := s.do(ctx, call)
	if out.Outcome != engine.Applied {
		return fmt.Errorf("listing failed: %s", out.Error)
	}
	items, err := catalog.ReadItems(d, out.Output)
	if err != nil {
		return err
	}
	known, err := s.st.KnownIDs(d.Name)
	if err != nil {
		return err
	}
	var inputs []liveInput // loaded only when needed
	seen := map[string][]string{}
	noID := 0
	now := s.now()
	for _, item := range items {
		id := catalog.ItemText(item[d.Inventory.ID])
		if id == "" {
			noID++
			continue
		}
		r.Listed++
		if known[id] {
			continue
		}
		f := store.Finding{Kind: "unknown", Operation: d.Name, ResourceID: id}
		if len(d.Inventory.Match) > 0 {
			if inputs == nil {
				if inputs, err = s.liveInputs(d.Name); err != nil {
					return err
				}
			}
			if m, ok := matching(item, d.Inventory.Match, inputs); ok {
				f.Kind, f.OtherID, f.TransactionID, f.OperationID = "duplicate", m.id, m.tx, m.op
			}
		}
		seen[f.Kind] = append(seen[f.Kind], id)
		if err := s.sighted(r, f, now, settle); err != nil {
			return err
		}
	}
	for _, kind := range []string{"unknown", "duplicate"} {
		if err := s.st.NotSighted(kind, d.Name, seen[kind], now); err != nil {
			return err
		}
	}
	if noID > 0 {
		return fmt.Errorf("%d listed items have no %s", noID, d.Inventory.ID)
	}
	return nil
}

func (s *Sweeper) sighted(r *Report, f store.Finding, now time.Time, settle time.Duration) error {
	opened, err := s.st.Sighted(f, now, settle)
	if opened {
		r.Opened++
	}
	return err
}

// liveInput is the check input of a live resource, for matching.
type liveInput struct {
	id, tx, op string
	input      map[string]any
}

// shortcut: loads every live resource of the operation once per pass; fine for thousands, an index of check inputs beyond that
func (s *Sweeper) liveInputs(name string) ([]liveInput, error) {
	rows, err := s.st.Resources(name, 100000)
	if err != nil {
		return nil, err
	}
	out := []liveInput{}
	for _, res := range rows {
		if res.State != "live" {
			continue
		}
		tx, err := s.load(res.TransactionID)
		if err != nil {
			return nil, err
		}
		if tx == nil || !tx.ErasedAt.IsZero() || tx.Op(res.OperationID) == nil {
			continue
		}
		call, err := catalog.CallFor(tx.ID, tx.Op(res.OperationID), engine.Start{Check: true})
		if err != nil {
			return nil, err
		}
		var input map[string]any
		dec := json.NewDecoder(bytes.NewReader(call.Input))
		dec.UseNumber()
		if err := dec.Decode(&input); err != nil {
			return nil, err
		}
		out = append(out, liveInput{res.ID, tx.ID, res.OperationID, input})
	}
	return out, nil
}

// matching finds the live resource whose check input has the item's values.
func matching(item map[string]any, match map[string]string, inputs []liveInput) (liveInput, bool) {
	for _, in := range inputs {
		same := true
		for field, input := range match {
			v := catalog.ItemText(item[field])
			same = same && v != "" && v == catalog.ItemText(in.input[input])
		}
		if same {
			return in, true
		}
	}
	return liveInput{}, false
}
