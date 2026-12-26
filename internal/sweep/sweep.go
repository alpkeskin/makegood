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
	"math"
	"slices"
	"strings"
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

	held map[string][]string // items of the operation at hand, and the transactions that may have made them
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
		r.held = map[string][]string{}
		dups, err := s.recheck(ctx, r, d, settle)
		if err != nil {
			r.Errors = append(r.Errors, fmt.Sprintf("%s: %v", name, err))
		}
		if d.Inventory != nil {
			if err := s.inventory(ctx, r, d, settle, dups, reported); err != nil {
				r.Errors = append(r.Errors, fmt.Sprintf("%s: %v", name, err))
			}
		}
		if len(r.held) > 0 {
			var by []string
			for _, ids := range r.held {
				by = append(by, ids...)
			}
			slices.Sort(by)
			by = slices.Compact(by)
			more := ""
			if len(by) > 3 {
				more = fmt.Sprintf(" and %d more", len(by)-3)
				by = by[:3]
			}
			r.Errors = append(r.Errors, fmt.Sprintf("%s: %d items held back, because these transactions may have made them and are not settled: %s%s",
				name, len(r.held), strings.Join(by, ", "), more))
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
	names, err := Makers(s.st, s.c, d.Name)
	if err != nil {
		return dups, err
	}
	current, err := s.st.CurrentFindings(names...)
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
		now = s.now() // what was sent before the answer may be in it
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
		made := func(time.Time) []string { return nil }
		theirs := false
		if kind == "duplicate" || kind == "still_there" {
			open, err := s.unsettled(names)
			if err != nil {
				return dups, err
			}
			recorded, live, err := s.st.KnownID(id, names...)
			if err != nil {
				return dups, err
			}
			if kind == "duplicate" && recorded || kind == "still_there" && live {
				// It belongs to another operation of makegood's. The check showed that one,
				// which says nothing about whether this one is still there.
				kind, theirs = "", kind == "duplicate"
			}
			input := texts(decode(call.Input))
			made = func(first time.Time) []string {
				return maybeMade(open, first, func(o liveInput) bool { return maps.Equal(texts(o.input), input) })
			}
		}
		switch {
		case theirs:
		case kind == "":
			err = s.st.Gone([]string{"missing", "still_there"}, d.Name, res.ID, now)
		default:
			f := store.Finding{Kind: kind, Operation: d.Name, ResourceID: id, OtherID: other, TransactionID: tx.ID, OperationID: op.ID}
			if kind == "duplicate" {
				f.MatchedBy = "check"
			}
			err = s.report(r, current, f, made, now, 0, settle)
		}
		if kind == "duplicate" {
			dups[id] = true
		}
		if err == nil && d.Inventory == nil && res.State == "live" { // otherwise the list says what is gone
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

// Makers lists the operations that may have made what this one makes: those
// like it in the catalog, and those the catalog no longer has, since they may
// have been renamed.
// shortcut: a removed operation of another service also counts, so an ID they share is not reported and cannot be undone, and its open work holds findings back; narrow it only where the undo guard keeps every name
func Makers(st *store.Store, c *catalog.Catalog, name string) ([]string, error) {
	out := c.Siblings(name)
	all, err := st.MakerNames()
	if err != nil {
		return nil, err
	}
	for _, other := range all {
		if _, ok := c.Get(other); !ok {
			out = append(out, other)
		}
	}
	return out, nil
}

// unsettled returns the operations that are not over and may have made
// something. Read them before the records: one that settles in between is then
// in both, not in neither.
func (s *Sweeper) unsettled(names []string) ([]liveInput, error) {
	ids, err := s.st.Unsettled(names...)
	if err != nil {
		return nil, err
	}
	return s.inputs(ids, names)
}

// inputs returns the check inputs of what these transactions may have made
// without a record.
func (s *Sweeper) inputs(ids, names []string) ([]liveInput, error) {
	out := []liveInput{}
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
			if !slices.Contains(names, op.Name) || !store.MaybeMade(op) || len(op.Forward.Attempts) == 0 {
				continue
			}
			in := liveInput{tx: tx.ID, op: op.ID, since: op.Forward.Attempts[0].StartedAt}
			if call, err := catalog.CallFor(tx.ID, op, engine.Start{Check: true}); err == nil {
				in.input = decode(call.Input)
			} // else it is older than its check, and only its time counts
			out = append(out, in)
		}
	}
	return out, nil
}

// maybeMade returns the transactions that may have made an item without a
// record: those with an operation sent before the item was first seen, even
// under another name since a service can change what it was given, and those
// that asked for exactly this.
func maybeMade(open []liveInput, first time.Time, exactly func(liveInput) bool) []string {
	var out []string
	for _, o := range open {
		if !o.since.After(first) || exactly(o) {
			out = append(out, o.tx)
		}
	}
	return out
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
	names, err := Makers(s.st, s.c, d.Name)
	if err != nil {
		return err
	}
	open, err := s.unsettled(names)
	if err != nil {
		return err
	}
	known, err := s.st.KnownIDs(names...)
	if err != nil {
		return err
	}
	current, err := s.st.CurrentFindings(names...)
	if err != nil {
		return err
	}
	var inputs, unnamed []liveInput // loaded only when needed
	seen := map[string][]string{}
	for id := range dups {
		seen["duplicate"] = append(seen["duplicate"], id)
	}
	noID := 0
	now := s.now()
	match := d.Inventory.Match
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
				ids, err := s.st.Unnamed(names...)
				if err != nil {
					return err
				}
				if unnamed, err = s.inputs(ids, names); err != nil {
					return err
				}
			}
			if _, ok := matching(item, match, unnamed); ok {
				continue // makegood made one like this, but nobody knew its ID
			}
			if m, ok := matching(item, match, inputs); ok {
				f.Kind, f.OtherID, f.TransactionID, f.OperationID = "duplicate", m.id, m.tx, m.op
				f.MatchedBy = "inventory"
				if dups[id] {
					f.MatchedBy = "check" // it said so in this pass
				}
			}
		}
		// A check found it, maybe the check of another operation that reads this list.
		if i := slices.IndexFunc(current[id], func(old store.Finding) bool { return old.Kind == "duplicate" }); i >= 0 && f.Kind == "unknown" {
			f = current[id][i]
		}
		seen[f.Kind] = append(seen[f.Kind], id)
		made := func(first time.Time) []string {
			return maybeMade(open, first, func(o liveInput) bool {
				_, same := matching(item, match, []liveInput{o})
				return same && len(match) > 0
			})
		}
		if err := s.report(r, current, f, made, now, settle, settle); err != nil {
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

// report records a difference, which opens once it was seen wait apart.
//
// A person's decision stands, also for operations like this one, except an undo
// that did not help. What an open operation may have made is only noted: made
// lists the transactions for something first seen at a time. The age of the
// note counts, because operations sent later cannot have made it.
func (s *Sweeper) report(r *Report, current map[string][]store.Finding, f store.Finding, made func(time.Time) []string, now time.Time, wait, settle time.Duration) error {
	extra := []string{"unknown", "duplicate"}
	first, isOpen := now, false
	var undone *store.Finding
	for _, old := range current[f.ResourceID] {
		same := old.Kind == f.Kind || slices.Contains(extra, old.Kind) && slices.Contains(extra, f.Kind)
		switch {
		case old.State != "resolved":
			if old.Kind != "missing" && old.FirstSeen.Before(first) {
				first = old.FirstSeen
			}
			isOpen = isOpen || same && old.State == "open"
		case same && old.Decision == "undo":
			undone = &old
		case same:
			return nil
		}
	}
	if undone != nil {
		tx, err := s.load(undone.UndoTransaction)
		if err != nil {
			return err
		}
		if tx == nil || !tx.State.Final() || tx.State == engine.Completed && now.Sub(tx.CompletedAt) < settle {
			return nil
		}
		if tx.State == engine.Completed && undone.FirstSeen.Before(tx.CompletedAt) {
			if err := s.st.SeenAfterUndo(undone.Seq, now); err != nil {
				return err
			}
		} else if undone.FirstSeen.Before(first) {
			first = undone.FirstSeen
		}
	}
	if by := made(first); len(by) > 0 {
		if !isOpen {
			r.held[f.ResourceID] = by
		}
		if undone != nil {
			return nil
		}
		wait = math.MaxInt64
	}
	if undone != nil {
		r.Opened++
		delete(current, f.ResourceID) // so that it does not count twice
		return s.st.Reopen(undone.Seq, now)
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
