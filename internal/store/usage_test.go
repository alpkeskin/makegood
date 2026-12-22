package store

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/alpkeskin/makegood/internal/engine"
)

const (
	day1 = "2026-01-01" // of t0
	day2 = "2026-01-02"
)

func runs(n int) []engine.Limit { return []engine.Limit{{Operations: []string{"svc.*"}, Runs: n}} }

// reserve decides, and fills in the reservations as the runner does.
func reserve(t *testing.T, tx *engine.Transaction, now time.Time, limits []engine.Limit) engine.Plan {
	t.Helper()
	plan := decide(tx, now)
	tx.Reservations = nil
	for _, start := range plan.Start {
		if start.First {
			r, err := engine.Reserve(limits, tx.Owner, tx.Op(start.OperationID), now)
			must(t, err)
			tx.Reservations = append(tx.Reservations, *r)
		}
	}
	return plan
}

func wantUsage(t *testing.T, s *Store, client, day string, want ...engine.Usage) {
	t.Helper()
	got, err := s.Usage(client, day)
	must(t, err)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s on %s: %+v, want %+v", client, day, got, want)
	}
}

func wantOver(t *testing.T, err error, opID string) {
	t.Helper()
	var over *engine.LimitReached
	if !errors.As(err, &over) || over.OperationID != opID {
		t.Fatalf("got %v, want a limit reached by %s", err, opID)
	}
}

// two operations that start together, with amounts.
func pair(t *testing.T, id string) *engine.Transaction {
	t.Helper()
	var ops []engine.Operation
	for _, op := range []string{"a", "b"} {
		ops = append(ops, engine.Operation{ID: op, Name: "svc." + op, Input: json.RawMessage(`{"n":1.5}`),
			Policy: engine.Policy{Effect: engine.Compensatable, HasCompensate: true, Retry: engine.Retry{MaxAttempts: 1}}})
	}
	tx, err := engine.New(id, engine.Options{Owner: "o1"}, ops, t0)
	must(t, err)
	return tx
}

func TestReservationIsHeldAndFreed(t *testing.T) {
	s, _ := open(t)
	limits := []engine.Limit{{Operations: []string{"svc.a"}, Sum: map[string]float64{"input.n": 10}}}
	row := engine.Usage{Operation: "svc.a", Amounts: map[string]string{"input.n": "1.5"}}
	record := func(tx *engine.Transaction, plan engine.Plan, res engine.Result) {
		t.Helper()
		must(t, engine.Record(tx, "a", plan.Start[0].AttemptID, res, t0))
	}
	begin := func(id string) (*engine.Transaction, engine.Plan) {
		t.Helper()
		tx, err := engine.New(id, engine.Options{Owner: "o1"}, []engine.Operation{pair(t, "x").Operations[0]}, t0)
		must(t, err)
		tx.OnFailure = engine.PauseOnFailure
		plan := reserve(t, tx, t0, limits)
		must(t, s.Create(tx, nil, time.Time{}))
		if tx.Reservations != nil {
			t.Fatal("reservations are left after the save")
		}
		return tx, plan
	}

	tx, plan := begin("t1")
	wantUsage(t, s, "o1", day1, row)
	wantUsage(t, s, "o1", day2)
	wantUsage(t, s, "o2", day1)
	record(tx, plan, engine.Result{Outcome: engine.Unknown})
	must(t, s.Save(tx, nil, time.Time{}))
	wantUsage(t, s, "o1", day1, row)
	decide(tx, t0) // stuck, since nothing can settle it
	must(t, engine.Resolve(tx, "a", engine.ResolvedApplied, nil, "op", t0))
	must(t, s.Save(tx, nil, time.Time{}))
	wantUsage(t, s, "o1", day1, row)
	must(t, engine.Compensate(tx, "op", t0))
	must(t, engine.Record(tx, "a", decide(tx, t0).Start[0].AttemptID, engine.Result{Outcome: engine.Applied}, t0))
	if tx.Op("a").State != engine.OpCompensated {
		t.Fatalf("a is %s", tx.Op("a").State)
	}
	must(t, s.Save(tx, nil, time.Time{}))
	wantUsage(t, s, "o1", day1, row)

	// A certain failure gives it back, and a retry counts on its own day.
	tx, plan = begin("t2")
	wantUsage(t, s, "o1", day1, row, row)
	record(tx, plan, engine.Result{Outcome: engine.Rejected})
	decide(tx, t0)
	must(t, s.Save(tx, nil, time.Time{}))
	wantUsage(t, s, "o1", day1, row)
	next := t0.Add(24 * time.Hour)
	must(t, engine.RetryOperation(tx, "a", "op", next))
	reserve(t, tx, next, limits)
	must(t, s.Save(tx, nil, time.Time{}))
	wantUsage(t, s, "o1", day1, row)
	wantUsage(t, s, "o1", day2, row)
}

func TestLimitRefusesTheWholeWrite(t *testing.T) {
	s, _ := open(t)
	first := pair(t, "t1")
	reserve(t, first, t0, runs(2))
	must(t, s.Create(first, first.TakeEvents(), time.Time{}))
	used, err := s.Usage("o1", day1)
	must(t, err)

	second := newTx(t, "t2", "", "")
	must(t, s.Create(second, second.TakeEvents(), time.Time{}))
	before, err := s.Load("t2")
	must(t, err)
	reserve(t, second, t0, runs(2))
	wantOver(t, s.Save(second, second.TakeEvents(), time.Time{}), "a")
	if after, err := s.Load("t2"); err != nil || !reflect.DeepEqual(after, before) {
		t.Errorf("%+v, %v, want %+v", after, err, before)
	}
	must(t, s.Verify("t2"))
	if events, err := s.Events(EventFilter{TransactionID: "t2", Limit: 10}); err != nil || len(events) != 3 {
		t.Errorf("%d events, %v", len(events), err)
	}
	wantUsage(t, s, "o1", day1, used...)

	third := newTx(t, "t3", "", "")
	reserve(t, third, t0, runs(2))
	wantOver(t, s.Create(third, nil, time.Time{}), "a")
	if _, err := s.Load("t3"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a refused transaction was saved: %v", err)
	}
}

func TestTwoInOneWrite(t *testing.T) {
	s, _ := open(t)
	tx := pair(t, "t1")
	reserve(t, tx, t0, runs(1))
	wantOver(t, s.Create(tx, nil, time.Time{}), "b")
	wantUsage(t, s, "o1", day1)

	// One that is only compared sees what the others take, and takes nothing.
	tx.Reservations[1].AskOnly = true
	wantOver(t, s.Create(tx, nil, time.Time{}), "b")
	tx.Reservations[0].AskOnly, tx.Reservations[1].AskOnly = true, false
	must(t, s.Create(tx, nil, time.Time{}))
	wantUsage(t, s, "o1", day1, engine.Usage{Operation: "svc.b", Amounts: map[string]string{}})
}

func TestManyInOneWrite(t *testing.T) {
	s, _ := open(t)
	limits := func(most float64) []engine.Limit {
		return []engine.Limit{{Operations: []string{"svc.b"}, Runs: 1}, {Operations: []string{"svc.*"}, Sum: map[string]float64{"input.n": most}}}
	}
	first := pair(t, "t1")
	reserve(t, first, t0, limits(3))
	must(t, s.Create(first, nil, time.Time{}))

	// 3 are used and 4.5 more are asked for, each counting for the next.
	next := func(most float64) *engine.Transaction {
		var ops []engine.Operation
		for _, id := range []string{"a", "b", "c"} {
			op := pair(t, "x").Operations[0]
			op.ID, op.AllowRepeat = id, true
			ops = append(ops, op)
		}
		tx, err := engine.New("t2", engine.Options{Owner: "o1"}, ops, t0)
		must(t, err)
		reserve(t, tx, t0, limits(most))
		return tx
	}
	err := s.Create(next(7.4), nil, time.Time{})
	wantOver(t, err, "c")
	if want := "the daily limit of 7.4 for input.n is reached: 6 used, 1.5 asked for; it starts again at 00:00 UTC"; err.Error() != want {
		t.Fatalf("%v, want %s", err, want)
	}
	must(t, s.Create(next(7.5), nil, time.Time{}))
	if used, err := s.Usage("o1", day1); err != nil || len(used) != 5 {
		t.Fatalf("%v %v", used, err)
	}
}

func TestOwnRowIsReplaced(t *testing.T) {
	s, _ := open(t)
	tx := newTx(t, "t1", "", "")
	reserve(t, tx, t0, runs(1))
	again := tx.Reservations
	must(t, s.Create(tx, nil, time.Time{}))
	tx.Reservations = again
	must(t, s.Save(tx, nil, time.Time{}))
	if used, err := s.Usage("o1", day1); err != nil || len(used) != 1 {
		t.Fatalf("%v %v", used, err)
	}
}

func TestSavingAResultIgnoresLimits(t *testing.T) {
	s, _ := open(t)
	tx := pair(t, "t1")
	plan := reserve(t, tx, t0, runs(2))
	must(t, s.Create(tx, nil, time.Time{}))
	_, err := s.db.Exec(`UPDATE usage SET amounts = '{"input.n":"1000000"}'`)
	must(t, err)
	must(t, engine.Record(tx, "a", plan.Start[0].AttemptID, engine.Result{Outcome: engine.Applied}, t0))
	reserve(t, tx, t0, runs(1))
	must(t, s.Save(tx, nil, time.Time{}))
	if back, err := s.Load("t1"); err != nil || back.Op("a").State != engine.OpSucceeded {
		t.Fatalf("%+v %v", back, err)
	}
}
