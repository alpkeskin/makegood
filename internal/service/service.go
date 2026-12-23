// Package service is the one door to transactions. HTTP and MCP both go through
// it, so roles, ownership and duplicate rules cannot differ between them.
package service

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/alpkeskin/makegood/internal/catalog"
	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/runner"
	"github.com/alpkeskin/makegood/internal/store"
)

const (
	defaultIdle   = 15 * time.Minute
	maxOperations = 100
	maxPage       = 500
)

// Error is a refused request. Operation is the earlier one when a duplicate was
// refused, and TransactionID and Key say where it is if that is elsewhere.
type Error struct {
	Code          string     `json:"code"`
	Message       string     `json:"message"`
	OperationID   string     `json:"operation_id,omitempty"`
	TransactionID string     `json:"transaction_id,omitempty"`
	Key           string     `json:"key,omitempty"`
	Operation     *Operation `json:"operation,omitempty"`
}

func (e *Error) Error() string { return e.Message }

func refuse(code, format string, a ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, a...)}
}

type Service struct {
	store   *store.Store
	runner  *runner.Runner
	catalog *catalog.Catalog
	now     func() time.Time
	MaxWait time.Duration             // how long Run waits for an operation to finish
	Sweep   Sweeper                   // nil when sweep is off
	Clients []Client                  // the configured ones
	Limits  map[string][]engine.Limit // the runner's daily limits, by client
}

func New(s *store.Store, r *runner.Runner, c *catalog.Catalog, now func() time.Time) *Service {
	return &Service{store: s, runner: r, catalog: c, MaxWait: 30 * time.Second,
		now: func() time.Time { return now().UTC().Round(0) }}
}

func (s *Service) Catalog() *catalog.Catalog { return s.catalog }

type OperationRequest struct {
	ID          string          `json:"id,omitempty"`
	Operation   string          `json:"operation"`
	Input       json.RawMessage `json:"input,omitempty"`
	DependsOn   []string        `json:"depends_on,omitempty"`
	AllowRepeat bool            `json:"allow_repeat,omitempty"`
}

type BeginRequest struct {
	Key                   string             `json:"key,omitempty"`
	ParentID              string             `json:"parent_id,omitempty"`
	Metadata              map[string]string  `json:"metadata,omitempty"`
	IdleTimeout           string             `json:"idle_timeout,omitempty"`
	OnFailure             string             `json:"on_failure,omitempty"`
	OnCompensationFailure string             `json:"on_compensation_failure,omitempty"`
	Operations            []OperationRequest `json:"operations,omitempty"`
}

func (r *BeginRequest) options(owner string) (engine.Options, error) {
	opt := engine.Options{Key: r.Key, ParentID: r.ParentID, Owner: owner, Metadata: r.Metadata,
		OnFailure: r.OnFailure, OnCompensationFailure: r.OnCompensationFailure, IdleTimeout: defaultIdle}
	if len(r.Key) > 255 || len(r.ParentID) > 255 {
		return opt, refuse("invalid_request", "key and parent_id can have up to 255 characters")
	}
	if len(r.Operations) > maxOperations {
		return opt, refuse("invalid_request", "a transaction can have up to %d operations", maxOperations)
	}
	if !slices.Contains([]string{"", engine.CompensateOnFailure, engine.PauseOnFailure, engine.Keep}, r.OnFailure) {
		return opt, refuse("invalid_request", "on_failure must be compensate, pause or keep")
	}
	if r.OnFailure != "" && len(r.Operations) == 0 {
		return opt, refuse("invalid_request", "on_failure needs operations; in an interactive transaction you decide what happens")
	}
	if !slices.Contains([]string{"", engine.ContinueOnFailure, engine.StopOnFailure}, r.OnCompensationFailure) {
		return opt, refuse("invalid_request", "on_compensation_failure must be continue or stop")
	}
	if r.IdleTimeout != "" {
		d, err := time.ParseDuration(r.IdleTimeout)
		if err != nil || d <= 0 {
			return opt, refuse("invalid_request", "idle_timeout must be a positive duration such as 15m")
		}
		opt.IdleTimeout = d
	}
	// Map keys are sorted by Marshal and inputs compacted below, so the same
	// content always gives the same fingerprint.
	same := *r
	if len(r.Operations) == 0 {
		// An agent that lost its context knows the key, but not the exact notes
		// and limits it once gave. Those of the first request stay in force.
		same = BeginRequest{Key: r.Key}
	}
	same.Operations = slices.Clone(r.Operations)
	for i := range same.Operations {
		var v any
		if json.Unmarshal(same.Operations[i].Input, &v) == nil {
			same.Operations[i].Input = engine.CanonicalJSON(same.Operations[i].Input)
		}
	}
	b, err := json.Marshal(same)
	if err != nil {
		return opt, refuse("invalid_request", "the request is not valid JSON")
	}
	sum := sha256.Sum256(b)
	opt.Fingerprint = hex.EncodeToString(sum[:])
	return opt, nil
}

// newID sorts by creation time.
func newID(now time.Time) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return idAt(now) + hex.EncodeToString(b[:])
}

// idAt is how the IDs of that millisecond begin.
func idAt(t time.Time) string { return fmt.Sprintf("tx_%012x", max(0, t.UnixMilli())) }

// build turns a request into an operation. Input that is already final is
// validated now, so mistakes are refused instead of failing later.
func (s *Service) build(r OperationRequest, final bool) (engine.Operation, error) {
	op, err := s.catalog.Operation(r.ID, r.Operation, r.Input)
	if err != nil {
		return op, err
	}
	op.DependsOn, op.AllowRepeat = r.DependsOn, r.AllowRepeat
	if final {
		if err := catalog.Prepare(&engine.Transaction{}, &op); err != nil {
			return op, &Error{Code: "invalid_input", Message: err.Error(), OperationID: r.ID}
		}
		op.Prepared = true
	}
	return op, nil
}

// Begin opens a transaction, or submits one when it has operations. The same
// key with the same content returns the existing transaction and false.
func (s *Service) Begin(who Identity, r BeginRequest) (*Transaction, bool, error) {
	if !who.starts() {
		return nil, false, noWork()
	}
	opt, err := r.options(who.Name)
	if err != nil {
		return nil, false, err
	}
	if r.Key != "" {
		if id, err := s.store.FindKey(who.Name, r.Key); err == nil {
			return s.existing(who, id, opt)
		} else if !errors.Is(err, store.ErrNotFound) {
			return nil, false, err
		}
	}
	for _, or := range r.Operations {
		if !who.Runs(or.Operation) {
			return nil, false, notYours(or.Operation)
		}
	}
	stops := s.stops()
	if st := cmp.Or(stops[who.Name], stops[store.Everyone]); st != nil {
		return nil, false, stopped(who.Name, st.By)
	}
	var ops []engine.Operation
	for i, or := range r.Operations {
		if or.ID == "" {
			or.ID = fmt.Sprintf("op%d", i+1)
		}
		op, err := s.build(or, !catalog.HasTemplates(or.Input))
		if err != nil {
			return nil, false, s.explain(who, err, nil)
		}
		ops = append(ops, op)
	}
	if err := catalog.CheckReferences(ops); err != nil {
		return nil, false, s.explain(who, err, nil)
	}
	now := s.now()
	tx, err := engine.New(newID(now), opt, ops, now)
	if err != nil {
		return nil, false, s.explain(who, err, nil)
	}
	err = s.runner.Create(tx)
	var taken *store.KeyTaken
	if errors.As(err, &taken) {
		return s.existing(who, taken.ID, opt)
	}
	if err != nil {
		return nil, false, s.explain(who, err, tx)
	}
	return viewTx(who, tx), true, nil
}

func (s *Service) existing(who Identity, id string, opt engine.Options) (*Transaction, bool, error) {
	tx, err := s.store.Load(id)
	if err != nil {
		return nil, false, err
	}
	if tx.Fingerprint != opt.Fingerprint {
		return nil, false, refuse("key_conflict", "the key was already used for transaction %s with different content", id)
	}
	return viewTx(who, tx), false, nil
}

// explain turns errors from below into ones that are safe to show.
func (s *Service) explain(who Identity, err error, tx *engine.Transaction) error {
	var rule *engine.Error
	var unique *store.UniqueTaken
	var over *engine.LimitReached
	switch {
	case errors.Is(err, store.ErrNotFound):
		return notFound()
	case errors.As(err, &unique):
		e := &Error{Code: "unique_conflict", Message: unique.Error(), OperationID: unique.OperationID}
		// Not there when both operations are in the request that was refused.
		holder, err := s.store.Load(unique.HolderTx)
		if err != nil || allowed(who, holder) != nil {
			return e
		}
		e.Message += ", in transaction " + holder.ID
		e.TransactionID, e.Key = holder.ID, holder.Key
		if op := holder.Op(unique.HolderOp); op != nil { // nil when its details were erased
			e.Operation = viewOp(op)
		}
		return e
	case errors.As(err, &over):
		return &Error{Code: "limit_reached", Message: over.Message, OperationID: over.OperationID}
	case errors.As(err, &rule):
		e := &Error{Code: rule.Code, Message: rule.Message, OperationID: rule.OperationID}
		if rule.Code == "duplicate_operation" && tx != nil {
			if op := tx.Op(rule.OperationID); op != nil {
				e.Operation = viewOp(op)
			}
		}
		return e
	}
	return err
}

func notFound() *Error { return refuse("transaction_not_found", "there is no such transaction") }

func noWork() *Error {
	return refuse("forbidden", "only a client with an agent or operator token starts work")
}

func notYours(operation string) *Error {
	return refuse("forbidden", "this client may not run %s", operation)
}

// allowed hides other clients' transactions completely.
func allowed(who Identity, tx *engine.Transaction) error {
	if !who.seesAll() && tx.Owner != who.Name {
		return notFound()
	}
	return nil
}

func (s *Service) Get(who Identity, id string) (*Transaction, error) {
	tx, err := s.store.Load(id)
	if err != nil {
		return nil, s.explain(who, err, nil)
	}
	if err := allowed(who, tx); err != nil {
		return nil, err
	}
	return viewTx(who, tx), nil
}

func page(limit int) int {
	if limit <= 0 {
		return 100
	}
	return min(limit, maxPage)
}

// ListRequest chooses transactions. Client is for operators; agents always see
// only their own.
type ListRequest struct {
	States       []engine.TxState
	Client       string
	Search       string
	Since, Until time.Time // when they were created, without Until itself
	Before       string
	Sort         string
	Limit        int
	Offset       int
	Operations   bool // include the operations
	ForMe        bool // only those with a question that the person asking can answer, with their operations
}

func (r *ListRequest) filter(who Identity) store.ListFilter {
	f := store.ListFilter{States: r.States, Owner: r.Client, Search: r.Search, Before: r.Before, Sort: r.Sort,
		Limit: page(r.Limit), Offset: r.Offset}
	if !who.seesAll() {
		f.Owner = who.Name
	}
	if !r.Since.IsZero() {
		f.From = idAt(r.Since)
	}
	if end := idAt(r.Until); !r.Until.IsZero() && (f.Before == "" || end < f.Before) {
		f.Before = end
	}
	return f
}

// Count says how many transactions there are in each state, whatever States says.
func (s *Service) Count(who Identity, r ListRequest) (map[engine.TxState]int, error) {
	return s.store.Count(r.filter(who))
}

// forMe looks further until the page is full, so that questions for others do
// not hide those for this person.
// shortcut: someone with few questions loads every transaction that matches, store who is asked when thousands wait
func (s *Service) forMe(who Identity, r ListRequest) ([]*Transaction, error) {
	out := []*Transaction{}
	if !who.manages() && who.Role != Approver {
		return out, nil
	}
	skip := r.Offset
	r.Limit = page(r.Limit)
	r.ForMe, r.Operations, r.Offset = false, true, 0
	for {
		list, err := s.List(who, r)
		if err != nil {
			return nil, err
		}
		for _, tx := range list {
			if !tx.asks() {
				continue
			}
			if skip > 0 {
				skip--
			} else if out = append(out, tx); len(out) == r.Limit {
				return out, nil
			}
		}
		if len(list) < r.Limit {
			return out, nil
		}
		r.Offset += r.Limit
	}
}

func (s *Service) List(who Identity, r ListRequest) ([]*Transaction, error) {
	if r.ForMe {
		return s.forMe(who, r)
	}
	rows, err := s.store.List(r.filter(who))
	out := make([]*Transaction, 0, len(rows))
	for i := range rows {
		tx := &rows[i]
		if r.Operations && err == nil {
			tx, err = s.store.Load(tx.ID)
		}
		if err != nil {
			return nil, err
		}
		v := viewTx(who, tx)
		if !r.Operations {
			v.Decisions = nil // they depend on the operations, which were not loaded
		}
		out = append(out, v)
	}
	return out, err
}

// Events returns the history of one transaction, or of all the client may see
// when id is empty.
func (s *Service) Events(who Identity, id string, after int64, limit int) ([]store.Event, error) {
	f := store.EventFilter{TransactionID: id, After: after, Limit: page(limit)}
	if id != "" {
		if _, err := s.Get(who, id); err != nil {
			return nil, err
		}
	} else if !who.seesAll() {
		f.Owner = who.Name
	}
	events, err := s.store.Events(f)
	if events == nil {
		events = []store.Event{}
	}
	return events, err
}

// Intact reports whether a transaction's history still matches its hashes.
func (s *Service) Intact(id string) bool { return s.store.Verify(id) == nil }

// change applies a rule to a transaction the client may see.
func (s *Service) change(who Identity, id string, f func(*engine.Transaction) error) (*engine.Transaction, error) {
	tx, err := s.runner.Do(id, func(tx *engine.Transaction) error {
		if err := allowed(who, tx); err != nil {
			return err
		}
		return f(tx)
	})
	if err != nil {
		return nil, s.explain(who, err, tx)
	}
	return tx, nil
}

// RunResult is one operation and the state of its transaction.
type RunResult struct {
	TransactionID string         `json:"transaction_id"`
	State         engine.TxState `json:"state"`
	Operation     *Operation     `json:"operation"`
}

// Run adds an operation to an interactive transaction and waits for it to
// finish, up to MaxWait.
func (s *Service) Run(ctx context.Context, who Identity, id string, r OperationRequest) (*RunResult, error) {
	if !who.starts() {
		return nil, noWork()
	}
	if _, err := s.Get(who, id); err != nil {
		return nil, err
	}
	if !who.Runs(r.Operation) {
		return nil, notYours(r.Operation)
	}
	op, err := s.build(r, true)
	if err != nil {
		return nil, s.explain(who, err, nil)
	}
	tx, err := s.change(who, id, func(tx *engine.Transaction) error {
		// Checked here, under the runner's lock, so no operation is left behind
		// that would start on its own later.
		if !tx.State.Final() {
			if tx.HeldBy != "" {
				return stopped(tx.Owner, tx.HeldBy)
			}
			// An operator runs operations in the transactions of others too.
			if by := s.runner.StoppedBy(who.Name); by != "" {
				return stopped(who.Name, by)
			}
		}
		if len(tx.Operations) >= maxOperations && tx.Op(r.ID) == nil {
			return &engine.Error{Code: "too_many_operations", Message: fmt.Sprintf("a transaction can have up to %d operations", maxOperations)}
		}
		if r.ID == "" {
			for n := len(tx.Operations) + 1; ; n++ {
				if op.ID = fmt.Sprintf("op%d", n); tx.Op(op.ID) == nil {
					break
				}
			}
		}
		_, _, err := engine.AddOperation(tx, op, s.now())
		return err
	})
	if err != nil {
		return nil, err
	}
	limit := time.NewTimer(s.MaxWait)
	defer limit.Stop()
	for again := true; again && !restful(tx, op.ID); {
		if tx, again, err = s.await(ctx, id, op.ID, limit.C); err != nil {
			return nil, err
		}
	}
	return &RunResult{TransactionID: id, State: tx.State, Operation: viewOp(tx.Op(op.ID))}, nil
}

// await loads the transaction and, if there is more to come, waits for its next
// change. again is false when the time is up.
func (s *Service) await(ctx context.Context, id, opID string, limit <-chan time.Time) (tx *engine.Transaction, again bool, err error) {
	changed, done := s.runner.Changed(id)
	defer done()
	if tx, err = s.store.Load(id); err != nil || restful(tx, opID) {
		return tx, false, err
	}
	select {
	case <-changed:
		return tx, true, nil
	case <-limit:
	case <-ctx.Done():
	}
	return tx, false, nil
}

// restful reports whether waiting longer would not tell the caller more.
func restful(tx *engine.Transaction, opID string) bool {
	if tx.State.Final() || tx.State == engine.RequiresAttention || tx.State == engine.Waiting {
		return true
	}
	switch tx.Op(opID).State {
	case engine.OpPending, engine.OpRunning, engine.OpRetryWait, engine.OpUnknown:
		return false
	}
	return true
}

// control is for decisions about a whole transaction. Agents make them about
// their own.
func (s *Service) control(who Identity, id string, f func(*engine.Transaction) error) (*Transaction, error) {
	tx, err := s.change(who, id, func(tx *engine.Transaction) error {
		if who.Role != Agent && !who.mayAll(tx) {
			return &engine.Error{Code: "forbidden", Message: "your role does not let you decide about all operations of this transaction"}
		}
		return f(tx)
	})
	if err != nil {
		return nil, err
	}
	return viewTx(who, tx), nil
}

func (s *Service) Commit(who Identity, id string, acceptFailed []string) (*Transaction, error) {
	return s.control(who, id, func(tx *engine.Transaction) error { return engine.Commit(tx, acceptFailed, who.Name, s.now()) })
}

func (s *Service) Cancel(who Identity, id string) (*Transaction, error) {
	return s.control(who, id, func(tx *engine.Transaction) error { return engine.Cancel(tx, who.Name, s.now()) })
}

func (s *Service) Compensate(who Identity, id string) (*Transaction, error) {
	return s.control(who, id, func(tx *engine.Transaction) error { return engine.Compensate(tx, who.Name, s.now()) })
}

func noDecision() *Error { return refuse("forbidden", "agents cannot decide this; it needs a person") }

// decide is for what only a person may do about one operation.
func (s *Service) decide(who Identity, id, opID string, f func(*engine.Transaction) error) (*Transaction, error) {
	if who.Role == Agent {
		return nil, noDecision()
	}
	tx, err := s.change(who, id, func(tx *engine.Transaction) error {
		if op := tx.Op(opID); op == nil && !who.mayAll(tx) || op != nil && !who.may(op.Name) {
			return &engine.Error{Code: "forbidden", Message: "your role does not let you decide about this operation", OperationID: opID}
		}
		return f(tx)
	})
	if err != nil {
		return nil, err
	}
	return viewTx(who, tx), nil
}

func (s *Service) Pause(who Identity, id string) (*Transaction, error) {
	if who.Role == Agent {
		return nil, noDecision()
	}
	return s.control(who, id, func(tx *engine.Transaction) error { return engine.Pause(tx, who.Name, s.now()) })
}

func (s *Service) Resume(who Identity, id string) (*Transaction, error) {
	if who.Role == Agent {
		return nil, noDecision()
	}
	return s.control(who, id, func(tx *engine.Transaction) error { return engine.Resume(tx, who.Name, s.now()) })
}

func (s *Service) Approve(who Identity, id, opID string) (*Transaction, error) {
	return s.decide(who, id, opID, func(tx *engine.Transaction) error { return engine.Approve(tx, opID, who.Name, s.now()) })
}

func (s *Service) Reject(who Identity, id, opID, reason string) (*Transaction, error) {
	return s.decide(who, id, opID, func(tx *engine.Transaction) error { return engine.Reject(tx, opID, reason, who.Name, s.now()) })
}

func (s *Service) Retry(who Identity, id, opID string) (*Transaction, error) {
	return s.decide(who, id, opID, func(tx *engine.Transaction) error { return engine.RetryOperation(tx, opID, who.Name, s.now()) })
}

func (s *Service) Resolve(who Identity, id, opID, outcome string, output json.RawMessage) (*Transaction, error) {
	return s.decide(who, id, opID, func(tx *engine.Transaction) error {
		return engine.Resolve(tx, opID, outcome, output, who.Name, s.now())
	})
}
