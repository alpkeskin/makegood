package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/alpkeskin/makegood/internal/engine"
)

func TestUpgradeFromVersion1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	must(t, err)
	_, err = db.Exec(schema + `
INSERT INTO transactions VALUES ('tx1', 'bot', 'K-1', 'WAITING', 1, NULL, 0, '', '{"id":"tx1","state":"WAITING","last_activity":"2026-01-01T00:00:00Z"}');
INSERT INTO operations VALUES ('tx1', 'r', 0, 'payment.refund', 'FAILED', '{}');
INSERT INTO events (transaction_id, operation_id, type, time, data, hash) VALUES
  ('tx1', '', 'transaction.created', '2026-01-01T00:00:00Z', '{}', ''),
  ('tx1', 'r', 'operation.rejected', '2026-01-01T00:00:01.25Z', '{"by":"alice"}', ''),
  ('tx1', '', 'transaction.stop_requested', '2026-01-01T00:00:02Z', '{"by":"bot"}', '');`)
	must(t, err)
	must(t, db.Close())

	s, err := Open(path)
	must(t, err)
	defer s.Close()
	entries, total, err := s.AuditLog(AuditFilter{Limit: 10})
	must(t, err)
	if want := time.Date(2026, 1, 1, 0, 0, 1, 250e6, time.UTC); total != 1 || entries[0].By != "alice" || entries[0].Task != "K-1" ||
		entries[0].Operation != "payment.refund" || !entries[0].Time.Equal(want) {
		t.Errorf("%d %+v", total, entries)
	}
	tx, err := s.Load("tx1")
	must(t, err)
	if tx.WaitingSince.IsZero() {
		t.Error("nobody knows since when it waits")
	}
}

func TestEraseKeepsWhatPreventsARepeat(t *testing.T) {
	s, _ := open(t)
	finish := func(id, key, unique string) {
		tx := newTx(t, id, key, unique)
		plan := decide(tx, t0)
		must(t, s.Create(tx, tx.TakeEvents(), plan.WakeAt))
		for range 2 {
			start := plan.Start[0]
			must(t, engine.Record(tx, start.OperationID, start.AttemptID, engine.Result{Outcome: engine.Applied}, t0))
			plan = decide(tx, t0)
		}
		if tx.State != engine.Completed {
			t.Fatal(tx.State)
		}
		must(t, s.Save(tx, tx.TakeEvents(), plan.WakeAt))
	}
	finish("t1", "k1", "p1")
	finish("t2", "k2", "p2")
	if n, err := s.Erase(t0, t0, 10); n != 0 || err != nil {
		t.Fatalf("erased %d too early, %v", n, err)
	}
	later := t0.Add(time.Hour)
	for _, want := range []int{1, 1, 0} {
		if n, err := s.Erase(later, later, 1); n != want || err != nil {
			t.Fatalf("erased %d, %v, want %d", n, err, want)
		}
	}
	tx, err := s.Load("t1")
	must(t, err)
	if len(tx.Operations) != 0 || tx.Metadata != nil || tx.State != engine.Completed || !tx.ErasedAt.Equal(later) || tx.Key != "k1" {
		t.Errorf("%+v", tx)
	}
	must(t, s.Verify("t1"))
	if events, err := s.Events(EventFilter{TransactionID: "t1", Limit: -1}); err != nil || len(events) != 0 {
		t.Errorf("%d events left, %v", len(events), err)
	}
	var key *KeyTaken
	if err := s.Create(newTx(t, "t3", "k1", "p3"), nil, time.Time{}); !errors.As(err, &key) {
		t.Errorf("the key is free again: %v", err)
	}
	var unique *UniqueTaken
	if err := s.Create(newTx(t, "t4", "k4", "p1"), nil, time.Time{}); !errors.As(err, &unique) {
		t.Errorf("the unique value is free again: %v", err)
	}
}

// The statements that are written twice, once per database.
func TestStatementsPerDialect(t *testing.T) {
	s, _ := open(t)
	tx := newTx(t, "t1", "k1", "")
	tx.Metadata = map[string]string{"customer": "Acme Ltd"}
	tx.State, tx.WaitingSince = engine.Waiting, t0
	must(t, s.Create(tx, tx.TakeEvents(), time.Time{}))

	if list, err := s.List(ListFilter{Search: "acme", Limit: 10}); err != nil || len(list) != 1 {
		t.Errorf("search in metadata: %v %v", len(list), err)
	}
	if since, err := s.WaitingSince(); err != nil || !since.Equal(t0) {
		t.Errorf("waiting since %v %v", since, err)
	}
	c, err := s.Cursor("slack")
	must(t, err)
	var last int64
	must(t, s.db.QueryRow(`SELECT max(seq) FROM events`).Scan(&last))
	if c.Seq != last || last == 0 {
		t.Errorf("a new cursor starts at %d, the last event is %d", c.Seq, last)
	}
	note := AuditEntry{Time: t0, By: "alice", Type: "channel.removed"}
	must(t, s.SaveChannel(Channel{Name: "slack"}, note))
	must(t, s.RemoveChannel("slack", note))
	entries, total, err := s.AuditLog(AuditFilter{Types: []string{"channel.removed"}, Accounts: true, Limit: 10})
	if err != nil || total != 2 || len(entries) != 2 {
		t.Errorf("audit by type: %d %v", total, err)
	}
	if _, total, _ = s.AuditLog(AuditFilter{Types: []string{"nothing"}, Accounts: true, Limit: 10}); total != 0 {
		t.Errorf("type filter ignored: %d", total)
	}
}
