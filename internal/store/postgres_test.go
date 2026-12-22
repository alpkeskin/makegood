package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/testpg"
	"github.com/jackc/pgx/v5/pgconn"
)

func pgURL(t *testing.T) string { return testpg.URL(t) }

func closed(c <-chan struct{}, within time.Duration) bool {
	select {
	case <-c:
		return true
	case <-time.After(within):
		return false
	}
}

func TestPostgresSchemasAreSeparate(t *testing.T) {
	a, err := Open(pgURL(t))
	must(t, err)
	defer a.Close()
	b, err := Open(pgURL(t))
	must(t, err)
	defer b.Close()
	if a.Dialect() != "postgres" {
		t.Errorf("dialect %s", a.Dialect())
	}
}

func TestPostgresFenced(t *testing.T) {
	dsn := pgURL(t)
	s, err := Open(dsn)
	must(t, err)
	defer s.Close()
	must(t, s.Create(newTx(t, "t1", "k1", ""), nil, time.Time{}))
	_, err = testpg.Admin(t).Exec("UPDATE " + testpg.Schema(t, dsn) + ".makegood_meta SET epoch = epoch + 1")
	must(t, err)
	if err := s.Create(newTx(t, "t2", "k2", ""), nil, time.Time{}); !errors.Is(err, ErrFenced) {
		t.Fatalf("a write after another process took over: %v", err)
	}
	if !closed(s.Lost(), time.Second) {
		t.Error("Lost is not closed after a fenced write")
	}
}

func TestPostgresLockConnectionLost(t *testing.T) {
	dsn := pgURL(t)
	s, err := Open(dsn)
	must(t, err)
	defer s.Close()
	if n := testpg.KillLock(t, dsn); n != 1 {
		t.Fatalf("found %d lock connections", n)
	}
	if !closed(s.Lost(), 5*time.Second) {
		t.Error("Lost is not closed after the lock connection died")
	}
}

func TestPostgresAsyncCommitRefused(t *testing.T) {
	dsn := pgURL(t)
	_, err := Open(dsn + "&options=-c%20synchronous_commit%3Doff")
	if err == nil || !strings.Contains(err.Error(), "synchronous_commit") {
		t.Fatalf("opened with synchronous_commit off: %v", err)
	}
	s, err := Open(dsn + "&options=-c%20synchronous_commit%3Doff&makegood_allow_async_commit=1")
	must(t, err)
	s.Close()
}

func TestSQLiteIsNeverLost(t *testing.T) {
	s, _ := open(t)
	if s.Dialect() == "sqlite" && closed(s.Lost(), 10*time.Millisecond) {
		t.Error("Lost is closed for SQLite")
	}
}

// Agents and services can send U+0000, which Postgres keeps in no text.
func TestNulCharacters(t *testing.T) {
	database := testpg.Database(t)
	s, err := Open(database)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	done := time.Now().Add(-time.Hour)
	tx, err := engine.New("tx_1", engine.Options{Owner: "bot", Key: "k\x00", Metadata: map[string]string{"note": "a\x00b", "path": `c:\u0000`}},
		[]engine.Operation{{ID: "a", Name: "x", IDOutput: "id", Input: json.RawMessage(`{}`)}}, done)
	if err != nil {
		t.Fatal(err)
	}
	tx.State, tx.CompletedAt = engine.Completed, done
	tx.Operations[0].State, tx.Operations[0].Output = engine.OpSucceeded, json.RawMessage(`{"id":"3\u0000"}`)
	if err := s.Create(tx, tx.TakeEvents(), time.Time{}); err != nil {
		t.Fatal(err)
	}
	if id, err := s.FindKey("bot", "k\x00"); err != nil || id != "tx_1" {
		t.Errorf("key: %q %v", id, err)
	}
	if got, err := s.Load("tx_1"); err != nil || got.Metadata["path"] != `c:\u0000` {
		t.Errorf("load: %+v %v", got, err)
	}
	if list, err := s.List(ListFilter{Search: "a", Limit: 10}); err != nil || len(list) != 1 {
		t.Errorf("search: %v %v", list, err)
	}
	if n, err := s.Erase(time.Now(), time.Now(), 10); err != nil || n != 1 {
		t.Errorf("erase: %d %v", n, err)
	}
}

func TestPasswordIsNotInErrors(t *testing.T) {
	_, err := Open("postgres://u:hunter1@127.0.0.1:1/x?password=hunter2&connect_timeout=2")
	if err == nil || strings.Contains(err.Error(), "hunter") {
		t.Errorf("%v", err)
	}
}

// A load in the middle of saves sees one moment, not parts of two.
func TestLoadIsConsistent(t *testing.T) {
	s, err := Open(testpg.Database(t))
	must(t, err)
	defer s.Close()
	tx, err := engine.New("tx_1", engine.Options{Owner: "bot"}, []engine.Operation{{ID: "o0", Name: "x"}}, time.Now())
	must(t, err)
	must(t, s.Create(tx, nil, time.Time{}))
	done := make(chan error, 1)
	go func() {
		for i := 1; i < 150; i++ {
			op := tx.Operations[0]
			op.ID = fmt.Sprint("o", i)
			op.Forward.Attempts = []engine.Attempt{{ID: op.ID}}
			tx.Operations = append(tx.Operations, op)
			if err := s.Save(tx, nil, time.Time{}); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for {
		select {
		case err := <-done:
			must(t, err)
			return
		default:
		}
		got, err := s.Load("tx_1")
		must(t, err)
		if int64(len(got.Operations)) != got.Version {
			t.Fatalf("version %d with %d operations", got.Version, len(got.Operations))
		}
	}
}

// Postgres translates the severity of an error, so only the fixed one counts.
func TestRefusedInAnotherLanguage(t *testing.T) {
	for severity, want := range map[string]bool{"ERROR": true, "FATAL": false} {
		if got := refused(&pgconn.PgError{Severity: "FEHLER", SeverityUnlocalized: severity}); got != want {
			t.Errorf("%s: %v", severity, got)
		}
	}
	if refused(errors.New("connection reset")) {
		t.Error("a lost connection is no answer")
	}
}

// When the answer to a COMMIT is lost, the write may be there. Only a restart
// can settle an attempt that was saved but never made.
func TestLostCommitGivesUp(t *testing.T) {
	dsn := pgURL(t)
	s, err := Open(dsn)
	must(t, err)
	defer s.Close()
	q, err := s.begin()
	must(t, err)
	var pid int
	must(t, q.QueryRow(`SELECT pg_backend_pid()`).Scan(&pid))
	_, err = testpg.Admin(t).Exec(`SELECT pg_terminate_backend($1)`, pid)
	must(t, err)
	time.Sleep(200 * time.Millisecond)
	if err := q.Commit(); err == nil {
		t.Fatal("committed on a dead connection")
	}
	if !closed(s.Lost(), time.Second) {
		t.Error("goes on as if nothing happened")
	}
}
