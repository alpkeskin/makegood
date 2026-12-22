package store

import (
	"bytes"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// dialect holds what differs between SQLite and Postgres. Shared SQL is written
// once with ? and ?N placeholders; q turns it into the dialect's form.
type dialect struct {
	name  string
	stmts map[string]string // the statements that differ, by name
}

var (
	sqlite   = &dialect{name: "sqlite", stmts: sqliteStmts}
	postgres = &dialect{name: "postgres", stmts: postgresStmts}
)

var sqliteStmts = map[string]string{
	// %s is a parameter holding a JSON array of strings.
	"jsonList":      `SELECT value FROM json_each(%s)`,
	"metadataMatch": `EXISTS (SELECT 1 FROM json_each(t.data, '$.metadata') WHERE instr(lower(value), lower(?4)))`,
	"duration":      `julianday(data ->> '$.completed_at') - julianday(data ->> '$.created_at')`,
	"erasable":      `SELECT id FROM transactions WHERE final = 1 AND erased = 0 AND julianday(data ->> '$.completed_at') < julianday(?) ORDER BY id LIMIT ?`,
	"eraseData":     `json_set(json_remove(data, '$.metadata', '$.reason', '$.held_reason', '$.accept_failed'), '$.erased_at', ?2)`,
	"waitingSince":  `SELECT min(data ->> '$.waiting_since') FROM transactions WHERE final = 0 AND state IN ('WAITING', 'REQUIRES_ATTENTION')`,
	"lastEventSeq":  `SELECT coalesce(max(seq), 0) FROM sqlite_sequence WHERE name = 'events'`,
}

var postgresStmts = map[string]string{
	"jsonList":      `SELECT jsonb_array_elements_text(%s::jsonb)`,
	"metadataMatch": `EXISTS (SELECT 1 FROM jsonb_each_text(t.data::jsonb -> 'metadata') AS m WHERE strpos(lower(m.value), lower(?4)) > 0)`,
	"duration":      `(data::jsonb ->> 'completed_at')::timestamptz - (data::jsonb ->> 'created_at')::timestamptz`,
	"erasable":      `SELECT id FROM transactions WHERE final = 1 AND erased = 0 AND (data::jsonb ->> 'completed_at')::timestamptz < ?::timestamptz ORDER BY id LIMIT ?`,
	"eraseData":     `((data::jsonb - 'metadata' - 'reason' - 'held_reason' - 'accept_failed') || jsonb_build_object('erased_at', ?2::text))::text`,
	"waitingSince":  `SELECT min(data::jsonb ->> 'waiting_since') FROM transactions WHERE final = 0 AND state IN ('WAITING', 'REQUIRES_ATTENTION')`,
	"lastEventSeq":  `SELECT coalesce(pg_sequence_last_value(pg_get_serial_sequence('events', 'seq')::regclass), 0)`,
}

func (d *dialect) stmt(name string) string {
	s, ok := d.stmts[name]
	if !ok {
		panic("store: no " + d.name + " statement " + name)
	}
	return s
}

// q rewrites shared SQL for the dialect: for Postgres, ? and ?N become $N and
// instr becomes strpos. Text in quotes is left alone.
func (d *dialect) q(query string) string {
	if d != postgres {
		return query
	}
	var b strings.Builder
	n, quoted := 0, false
	for i := 0; i < len(query); i++ {
		c := query[i]
		switch {
		case c == '\'':
			quoted = !quoted
		case quoted:
		case c == '?':
			j := i + 1
			for j < len(query) && query[j] >= '0' && query[j] <= '9' {
				j++
			}
			if j > i+1 {
				b.WriteString("$" + query[i+1:j])
			} else {
				n++
				b.WriteString("$" + strconv.Itoa(n))
			}
			i = j - 1
			continue
		case strings.HasPrefix(query[i:], "instr(") && (i == 0 || !isWord(query[i-1])):
			b.WriteString("strpos(")
			i += len("instr(") - 1
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// args replaces U+0000 in text, which Postgres cannot keep. Reads and writes
// both pass here, so a key with one is still found.
func (d *dialect) args(args []any) []any {
	if d != postgres {
		return args
	}
	for i, a := range args {
		if s, ok := a.(string); ok && strings.Contains(s, "\x00") {
			args = slices.Clone(args)
			args[i] = strings.ReplaceAll(s, "\x00", "\uFFFD")
		}
	}
	return args
}

// withoutNul replaces the escape for U+0000 in JSON, which jsonb refuses.
func withoutNul(data []byte) []byte {
	for i := 0; i+1 < len(data); i++ {
		if data[i] != '\\' {
			continue
		}
		if bytes.HasPrefix(data[i+1:], []byte("u0000")) {
			copy(data[i+2:], "fffd")
		}
		i++ // what follows a backslash belongs to it
	}
	return data
}

func isWord(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// conn and tx pass every query through the dialect.
type conn struct {
	*sql.DB
	d *dialect
}

func (c conn) Exec(query string, args ...any) (sql.Result, error) {
	return c.DB.Exec(c.d.q(query), c.d.args(args)...)
}

func (c conn) Query(query string, args ...any) (*sql.Rows, error) {
	return c.DB.Query(c.d.q(query), c.d.args(args)...)
}

func (c conn) QueryRow(query string, args ...any) *sql.Row {
	return c.DB.QueryRow(c.d.q(query), c.d.args(args)...)
}

type dbtx struct {
	*sql.Tx
	d    *dialect
	lose func() // gives up the database; nil for reads
}

// Commit gives up the database when Postgres did not answer. The write may have
// happened, and only a restart settles attempts that were saved but never made.
func (t dbtx) Commit() error {
	err := t.Tx.Commit()
	if err != nil && t.d == postgres && !refused(err) {
		t.lose()
	}
	return err
}

// refused reports whether Postgres answered with a plain error, after which
// the connection goes on. A server translates Severity to its own language.
func refused(err error) bool {
	var e *pgconn.PgError
	return errors.As(err, &e) && e.SeverityUnlocalized == "ERROR"
}

func (t dbtx) Exec(query string, args ...any) (sql.Result, error) {
	return t.Tx.Exec(t.d.q(query), t.d.args(args)...)
}

func (t dbtx) Query(query string, args ...any) (*sql.Rows, error) {
	return t.Tx.Query(t.d.q(query), t.d.args(args)...)
}

func (t dbtx) QueryRow(query string, args ...any) *sql.Row {
	return t.Tx.QueryRow(t.d.q(query), t.d.args(args)...)
}

// begin opens a write transaction. Every write goes through it.
func (s *Store) begin() (dbtx, error) {
	b, err := s.db.DB.Begin()
	if err != nil {
		return dbtx{}, err
	}
	q := dbtx{b, s.db.d, s.lose}
	if s.db.d == postgres {
		if err := s.fence(q); err != nil {
			b.Rollback()
			return dbtx{}, err
		}
	}
	return q, nil
}

// one runs a single write statement in its own transaction.
func (s *Store) one(query string, args ...any) error {
	q, err := s.begin()
	if err != nil {
		return err
	}
	defer q.Rollback()
	if _, err := q.Exec(query, args...); err != nil {
		return err
	}
	return q.Commit()
}

func flag(b bool) int {
	if b {
		return 1
	}
	return 0
}
