package store

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/alpkeskin/makegood/internal/engine"
)

func TestResourcesFollowOperations(t *testing.T) {
	s, _ := open(t)
	tx := newTx(t, "t1", "k1", "")
	a, b := &tx.Operations[0], &tx.Operations[1]
	a.IDOutput, b.IDOutput = "id", "id"
	must(t, s.Create(tx, tx.TakeEvents(), time.Time{}))

	a.State, a.Output = engine.OpSucceeded, json.RawMessage(`{"id":"srv_1"}`)
	b.State, b.Output = engine.OpFailed, json.RawMessage(`{"id":"srv_2"}`)
	must(t, s.Save(tx, nil, time.Time{}))
	rows, err := s.Resources("svc.a", 10)
	must(t, err)
	if len(rows) != 1 || rows[0].ID != "srv_1" || rows[0].State != "live" || rows[0].TransactionID != "t1" || rows[0].OperationID != "a" {
		t.Fatalf("%+v", rows)
	}
	if rows, _ := s.Resources("svc.b", 10); len(rows) != 0 {
		t.Errorf("a failed operation made a resource: %+v", rows)
	}

	a.State = engine.OpCompensated
	must(t, s.Save(tx, nil, time.Time{}))
	if rows, _ = s.Resources("svc.a", 10); len(rows) != 1 || rows[0].State != "undone" {
		t.Fatalf("after compensation: %+v", rows)
	}

	tx.State, tx.CompletedAt = engine.Compensated, t0
	must(t, s.Save(tx, nil, time.Time{}))
	if n, err := s.Erase(t0.Add(time.Hour), t0.Add(time.Hour), 10); err != nil || n != 1 {
		t.Fatalf("erase: %d %v", n, err)
	}
	known, err := s.KnownIDs("svc.a")
	must(t, err)
	if live, ok := known["srv_1"]; !ok || live || len(known) != 1 {
		t.Errorf("forgotten after erase: %v", known)
	}
}

func TestResourceIDMayBeANumber(t *testing.T) {
	s, _ := open(t)
	tx := newTx(t, "t1", "k1", "")
	a := &tx.Operations[0]
	a.IDOutput, a.State, a.Output = "id", engine.OpSucceeded, json.RawMessage(`{"id":101}`)
	must(t, s.Create(tx, tx.TakeEvents(), time.Time{}))
	if known, _ := s.KnownIDs("svc.a"); !known["101"] {
		t.Errorf("%v", known)
	}
}

func TestResourcesAreCheckedOldestFirst(t *testing.T) {
	s, _ := open(t)
	for _, id := range []string{"t1", "t2"} {
		tx := newTx(t, id, id, "")
		a := &tx.Operations[0]
		a.IDOutput, a.State, a.Output = "id", engine.OpSucceeded, json.RawMessage(`{"id":"`+id+`"}`)
		must(t, s.Create(tx, tx.TakeEvents(), time.Time{}))
	}
	rows, _ := s.Resources("svc.a", 1)
	must(t, s.Checked(rows[0], t0))
	if next, _ := s.Resources("svc.a", 1); next[0].ID == rows[0].ID {
		t.Errorf("checked again first: %+v", next)
	}
}

func TestResourcesBackfill(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v2.db")
	db, err := sql.Open("sqlite", path)
	must(t, err)
	_, err = db.Exec(schema + v2 + `
INSERT INTO transactions VALUES ('tx1', 'bot', '', 'COMPLETED', 1, NULL, 1, '', '{"id":"tx1"}', 0);
INSERT INTO operations VALUES ('tx1', 's', 0, 'server.create', 'SUCCEEDED',
  '{"definition":{"main":{"check":{"operation":"server.find","found":"output.id"}}},"output":{"id":"srv_9"}}');
INSERT INTO operations VALUES ('tx1', 'n', 1, 'note.create', 'SUCCEEDED', '{"output":{"id":"n1"}}');
INSERT INTO operations VALUES ('tx1', 'k', 2, 'server.create', 'COMPENSATION_FAILED',
  '{"definition":{"main":{"check":{"operation":"server.find","found":"output.id"}}},"output":{"id":"srv_kept"}}');`)
	must(t, err)
	must(t, db.Close())

	s, err := Open(path)
	must(t, err)
	defer s.Close()
	if known, _ := s.KnownIDs("server.create"); !known["srv_9"] || !known["srv_kept"] {
		t.Errorf("not filled in: %v", known)
	}
	if known, _ := s.KnownIDs("note.create"); len(known) != 0 {
		t.Errorf("an operation without a check: %v", known)
	}
}

// Work accepted by version 0.2 finishes under this one.
func TestResourcesOfWorkFromBefore(t *testing.T) {
	s, _ := open(t)
	tx := newTx(t, "t1", "k1", "")
	tx.Operations[0].Definition = json.RawMessage(`{"main":{"check":{"found":"output.id"}}}`)
	must(t, s.Create(tx, tx.TakeEvents(), time.Time{}))
	tx, err := s.Load("t1")
	must(t, err)
	a := &tx.Operations[0]
	a.State, a.Output = engine.OpSucceeded, json.RawMessage(`{"id":"srv_1"}`)
	must(t, s.Save(tx, nil, time.Time{}))
	if known, _ := s.KnownIDs("svc.a"); !known["srv_1"] {
		t.Errorf("no record: %v", known)
	}
}

func TestErasedResourcesDoNotUseTheLimit(t *testing.T) {
	s, _ := open(t)
	for _, id := range []string{"t1", "t2"} {
		tx := newTx(t, id, id, "")
		tx.State, tx.CompletedAt = engine.Completed, t0
		a := &tx.Operations[0]
		a.IDOutput, a.State, a.Output = "id", engine.OpSucceeded, json.RawMessage(`{"id":"`+id+`"}`)
		must(t, s.Create(tx, tx.TakeEvents(), time.Time{}))
	}
	if n, err := s.Erase(t0.Add(time.Hour), t0.Add(time.Hour), 1); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if rows, _ := s.Resources("svc.a", 1); len(rows) != 1 || rows[0].ID != "t2" {
		t.Errorf("%+v", rows)
	}
}

func TestKnownID(t *testing.T) {
	s, _ := open(t)
	for id, state := range map[string]engine.OpState{"live": engine.OpSucceeded, "undone": engine.OpCompensated} {
		tx := newTx(t, id, id, "")
		a := &tx.Operations[0]
		a.IDOutput, a.State, a.Output = "id", state, json.RawMessage(`{"id":"`+id+`"}`)
		must(t, s.Create(tx, tx.TakeEvents(), time.Time{}))
	}
	for id, want := range map[string][2]bool{"live": {true, true}, "undone": {true, false}, "other": {false, false}} {
		recorded, live, err := s.KnownID(id, "svc.b", "svc.a")
		must(t, err)
		if got := [2]bool{recorded, live}; got != want {
			t.Errorf("%s: recorded, live = %v", id, got)
		}
	}
}

// Only Postgres cannot keep U+0000.
func TestSQLiteKeepsNul(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "x.db"))
	must(t, err)
	defer s.Close()
	tx := newTx(t, "t1", "k1", "")
	tx.Metadata = map[string]string{"a": "a\x00b"}
	must(t, s.Create(tx, nil, time.Time{}))
	tx, err = s.Load("t1")
	must(t, err)
	if tx.Metadata["a"] != "a\x00b" {
		t.Errorf("%q", tx.Metadata["a"])
	}
}
