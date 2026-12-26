// Package store keeps transactions and their events in SQLite.
package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/alpkeskin/makegood/internal/engine"
)

//go:embed schema.sql
var schema string

//go:embed v2.sql
var v2 string

//go:embed v3.sql
var v3 string

//go:embed v4.sql
var v4 string

//go:embed v5.sql
var v5 string // the same for Postgres

const schemaVersion = 5

var (
	ErrNotFound = errors.New("transaction not found")
	ErrStale    = errors.New("the transaction changed since it was loaded")
)

// KeyTaken means the owner already has a transaction with this key.
type KeyTaken struct{ ID string }

func (e *KeyTaken) Error() string { return "the key belongs to transaction " + e.ID }

// UniqueTaken means another operation holds the unique value.
type UniqueTaken struct{ OperationID, Name, HolderTx, HolderOp string }

func (e *UniqueTaken) Error() string {
	return fmt.Sprintf("another %s for the same target already ran or is running", e.Name)
}

type Store struct {
	db conn

	// Postgres only
	lock      *sql.Conn // holds the advisory lock
	epoch     int64
	lost      chan struct{}
	loseOnce  sync.Once
	stop      chan struct{}
	closeOnce sync.Once
}

// Open opens or creates the database and locks it for this process. The lock
// disappears with the process, so a crash never leaves it behind.
func Open(path string) (*Store, error) {
	if strings.HasPrefix(path, "postgres://") || strings.HasPrefix(path, "postgresql://") {
		return openPostgres(path)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()

	slash := filepath.ToSlash(abs)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash // Windows drive letters
	}
	dsn := "file://" + (&url.URL{Path: slash}).EscapedPath() +
		"?_pragma=locking_mode(EXCLUSIVE)&_pragma=journal_mode(WAL)&_pragma=secure_delete(1)&_pragma=synchronous(FULL)&_pragma=fullfsync(1)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: conn{db, sqlite}, lost: make(chan struct{}), stop: make(chan struct{})}
	if err := s.init(); err != nil {
		db.Close()
		if strings.Contains(err.Error(), "SQLITE_BUSY") || strings.Contains(err.Error(), "locked") {
			return nil, fmt.Errorf("%s is already in use by another makegood process", path)
		}
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return s, nil
}

func (s *Store) init() error {
	// A write takes the exclusive lock now instead of at the first transaction.
	if _, err := s.db.Exec("BEGIN EXCLUSIVE; COMMIT"); err != nil {
		return err
	}
	var v int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		return err
	}
	steps := []string{schema, v2, v3, v4, v5 + "PRAGMA user_version = 5;"}
	if v == schemaVersion {
		return nil
	}
	if v < 0 || v > schemaVersion {
		return fmt.Errorf("the database has version %d, this makegood knows version %d", v, schemaVersion)
	}
	_, err := s.db.Exec("BEGIN;" + strings.Join(steps[v:], "") + "COMMIT;")
	return err
}

// Close may be called more than once.
func (s *Store) Close() error {
	s.closeOnce.Do(func() { close(s.stop) })
	if s.lock != nil {
		s.lock.Close() // ends the session, which gives up the lock
	}
	return s.db.Close()
}

// Lost is closed when this process no longer owns the database: its lock's
// connection died, or another process took over. Never for SQLite.
func (s *Store) Lost() <-chan struct{} { return s.lost }

// Dialect is "sqlite" or "postgres".
func (s *Store) Dialect() string { return s.db.d.name }

func dueValue(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	if last := time.Unix(0, math.MaxInt64); t.After(last) {
		t = last // in the year 2262; a later time would wrap around into the past
	}
	return t.UnixNano()
}

func (d *dialect) txData(tx *engine.Transaction) (string, error) {
	row := *tx
	row.Operations = nil
	b, err := json.Marshal(&row)
	if d == postgres {
		b = withoutNul(b)
	}
	return string(b), err
}

// Create saves a new transaction with its events. due is when the runner
// should look at it again.
func (s *Store) Create(tx *engine.Transaction, events []engine.Event, due time.Time) error {
	return s.write(tx, events, due, func(q dbtx, data string) error { return insert(q, tx, due, data) })
}

func insert(q dbtx, tx *engine.Transaction, due time.Time, data string) error {
	res, err := q.Exec(`INSERT INTO transactions (id, owner, key, state, version, due_at, final, last_hash, data)
		VALUES (?, ?, ?, ?, 1, ?, ?, '', ?) ON CONFLICT (owner, key) WHERE key <> '' DO NOTHING`,
		tx.ID, tx.Owner, tx.Key, tx.State, dueValue(due), flag(tx.State.Final()), data)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil
	}
	taken := &KeyTaken{}
	if err := q.QueryRow(`SELECT id FROM transactions WHERE owner = ? AND key = ?`, tx.Owner, tx.Key).Scan(&taken.ID); err != nil {
		return err
	}
	return taken
}

// Save writes a changed transaction with its events, or nothing at all.
func (s *Store) Save(tx *engine.Transaction, events []engine.Event, due time.Time) error {
	return s.write(tx, events, due, func(q dbtx, data string) error {
		res, err := q.Exec(`UPDATE transactions SET state = ?, version = version + 1, due_at = ?, final = ?, data = ?
			WHERE id = ? AND version = ?`, tx.State, dueValue(due), flag(tx.State.Final()), data, tx.ID, tx.Version)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrStale
		}
		return nil
	})
}

func (s *Store) write(tx *engine.Transaction, events []engine.Event, due time.Time, head func(dbtx, string) error) error {
	data, err := s.db.d.txData(tx)
	if err != nil {
		return err
	}
	q, err := s.begin()
	if err != nil {
		return err
	}
	defer q.Rollback()
	if err := head(q, data); err != nil {
		return err
	}
	if err := writeOperations(q, tx); err != nil {
		return err
	}
	if err := writeResources(q, tx); err != nil {
		return err
	}
	if err := writeUnique(q, tx); err != nil {
		return err
	}
	if err := writeUsage(q, tx); err != nil {
		return err
	}
	if err := writeEvents(q, tx, events); err != nil {
		return err
	}
	if err := q.Commit(); err != nil {
		return err
	}
	tx.Version++
	tx.Reservations = nil
	return nil
}

func writeOperations(q dbtx, tx *engine.Transaction) error {
	for i := range tx.Operations {
		if err := findRepeat(q, tx, &tx.Operations[i]); err != nil {
			return err
		}
		op := tx.Operations[i]
		runs := [2][]engine.Attempt{op.Forward.Attempts, op.Undo.Attempts}
		op.Forward.Attempts, op.Undo.Attempts = nil, nil
		data, err := json.Marshal(&op)
		if err != nil {
			return err
		}
		if _, err := q.Exec(`INSERT INTO operations (transaction_id, id, position, name, state, data, call_hash) VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (transaction_id, id) DO UPDATE SET state = excluded.state, data = excluded.data, call_hash = excluded.call_hash WHERE operations.data <> excluded.data`,
			tx.ID, op.ID, i, op.Name, op.State, string(data), op.CallHash); err != nil {
			return err
		}
		for c, attempts := range runs {
			for n, a := range attempts {
				data, err := json.Marshal(&a)
				if err != nil {
					return err
				}
				if _, err := q.Exec(`INSERT INTO attempts (transaction_id, operation_id, compensation, number, data) VALUES (?, ?, ?, ?, ?)
					ON CONFLICT (transaction_id, operation_id, compensation, number) DO UPDATE SET data = excluded.data WHERE attempts.data <> excluded.data`,
					tx.ID, op.ID, c, n, string(data)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// findRepeat looks once, as soon as the input is final, for earlier work of the
// same client that did the same. In the same write as the operation, so that
// two at the same time cannot miss each other.
func findRepeat(q dbtx, tx *engine.Transaction, op *engine.Operation) error {
	if op.CallHash != "" || !op.Prepared || op.Policy.Effect == engine.None {
		return nil
	}
	op.CallHash = eventHash(tx.Owner, op.Name, string(engine.CanonicalJSON(op.Input)))
	switch op.State {
	case engine.OpPending, engine.OpAwaitingApproval, engine.OpRunning:
	default:
		return nil // accepted before version 5, and what looks the same may be younger
	}
	r := engine.Repeat{}
	err := q.QueryRow(`SELECT o.transaction_id, t.key, o.id, o.state FROM operations AS o JOIN transactions AS t ON t.id = o.transaction_id
		WHERE o.call_hash = ? AND o.call_hash <> '' AND o.transaction_id <> ? AND o.state NOT IN ('FAILED', 'SKIPPED')
		ORDER BY o.transaction_id DESC, o.position DESC LIMIT 1`, op.CallHash, tx.ID).Scan(&r.TransactionID, &r.Key, &r.OperationID, &r.State)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	op.Repeats = &r
	return err
}

// UniqueHolder returns the operation that holds a unique value, or nothing.
func (s *Store) UniqueHolder(name, value string) (txID, opID string, err error) {
	err = s.db.QueryRow(`SELECT transaction_id, operation_id FROM unique_values WHERE name = ? AND value = ?`, name, value).Scan(&txID, &opID)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return txID, opID, err
}

func writeUnique(q dbtx, tx *engine.Transaction) error {
	for i := range tx.Operations {
		if op := &tx.Operations[i]; op.UniqueValue != "" && !op.HoldsUnique() {
			if _, err := q.Exec(`DELETE FROM unique_values WHERE name = ? AND value = ? AND transaction_id = ? AND operation_id = ?`,
				op.Name, op.UniqueValue, tx.ID, op.ID); err != nil {
				return err
			}
		}
	}
	for i := range tx.Operations {
		op := &tx.Operations[i]
		if !op.HoldsUnique() {
			continue
		}
		if _, err := q.Exec(`INSERT INTO unique_values (name, value, transaction_id, operation_id) VALUES (?, ?, ?, ?) ON CONFLICT (name, value) DO NOTHING`,
			op.Name, op.UniqueValue, tx.ID, op.ID); err != nil {
			return err
		}
		taken := UniqueTaken{OperationID: op.ID, Name: op.Name}
		if err := q.QueryRow(`SELECT transaction_id, operation_id FROM unique_values WHERE name = ? AND value = ?`,
			op.Name, op.UniqueValue).Scan(&taken.HolderTx, &taken.HolderOp); err != nil {
			return err
		}
		if taken.HolderTx != tx.ID || taken.HolderOp != op.ID {
			return &taken
		}
	}
	return nil
}

func writeEvents(q dbtx, tx *engine.Transaction, events []engine.Event) error {
	txID := tx.ID
	if len(events) == 0 {
		return nil
	}
	var last string
	if err := q.QueryRow(`SELECT last_hash FROM transactions WHERE id = ?`, txID).Scan(&last); err != nil {
		return err
	}
	for _, e := range events {
		data := "{}"
		if len(e.Data) > 0 {
			b, err := json.Marshal(e.Data)
			if err != nil {
				return err
			}
			data = string(b)
		}
		at := e.Time.UTC().Format(time.RFC3339Nano)
		last = eventHash(last, txID, e.OperationID, e.Type, at, data)
		if _, err := q.Exec(`INSERT INTO events (transaction_id, operation_id, type, time, data, hash) VALUES (?, ?, ?, ?, ?, ?)`,
			txID, e.OperationID, e.Type, at, data, last); err != nil {
			return err
		}
		by, _ := e.Data["by"].(string)
		if by == "" || by == tx.Owner && (e.Type == "transaction.committed" || e.Type == "transaction.stop_requested") {
			continue // makegood or the agent itself, not a person
		}
		note := AuditEntry{Time: e.Time, By: by, Type: e.Type, TransactionID: txID, Task: tx.Key, OperationID: e.OperationID, Data: e.Data}
		if op := tx.Op(e.OperationID); op != nil {
			note.Operation = op.Name
		}
		if err := writeAudit(q, note); err != nil {
			return err
		}
	}
	_, err := q.Exec(`UPDATE transactions SET last_hash = ? WHERE id = ?`, last, txID)
	return err
}

func eventHash(fields ...string) string {
	b, _ := json.Marshal(fields) // unambiguous separation of the fields
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (s *Store) Load(id string) (*engine.Transaction, error) {
	// Reads only, so no fence. The three reads must see the same moment, which
	// is the default only in SQLite.
	var opt *sql.TxOptions
	if s.db.d == postgres {
		opt = &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	}
	b, err := s.db.BeginTx(context.Background(), opt)
	if err != nil {
		return nil, err
	}
	defer b.Rollback()
	q := dbtx{b, s.db.d, nil}
	var data string
	var version int64
	err = q.QueryRow(`SELECT data, version FROM transactions WHERE id = ?`, id).Scan(&data, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	tx := &engine.Transaction{}
	if err := json.Unmarshal([]byte(data), tx); err != nil {
		return nil, err
	}
	tx.Version = version
	if err := scan(q, func(row *sql.Rows) error {
		var op engine.Operation
		if err := scanJSON(row, &op); err != nil {
			return err
		}
		if op.IDOutput == "" {
			op.IDOutput = savedIDOutput(&op)
		}
		tx.Operations = append(tx.Operations, op)
		return nil
	}, `SELECT data FROM operations WHERE transaction_id = ? ORDER BY position`, id); err != nil {
		return nil, err
	}
	return tx, scan(q, func(row *sql.Rows) error {
		var opID, data string
		var compensation bool
		var a engine.Attempt
		if err := row.Scan(&opID, &compensation, &data); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(data), &a); err != nil {
			return err
		}
		run := &tx.Op(opID).Forward
		if compensation {
			run = &tx.Op(opID).Undo
		}
		run.Attempts = append(run.Attempts, a)
		return nil
	}, `SELECT operation_id, compensation, data FROM attempts WHERE transaction_id = ? ORDER BY operation_id, compensation, number`, id)
}

// FindKey returns the owner's transaction with this key.
func (s *Store) FindKey(owner, key string) (string, error) {
	var id string
	err := s.db.QueryRow(`SELECT id FROM transactions WHERE owner = ? AND key = ?`, owner, key).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return id, err
}

type querier interface {
	Query(string, ...any) (*sql.Rows, error)
}

func scan(q querier, each func(*sql.Rows) error, query string, args ...any) error {
	rows, err := q.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := each(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func scanJSON(row *sql.Rows, v any) error {
	var data string
	if err := row.Scan(&data); err != nil {
		return err
	}
	return json.Unmarshal([]byte(data), v)
}

// ListFilter chooses transactions. IDs sort by creation time, so From and Before
// also limit when they were created.
type ListFilter struct {
	Owner  string
	States []engine.TxState // any of them, or all when empty
	Search string           // part of the key, the ID, an operation's name or a metadata value
	From   string           // the first ID
	Before string           // the ID after the last
	Sort   string           // a key of listOrders; newest first when empty
	Limit  int
	Offset int
}

// shortcut: a search and Count read every matching row, 0.25 s for 100,000 transactions; add a search index beyond that
func (s *Store) listWhere() string {
	return ` FROM transactions AS t WHERE (?1 = '' OR owner = ?1) AND (?2 = '' OR id >= ?2) AND (?3 = '' OR id < ?3)
	AND (?4 = '' OR instr(lower(key), lower(?4)) > 0 OR instr(id, lower(?4)) > 0
		OR EXISTS (SELECT 1 FROM operations WHERE transaction_id = t.id AND instr(lower(name), lower(?4)) > 0)
		OR ` + s.db.d.stmt("metadataMatch") + `)`
}

// {duration} in an order is replaced by the dialect's statement.
const listTask = `lower(CASE key WHEN '' THEN id ELSE key END)`

var listOrders = map[string]string{
	"": "id DESC", "-created": "id DESC", "created": "id",
	"task": listTask + ", id DESC", "-task": listTask + " DESC, id DESC",
	"client": "lower(owner), id DESC", "-client": "lower(owner) DESC, id DESC",
	"duration": "{duration} NULLS LAST, id DESC", "-duration": "{duration} DESC NULLS LAST, id DESC",
}

// CanSort reports whether List knows this order.
func CanSort(order string) bool { _, ok := listOrders[order]; return ok }

// List returns transactions without their operations.
func (s *Store) List(f ListFilter) ([]engine.Transaction, error) {
	states, err := json.Marshal(f.States)
	if err != nil {
		return nil, err
	}
	var out []engine.Transaction
	err = scan(s.db, func(row *sql.Rows) error {
		var tx engine.Transaction
		if err := scanJSON(row, &tx); err != nil {
			return err
		}
		out = append(out, tx)
		return nil
	}, `SELECT data`+s.listWhere()+` AND (?5 = 0 OR state IN (`+fmt.Sprintf(s.db.d.stmt("jsonList"), "?6")+`))
		ORDER BY `+strings.ReplaceAll(listOrders[f.Sort], "{duration}", s.db.d.stmt("duration"))+` LIMIT ?7 OFFSET ?8`,
		f.Owner, f.From, f.Before, f.Search, len(f.States), string(states), f.Limit, f.Offset)
	return out, err
}

// Count says how many transactions there are in each state. It ignores States,
// so that the numbers do not change with the state someone looks at.
func (s *Store) Count(f ListFilter) (map[engine.TxState]int, error) {
	out := map[engine.TxState]int{}
	err := scan(s.db, func(row *sql.Rows) error {
		var state engine.TxState
		var n int
		if err := row.Scan(&state, &n); err != nil {
			return err
		}
		out[state] = n
		return nil
	}, `SELECT state, count(*)`+s.listWhere()+` GROUP BY state`, f.Owner, f.From, f.Before, f.Search)
	return out, err
}

func (s *Store) ids(query string, args ...any) ([]string, error) {
	var out []string
	err := scan(s.db, func(row *sql.Rows) error {
		var id string
		if err := row.Scan(&id); err != nil {
			return err
		}
		out = append(out, id)
		return nil
	}, query, args...)
	return out, err
}

// Active lists every transaction that has not finished.
func (s *Store) Active() ([]string, error) {
	return s.ids(`SELECT id FROM transactions WHERE final = 0 ORDER BY id`)
}

// Due lists the transactions whose time has come, and when the next one is due.
func (s *Store) Due(now time.Time) (ids []string, next time.Time, err error) {
	ids, err = s.ids(`SELECT id FROM transactions WHERE due_at <= ? ORDER BY due_at`, now.UnixNano())
	if err != nil {
		return nil, next, err
	}
	var at sql.NullInt64
	err = s.db.QueryRow(`SELECT min(due_at) FROM transactions WHERE due_at > ?`, now.UnixNano()).Scan(&at)
	if at.Valid {
		next = time.Unix(0, at.Int64).UTC()
	}
	return ids, next, err
}

type Event struct {
	Seq           int64  `json:"id"`
	TransactionID string `json:"transaction_id"`
	engine.Event
	Hash string `json:"hash"`
}

type EventFilter struct {
	TransactionID string
	Owner         string
	After         int64
	Limit         int
}

func (s *Store) Events(f EventFilter) ([]Event, error) {
	var out []Event
	err := s.events(f, func(e Event, _, _ string) error {
		out = append(out, e)
		return nil
	})
	return out, err
}

func (s *Store) events(f EventFilter, each func(e Event, at, data string) error) error {
	if f.Limit < 0 {
		f.Limit = math.MaxInt64 // Postgres does not take -1 for no limit
	}
	return scan(s.db, func(row *sql.Rows) error {
		var e Event
		var at, data string
		if err := row.Scan(&e.Seq, &e.TransactionID, &e.OperationID, &e.Type, &at, &data, &e.Hash); err != nil {
			return err
		}
		var err error
		if e.Time, err = time.Parse(time.RFC3339Nano, at); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(data), &e.Data); err != nil {
			return err
		}
		return each(e, at, data)
	}, `SELECT e.seq, e.transaction_id, e.operation_id, e.type, e.time, e.data, e.hash FROM events e
		WHERE e.seq > ?1 AND (?2 = '' OR e.transaction_id = ?2)
		AND (?3 = '' OR e.transaction_id IN (SELECT id FROM transactions WHERE owner = ?3))
		ORDER BY e.seq LIMIT ?4`, f.After, f.TransactionID, f.Owner, f.Limit)
}

// Verify recomputes the event chain of a transaction. It finds edits and
// removals, but not a rewrite by someone who recomputed the whole chain.
func (s *Store) Verify(txID string) error {
	var want, last string
	if err := s.db.QueryRow(`SELECT last_hash FROM transactions WHERE id = ?`, txID).Scan(&want); err != nil {
		return err
	}
	err := s.events(EventFilter{TransactionID: txID, Limit: -1}, func(e Event, at, data string) error {
		last = eventHash(last, txID, e.OperationID, e.Type, at, data)
		if last != e.Hash {
			return fmt.Errorf("event %d of transaction %s does not match its hash", e.Seq, txID)
		}
		return nil
	})
	if err == nil && last != want {
		err = fmt.Errorf("the newest events of transaction %s are missing", txID)
	}
	return err
}
