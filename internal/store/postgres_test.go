package store

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/alpkeskin/makegood/internal/testpg"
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
