package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// User is a person who signs in with a name and a password.
type User struct {
	Name       string    `json:"name"`
	Role       string    `json:"role"`
	Operations []string  `json:"operations,omitempty"` // patterns; empty means all
	Password   string    `json:"password"`             // a salted hash
	MustChange bool      `json:"must_change,omitempty"`
	Disabled   bool      `json:"disabled,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	LastSignIn time.Time `json:"last_sign_in,omitzero"`
}

// User returns nil when there is none with this name.
func (s *Store) User(name string) (*User, error) {
	var data string
	err := s.db.QueryRow(`SELECT data FROM users WHERE name = ?`, name).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	u := &User{}
	return u, json.Unmarshal([]byte(data), u)
}

func (s *Store) Users() ([]User, error) {
	var out []User
	err := scan(s.db, func(row *sql.Rows) error {
		var u User
		if err := scanJSON(row, &u); err != nil {
			return err
		}
		out = append(out, u)
		return nil
	}, `SELECT data FROM users ORDER BY name`)
	return out, err
}

// SaveUser writes a person together with the record of who changed what. note
// is nil for what needs no record.
func (s *Store) SaveUser(u *User, note *AuditEntry) error {
	data, err := json.Marshal(u)
	if err != nil {
		return err
	}
	return s.noted(note, `INSERT INTO users (name, data) VALUES (?, ?) ON CONFLICT (name) DO UPDATE SET data = excluded.data`, u.Name, string(data))
}

// noted makes a change together with its record in the audit log.
func (s *Store) noted(note *AuditEntry, query string, args ...any) error {
	q, err := s.begin()
	if err != nil {
		return err
	}
	defer q.Rollback()
	if _, err := q.Exec(query, args...); err != nil {
		return err
	}
	if note != nil {
		if err := writeAudit(q, *note); err != nil {
			return err
		}
	}
	return q.Commit()
}

// AuditEntry is a decision of a person, or a change to accounts, channels or stops.
type AuditEntry struct {
	Seq           int64          `json:"id"`
	Time          time.Time      `json:"time"`
	By            string         `json:"by"`
	Type          string         `json:"type"`
	TransactionID string         `json:"transaction_id,omitempty"`
	Task          string         `json:"task,omitempty"`
	OperationID   string         `json:"operation_id,omitempty"`
	Operation     string         `json:"operation,omitempty"`
	Data          map[string]any `json:"data,omitempty"`
}

func writeAudit(q dbtx, e AuditEntry) error {
	data, err := json.Marshal(e.Data)
	if err != nil {
		return err
	}
	_, err = q.Exec(`INSERT INTO audit (time, actor, type, transaction_id, task, operation_id, operation, data) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		e.Time.UnixMilli(), e.By, e.Type, e.TransactionID, e.Task, e.OperationID, e.Operation, string(data))
	return err
}

type AuditFilter struct {
	By           string
	Types        []string
	Search       string // part of the task, the transaction's ID or the operation's name
	Since, Until time.Time
	Accounts     bool // also changes to accounts and channels
	Limit        int
	Offset       int
}

// everyonesAudit chooses the records that are not about accounts or channels.
const everyonesAudit = `(transaction_id <> '' OR type IN ('client.stopped', 'client.started'))`

// AuditLog returns the newest entries first, and how many match in all.
func (s *Store) AuditLog(f AuditFilter) (out []AuditEntry, total int, err error) {
	types, err := json.Marshal(f.Types)
	if err != nil {
		return nil, 0, err
	}
	ms := func(t time.Time) int64 {
		if t.IsZero() {
			return 0
		}
		return t.UnixMilli()
	}
	where := ` FROM audit WHERE (?1 = '' OR actor = ?1) AND (?2 = 0 OR type IN (` + fmt.Sprintf(s.db.d.stmt("jsonList"), "?3") + `))
		AND (?4 = '' OR instr(lower(task), lower(?4)) > 0 OR instr(transaction_id, lower(?4)) > 0 OR instr(lower(operation), lower(?4)) > 0)
		AND (CAST(?5 AS BIGINT) = 0 OR time >= ?5) AND (CAST(?6 AS BIGINT) = 0 OR time < ?6) AND (?7 OR ` + everyonesAudit + `)`
	args := []any{f.By, len(f.Types), string(types), f.Search, ms(f.Since), ms(f.Until), f.Accounts}
	if err := s.db.QueryRow(`SELECT count(*)`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	out = []AuditEntry{}
	err = scan(s.db, func(row *sql.Rows) error {
		var e AuditEntry
		var at int64
		var data string
		if err := row.Scan(&e.Seq, &at, &e.By, &e.Type, &e.TransactionID, &e.Task, &e.OperationID, &e.Operation, &data); err != nil {
			return err
		}
		e.Time = time.UnixMilli(at).UTC()
		if err := json.Unmarshal([]byte(data), &e.Data); err != nil {
			return err
		}
		out = append(out, e)
		return nil
	}, `SELECT seq, time, actor, type, transaction_id, task, operation_id, operation, data`+where+` ORDER BY seq DESC LIMIT ?8 OFFSET ?9`,
		append(args, f.Limit, f.Offset)...)
	return out, total, err
}

// AuditPeople lists who appears in the records.
func (s *Store) AuditPeople(accounts bool) ([]string, error) {
	out, err := s.ids(`SELECT DISTINCT actor FROM audit WHERE ? OR `+everyonesAudit+` ORDER BY actor`, accounts)
	if out == nil {
		out = []string{}
	}
	return out, err
}

// Channel is a Slack channel that gets notifications.
type Channel struct {
	Name        string        `json:"name"`
	URL         string        `json:"url"`
	Link        string        `json:"link"`
	Operations  []string      `json:"operations,omitempty"`
	RemindAfter time.Duration `json:"remind_after,omitempty"`
}

func (s *Store) Channels() ([]Channel, error) {
	var out []Channel
	err := scan(s.db, func(row *sql.Rows) error {
		var c Channel
		if err := scanJSON(row, &c); err != nil {
			return err
		}
		out = append(out, c)
		return nil
	}, `SELECT data FROM channels ORDER BY name`)
	return out, err
}

func (s *Store) SaveChannel(c Channel, note AuditEntry) error {
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return s.noted(&note, `INSERT INTO channels (name, data) VALUES (?, ?) ON CONFLICT (name) DO UPDATE SET data = excluded.data`, c.Name, string(data))
}

// RemoveChannel also forgets how far it had read, so that a new one with the
// same name starts afresh.
func (s *Store) RemoveChannel(name string, note AuditEntry) error {
	q, err := s.begin()
	if err != nil {
		return err
	}
	defer q.Rollback()
	for _, query := range []string{`DELETE FROM channels WHERE name = ?`, `DELETE FROM cursors WHERE name = ?`} {
		if _, err := q.Exec(query, name); err != nil {
			return err
		}
	}
	if err := writeAudit(q, note); err != nil {
		return err
	}
	return q.Commit()
}

// Cursor is how far a notification channel has read the events, and how it went.
type Cursor struct {
	Name        string    `json:"-"`
	Seq         int64     `json:"seq"`
	FindingSeq  int64     `json:"finding_seq,omitempty"` // how far it has read the findings of sweep, in the order they opened
	Attempts    int       `json:"attempts,omitempty"`    // failed ones for the next message
	NextAt      time.Time `json:"next_at,omitzero"`
	Error       string    `json:"error,omitempty"`
	DeliveredAt time.Time `json:"delivered_at,omitzero"`
	RemindedAt  time.Time `json:"reminded_at,omitzero"`
}

// Cursor returns where a channel stands. A new one starts now, so that it does
// not tell people about the past.
func (s *Store) Cursor(name string) (Cursor, error) {
	c := Cursor{Name: name}
	var data string
	err := s.db.QueryRow(`SELECT data FROM cursors WHERE name = ?`, name).Scan(&data)
	if err == nil {
		return c, json.Unmarshal([]byte(data), &c)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return c, err
	}
	if err := s.db.QueryRow(s.db.d.stmt("lastEventSeq")).Scan(&c.Seq); err != nil {
		return c, err
	}
	if err := s.db.QueryRow(`SELECT coalesce(max(open_seq), 0) FROM findings`).Scan(&c.FindingSeq); err != nil {
		return c, err
	}
	return c, s.SaveCursor(c)
}

func (s *Store) SaveCursor(c Cursor) error {
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return s.one(`INSERT INTO cursors (name, data) VALUES (?, ?) ON CONFLICT (name) DO UPDATE SET data = excluded.data`, c.Name, string(data))
}

// Erase removes the details of up to limit transactions that finished before a
// time: operations, calls, history and metadata. The key, the state and the
// values held by "unique" stay, so that nothing can run a second time because
// its record was cleaned up.
func (s *Store) Erase(before, now time.Time, limit int) (int, error) {
	q, err := s.begin()
	if err != nil {
		return 0, err
	}
	defer q.Rollback()
	var ids []string
	if err := scan(q, func(row *sql.Rows) error {
		var id string
		err := row.Scan(&id)
		ids = append(ids, id)
		return err
	}, s.db.d.stmt("erasable"),
		before.UTC().Format(time.RFC3339Nano), limit); err != nil {
		return 0, err
	}
	for _, id := range ids {
		for _, query := range []string{
			`DELETE FROM attempts WHERE transaction_id = ?1`,
			`DELETE FROM operations WHERE transaction_id = ?1`,
			`DELETE FROM events WHERE transaction_id = ?1`,
			`UPDATE transactions SET erased = 1, version = version + 1, last_hash = '',
				data = ` + s.db.d.stmt("eraseData") + ` WHERE id = ?1`,
		} {
			args := []any{id, now.UTC().Format(time.RFC3339Nano)}
			if query[0] == 'D' {
				args = args[:1]
			}
			if _, err := q.Exec(query, args...); err != nil {
				return 0, err
			}
		}
	}
	return len(ids), q.Commit()
}

// WaitingSince is when the oldest question to a person came up; zero for none.
func (s *Store) WaitingSince() (time.Time, error) {
	var at sql.NullString
	err := s.db.QueryRow(s.db.d.stmt("waitingSince")).Scan(&at)
	if err != nil || !at.Valid {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339Nano, at.String)
}
