// Package runner carries out what the engine decides: it saves, then calls,
// then saves the result.
package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/alpkeskin/makegood/internal/catalog"
	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/executor"
	"github.com/alpkeskin/makegood/internal/store"
)

// crashPoint marks the moments a crash matters most. It does nothing, except in
// builds for the crash tests.
var crashPoint = func() {}

type Store interface {
	Create(tx *engine.Transaction, events []engine.Event, due time.Time) error
	Save(tx *engine.Transaction, events []engine.Event, due time.Time) error
	Load(id string) (*engine.Transaction, error)
	Active() ([]string, error)
	Due(now time.Time) (ids []string, next time.Time, err error)
	Stops() ([]store.Stop, error)
	SetStop(st store.Stop) error
	LiftStop(client, by string, now time.Time) error
}

// ErrStopNotSaved means that the client is stopped, but only until this process
// ends.
var ErrStopNotSaved = errors.New("the stop could not be saved")

// ErrNotCounted means that the client is stopped, but the number of its calls
// in progress is not known.
var ErrNotCounted = errors.New("the client is stopped, but its calls in progress could not be counted")

type Runner struct {
	// Limits are the daily limits by client. Set them before Run.
	Limits map[string][]engine.Limit

	store Store
	exec  executor.Executor
	now   func() time.Time
	log   *slog.Logger

	mu       sync.Mutex // one change at a time; the database has one writer anyway
	stopping bool
	stops    map[string]store.Stop // by client
	waiting  map[string]*waiter

	calls  sync.WaitGroup
	spawn  func(func()) // runs a call in the background
	nudge  chan struct{}
	closed chan struct{} // closed when Run has been told to stop
}

type waiter struct {
	saved chan struct{}
	count int
}

// New takes over the store. Attempts that were running when the last process
// ended become unknown here, before any new work can begin.
func New(s Store, e executor.Executor, now func() time.Time, log *slog.Logger) (*Runner, error) {
	r := &Runner{store: s, exec: e, now: func() time.Time { return now().UTC().Round(0) }, log: log,
		stops: map[string]store.Stop{}, waiting: map[string]*waiter{}, nudge: make(chan struct{}, 1), closed: make(chan struct{})}
	r.spawn = func(f func()) { r.calls.Go(f) }
	stops, err := s.Stops()
	if err != nil {
		return nil, err
	}
	for _, st := range stops {
		r.stops[st.Client] = st
	}
	ids, err := s.Active()
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		tx, err := s.Load(id)
		if err != nil {
			return nil, err
		}
		// A stop that was never saved ended with the last process. Nothing else
		// would wake the transactions it held.
		if at := r.now(); engine.Recover(tx, at) || tx.HeldBy != r.heldBy(tx.Owner) {
			if err := r.save(tx, at, s.Save); err != nil {
				return nil, fmt.Errorf("recover transaction %s: %w", id, err)
			}
		}
	}
	return r, nil
}

// Run works on due transactions until ctx ends, then waits for calls in
// progress. Each of those is limited by its own timeout.
func (r *Runner) Run(ctx context.Context) error {
	for {
		wait := r.runDue()
		timer := time.NewTimer(wait)
		select {
		case <-r.nudge:
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			r.mu.Lock()
			r.stopping = true
			r.mu.Unlock()
			close(r.closed)
			r.calls.Wait()
			return nil
		}
		timer.Stop()
	}
}

// runDue advances everything that is due and returns how long to wait. The wait
// is capped so a change of the system clock is noticed.
func (r *Runner) runDue() time.Duration {
	ids, next, err := r.store.Due(r.now())
	if err != nil {
		r.log.Error("cannot read due transactions", "error", err)
		return time.Second
	}
	wait := time.Minute
	if !next.IsZero() {
		wait = min(wait, max(0, next.Sub(r.now())))
	}
	for _, id := range ids {
		if _, err := r.Do(id, nil); err != nil {
			r.log.Error("cannot advance transaction", "transaction_id", id, "error", err)
			wait = min(wait, time.Second)
		}
	}
	return wait
}

func (r *Runner) wake() {
	select {
	case r.nudge <- struct{}{}:
	default:
	}
}

// Stop holds the forward work of a client and returns how many of its calls are
// still in progress. The first stop of a client stays until it is lifted.
func (r *Runner) Stop(st store.Stop) (inProgress int, err error) {
	if st.By == "" { // no name means not held
		return 0, errors.New("a stop needs the name of who asked for it")
	}
	defer func() {
		if err != nil {
			r.log.Error("the stop did not fully work", "client", st.Client, "error", err)
		}
	}()
	if err = r.setStop(st); err != nil {
		err = fmt.Errorf("%w: %w", ErrStopNotSaved, err)
	}
	inProgress, countErr := r.inProgress(st.Client)
	if countErr != nil {
		countErr = fmt.Errorf("%w: %w", ErrNotCounted, countErr)
		if err == nil {
			return 0, countErr
		}
		err = fmt.Errorf("%w; %w", err, countErr)
	}
	return inProgress, err
}

func (r *Runner) setStop(st store.Stop) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	defer r.wake()
	if first, ok := r.stops[st.Client]; ok {
		st = first // it may not have been saved
	}
	r.stops[st.Client] = st
	crashPoint()
	err := r.store.SetStop(st)
	crashPoint()
	return err
}

// Start lets a client go on.
func (r *Runner) Start(client, by string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	defer r.wake()
	crashPoint()
	err := r.store.LiftStop(client, by, r.now())
	if st, ok := r.stops[client]; ok && errors.Is(err, store.ErrNotStopped) {
		// The stop was not saved. Saving it now lets the lift wake its transactions.
		if err = r.store.SetStop(st); err == nil {
			crashPoint()
			err = r.store.LiftStop(client, by, r.now())
		}
	}
	if err != nil {
		if !errors.Is(err, store.ErrNotStopped) {
			r.log.Error("cannot lift a stop", "client", client, "error", err)
		}
		return err
	}
	crashPoint()
	delete(r.stops, client)
	return nil
}

// Stops returns the stops in force, also those that could not be saved.
func (r *Runner) Stops() []store.Stop {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.SortedFunc(maps.Values(r.stops), func(a, b store.Stop) int { return strings.Compare(a.Client, b.Client) })
}

// heldBy says who stopped a client, or "". Its own stop counts before that of
// everyone. It must be called with mu held.
func (r *Runner) heldBy(owner string) string {
	if owner == store.SweepOwner {
		return ""
	}
	if st, ok := r.stops[owner]; ok {
		return st.By
	}
	return r.stops[store.Everyone].By
}

// StoppedBy is heldBy for any client. It is only for a change passed to Do, which
// runs with mu held.
func (r *Runner) StoppedBy(client string) string { return r.heldBy(client) }

// inProgress counts the calls of a client that are being made, without checks.
func (r *Runner) inProgress(client string) (n int, err error) {
	ids, err := r.store.Active()
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		tx, err := r.store.Load(id)
		if errors.Is(err, store.ErrNotFound) {
			continue // removed since
		}
		if err != nil {
			return 0, err
		}
		if tx.Owner != client && (client != store.Everyone || tx.Owner == store.SweepOwner) {
			continue
		}
		for i := range tx.Operations {
			for _, run := range []engine.Run{tx.Operations[i].Forward, tx.Operations[i].Undo} {
				for _, a := range run.Attempts {
					if !a.Check && a.EndedAt.IsZero() {
						n++
					}
				}
			}
		}
	}
	return n, nil
}

// Changed returns a channel that closes the next time the transaction is saved.
// Call done when no longer waiting.
func (r *Runner) Changed(id string) (saved <-chan struct{}, done func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	w := r.waiting[id]
	if w == nil {
		w = &waiter{saved: make(chan struct{})}
		r.waiting[id] = w
	}
	w.count++
	return w.saved, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if w.count--; w.count == 0 && r.waiting[id] == w {
			delete(r.waiting, id)
		}
	}
}

// Create saves a new transaction and starts it.
func (r *Runner) Create(tx *engine.Transaction) error { return r.CreateWith(tx, r.store.Create) }

// CreateWith is Create with another way to save the new transaction.
func (r *Runner) CreateWith(tx *engine.Transaction, create func(*engine.Transaction, []engine.Event, time.Time) error) (err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	defer r.guard(tx.ID, &err)
	engine.Hold(tx, r.heldBy(tx.Owner), r.now())
	return r.advance(tx, create)
}

// Do loads a transaction, applies a change, decides what follows and saves it
// all at once. change may be nil, and may run more than once.
func (r *Runner) Do(id string, change func(*engine.Transaction) error) (tx *engine.Transaction, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	defer r.guard(id, &err)
	refused := map[string]string{}
	for {
		tx, err := r.store.Load(id)
		if err != nil {
			return nil, err
		}
		engine.Hold(tx, r.heldBy(tx.Owner), r.now())
		if change != nil {
			if err := change(tx); err != nil {
				return tx, err
			}
		}
		for opID, reason := range refused {
			if err := engine.Refuse(tx, opID, reason, r.now()); err != nil {
				return nil, err
			}
		}
		err = r.advance(tx, r.store.Save)
		if opID := refusedOperation(err); opID != "" && refused[opID] == "" {
			before, loadErr := r.store.Load(id)
			if loadErr != nil {
				return nil, loadErr
			}
			if op := before.Op(opID); op != nil && failsAlone(op, err) {
				refused[opID] = err.Error()
				continue
			}
		}
		if err != nil {
			return nil, err
		}
		return tx, nil
	}
}

// refusedOperation names the operation that must not start, or "" when err is
// about something else.
func refusedOperation(err error) string {
	var taken *store.UniqueTaken
	var over *engine.LimitReached
	switch {
	case errors.As(err, &taken):
		return taken.OperationID
	case errors.As(err, &over):
		return over.OperationID
	}
	return ""
}

// failsAlone reports whether a refused operation, as it was before the change,
// had been accepted earlier. Then it fails, and the change we were asked to make
// is still saved. Otherwise the change itself asked for it, and is refused.
func failsAlone(op *engine.Operation, err error) bool {
	var over *engine.LimitReached
	if errors.As(err, &over) {
		return op.State == engine.OpPending || op.State == engine.OpAwaitingApproval
	}
	return op.State == engine.OpPending && !op.Prepared // the value became known only now
}

// guard turns a broken rule into an error for one transaction. Nothing has been
// saved at that point, so its last good state stands.
func (r *Runner) guard(id string, err *error) {
	if p := recover(); p != nil {
		r.log.Error("internal error", "transaction_id", id, "panic", p, "stack", string(debug.Stack()))
		*err = fmt.Errorf("internal error in transaction %s: %v", id, p)
	}
}

type saveFunc func(*engine.Transaction, []engine.Event, time.Time) error

// advance must be called with mu held. Calls start only after the save.
func (r *Runner) advance(tx *engine.Transaction, save saveFunc) error {
	if r.stopping {
		return r.save(tx, r.now(), save) // the next process decides what follows
	}
	now := r.now()
	plan := engine.Decide(tx, now, catalog.Prepare)
	if err := r.reserve(tx, plan, now); err != nil {
		return err
	}
	if err := r.save(tx, plan.WakeAt, save); err != nil {
		return err
	}
	for _, start := range plan.Start {
		call, err := catalog.CallFor(tx.ID, tx.Op(start.OperationID), start)
		id := tx.ID
		r.spawn(func() {
			res := engine.Result{Outcome: engine.Rejected}
			if err != nil {
				res.Error = "request not sent: " + err.Error()
			} else {
				crashPoint()
				res = r.exec.Do(context.Background(), call)
				crashPoint()
			}
			r.record(id, start, res)
		})
	}
	return nil
}

// reserve tells the save what to take from the daily limits of the client: only
// for first sends, so that nothing else can be refused.
func (r *Runner) reserve(tx *engine.Transaction, plan engine.Plan, now time.Time) error {
	tx.Reservations = nil
	limits := r.Limits[tx.Owner]
	if limits == nil {
		return nil
	}
	add := func(opID string, askOnly bool) error {
		res, err := engine.Reserve(limits, tx.Owner, tx.Op(opID), now)
		if res != nil {
			res.AskOnly = askOnly
			tx.Reservations = append(tx.Reservations, *res)
		}
		return err
	}
	for _, start := range plan.Start {
		if start.First {
			if err := add(start.OperationID, false); err != nil {
				return err
			}
		}
	}
	for _, opID := range plan.Asked {
		if err := add(opID, true); err != nil {
			return err
		}
	}
	return nil
}

func (r *Runner) save(tx *engine.Transaction, due time.Time, save saveFunc) error {
	events := tx.TakeEvents()
	crashPoint()
	if err := save(tx, events, due); err != nil {
		return err
	}
	crashPoint()
	for _, e := range events {
		attrs := []any{"transaction_id", tx.ID}
		if e.OperationID != "" {
			attrs = append(attrs, "operation_id", e.OperationID)
		}
		for k, v := range e.Data {
			attrs = append(attrs, k, v)
		}
		r.log.Info(e.Type, attrs...)
	}
	if w := r.waiting[tx.ID]; w != nil {
		close(w.saved)
		delete(r.waiting, tx.ID)
	}
	r.wake()
	return nil
}

// record keeps trying until the result is saved. If the process ends first, the
// attempt is still marked as running and the next process treats it as unknown.
func (r *Runner) record(id string, start engine.Start, res engine.Result) {
	for delay := 100 * time.Millisecond; ; delay = min(2*delay, 5*time.Second) {
		_, err := r.Do(id, func(tx *engine.Transaction) error {
			return engine.Record(tx, start.OperationID, start.AttemptID, res, r.now())
		})
		var refused *engine.Error
		if err == nil || errors.As(err, &refused) {
			return
		}
		r.log.Error("cannot save a result, trying again", "transaction_id", id, "operation_id", start.OperationID, "error", err)
		select {
		case <-time.After(delay):
		case <-r.closed:
			// One last try after shutdown began.
			if _, err := r.Do(id, func(tx *engine.Transaction) error {
				return engine.Record(tx, start.OperationID, start.AttemptID, res, r.now())
			}); err != nil {
				r.log.Error("a result was lost at shutdown; its outcome will be unknown", "transaction_id", id, "operation_id", start.OperationID, "error", err)
			}
			return
		}
	}
}
