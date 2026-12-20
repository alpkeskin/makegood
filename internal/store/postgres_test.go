package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// pgURL makes an empty schema for one test on the server in
// MAKEGOOD_TEST_POSTGRES, and returns a URL that uses it.
func pgURL(t *testing.T) string {
	t.Helper()
	base := os.Getenv("MAKEGOOD_TEST_POSTGRES")
	if base == "" {
		t.Skip("MAKEGOOD_TEST_POSTGRES is not set")
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	schema := "t_" + hex.EncodeToString(b)
	db, err := sql.Open("pgx", base)
	must(t, err)
	_, err = db.Exec("CREATE SCHEMA " + schema)
	must(t, err)
	t.Cleanup(func() {
		_, _ = db.Exec("DROP SCHEMA " + schema + " CASCADE")
		db.Close()
	})
	u, err := url.Parse(base)
	must(t, err)
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}

// admin is a plain connection to the test server, for doing things behind
// makegood's back.
func admin(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", os.Getenv("MAKEGOOD_TEST_POSTGRES"))
	must(t, err)
	t.Cleanup(func() { db.Close() })
	return db
}

func schemaOf(t *testing.T, dsn string) string {
	u, err := url.Parse(dsn)
	must(t, err)
	return u.Query().Get("search_path")
}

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
	_, err = admin(t).Exec("UPDATE " + schemaOf(t, dsn) + ".makegood_meta SET epoch = epoch + 1")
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
	res, err := admin(t).Exec(`SELECT pg_terminate_backend(pid) FROM pg_locks
		WHERE locktype = 'advisory' AND objsubid = 2 AND classid = $1 AND objid::bigint = (hashtext($2)::bigint & 4294967295)`,
		lockClass, schemaOf(t, dsn))
	must(t, err)
	if n, _ := res.RowsAffected(); n != 1 {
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
