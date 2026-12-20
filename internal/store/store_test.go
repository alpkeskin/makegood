package store

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/testpg"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 123456789, time.UTC)

func open(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a b?#%.db")
	if testpg.On() {
		path = pgURL(t)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

func newTx(t *testing.T, id, key, unique string) *engine.Transaction {
	t.Helper()
	tx, err := engine.New(id, engine.Options{Key: key, Owner: "o1", Metadata: map[string]string{"k": "v"}}, []engine.Operation{
		{ID: "a", Name: "svc.a", Input: json.RawMessage(`{"n":9007199254740993}`), UniqueValue: unique,
			Policy: engine.Policy{Effect: engine.Unspecified, Retry: engine.Retry{MaxAttempts: 3, Initial: time.Second, Max: time.Minute}}},
		{ID: "b", Name: "svc.b", Input: json.RawMessage(`{}`), DependsOn: []string{"a"}},
	}, t0)
	if err != nil {
		t.Fatal(err)
	}
	return tx
}

func decide(tx *engine.Transaction, now time.Time) engine.Plan {
	return engine.Decide(tx, now, func(*engine.Transaction, *engine.Operation) error { return nil })
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestRoundTripAfterReopen(t *testing.T) {
	s, path := open(t)
	tx := newTx(t, "t1", "k1", "")
	plan := decide(tx, t0)
	must(t, s.Create(tx, tx.TakeEvents(), plan.WakeAt))
	must(t, engine.Record(tx, "a", plan.Start[0].AttemptID, engine.Result{Outcome: engine.Unknown, Error: "timeout"}, t0.Add(time.Second)))
	plan = decide(tx, t0.Add(time.Second))
	must(t, s.Save(tx, tx.TakeEvents(), plan.WakeAt))
	must(t, s.Close())

	s, err := Open(path)
	must(t, err)
	defer s.Close()
	back, err := s.Load("t1")
	must(t, err)
	if !reflect.DeepEqual(back, tx) {
		a, _ := json.MarshalIndent(tx, "", " ")
		b, _ := json.MarshalIndent(back, "", " ")
		t.Fatalf("saved\n%s\nread\n%s", a, b)
	}
	if len(back.Op("a").Forward.Attempts) != 1 {
		t.Fatal("attempts lost")
	}
	if _, err := s.Load("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestOnlyOneProcess(t *testing.T) {
	_, path := open(t)
	if s, err := Open(path); err == nil {
		s.Close()
		t.Fatal("opened twice")
	} else if !strings.Contains(err.Error(), "already") {
		t.Fatalf("unclear message: %v", err)
	}
}

func TestStaleSaveIsRefused(t *testing.T) {
	s, _ := open(t)
	tx := newTx(t, "t1", "", "")
	must(t, s.Create(tx, nil, time.Time{}))
	a, _ := s.Load("t1")
	b, _ := s.Load("t1")
	must(t, s.Save(a, nil, time.Time{}))
	if err := s.Save(b, nil, time.Time{}); !errors.Is(err, ErrStale) {
		t.Fatalf("got %v", err)
	}
	must(t, s.Save(a, nil, time.Time{})) // the version moved on with the first save
}

func TestSameKeyAtTheSameMoment(t *testing.T) {
	s, _ := open(t)
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		tx := newTx(t, "t"+string(rune('a'+i)), "same", "")
		wg.Go(func() { errs[i] = s.Create(tx, nil, time.Time{}) })
	}
	wg.Wait()
	created, winner := 0, ""
	for i, err := range errs {
		if err == nil {
			created++
			winner = "t" + string(rune('a'+i))
		}
	}
	for _, err := range errs {
		var taken *KeyTaken
		if err != nil && (!errors.As(err, &taken) || taken.ID != winner) {
			t.Fatalf("got %v, winner %s", err, winner)
		}
	}
	if created != 1 {
		t.Fatalf("%d created", created)
	}
	other := newTx(t, "other", "same", "")
	other.Owner = "o2"
	must(t, s.Create(other, nil, time.Time{}))
	must(t, s.Create(newTx(t, "n1", "", ""), nil, time.Time{}))
	must(t, s.Create(newTx(t, "n2", "", ""), nil, time.Time{}))
}

func TestUniqueValueIsHeldThenFreed(t *testing.T) {
	s, _ := open(t)
	first := newTx(t, "t1", "", "pay_1")
	plan := decide(first, t0)
	must(t, s.Create(first, nil, time.Time{}))

	second := newTx(t, "t2", "", "pay_1")
	var taken *UniqueTaken
	if err := s.Create(second, nil, time.Time{}); !errors.As(err, &taken) || taken.OperationID != "a" || taken.HolderTx != "t1" || taken.HolderOp != "a" {
		t.Fatalf("got %v", err)
	}
	if _, err := s.Load("t2"); !errors.Is(err, ErrNotFound) {
		t.Fatal("a refused transaction was partly saved")
	}

	must(t, engine.Record(first, "a", plan.Start[0].AttemptID, engine.Result{Outcome: engine.Rejected}, t0))
	must(t, s.Save(first, nil, time.Time{}))
	must(t, s.Create(second, nil, time.Time{}))
}

func TestEventChainRevealsEdits(t *testing.T) {
	for name, edit := range map[string]string{
		"changed":      `UPDATE events SET data = '{"error":"x"}' WHERE seq = 2`,
		"removed":      `DELETE FROM events WHERE seq = 2`,
		"last removed": `DELETE FROM events WHERE seq = (SELECT max(seq) FROM events)`,
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := open(t)
			tx := newTx(t, "t1", "", "")
			decide(tx, t0)
			must(t, s.Create(tx, tx.TakeEvents(), time.Time{}))
			must(t, s.Verify("t1"))
			_, err := s.db.Exec(edit)
			must(t, err)
			if s.Verify("t1") == nil {
				t.Fatal("edit not noticed")
			}
		})
	}
}

func TestEvents(t *testing.T) {
	s, _ := open(t)
	for _, id := range []string{"t1", "t2"} {
		tx := newTx(t, id, "", "")
		if id == "t2" {
			tx.Owner = "o2"
		}
		must(t, s.Create(tx, tx.TakeEvents(), time.Time{}))
	}
	all, err := s.Events(EventFilter{Limit: 100})
	must(t, err)
	if len(all) != 6 || all[0].Type != "transaction.created" || all[0].TransactionID != "t1" || !all[0].Time.Equal(t0) {
		t.Fatalf("%+v", all)
	}
	rest, _ := s.Events(EventFilter{After: all[1].Seq, Limit: 2})
	if len(rest) != 2 || rest[0].Seq != all[2].Seq {
		t.Fatalf("%+v", rest)
	}
	if own, _ := s.Events(EventFilter{Owner: "o2", Limit: 100}); len(own) != 3 {
		t.Fatalf("%+v", own)
	}
	if one, _ := s.Events(EventFilter{TransactionID: "t1", Limit: 100}); len(one) != 3 {
		t.Fatalf("%+v", one)
	}
}

func TestDueAndList(t *testing.T) {
	s, _ := open(t)
	for id, due := range map[string]time.Time{"t1": t0, "t2": t0.Add(time.Hour), "t3": {}} {
		must(t, s.Create(newTx(t, id, "", ""), nil, due))
	}
	ids, next, err := s.Due(t0)
	must(t, err)
	if !reflect.DeepEqual(ids, []string{"t1"}) || !next.Equal(t0.Add(time.Hour)) {
		t.Fatalf("%v %v", ids, next)
	}
	active, err := s.Active()
	must(t, err)
	if len(active) != 3 {
		t.Fatalf("%v", active)
	}
	list, err := s.List(ListFilter{Limit: 2})
	must(t, err)
	if len(list) != 2 || list[0].ID != "t3" || list[0].Metadata["k"] != "v" {
		t.Fatalf("%+v", list)
	}
	list, _ = s.List(ListFilter{Before: "t2", Limit: 10})
	if len(list) != 1 || list[0].ID != "t1" {
		t.Fatalf("%+v", list)
	}
	if list, _ = s.List(ListFilter{States: []engine.TxState{engine.Completed}, Limit: 10}); len(list) != 0 {
		t.Fatal("state filter ignored")
	}
	if list, _ = s.List(ListFilter{Owner: "o2", Limit: 10}); len(list) != 0 {
		t.Fatal("owner filter ignored")
	}
}

func TestFailedWriteChangesNothing(t *testing.T) {
	s, _ := open(t)
	tx := newTx(t, "t1", "", "")
	must(t, s.Create(tx, tx.TakeEvents(), time.Time{}))
	stop := `PRAGMA query_only = 1`
	if s.Dialect() == "postgres" {
		stop = `ALTER TABLE transactions ADD CONSTRAINT no_writes CHECK (false) NOT VALID`
	}
	_, err := s.db.Exec(stop)
	must(t, err)
	v := tx.Version
	if s.Save(tx, nil, time.Time{}) == nil || tx.Version != v {
		t.Fatal("a failed save moved the version")
	}
}

// Such a time does not fit the column. It must not turn into one in the past.
func TestDueInTheFarFuture(t *testing.T) {
	s, _ := open(t)
	tx := newTx(t, "t1", "", "")
	must(t, s.Create(tx, tx.TakeEvents(), t0.AddDate(285, 0, 0)))
	ids, next, err := s.Due(t0)
	must(t, err)
	if len(ids) != 0 || !next.After(t0.AddDate(200, 0, 0)) {
		t.Fatalf("due now %v, next %v", ids, next)
	}
}

func TestListSearchSortCount(t *testing.T) {
	s, _ := open(t)
	for i, id := range []string{"t1", "t2", "t3", "t4"} {
		tx := newTx(t, id, []string{"Beta", "alpha", "", "100%"}[i], "")
		tx.Owner = []string{"o1", "o1", "O0", "o2"}[i]
		if i < 3 { // t3 took 1 s, t2 2 s, t1 3 s; t4 is not finished
			tx.State, tx.CompletedAt = engine.Completed, tx.CreatedAt.Add(time.Duration(3-i)*time.Second)
		}
		must(t, s.Create(tx, nil, time.Time{}))
	}
	done := []engine.TxState{engine.Completed, engine.Failed}
	for _, c := range []struct {
		f    ListFilter
		want string
	}{
		{ListFilter{}, "t4 t3 t2 t1"},
		{ListFilter{Sort: "created"}, "t1 t2 t3 t4"},
		{ListFilter{Sort: "task"}, "t4 t2 t1 t3"},
		{ListFilter{Sort: "-task"}, "t3 t1 t2 t4"},
		{ListFilter{Sort: "client"}, "t3 t2 t1 t4"},
		{ListFilter{Sort: "duration"}, "t3 t2 t1 t4"},
		{ListFilter{Sort: "-duration"}, "t1 t2 t3 t4"},
		{ListFilter{Offset: 1, Limit: 2}, "t3 t2"},
		{ListFilter{States: done}, "t3 t2 t1"},
		{ListFilter{From: "t2", Before: "t4"}, "t3 t2"},
		{ListFilter{Search: "ALPH"}, "t2"},
		{ListFilter{Search: "T3"}, "t3"},
		{ListFilter{Search: "%"}, "t4"}, // not a wildcard
		{ListFilter{Search: "SVC.b"}, "t4 t3 t2 t1"},
		{ListFilter{Search: "nothing"}, ""},
	} {
		if c.f.Limit == 0 {
			c.f.Limit = 10
		}
		list, err := s.List(c.f)
		must(t, err)
		var ids []string
		for _, tx := range list {
			ids = append(ids, tx.ID)
		}
		if got := strings.Join(ids, " "); got != c.want {
			t.Errorf("%+v: %s, want %s", c.f, got, c.want)
		}
	}
	n, err := s.Count(ListFilter{States: done, Search: "v"})
	must(t, err)
	if n[engine.Completed] != 3 || len(n) != 2 {
		t.Errorf("%v", n)
	}
}
