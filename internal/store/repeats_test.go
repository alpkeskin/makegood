package store

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/alpkeskin/makegood/internal/engine"
)

func prepared(t *testing.T, id, owner, input string, state engine.OpState, effect engine.Effect) *engine.Transaction {
	t.Helper()
	tx := newTx(t, id, "key-"+id, "")
	tx.Owner = owner
	tx.Operations = tx.Operations[:1]
	op := &tx.Operations[0]
	op.Input, op.State, op.Prepared, op.Policy.Effect = json.RawMessage(input), state, true, effect
	return tx
}

func TestRepeatsAreMarked(t *testing.T) {
	for _, c := range []struct {
		name          string
		owner, input  string
		before        engine.OpState
		effect        engine.Effect
		want, prepare bool
	}{
		{"same work, done", "o1", `{"n":1}`, engine.OpSucceeded, engine.Irreversible, true, true},
		{"undone", "o1", `{"n":1}`, engine.OpCompensated, engine.Irreversible, true, true},
		{"not known", "o1", `{"n":1}`, engine.OpUnknown, engine.Irreversible, true, true},
		{"written differently", "o1", ` { "n" : 1.0 } `, engine.OpSucceeded, engine.Irreversible, true, true},
		{"failed", "o1", `{"n":1}`, engine.OpFailed, engine.Irreversible, false, true},
		{"skipped", "o1", `{"n":1}`, engine.OpSkipped, engine.Irreversible, false, true},
		{"other input", "o1", `{"n":2}`, engine.OpSucceeded, engine.Irreversible, false, true},
		{"other client", "o2", `{"n":1}`, engine.OpSucceeded, engine.Irreversible, false, true},
		{"only reads", "o1", `{"n":1}`, engine.OpSucceeded, engine.None, false, true},
		{"input not final", "o1", `{"n":1}`, engine.OpSucceeded, engine.Irreversible, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := open(t)
			must(t, s.Create(prepared(t, "t1", "o1", `{"n":1}`, c.before, c.effect), nil, time.Time{}))
			tx := prepared(t, "t2", c.owner, c.input, engine.OpPending, c.effect)
			tx.Operations[0].Prepared = c.prepare
			must(t, s.Create(tx, nil, time.Time{}))
			back, err := s.Load("t2")
			must(t, err)
			got := back.Operations[0].Repeats
			if !c.want {
				if got != nil {
					t.Fatalf("marked: %+v", got)
				}
				return
			}
			if got == nil || *got != (engine.Repeat{TransactionID: "t1", Key: "key-t1", OperationID: "a", State: c.before}) {
				t.Fatalf("got %+v", got)
			}
		})
	}
}

func TestRepeatsNameTheNewestAndStay(t *testing.T) {
	s, _ := open(t)
	for _, id := range []string{"t1", "t2", "t3"} {
		must(t, s.Create(prepared(t, id, "o1", `{}`, engine.OpPending, engine.Irreversible), nil, time.Time{}))
	}
	// The first one goes on. It repeats nothing, although others now look like it.
	first, err := s.Load("t1")
	must(t, err)
	first.Operations[0].State = engine.OpRunning
	must(t, s.Save(first, nil, time.Time{}))
	for id, want := range map[string]string{"t1": "", "t2": "t1", "t3": "t2"} {
		tx, err := s.Load(id)
		must(t, err)
		got := ""
		if r := tx.Operations[0].Repeats; r != nil {
			got = r.TransactionID
		}
		if got != want {
			t.Errorf("%s repeats %q, want %q", id, got, want)
		}
	}
}

func TestSameWorkTwiceInOneTransactionIsNoRepeat(t *testing.T) {
	s, _ := open(t)
	tx := prepared(t, "t1", "o1", `{}`, engine.OpSucceeded, engine.Irreversible)
	second := tx.Operations[0]
	second.ID, second.State = "a2", engine.OpPending
	tx.Operations = append(tx.Operations, second)
	must(t, s.Create(tx, nil, time.Time{}))
	if tx.Operations[1].Repeats != nil {
		t.Error("marked")
	}
}

func TestErasedWorkIsNotRepeated(t *testing.T) {
	s, _ := open(t)
	tx := prepared(t, "t1", "o1", `{}`, engine.OpSucceeded, engine.Irreversible)
	tx.State, tx.CompletedAt = engine.Completed, t0
	must(t, s.Create(tx, nil, time.Time{}))
	if n, err := s.Erase(t0.Add(time.Hour), t0.Add(time.Hour), 1); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	var left int
	must(t, s.db.QueryRow(`SELECT count(*) FROM operations WHERE call_hash <> ''`).Scan(&left))
	again := prepared(t, "t2", "o1", `{}`, engine.OpPending, engine.Irreversible)
	must(t, s.Create(again, nil, time.Time{}))
	if left != 0 || again.Operations[0].Repeats != nil {
		t.Errorf("%d hashes left, %+v", left, again.Operations[0].Repeats)
	}
}
