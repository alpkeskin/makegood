// Package testpg gives tests their own schema on the Postgres server named in
// MAKEGOOD_TEST_POSTGRES. Without it, Postgres tests skip.
package testpg

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
)

const Var = "MAKEGOOD_TEST_POSTGRES"

// On reports whether tests run against Postgres.
func On() bool { return os.Getenv(Var) != "" }

// Database is where a test keeps its data: an own schema when tests run against
// Postgres, else a new SQLite file.
func Database(t testing.TB) string {
	t.Helper()
	if On() {
		return URL(t)
	}
	return filepath.Join(t.TempDir(), "x.db")
}

// URL makes an empty schema for one test and returns a URL that uses it. The
// schema is dropped when the test ends.
func URL(t testing.TB) string {
	t.Helper()
	if !On() {
		t.Skip(Var + " is not set")
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	schema := "t_" + hex.EncodeToString(b)
	db := Admin(t)
	if _, err := db.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.Exec("DROP SCHEMA " + schema + " CASCADE") })
	u, err := url.Parse(os.Getenv(Var))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}

// Admin is a plain connection to the server, for doing things behind
// makegood's back.
func Admin(t testing.TB) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", os.Getenv(Var))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// Schema is the schema a URL from URL uses.
func Schema(t testing.TB, dsn string) string {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("search_path")
}

// KillLock ends the connection that holds makegood's lock on the schema, and
// says how many it ended.
func KillLock(t testing.TB, dsn string) int64 {
	t.Helper()
	res, err := Admin(t).Exec(`SELECT pg_terminate_backend(pid) FROM pg_locks
		WHERE locktype = 'advisory' AND objsubid = 2 AND classid = $1 AND objid::bigint = (hashtext($2)::bigint & 4294967295)`,
		0x6d676f64, Schema(t, dsn))
	if err != nil {
		t.Fatal(err)
	}
	n, _ := res.RowsAffected()
	return n
}
