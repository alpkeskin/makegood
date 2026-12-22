package runner

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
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
	fail   func() (before, after error)
}

func newMem() *memStore {
	return &memStore{rows: map[string][]byte{}, ver: map[string]int64{}, due: map[string]time.Time{}, final: map[string]bool{}, unique: map[string]string{}}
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
	var after error
	if m.fail != nil {
		var before error
		if before, after = m.fail(); before != nil {
			return before
		}
	}
	for i := range tx.Operations {
		op := &tx.Operations[i]
		k, me := op.Name+"\x00"+op.UniqueValue, tx.ID+"."+op.ID
		if held := m.unique[k]; op.HoldsUnique() && held != "" && held != me {
			return &store.UniqueTaken{OperationID: op.ID, Name: op.Name}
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
	m.ver[tx.ID]++
	if after == nil {
		tx.Version = m.ver[tx.ID]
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
	return ids, nil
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
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	return r, func() {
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
