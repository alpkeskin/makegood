package store

import (
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/testpg"
)

// version3 makes a database as v0.3 left it, with one unfinished transaction.
func version3(t *testing.T) (*sql.DB, string, *engine.Transaction) {
	t.Helper()
	path, driver, d, tables := testpg.Database(t), "sqlite", sqlite, schema+v2+v3
	if testpg.On() {
		driver, d, tables = "pgx", postgres, postgresSchema
	}
	db, err := sql.Open(driver, path)
	must(t, err)
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec(tables)
	must(t, err)
	tx := newTx(t, "t1", "k1", "p1")
	must(t, (&Store{db: conn{db, d}}).Create(tx, tx.TakeEvents(), t0))
	return db, path, tx
}

func TestUpgradeFromVersion3(t *testing.T) {
	db, path, tx := version3(t)
	must(t, db.Close())
	for range 2 {
		s, err := Open(path)
		must(t, err)
		back, err := s.Load("t1")
		must(t, err)
		if !reflect.DeepEqual(back, tx) {
			t.Errorf("saved %+v, read %+v", tx, back)
		}
		must(t, s.Verify("t1"))
		if ids, _, err := s.Due(t0); err != nil || !slices.Equal(ids, []string{"t1"}) {
			t.Errorf("due %v %v", ids, err)
		}
		if stops, err := s.Stops(); err != nil || len(stops) != 0 {
			t.Errorf("%v %v", stops, err)
		}
		must(t, s.Close())
	}
}

func TestFailedUpgradeChangesNothing(t *testing.T) {
	db, path, _ := version3(t)
	_, err := db.Exec(`CREATE TABLE usage (x TEXT)`) // in the way of the second table
	must(t, err)
	must(t, db.Close())
	if s, err := Open(path); err == nil {
		s.Close()
		t.Fatal("opened")
	}
	driver := "sqlite"
	if testpg.On() {
		driver = "pgx"
	}
	db, err = sql.Open(driver, path)
	must(t, err)
	defer db.Close()
	_, err = db.Exec(`DROP TABLE usage`)
	must(t, err)
	must(t, db.Close())
	s, err := Open(path) // fails if the first table was left behind
	must(t, err)
	must(t, s.Close())
}

func TestVersionFromTheFuture(t *testing.T) {
	s, path := open(t)
	query := `PRAGMA user_version = 5`
	if s.Dialect() == "postgres" {
		query = `UPDATE makegood_meta SET version = 5`
	}
	_, err := s.db.Exec(query)
	must(t, err)
	must(t, s.Close())
	s, err = Open(path)
	if err == nil {
		s.Close()
		t.Fatal("opened")
	}
	if !strings.Contains(err.Error(), "version 5") || !strings.Contains(err.Error(), "version 4") {
		t.Errorf("unclear message: %v", err)
	}
}

// work saves an unfinished transaction that is not due, and a finished one.
func work(t *testing.T, s *Store, owner string) {
	t.Helper()
	for _, id := range []string{owner + "-open", owner + "-done"} {
		tx := newTx(t, id, "", "")
		tx.Owner = owner
		if id == owner+"-done" {
			tx.State, tx.CompletedAt = engine.Completed, t0
		}
		must(t, s.Create(tx, nil, time.Time{}))
	}
}

func wantDue(t *testing.T, s *Store, now time.Time, want ...string) {
	t.Helper()
	ids, _, err := s.Due(now)
	must(t, err)
	slices.Sort(ids)
	if !slices.Equal(ids, want) {
		t.Errorf("due %v, want %v", ids, want)
	}
}

func TestStopAndLift(t *testing.T) {
	s, path := open(t)
	work(t, s, "a")
	work(t, s, "b")
	before, err := s.Load("a-open")
	must(t, err)
	stop := Stop{Client: "a", By: "alice", Reason: "runs wild", At: t0}
	must(t, s.SetStop(stop))
	wantDue(t, s, t0.Add(-1))
	wantDue(t, s, t0, "a-open")
	must(t, s.SetStop(Stop{Client: "a", By: "bob", At: t0.Add(time.Hour)}))

	must(t, s.Close())
	s, err = Open(path)
	must(t, err)
	defer s.Close()
	if stops, err := s.Stops(); err != nil || !slices.Equal(stops, []Stop{stop}) {
		t.Errorf("%+v %v", stops, err)
	}
	wantAudit := func(typ, by string) {
		t.Helper()
		entries, total, err := s.AuditLog(AuditFilter{Types: []string{typ}, Limit: 10})
		must(t, err)
		if total != 1 || entries[0].By != by || !reflect.DeepEqual(entries[0].Data, map[string]any{"client": "a", "reason": "runs wild"}) {
			t.Errorf("%s: %+v", typ, entries)
		}
	}
	wantAudit("client.stopped", "alice")

	must(t, s.Save(before, nil, time.Time{})) // the stop did not change the version
	later := t0.Add(2 * time.Hour)
	must(t, s.LiftStop("a", "bob", later))
	wantDue(t, s, later.Add(-1))
	wantDue(t, s, later, "a-open")
	if stops, err := s.Stops(); err != nil || len(stops) != 0 {
		t.Errorf("%+v %v", stops, err)
	}
	if err := s.LiftStop("a", "bob", later); !errors.Is(err, ErrNotStopped) {
		t.Errorf("got %v", err)
	}
	wantAudit("client.started", "bob")
}

func TestStopEveryone(t *testing.T) {
	s, _ := open(t)
	for _, owner := range []string{"a", "b", SweepOwner} {
		work(t, s, owner)
	}
	must(t, s.SetStop(Stop{Client: "b", By: "alice", At: t0}))
	must(t, s.SetStop(Stop{Client: Everyone, By: "alice", At: t0}))
	wantDue(t, s, t0, "a-open", "b-open")
	later := t0.Add(time.Hour)
	must(t, s.LiftStop(Everyone, "alice", later))
	wantDue(t, s, later.Add(-1))
	wantDue(t, s, later, "a-open", "b-open")
	if stops, err := s.Stops(); err != nil || len(stops) != 1 || stops[0].Client != "b" {
		t.Errorf("%+v %v", stops, err)
	}
}

func TestStopsAreInEveryonesAudit(t *testing.T) {
	s, _ := open(t)
	must(t, s.SaveUser(&User{Name: "carol"}, &AuditEntry{Time: t0, By: "admin", Type: "user.created"}))
	must(t, s.SetStop(Stop{Client: "a", By: "alice", At: t0}))
	must(t, s.LiftStop("a", "bob", t0))
	entries, total, err := s.AuditLog(AuditFilter{Limit: 10})
	must(t, err)
	if total != 2 || len(entries) != 2 || entries[0].Type != "client.started" || entries[1].Type != "client.stopped" {
		t.Errorf("%d %+v", total, entries)
	}
	if people, err := s.AuditPeople(false); err != nil || !slices.Equal(people, []string{"alice", "bob"}) {
		t.Errorf("%v %v", people, err)
	}
	if people, err := s.AuditPeople(true); err != nil || len(people) != 3 {
		t.Errorf("%v %v", people, err)
	}
}
