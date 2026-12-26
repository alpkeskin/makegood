package store

import (
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/alpkeskin/makegood/internal/engine"
)

var (
	ErrNoFinding = errors.New("finding not found")
	ErrDecided   = errors.New("somebody already decided about this finding")
)

// Finding is a difference between makegood's records and the service.
type Finding struct {
	Seq             int64     `json:"id"`
	Kind            string    `json:"kind"` // still_there, missing, unknown or duplicate
	Operation       string    `json:"operation"`
	ResourceID      string    `json:"resource_id"`
	OtherID         string    `json:"other_id,omitempty"`   // duplicate: the recorded ID
	MatchedBy       string    `json:"matched_by,omitempty"` // duplicate: check or inventory; empty before version 5
	TransactionID   string    `json:"transaction_id,omitempty"`
	OperationID     string    `json:"operation_id,omitempty"`
	State           string    `json:"state"`              // pending, open, resolved or gone
	OpenSeq         int64     `json:"open_seq,omitempty"` // the order in which findings opened
	FirstSeen       time.Time `json:"first_seen"`
	LastSeen        time.Time `json:"last_seen"`
	Decision        string    `json:"decision,omitempty"`
	DecidedBy       string    `json:"decided_by,omitempty"`
	DecidedAt       time.Time `json:"decided_at,omitzero"`
	UndoTransaction string    `json:"undo_transaction,omitempty"`
}

const findingColumns = `seq, kind, operation, resource_id, other_id, transaction_id, operation_id, state, open_seq,
	first_seen, last_seen, decision, decided_by, decided_at, undo_transaction, matched_by`

func scanFinding(row interface{ Scan(...any) error }) (Finding, error) {
	var f Finding
	var first, last, decided int64
	err := row.Scan(&f.Seq, &f.Kind, &f.Operation, &f.ResourceID, &f.OtherID, &f.TransactionID, &f.OperationID, &f.State, &f.OpenSeq,
		&first, &last, &f.Decision, &f.DecidedBy, &decided, &f.UndoTransaction, &f.MatchedBy)
	f.FirstSeen, f.LastSeen = time.Unix(0, first).UTC(), time.Unix(0, last).UTC()
	if decided != 0 {
		f.DecidedAt = time.Unix(0, decided).UTC()
	}
	return f, err
}

// Sighted records that sweep saw a difference. A new one opens once it was
// seen settle apart; with settle 0 at once. It reports whether it opened now.
// A finding somebody decided about stays decided.
func (s *Store) Sighted(f Finding, now time.Time, settle time.Duration) (opened bool, err error) {
	q, err := s.begin()
	if err != nil {
		return false, err
	}
	defer q.Rollback()
	old, err := scanFinding(q.QueryRow(`SELECT `+findingColumns+` FROM findings WHERE kind = ? AND operation = ? AND resource_id = ?`,
		f.Kind, f.Operation, f.ResourceID))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		old = Finding{State: "gone"}
	case err != nil:
		return false, err
	}
	first := old.FirstSeen
	state := old.State
	switch old.State {
	case "gone":
		first, state = now, "pending"
	case "resolved":
		_, err = q.Exec(`UPDATE findings SET last_seen = ? WHERE seq = ?`, now.UnixNano(), old.Seq)
		if err != nil {
			return false, err
		}
		return false, q.Commit()
	}
	if state == "pending" && now.Sub(first) >= settle {
		state, opened = "open", true
	}
	openSeq := "open_seq"
	if opened {
		openSeq = "(SELECT coalesce(max(open_seq), 0) + 1 FROM findings)"
	}
	if old.Seq == 0 {
		_, err = q.Exec(`INSERT INTO findings (kind, operation, resource_id, other_id, transaction_id, operation_id, state, open_seq,
			first_seen, last_seen, decision, decided_by, decided_at, undo_transaction)
			VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?, '', '', 0, '')`,
			f.Kind, f.Operation, f.ResourceID, f.OtherID, f.TransactionID, f.OperationID, "pending", first.UnixNano(), now.UnixNano())
		if err == nil {
			err = q.QueryRow(`SELECT seq FROM findings WHERE kind = ? AND operation = ? AND resource_id = ?`, f.Kind, f.Operation, f.ResourceID).Scan(&old.Seq)
		}
		if err != nil {
			return false, err
		}
	}
	if _, err = q.Exec(`UPDATE findings SET state = ?, open_seq = `+openSeq+`, other_id = ?, transaction_id = ?, operation_id = ?, matched_by = ?,
		first_seen = ?, last_seen = ? WHERE seq = ?`,
		state, f.OtherID, f.TransactionID, f.OperationID, f.MatchedBy, first.UnixNano(), now.UnixNano(), old.Seq); err != nil {
		return false, err
	}
	return opened, q.Commit()
}

// NotSighted marks the open and pending findings of a kind and operation that
// sweep no longer saw as gone.
func (s *Store) NotSighted(kind, operation string, seen []string, now time.Time) error {
	q, err := s.begin()
	if err != nil {
		return err
	}
	defer q.Rollback()
	var gone []int64
	if err := scan(q, func(row *sql.Rows) error {
		var seq int64
		var id string
		if err := row.Scan(&seq, &id); err != nil {
			return err
		}
		if !slices.Contains(seen, id) {
			gone = append(gone, seq)
		}
		return nil
	}, `SELECT seq, resource_id FROM findings WHERE kind = ? AND operation = ? AND state IN ('open', 'pending')`, kind, operation); err != nil {
		return err
	}
	for _, seq := range gone {
		if _, err := q.Exec(`UPDATE findings SET state = 'gone', last_seen = ? WHERE seq = ?`, now.UnixNano(), seq); err != nil {
			return err
		}
	}
	return q.Commit()
}

type FindingFilter struct {
	States []string // any of them, or all when empty
	Limit  int
	Offset int
}

// Findings returns open ones first, then the newest, and how many match.
func (s *Store) Findings(f FindingFilter) (out []Finding, total int, err error) {
	states := "?1 = 0"
	args := []any{len(f.States)}
	for _, st := range f.States {
		args = append(args, st)
		states += " OR state = ?" + itoa(len(args))
	}
	if err := s.db.QueryRow(`SELECT count(*) FROM findings WHERE `+states, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	out = []Finding{}
	n := len(args)
	err = scan(s.db, func(row *sql.Rows) error {
		f, err := scanFinding(row)
		out = append(out, f)
		return err
	}, `SELECT `+findingColumns+` FROM findings WHERE (`+states+`)
		ORDER BY CASE state WHEN 'open' THEN 0 ELSE 1 END, seq DESC LIMIT ?`+itoa(n+1)+` OFFSET ?`+itoa(n+2),
		append(args, f.Limit, f.Offset)...)
	return out, total, err
}

func (s *Store) Finding(seq int64) (*Finding, error) {
	f, err := scanFinding(s.db.QueryRow(`SELECT `+findingColumns+` FROM findings WHERE seq = ?`, seq))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoFinding
	}
	return &f, err
}

// FindingsAfter returns findings in the order they opened, after a position
// in that order. Some may since have been decided or be gone.
func (s *Store) FindingsAfter(openSeq int64, limit int) ([]Finding, error) {
	var out []Finding
	err := scan(s.db, func(row *sql.Rows) error {
		f, err := scanFinding(row)
		out = append(out, f)
		return err
	}, `SELECT `+findingColumns+` FROM findings WHERE open_seq > ? ORDER BY open_seq LIMIT ?`, openSeq, limit)
	return out, err
}

// DecideFinding records a person's decision about an open finding, with an
// entry in the audit log. undoTx is the transaction that undoes it, if any.
func (s *Store) DecideFinding(seq int64, decision, by, undoTx string, now time.Time) error {
	q, err := s.begin()
	if err != nil {
		return err
	}
	defer q.Rollback()
	if err := resolve(q, seq, decision, by, undoTx, now); err != nil {
		return err
	}
	return q.Commit()
}

// CreateUndo returns a function like Create that also records the decision to
// undo a finding. Both are saved, or neither: nothing runs for a finding that
// is no longer open.
func (s *Store) CreateUndo(seq int64, by string, now time.Time) func(*engine.Transaction, []engine.Event, time.Time) error {
	return func(tx *engine.Transaction, events []engine.Event, due time.Time) error {
		return s.write(tx, events, due, func(q dbtx, data string) error {
			if err := resolve(q, seq, "undo", by, tx.ID, now); err != nil {
				return err
			}
			return insert(q, tx, due, data)
		})
	}
}

func resolve(q dbtx, seq int64, decision, by, undoTx string, now time.Time) error {
	f, err := scanFinding(q.QueryRow(`SELECT `+findingColumns+` FROM findings WHERE seq = ?`, seq))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNoFinding
	}
	if err != nil {
		return err
	}
	if f.State != "open" {
		return ErrDecided
	}
	if _, err := q.Exec(`UPDATE findings SET state = 'resolved', decision = ?, decided_by = ?, decided_at = ?, undo_transaction = ? WHERE seq = ?`,
		decision, by, now.UnixNano(), undoTx, seq); err != nil {
		return err
	}
	data := map[string]any{"finding": seq, "kind": f.Kind, "resource": f.ResourceID}
	return writeAudit(q, AuditEntry{Time: now, By: by, Type: "sweep." + decision, TransactionID: undoTx, Operation: f.Operation, Data: data})
}

// Reopen brings back a finding whose undo did not help. It keeps the
// transaction that tried.
func (s *Store) Reopen(seq int64, now time.Time) error {
	return s.one(`UPDATE findings SET state = 'open', open_seq = (SELECT max(open_seq) + 1 FROM findings), last_seen = ?,
		decision = '', decided_by = '', decided_at = 0 WHERE seq = ? AND state = 'resolved' AND decision = 'undo'`, now.UnixNano(), seq)
}

// CloseDuplicates marks the findings about duplicates of a recorded resource
// as gone, except one.
func (s *Store) CloseDuplicates(operation, recorded, except string, now time.Time) error {
	return s.one(`UPDATE findings SET state = 'gone', last_seen = ? WHERE kind = 'duplicate' AND operation = ? AND other_id = ?
		AND resource_id <> ? AND state IN ('open', 'pending')`, now.UnixNano(), operation, recorded, except)
}

// SeenAfterUndo notes that something is still, or again, there after its undo
// was done. From now on its age counts from here.
func (s *Store) SeenAfterUndo(seq int64, now time.Time) error {
	return s.one(`UPDATE findings SET first_seen = ?, last_seen = ? WHERE seq = ? AND state = 'resolved'`, now.UnixNano(), now.UnixNano(), seq)
}

// CurrentFindings returns what is known about these operations and not gone,
// by resource.
func (s *Store) CurrentFindings(operations ...string) (map[string][]Finding, error) {
	out := map[string][]Finding{}
	for _, operation := range operations {
		if err := scan(s.db, func(row *sql.Rows) error {
			f, err := scanFinding(row)
			out[f.ResourceID] = append(out[f.ResourceID], f)
			return err
		}, `SELECT `+findingColumns+` FROM findings WHERE operation = ? AND state <> 'gone'`, operation); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func itoa(n int) string { return strconv.Itoa(n) }

// Gone marks the open and pending findings of these kinds about one resource
// as gone, when sweep found it as recorded. An acknowledged one goes too: what
// was missing is back, and can go missing again.
func (s *Store) Gone(kinds []string, operation, id string, now time.Time) error {
	q, err := s.begin()
	if err != nil {
		return err
	}
	defer q.Rollback()
	for _, kind := range kinds {
		if _, err := q.Exec(`UPDATE findings SET state = 'gone', last_seen = ?, decision = '', decided_by = '', decided_at = 0
			WHERE kind = ? AND operation = ? AND resource_id = ? AND (state IN ('open', 'pending') OR decision = 'acknowledge')`,
			now.UnixNano(), kind, operation, id); err != nil {
			return err
		}
	}
	return q.Commit()
}
