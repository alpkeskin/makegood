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
	"maps"
	"slices"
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

	held int // items of the operation at hand that an unsettled one may have made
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
	reported := map[string]bool{}
	for _, name := range s.c.Swept() {
		if ctx.Err() != nil {
			r.Errors = append(r.Errors, "stopped before the end")
			break
		}
		d, _ := s.c.Get(name)
		settle := time.Duration(d.Check.Settle)
		r.held = 0
		dups, err := s.recheck(ctx, r, d, settle)
		if err != nil {
			r.Errors = append(r.Errors, fmt.Sprintf("%s: %v", name, err))
		}
		if d.Inventory != nil {
			if err := s.inventory(ctx, r, d, settle, dups, reported); err != nil {
				r.Errors = append(r.Errors, fmt.Sprintf("%s: %v", name, err))
			}
		}
		if r.held > 0 {
			r.Errors = append(r.Errors, fmt.Sprintf("%s: %d items held back, because an operation that may have made them has no outcome yet", name, r.held))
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

// recheck looks again at the resources checked longest ago. It returns the
// duplicates it found, by ID.
func (s *Sweeper) recheck(ctx context.Context, r *Report, d *catalog.Definition, settle time.Duration) (map[string]bool, error) {
	dups := map[string]bool{}
	rows, err := s.st.Resources(d.Name, s.cfg.Limit)
	if err != nil {
		return dups, err
	}
	current, err := s.st.CurrentFindings(d.Name)
	if err != nil {
		return dups, err
	}
	failed, why := 0, ""
	for _, res := range rows {
		if ctx.Err() != nil {
			return dups, ctx.Err()
		}
		now := s.now()
		tx, err := s.load(res.TransactionID)
		if err != nil {
			return dups, err
		}
		if skip(res, tx, now, settle) || tx.Op(res.OperationID) == nil {
			if err := s.st.Checked(res, now); err != nil { // to the back of the line
				return dups, err
			}
			continue
		}
		op := tx.Op(res.OperationID)
		call, err := catalog.CallFor(tx.ID, op, engine.Start{Check: true})
		var out engine.Result
		if err != nil {
			out.Error = err.Error()
		} else {
			out = s.do(ctx, call)
		}
		if ctx.Err() != nil {
			return dups, ctx.Err()
		}
		if out.Outcome != engine.Applied {
			if failed++; failed == 1 {
				why = out.Error
			}
			if err := s.st.Checked(res, now); err != nil {
				return dups, err
			}
			continue
		}
		kind, id, other := recheck(res.State, res.ID, out.Found, catalog.FoundValue(op, out.Output))
		held := false
		if kind == "duplicate" || kind == "still_there" {
			names := s.c.Siblings(d.Name)
			open, err := s.unsettled(names)
			if err != nil {
				return dups, err
			}
			recorded, live, err := s.st.KnownID(id, names...)
			if err != nil {
				return dups, err
			}
			if kind == "duplicate" && recorded || kind == "still_there" && live {
				kind = "" // it belongs to another operation of makegood's
			}
			held = kind != "" && (anyOlder(open, now.Add(-settle)) ||
				slices.ContainsFunc(open, func(o liveInput) bool { return maps.Equal(texts(o.input), texts(decode(call.Input))) }))
		}
		switch {
		case held:
			r.held++
		case kind == "":
			err = s.st.Gone([]string{"missing", "still_there"}, d.Name, res.ID, now)
		default:
			err = s.sighted(r, current, store.Finding{Kind: kind, Operation: d.Name, ResourceID: id, OtherID: other, TransactionID: tx.ID, OperationID: op.ID}, now, 0, settle)
		}
		if kind == "duplicate" {
			dups[id] = true
		}
		if err == nil && d.Inventory == nil && !held && res.State == "live" { // otherwise the list says what is gone
			except := ""
			if kind == "duplicate" {
				except = id
			}
			err = s.st.CloseDuplicates(d.Name, res.ID, except, now)
		}
		if err == nil {
			err = s.st.Checked(res, now)
		}
		if err != nil {
			return dups, err
		}
		r.Checked++
	}
	if failed > 0 {
		return dups, fmt.Errorf("%d checks failed, the first with: %s", failed, why)
	}
	return dups, nil
}

// unsettled returns the check inputs of operations whose outcome is still
// open. Read them before the records: one that settles in between is then in
// both, not in neither.
func (s *Sweeper) unsettled(names []string) ([]liveInput, error) {
	ids, err := s.st.Unsettled(names...)
	if err != nil {
		return nil, err
	}
	var open []liveInput
	for _, id := range ids {
		tx, err := s.load(id)
		if err != nil {
			return nil, err
		}
		if tx == nil {
			continue
		}
		for i := range tx.Operations {
			op := &tx.Operations[i]
			if !slices.Contains(names, op.Name) || len(op.Forward.Attempts) == 0 {
				continue
			}
			call, err := catalog.CallFor(tx.ID, op, engine.Start{Check: true})
			if err != nil {
				return nil, err
			}
			open = append(open, liveInput{tx: tx.ID, op: op.ID, input: decode(call.Input), since: op.Forward.Attempts[0].StartedAt})
		}
	}
	return open, nil
}

// anyOlder reports whether one of the operations was sent by then. It may have
// made anything that has no record, even under another name, since a service
// can change what it was given. Newer ones settle or count in a later pass.
func anyOlder(open []liveInput, then time.Time) bool {
	return slices.ContainsFunc(open, func(o liveInput) bool { return !o.since.After(then) })
}

func decode(raw json.RawMessage) map[string]any {
	var out map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	_ = d.Decode(&out) // makegood wrote it
	return out
}

func texts(in map[string]any) map[string]string {
	out := map[string]string{}
	for k, v := range in {
		out[k] = fmt.Sprint(v)
	}
	return out
}

// inventory lists the service and looks for what the records do not know. dups
// are the duplicates that the checks of this pass found, and reported holds the
// items that another operation with the same list already reported.
// shortcut: a duplicate that is not in the list and whose check was not due in this pass closes, and opens again later; matters only beyond Limit resources
func (s *Sweeper) inventory(ctx context.Context, r *Report, d *catalog.Definition, settle time.Duration, dups, reported map[string]bool) error {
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
	names := s.c.Siblings(d.Name)
	open, err := s.unsettled(names)
	if err != nil {
		return err
	}
	known, err := s.st.KnownIDs(names...)
	if err != nil {
		return err
	}
	current, err := s.st.CurrentFindings(d.Name)
	if err != nil {
		return err
	}
	var inputs []liveInput // loaded only when needed
	seen := map[string][]string{}
	for id := range dups {
		seen["duplicate"] = append(seen["duplicate"], id)
	}
	noID := 0
	now := s.now()
	match := d.Inventory.Match
	anyOpen := anyOlder(open, now.Add(-settle))
	for _, item := range items {
		id := catalog.ItemText(item[d.Inventory.ID])
		if id == "" {
			noID++
			continue
		}
		r.Listed++
		if _, ok := known[id]; ok {
			continue
		}
		dup, isDup := current[[2]string{"duplicate", id}]
		_, mayBeOpen := matching(item, match, open)
		if anyOpen && !isDup || mayBeOpen && len(match) > 0 {
			r.held++
			seen["unknown"], seen["duplicate"] = append(seen["unknown"], id), append(seen["duplicate"], id)
			continue
		}
		listed := d.Inventory.Operation + "\x00" + id
		if reported[listed] {
			continue
		}
		reported[listed] = true
		f := store.Finding{Kind: "unknown", Operation: d.Name, ResourceID: id}
		if len(match) > 0 {
			if inputs == nil {
				if inputs, err = s.liveInputs(d.Name); err != nil {
					return err
				}
			}
			if m, ok := matching(item, match, inputs); ok {
				f.Kind, f.OtherID, f.TransactionID, f.OperationID = "duplicate", m.id, m.tx, m.op
			}
		}
		if f.Kind == "unknown" && isDup { // a check found it
			f = dup
		}
		seen[f.Kind] = append(seen[f.Kind], id)
		if err := s.sighted(r, current, f, now, settle, settle); err != nil {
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

// sighted records a difference, which opens once it was seen wait apart. A
// person's decision stands, except an undo that did not help.
func (s *Sweeper) sighted(r *Report, current map[[2]string]store.Finding, f store.Finding, now time.Time, wait, settle time.Duration) error {
	if other := map[string]string{"unknown": "duplicate", "duplicate": "unknown"}[f.Kind]; current[[2]string{other, f.ResourceID}].Decision == "ignore" {
		return nil // ignored under the other name
	}
	if old := current[[2]string{f.Kind, f.ResourceID}]; old.State == "resolved" && old.Decision == "undo" {
		tx, err := s.load(old.UndoTransaction)
		if err != nil {
			return err
		}
		if tx != nil && tx.State.Final() && (tx.State != engine.Completed || now.Sub(tx.CompletedAt) >= settle) {
			r.Opened++
			return s.st.Reopen(old.Seq, now)
		}
	}
	opened, err := s.st.Sighted(f, now, wait)
	if opened {
		r.Opened++
	}
	return err
}

// liveInput is the check input of a live resource, for matching.
type liveInput struct {
	id, tx, op string
	input      map[string]any
	since      time.Time // when it was first sent, for one that is not settled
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
		out = append(out, liveInput{id: res.ID, tx: tx.ID, op: res.OperationID, input: decode(call.Input)})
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
