package runner

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/alpkeskin/makegood/internal/catalog"
	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/executor"
	"github.com/alpkeskin/makegood/internal/store"
	"github.com/alpkeskin/makegood/internal/testpg"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// memStore keeps JSON, like the real one, and can be told to fail.
type memStore struct {
	mu     sync.Mutex
	rows   map[string][]byte
	ver    map[string]int64
	due    map[string]time.Time
	final  map[string]bool
	unique map[string]string
	stops  map[string]store.Stop
	usage  map[string]engine.Reservation // by transaction and operation
	fail   func() (before, after error)
	noList error // what Active fails with
}

func newMem() *memStore {
	return &memStore{rows: map[string][]byte{}, ver: map[string]int64{}, due: map[string]time.Time{}, final: map[string]bool{}, unique: map[string]string{}, stops: map[string]store.Stop{}, usage: map[string]engine.Reservation{}}
}

// failure is what the next write fails with, before or after it happens.
func (m *memStore) failure() (before, after error) {
	if m.fail == nil {
		return nil, nil
	}
	return m.fail()
}

func (m *memStore) Create(tx *engine.Transaction, e []engine.Event, due time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.put(tx, due)
}

func (m *memStore) Save(tx *engine.Transaction, e []engine.Event, due time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ver[tx.ID] != tx.Version {
		return store.ErrStale
	}
	return m.put(tx, due)
}

func (m *memStore) put(tx *engine.Transaction, due time.Time) error {
	before, after := m.failure()
	if before != nil {
		return before
	}
	for i := range tx.Operations {
		op := &tx.Operations[i]
		k, me := op.Name+"\x00"+op.UniqueValue, tx.ID+"."+op.ID
		if held := m.unique[k]; op.HoldsUnique() && held != "" && held != me {
			return &store.UniqueTaken{OperationID: op.ID, Name: op.Name}
		}
	}
	usage := maps.Clone(m.usage)
	for i := range tx.Operations {
		if tx.Operations[i].FreesLimit() {
			delete(usage, tx.ID+"."+tx.Operations[i].ID)
		}
	}
	for _, r := range tx.Reservations {
		me := tx.ID + "." + r.OperationID
		var used []engine.Usage
		for k, u := range usage {
			if k != me && u.Client == r.Client && u.Day == r.Day {
				used = append(used, u.Usage)
			}
		}
		if err := r.Fits(engine.AddUp(r.Limits, used)); err != nil {
			return err
		}
		if !r.AskOnly {
			usage[me] = r
		}
	}
	for i := range tx.Operations {
		op := &tx.Operations[i]
		k, me := op.Name+"\x00"+op.UniqueValue, tx.ID+"."+op.ID
		if op.HoldsUnique() {
			m.unique[k] = me
		} else if m.unique[k] == me {
			delete(m.unique, k)
		}
	}
	b, err := json.Marshal(tx)
	if err != nil {
		return err
	}
	m.rows[tx.ID], m.due[tx.ID], m.final[tx.ID] = b, due, tx.State.Final()
	m.usage = usage
	m.ver[tx.ID]++
	if after == nil {
		tx.Version, tx.Reservations = m.ver[tx.ID], nil
	}
	return after
}

func (m *memStore) Load(id string) (*engine.Transaction, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.rows[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	tx := &engine.Transaction{}
	err := json.Unmarshal(b, tx)
	tx.Version = m.ver[id]
	return tx, err
}

func (m *memStore) Active() (ids []string, _ error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id := range m.rows {
		if !m.final[id] {
			ids = append(ids, id)
		}
	}
	return ids, m.noList
}

func (m *memStore) Due(now time.Time) (ids []string, next time.Time, _ error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, at := range m.due {
		switch {
		case at.IsZero():
		case !at.After(now):
			ids = append(ids, id)
		case next.IsZero() || at.Before(next):
			next = at
		}
	}
	return ids, next, nil
}

func (m *memStore) Stops() (out []store.Stop, _ error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, st := range m.stops {
		out = append(out, st)
	}
	return out, nil
}

func (m *memStore) SetStop(st store.Stop) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	before, after := m.failure()
	if before != nil {
		return before
	}
	if _, ok := m.stops[st.Client]; !ok {
		m.stops[st.Client] = st
		return errors.Join(m.makeDue(st.Client, st.At), after)
	}
	return after
}

func (m *memStore) LiftStop(client, by string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	before, after := m.failure()
	if before != nil {
		return before
	}
	if _, ok := m.stops[client]; !ok {
		return store.ErrNotStopped
	}
	delete(m.stops, client)
	return errors.Join(m.makeDue(client, now), after)
}

func (m *memStore) makeDue(client string, now time.Time) error {
	for id, b := range m.rows {
		var tx engine.Transaction
		if err := json.Unmarshal(b, &tx); err != nil {
			return err
		}
		if !m.final[id] && (tx.Owner == client || client == store.Everyone && tx.Owner != store.SweepOwner) {
			m.due[id] = now
		}
	}
	return nil
}

func simCatalog(t testing.TB) *catalog.Catalog {
	t.Helper()
	c, err := catalog.Load("testdata/sim.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func ref(s string) json.RawMessage { return json.RawMessage(`{"ref":"` + s + `"}`) }

func build(t testing.TB, c *catalog.Catalog, id, name string, input json.RawMessage, deps ...string) engine.Operation {
	t.Helper()
	op, err := c.Operation(id, name, input)
	if err != nil {
		t.Fatal(err)
	}
	op.DependsOn = deps
	return op
}

func submitted(t testing.TB, id string, ops ...engine.Operation) *engine.Transaction {
	t.Helper()
	tx, err := engine.New(id, engine.Options{}, ops, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	return tx
}

func ok(context.Context, catalog.Call) engine.Result {
	return engine.Result{Outcome: engine.Applied, Output: json.RawMessage(`{"id":"1"}`)}
}

func start(t *testing.T, s Store, e executor.Executor) (*Runner, func()) {
	t.Helper()
	r, err := New(s, e, time.Now, quiet)
	if err != nil {
		t.Fatal(err)
	}
	return r, running(t, r)
}

func running(t *testing.T, r *Runner) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	return func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

func state(t *testing.T, s Store, id string) engine.TxState {
	t.Helper()
	tx, err := s.Load(id)
	if err != nil {
		t.Fatal(err)
	}
	return tx.State
}

func TestRunsToCompletionOnSQLite(t *testing.T) {
	c := simCatalog(t)
	s, err := store.Open(testpg.Database(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r, stop := start(t, s, executor.Func(ok))
	defer stop()
	changed, _ := r.Changed("t1")
	if err := r.Create(submitted(t, "t1", build(t, c, "a", "do.plain", ref("1")), build(t, c, "b", "do.plain", ref("2"), "a"))); err != nil {
		t.Fatal(err)
	}
	for deadline := time.After(10 * time.Second); state(t, s, "t1") != engine.Completed; changed, _ = r.Changed("t1") {
		if state(t, s, "t1") == engine.Completed {
			break
		}
		select {
		case <-changed:
		case <-deadline:
			t.Fatalf("still %s", state(t, s, "t1"))
		}
	}
	if err := s.Verify("t1"); err != nil {
		t.Fatal(err)
	}
}

func TestWaitsAndRetriesOnTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, s := simCatalog(t), newMem()
		var calls []time.Time
		r, stop := start(t, s, executor.Func(func(ctx context.Context, call catalog.Call) engine.Result {
			calls = append(calls, time.Now())
			if len(calls) < 3 {
				return engine.Result{Outcome: engine.NotApplied}
			}
			return ok(ctx, call)
		}))
		defer stop()
		began := time.Now()
		if err := r.Create(submitted(t, "t1", build(t, c, "a", "do.plain", ref("1")))); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if state(t, s, "t1") != engine.Completed || len(calls) != 3 || calls[1].Sub(began) != time.Second || calls[2].Sub(calls[1]) != 2*time.Second {
			t.Fatalf("%s after %v", state(t, s, "t1"), calls)
		}
	})
}

func TestNoCallWhenTheAttemptCannotBeSaved(t *testing.T) {
	c, s := simCatalog(t), newMem()
	full := errors.New("disk full")
	s.fail = func() (error, error) { return full, nil }
	var calls atomic.Int32
	r, stop := start(t, s, executor.Func(func(ctx context.Context, call catalog.Call) engine.Result { calls.Add(1); return ok(ctx, call) }))
	if err := r.Create(submitted(t, "t1", build(t, c, "a", "do.plain", ref("1")))); !errors.Is(err, full) {
		t.Fatalf("got %v", err)
	}
	stop()
	if calls.Load() != 0 {
		t.Fatal("a call was made without a saved attempt")
	}
}

func TestResultIsKeptUntilItCanBeSaved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, s := simCatalog(t), newMem()
		var calls atomic.Int32
		r, stop := start(t, s, executor.Func(func(ctx context.Context, call catalog.Call) engine.Result {
			calls.Add(1)
			s.mu.Lock()
			left := 5
			s.fail = func() (error, error) {
				if left--; left >= 0 {
					return errors.New("disk full"), nil
				}
				return nil, nil
			}
			s.mu.Unlock()
			return ok(ctx, call)
		}))
		defer stop()
		if err := r.Create(submitted(t, "t1", build(t, c, "a", "do.plain", ref("1")))); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if state(t, s, "t1") != engine.Completed || calls.Load() != 1 {
			t.Fatalf("%s after %d calls", state(t, s, "t1"), calls.Load())
		}
	})
}

// makegood was down for longer than the service remembers the key.
func TestKeyThatExpiredWhileDownIsNotUsed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, s := simCatalog(t), newMem()
		var calls atomic.Int32
		hang := make(chan struct{})
		dead, err := New(s, executor.Func(func(context.Context, catalog.Call) engine.Result { calls.Add(1); <-hang; return engine.Result{} }), time.Now, quiet)
		if err != nil {
			t.Fatal(err)
		}
		if err := dead.Create(submitted(t, "t1", build(t, c, "a", "do.key", ref("1")))); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		s2 := newMem() // what the disk held when the process died
		s2.rows["t1"], s2.ver["t1"] = s.rows["t1"], s.ver["t1"]
		close(hang)
		time.Sleep(25 * time.Hour)

		_, stop := start(t, s2, executor.Func(func(ctx context.Context, call catalog.Call) engine.Result { calls.Add(1); return ok(ctx, call) }))
		defer stop()
		time.Sleep(time.Hour)
		synctest.Wait()
		if state(t, s2, "t1") != engine.RequiresAttention || calls.Load() != 1 {
			t.Fatalf("%s after %d calls", state(t, s2, "t1"), calls.Load())
		}
	})
}

func TestShutdownWaitsForCallsAndStartsNone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, s := simCatalog(t), newMem()
		var calls atomic.Int32
		slow := executor.Func(func(ctx context.Context, call catalog.Call) engine.Result {
			calls.Add(1)
			select {
			case <-ctx.Done():
				return engine.Result{Outcome: engine.Unknown}
			case <-time.After(5 * time.Second):
				return ok(ctx, call)
			}
		})
		r, stop := start(t, s, slow)
		if err := r.Create(submitted(t, "t1", build(t, c, "a", "do.plain", ref("1")), build(t, c, "b", "do.plain", ref("2"), "a"))); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		stop()
		tx, _ := s.Load("t1")
		if tx.Op("a").State != engine.OpSucceeded || tx.Op("b").State != engine.OpPending || calls.Load() != 1 {
			t.Fatalf("a %s, b %s, %d calls", tx.Op("a").State, tx.Op("b").State, calls.Load())
		}
		_, stop = start(t, s, slow)
		defer stop()
		time.Sleep(time.Minute)
		synctest.Wait()
		if state(t, s, "t1") != engine.Completed || calls.Load() != 2 {
			t.Fatalf("after restart %s, %d calls", state(t, s, "t1"), calls.Load())
		}
	})
}

// The value only becomes known when the second operation starts, and by then
// another transaction holds it. The first operation's result must survive.
func TestUniqueValueTakenMidway(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, s := simCatalog(t), newMem()
		s.unique["do.unique\x001"] = "other.op"
		r, stop := start(t, s, executor.Func(ok))
		defer stop()
		b := build(t, c, "b", "do.unique", json.RawMessage(`{"ref":"${operations.a.output.id}"}`), "a")
		if err := r.Create(submitted(t, "t1", build(t, c, "a", "do.plain", ref("1")), b)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		tx, _ := s.Load("t1")
		if tx.State != engine.Compensated || tx.Op("b").State != engine.OpFailed || len(tx.Op("b").Forward.Attempts) != 0 {
			t.Fatalf("%s, b %+v", tx.State, tx.Op("b"))
		}
	})
}

// A service may answer a known key with its stored first reply. After a definite
// failure a person's retry must be a new request, with a key lifetime of its own.
func TestManualRetryUsesANewKey(t *testing.T) {
	for _, undo := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			c, s := simCatalog(t), newMem()
			var keys []string
			var outcomes []engine.Outcome
			r, stop := start(t, s, executor.Func(func(ctx context.Context, call catalog.Call) engine.Result {
				if undo && call.Def.Name == "do.key.key" {
					return ok(ctx, call)
				}
				keys = append(keys, call.Key)
				if n := len(keys) - 1; n < len(outcomes) {
					return engine.Result{Outcome: outcomes[n]}
				}
				return ok(ctx, call)
			}))
			defer stop()
			outcomes = []engine.Outcome{engine.Rejected, engine.Unknown}
			tx, err := engine.New("t1", engine.Options{OnFailure: engine.PauseOnFailure, IdleTimeout: time.Hour}, nil, time.Now().UTC())
			if !undo {
				tx, err = engine.New("t1", engine.Options{OnFailure: engine.PauseOnFailure}, []engine.Operation{build(t, c, "a", "do.key.key", ref("1"))}, time.Now().UTC())
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := r.Create(tx); err != nil {
				t.Fatal(err)
			}
			do := func(change func(*engine.Transaction) error) {
				t.Helper()
				if _, err := r.Do("t1", change); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
			}
			want := engine.Completed
			if undo {
				want = engine.Compensated
				do(func(tx *engine.Transaction) error {
					op := build(t, c, "a", "do.key.key", ref("1"))
					if err := catalog.Prepare(tx, &op); err != nil {
						return err
					}
					op.Prepared = true
					_, _, err := engine.AddOperation(tx, op, time.Now().UTC())
					return err
				})
				do(func(tx *engine.Transaction) error { return engine.Cancel(tx, "op", time.Now().UTC()) })
			}
			time.Sleep(30 * time.Hour) // longer than the first key lives
			do(func(tx *engine.Transaction) error { return engine.RetryOperation(tx, "a", "op", time.Now().UTC()) })
			time.Sleep(time.Minute)
			synctest.Wait()
			if got := state(t, s, "t1"); got != want || len(keys) != 3 || keys[0] == keys[1] || keys[1] != keys[2] {
				t.Fatalf("undo=%v: %s with keys %q", undo, got, keys)
			}
		})
	}
}

func TestWaitersAreForgotten(t *testing.T) {
	c, s := simCatalog(t), newMem()
	r, err := New(s, executor.Func(ok), time.Now, quiet)
	if err != nil {
		t.Fatal(err)
	}
	_, done1 := r.Changed("t1")
	ch, done2 := r.Changed("t1")
	done1()
	if err := r.Create(submitted(t, "t1", build(t, c, "a", "do.plain", ref("1")))); err != nil {
		t.Fatal(err)
	}
	<-ch // the second waiter still hears about it
	_, done3 := r.Changed("t1")
	done2() // must not disturb the newer waiter
	r.calls.Wait()
	_, done4 := r.Changed("t1")
	done3()
	done4()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.waiting) != 0 {
		t.Fatalf("%d left", len(r.waiting))
	}
}

func owned(t testing.TB, id, owner string, ops ...engine.Operation) *engine.Transaction {
	t.Helper()
	tx := submitted(t, id, ops...)
	tx.Owner = owner
	return tx
}

func stopOf(client, by string) store.Stop {
	return store.Stop{Client: client, By: by, At: time.Now().UTC()}
}

func (m *memStore) failWith(before, after error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.fail = func() (error, error) { return before, after }
}

func wantHeldBy(t *testing.T, s Store, id, by string) {
	t.Helper()
	synctest.Wait()
	tx, err := s.Load(id)
	if err != nil {
		t.Fatal(err)
	}
	if tx.State != engine.Waiting || tx.HeldBy != by {
		t.Fatalf("%s is %s, held by %q, want %q", id, tx.State, tx.HeldBy, by)
	}
}

func wantCompleted(t *testing.T, s Store, id string) {
	t.Helper()
	synctest.Wait()
	if got := state(t, s, id); got != engine.Completed {
		t.Fatalf("%s is %s", id, got)
	}
}

// slowly answers after five seconds and counts the calls.
func slowly(calls *atomic.Int32) executor.Executor {
	return executor.Func(func(ctx context.Context, call catalog.Call) engine.Result {
		calls.Add(1)
		time.Sleep(5 * time.Second)
		return ok(ctx, call)
	})
}

func TestStopHoldsAndStartContinues(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, s := simCatalog(t), newMem()
		var calls atomic.Int32
		r, stop := start(t, s, slowly(&calls))
		defer stop()
		if err := r.Create(owned(t, "t1", "a", build(t, c, "a", "do.plain", ref("1")), build(t, c, "b", "do.plain", ref("2"), "a"))); err != nil {
			t.Fatal(err)
		}
		if err := r.Create(owned(t, "t2", "b", build(t, c, "a", "do.plain", ref("3")))); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if n, err := r.Stop(stopOf("a", "ann")); n != 1 || err != nil {
			t.Fatalf("%d in progress, %v", n, err)
		}
		// A second stop changes nothing.
		if n, err := r.Stop(stopOf("a", "bob")); n != 1 || err != nil {
			t.Fatalf("%d in progress, %v", n, err)
		}
		time.Sleep(10 * time.Hour)
		wantHeldBy(t, s, "t1", "ann")
		tx, _ := s.Load("t1")
		if tx.Op("a").State != engine.OpSucceeded || calls.Load() != 2 {
			t.Fatalf("a %s, %d calls", tx.Op("a").State, calls.Load())
		}
		if got := r.Stops(); len(got) != 1 || got[0].By != "ann" || s.stops["a"].By != "ann" {
			t.Fatalf("stops %v, saved %v", got, s.stops)
		}
		if err := r.Start("a", "bob"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(6 * time.Second) // not only when Run looks again after a minute
		wantCompleted(t, s, "t1")
		if err := r.Start("a", "bob"); !errors.Is(err, store.ErrNotStopped) || len(r.Stops()) != 0 {
			t.Fatalf("%v, stops %v", err, r.Stops())
		}
	})
}

func TestNewWorkOfAStoppedClientWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, s := simCatalog(t), newMem()
		r, stop := start(t, s, executor.Func(ok))
		defer stop()
		if _, err := r.Stop(stopOf("a", "ann")); err != nil {
			t.Fatal(err)
		}
		if err := r.Create(owned(t, "t1", "a", build(t, c, "a", "do.plain", ref("1")))); err != nil {
			t.Fatal(err)
		}
		wantHeldBy(t, s, "t1", "ann")
		// A change can see the stop.
		if _, err := r.Do("t1", func(tx *engine.Transaction) error {
			if tx.HeldBy != "ann" {
				t.Errorf("held by %q", tx.HeldBy)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestStopSurvivesARestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, s := simCatalog(t), newMem()
		var calls atomic.Int32
		r, stop := start(t, s, slowly(&calls))
		if err := r.Create(owned(t, "t1", "a", build(t, c, "a", "do.plain", ref("1")), build(t, c, "b", "do.plain", ref("2"), "a"))); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Stop(stopOf("a", "ann")); err != nil {
			t.Fatal(err)
		}
		stop()
		r, stop = start(t, s, slowly(&calls))
		defer stop()
		time.Sleep(10 * time.Hour)
		wantHeldBy(t, s, "t1", "ann")
		if calls.Load() != 1 {
			t.Fatalf("%d calls", calls.Load())
		}
		if err := r.Start("a", "bob"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(6 * time.Second)
		wantCompleted(t, s, "t1")
	})
}

func TestStopThatCannotBeSaved(t *testing.T) {
	for _, restart := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			c, s := simCatalog(t), newMem()
			var calls atomic.Int32
			r, stop := start(t, s, slowly(&calls))
			defer func() { stop() }()
			if err := r.Create(owned(t, "t1", "a", build(t, c, "a", "do.plain", ref("1")), build(t, c, "b", "do.plain", ref("2"), "a"))); err != nil {
				t.Fatal(err)
			}
			full := errors.New("disk full")
			s.failWith(full, nil)
			if n, err := r.Stop(stopOf("a", "ann")); n != 1 || !errors.Is(err, ErrStopNotSaved) || !errors.Is(err, full) {
				t.Fatalf("%d in progress, %v", n, err)
			}
			s.failWith(nil, nil)
			time.Sleep(10 * time.Hour)
			wantHeldBy(t, s, "t1", "ann")
			if calls.Load() != 1 {
				t.Fatalf("%d calls", calls.Load())
			}
			if restart { // nobody can know about the stop any more
				stop()
				_, stop = start(t, s, slowly(&calls))
			} else if err := r.Start("a", "bob"); err != nil {
				t.Fatal(err)
			}
			time.Sleep(6 * time.Second)
			wantCompleted(t, s, "t1")
		})
	}
}

// Nobody may read "0 calls in progress" when the calls could not be counted.
func TestStopSaysWhenCallsCannotBeCounted(t *testing.T) {
	for _, saved := range []bool{true, false} {
		s := newMem()
		r, err := New(s, executor.Func(ok), time.Now, quiet)
		if err != nil {
			t.Fatal(err)
		}
		full, gone := errors.New("disk full"), errors.New("connection lost")
		if s.noList = gone; !saved {
			s.failWith(full, nil)
		}
		_, err = r.Stop(stopOf("a", "ann"))
		if !errors.Is(err, ErrNotCounted) || !errors.Is(err, gone) || errors.Is(err, ErrStopNotSaved) == saved || errors.Is(err, full) == saved {
			t.Errorf("saved=%v: %v", saved, err)
		}
		if len(r.Stops()) != 1 {
			t.Errorf("saved=%v: not stopped", saved)
		}
	}
}

func TestStopNeedsAName(t *testing.T) {
	s := newMem()
	r, err := New(s, executor.Func(ok), time.Now, quiet)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Stop(stopOf("a", "")); err == nil || len(r.Stops()) != 0 || len(s.stops) != 0 {
		t.Fatalf("%v, stops %v, saved %v", err, r.Stops(), s.stops)
	}
}

func TestStopAgainSavesIt(t *testing.T) {
	s := newMem()
	r, err := New(s, executor.Func(ok), time.Now, quiet)
	if err != nil {
		t.Fatal(err)
	}
	s.failWith(errors.New("disk full"), nil)
	if _, err := r.Stop(stopOf("a", "ann")); !errors.Is(err, ErrStopNotSaved) {
		t.Fatal(err)
	}
	s.failWith(nil, nil)
	if _, err := r.Stop(stopOf("a", "bob")); err != nil || s.stops["a"].By != "ann" {
		t.Fatalf("%v, saved %v", err, s.stops)
	}
}

func TestSweepIsNotStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, s := simCatalog(t), newMem()
		r, stop := start(t, s, executor.Func(ok))
		defer stop()
		if _, err := r.Stop(stopOf(store.Everyone, "ann")); err != nil {
			t.Fatal(err)
		}
		for _, owner := range []string{"a", store.SweepOwner} {
			if err := r.Create(owned(t, owner, owner, build(t, c, "a", "do.plain", ref(owner)))); err != nil {
				t.Fatal(err)
			}
		}
		wantCompleted(t, s, store.SweepOwner)
		time.Sleep(10 * time.Hour)
		wantHeldBy(t, s, "a", "ann")
	})
}

func TestEveryoneAndOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, s := simCatalog(t), newMem()
		r, stop := start(t, s, executor.Func(ok))
		defer stop()
		for _, st := range []store.Stop{stopOf(store.Everyone, "bob"), stopOf("a", "ann")} {
			if _, err := r.Stop(st); err != nil {
				t.Fatal(err)
			}
		}
		for _, owner := range []string{"a", "b"} {
			if err := r.Create(owned(t, owner, owner, build(t, c, "a", "do.plain", ref(owner)))); err != nil {
				t.Fatal(err)
			}
		}
		wantHeldBy(t, s, "a", "ann")
		wantHeldBy(t, s, "b", "bob")
		if err := r.Start(store.Everyone, "bob"); err != nil {
			t.Fatal(err)
		}
		wantCompleted(t, s, "b")
		wantHeldBy(t, s, "a", "ann")

		// The other way round: everyone's stop still holds a.
		if _, err := r.Stop(stopOf(store.Everyone, "bob")); err != nil {
			t.Fatal(err)
		}
		if err := r.Start("a", "ann"); err != nil {
			t.Fatal(err)
		}
		wantHeldBy(t, s, "a", "bob")
	})
}

func TestStopAndStartWhenTheAnswerIsLost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, s := simCatalog(t), newMem()
		r, stop := start(t, s, executor.Func(ok))
		defer stop()
		gone := errors.New("connection lost")
		s.failWith(nil, gone)
		if _, err := r.Stop(stopOf("a", "ann")); !errors.Is(err, ErrStopNotSaved) || len(s.stops) != 1 {
			t.Fatalf("%v, saved %v", err, s.stops)
		}
		s.failWith(nil, nil)
		if err := r.Create(owned(t, "t1", "a", build(t, c, "a", "do.plain", ref("1")))); err != nil {
			t.Fatal(err)
		}
		wantHeldBy(t, s, "t1", "ann")
		// Whether or not the lift was saved, the client stays stopped here until it works.
		for _, fail := range [][2]error{{gone, nil}, {nil, gone}} {
			s.failWith(fail[0], fail[1])
			if err := r.Start("a", "bob"); !errors.Is(err, gone) || len(r.Stops()) != 1 {
				t.Fatalf("%v, stops %v", err, r.Stops())
			}
			s.failWith(nil, nil)
			time.Sleep(time.Hour)
			wantHeldBy(t, s, "t1", "ann")
		}
		if err := r.Start("a", "bob"); err != nil || len(s.stops) != 0 {
			t.Fatalf("%v, saved %v", err, s.stops)
		}
		time.Sleep(6 * time.Second)
		wantCompleted(t, s, "t1")
	})
}

// limited starts a runner whose client a may run what matches the pattern so
// many times a day. It counts the calls by operation.
func limited(t *testing.T, s Store, pattern string, runs int, reply func() engine.Result) (r *Runner, calls map[string]int, stop func()) {
	t.Helper()
	calls = map[string]int{}
	var mu sync.Mutex
	r, err := New(s, executor.Func(func(_ context.Context, call catalog.Call) engine.Result {
		mu.Lock()
		defer mu.Unlock()
		calls[call.Def.Name]++
		return reply()
	}), time.Now, quiet)
	if err != nil {
		t.Fatal(err)
	}
	r.Limits = map[string][]engine.Limit{"a": {{Operations: []string{pattern}, Runs: runs}}}
	return r, calls, running(t, r)
}

func yes() engine.Result { return ok(context.Background(), catalog.Call{}) }

// fill takes one run of client a on the day.
func (m *memStore) fill(name string, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.usage["other."+name] = engine.Reservation{Client: "a", Day: now.UTC().Format(time.DateOnly), Usage: engine.Usage{Operation: name}}
}

func load(t *testing.T, s Store, id string) *engine.Transaction {
	t.Helper()
	synctest.Wait()
	tx, err := s.Load(id)
	if err != nil {
		t.Fatal(err)
	}
	return tx
}

func create(t *testing.T, r *Runner, tx *engine.Transaction) {
	t.Helper()
	if err := r.Create(tx); err != nil {
		t.Fatal(err)
	}
}

func wantOver(t *testing.T, err error, opID string) {
	t.Helper()
	var over *engine.LimitReached
	if !errors.As(err, &over) || over.OperationID != opID {
		t.Fatalf("got %v, want a limit reached by %s", err, opID)
	}
}

const oneRun = "the daily limit of 1 runs is reached; it starts again at 00:00 UTC"

// needsApproval makes one or two people decide: the ref is not a number.
func needsApproval(t *testing.T, people int, id, name string, deps ...string) engine.Operation {
	t.Helper()
	c := simCatalog(t)
	def, _ := c.Get(name)
	def.ApprovalAbove = map[string]float64{"input.ref": 0}
	if people == 2 {
		def.SecondAbove = def.ApprovalAbove
	}
	return build(t, c, id, name, ref(id), deps...)
}

func TestLimitFailsALaterOperation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, s := simCatalog(t), newMem()
		r, calls, stop := limited(t, s, "do.*", 1, yes)
		defer stop()
		create(t, r, owned(t, "t1", "a", build(t, c, "a", "do.plain", ref("1")), build(t, c, "b", "do.safe", ref("2"), "a")))
		time.Sleep(time.Minute)
		tx := load(t, s, "t1")
		if tx.State != engine.Compensated || tx.Op("a").State != engine.OpCompensated || tx.Op("b").State != engine.OpFailed || tx.Op("b").Error != oneRun {
			t.Fatalf("%s, b %+v", tx.State, tx.Op("b"))
		}
		if !maps.Equal(calls, map[string]int{"do.plain": 1, "undo.plain": 1}) || len(s.usage) != 1 {
			t.Fatalf("calls %v, usage %v", calls, s.usage)
		}
	})
}

// Several can be refused one after the other.
func TestLimitRefusesOneAfterAnother(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, s := simCatalog(t), newMem()
		r, calls, stop := limited(t, s, "do.*", 1, yes)
		defer stop()
		create(t, r, owned(t, "t1", "a"))
		if _, err := r.Stop(stopOf("a", "ann")); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"a", "b", "c", "d"} {
			if _, err := r.Do("t1", func(tx *engine.Transaction) error {
				_, _, err := engine.AddOperation(tx, build(t, c, id, "do.plain", ref(id)), time.Now().UTC())
				return err
			}); err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		if len(s.usage) != 0 {
			t.Fatalf("held, but took %v", s.usage)
		}
		if err := r.Start("a", "ann"); err != nil {
			t.Fatal(err)
		}
		tx := load(t, s, "t1")
		for i, want := range []engine.OpState{engine.OpSucceeded, engine.OpFailed, engine.OpFailed, engine.OpFailed} {
			if got := tx.Operations[i].State; got != want {
				t.Errorf("%s is %s, want %s", tx.Operations[i].ID, got, want)
			}
		}
		if calls["do.plain"] != 1 || len(s.usage) != 1 {
			t.Errorf("calls %v, usage %v", calls, s.usage)
		}
	})
}

func TestLimitRefusesNewWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, s := simCatalog(t), newMem()
		r, calls, stop := limited(t, s, "do.*", 1, yes)
		defer stop()
		wantOver(t, r.Create(owned(t, "t1", "a", build(t, c, "a", "do.plain", ref("1")), build(t, c, "b", "do.plain", ref("2")))), "b")
		if _, err := s.Load("t1"); !errors.Is(err, store.ErrNotFound) || len(s.usage) != 0 {
			t.Fatalf("%v, usage %v", err, s.usage)
		}
		add := func(id string) error {
			_, err := r.Do("t2", func(tx *engine.Transaction) error {
				_, _, err := engine.AddOperation(tx, build(t, c, id, "do.plain", ref(id)), time.Now().UTC())
				return err
			})
			synctest.Wait()
			return err
		}
		create(t, r, owned(t, "t2", "a"))
		if err := add("a"); err != nil {
			t.Fatal(err)
		}
		wantOver(t, add("b"), "b")
		if tx := load(t, s, "t2"); len(tx.Operations) != 1 || calls["do.plain"] != 1 {
			t.Fatalf("%+v, calls %v", tx, calls)
		}
		// Others have their own limits, or none.
		create(t, r, owned(t, "t3", "b", build(t, c, "a", "do.plain", ref("3")), build(t, c, "b", "do.plain", ref("4"))))
		wantCompleted(t, s, "t3")
	})
}

func TestLimitAfterApproval(t *testing.T) {
	for _, people := range [][]string{{"ann"}, {"ann", "bob"}} {
		synctest.Test(t, func(t *testing.T) {
			s := newMem()
			r, calls, stop := limited(t, s, "do.*", 1, yes)
			defer stop()
			create(t, r, owned(t, "t1", "a", needsApproval(t, len(people), "a", "do.plain")))
			s.fill("do.key", time.Now())
			for _, by := range people {
				if a := load(t, s, "t1").Op("a"); a.State != engine.OpAwaitingApproval || len(s.usage) != 1 {
					t.Fatalf("before %s: a %s, usage %v", by, a.State, s.usage)
				}
				if _, err := r.Do("t1", func(tx *engine.Transaction) error { return engine.Approve(tx, "a", by, time.Now().UTC()) }); err != nil {
					t.Fatal(err)
				}
			}
			a := load(t, s, "t1").Op("a")
			if !a.Approved || !slices.Equal(a.ApprovedBy, people) || a.State != engine.OpFailed || a.Error != oneRun || len(calls) != 0 {
				t.Fatalf("%+v, calls %v", a, calls)
			}
		})
	}
}

func TestLimitBeforeApproval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, s := simCatalog(t), newMem()
		var log strings.Builder
		r, calls, stop := limited(t, s, "do.plain", 1, yes)
		defer stop()
		r.log = slog.New(slog.NewTextHandler(&log, nil))
		s.fill("do.plain", time.Now())
		create(t, r, owned(t, "t1", "a", build(t, c, "a", "read", ref("1")), needsApproval(t, 1, "b", "do.plain", "a")))
		b := load(t, s, "t1").Op("b")
		if b.State != engine.OpFailed || b.Error != oneRun || calls["do.plain"] != 0 || strings.Contains(log.String(), "approval_required") {
			t.Fatalf("%+v, calls %v\n%s", b, calls, log.String())
		}
	})
}

func TestLimitOnRetryByAPerson(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, s := simCatalog(t), newMem()
		r, calls, stop := limited(t, s, "do.*", 1, func() engine.Result { return engine.Result{Outcome: engine.Rejected, Error: "HTTP 400"} })
		defer stop()
		tx := owned(t, "t1", "a", build(t, c, "a", "do.plain", ref("1")))
		tx.OnFailure = engine.PauseOnFailure
		create(t, r, tx)
		before := load(t, s, "t1")
		if len(s.usage) != 0 {
			t.Fatalf("a failure is still counted: %v", s.usage)
		}
		s.fill("do.key", time.Now())
		_, err := r.Do("t1", func(tx *engine.Transaction) error { return engine.RetryOperation(tx, "a", "op", time.Now().UTC()) })
		wantOver(t, err, "a")
		if after := load(t, s, "t1"); !reflect.DeepEqual(after, before) || calls["do.plain"] != 1 {
			t.Fatalf("%+v, want %+v, calls %v", after, before, calls)
		}
	})
}

func TestRetryPastMidnight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, s := simCatalog(t), newMem()
		time.Sleep(time.Until(time.Now().UTC().Truncate(24 * time.Hour).Add(24*time.Hour - time.Second/2)))
		first := time.Now().UTC().Format(time.DateOnly)
		replies := []engine.Result{{Outcome: engine.NotApplied}, yes()}
		r, calls, stop := limited(t, s, "do.*", 1, func() engine.Result {
			res := replies[0]
			replies = replies[1:]
			return res
		})
		defer stop()
		create(t, r, owned(t, "t1", "a", build(t, c, "a", "do.plain", ref("1"))))
		time.Sleep(time.Minute)
		wantCompleted(t, s, "t1")
		if today := time.Now().UTC().Format(time.DateOnly); today == first || calls["do.plain"] != 2 || len(s.usage) != 1 || s.usage["t1.a"].Day != first {
			t.Fatalf("first %s, today %s, calls %v, usage %v", first, today, calls, s.usage)
		}
	})
}

func TestResultIsKeptWhenTheNextIsRefused(t *testing.T) {
	for name, next := range map[string]string{"full": `{"ref":"1"}`, "unreadable": `{"ref":"${operations.a.output.id}"}`} {
		synctest.Test(t, func(t *testing.T) {
			c, s := simCatalog(t), newMem()
			r, calls, stop := limited(t, s, "do.*", 1, yes)
			defer stop()
			if name == "unreadable" { // the ref is text, not a number
				r.Limits["a"] = []engine.Limit{{Operations: []string{"do.safe"}, Sum: map[string]float64{"input.ref": 5}}}
			}
			tx := owned(t, "t1", "a", build(t, c, "a", "do.final", ref("1")), build(t, c, "b", "do.safe", json.RawMessage(next), "a"))
			tx.OnFailure = engine.Keep
			create(t, r, tx)
			time.Sleep(time.Minute)
			tx = load(t, s, "t1")
			a, b := tx.Op("a"), tx.Op("b")
			if tx.State != engine.PartiallyFailed || a.State != engine.OpSucceeded || string(a.Output) != `{"id":"1"}` ||
				b.State != engine.OpFailed || !strings.Contains(b.Error, "daily limit") || !maps.Equal(calls, map[string]int{"do.final": 1}) {
				t.Fatalf("%s: %s, a %+v, b %+v, calls %v", name, tx.State, a, b, calls)
			}
		})
	}
}

// The write happened, but nobody knows. What it took counts once, and does not
// stop the operation itself.
func TestReservationWhenTheAnswerIsLost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, s := simCatalog(t), newMem()
		gone := errors.New("connection lost")
		s.failWith(nil, gone)
		r, calls, stop := limited(t, s, "do.*", 1, yes)
		if err := r.Create(owned(t, "t1", "a", build(t, c, "a", "do.key", ref("1")))); !errors.Is(err, gone) {
			t.Fatal(err)
		}
		stop()
		if len(calls) != 0 || len(s.usage) != 1 {
			t.Fatalf("calls %v, usage %v", calls, s.usage)
		}
		s.failWith(nil, nil)
		_, calls, stop = limited(t, s, "do.*", 1, yes)
		defer stop()
		time.Sleep(time.Minute)
		wantCompleted(t, s, "t1")
		if calls["do.key"] != 1 || len(s.usage) != 1 {
			t.Fatalf("calls %v, usage %v", calls, s.usage)
		}
	})
}
