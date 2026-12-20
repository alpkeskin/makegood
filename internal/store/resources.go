package store

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/alpkeskin/makegood/internal/engine"
)

// Resource is something an operation created, named by the output that its
// check looks for. It stays after retention erased the transaction's details.
type Resource struct {
	Name          string    `json:"operation"`
	ID            string    `json:"id"`
	TransactionID string    `json:"transaction_id"`
	OperationID   string    `json:"operation_id"`
	State         string    `json:"state"` // live or undone
	UpdatedAt     time.Time `json:"updated_at"`
	CheckedAt     time.Time `json:"checked_at,omitzero"`
}

// resourceID is the value of the operation's ID output, or empty.
func resourceID(op *engine.Operation) string {
	if op.IDOutput == "" || len(op.Output) == 0 {
		return ""
	}
	var out map[string]json.RawMessage
	if json.Unmarshal(op.Output, &out) != nil {
		return ""
	}
	raw := out[op.IDOutput]
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	if v := strings.TrimSpace(string(raw)); v != "null" && v != "false" {
		return v // a number
	}
	return ""
}

func writeResources(q dbtx, tx *engine.Transaction) error {
	now := time.Now().UnixNano()
	for i := range tx.Operations {
		op := &tx.Operations[i]
		state := map[engine.OpState]string{engine.OpSucceeded: "live", engine.OpCompensated: "undone"}[op.State]
		id := resourceID(op)
		if state == "" || id == "" {
			continue
		}
		if _, err := q.Exec(`INSERT INTO resources (name, id, transaction_id, operation_id, state, updated_at) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (transaction_id, operation_id) DO UPDATE SET state = excluded.state, updated_at = excluded.updated_at
			WHERE resources.state <> excluded.state`, op.Name, id, tx.ID, op.ID, state, now); err != nil {
			return err
		}
	}
	return nil
}

// Resources returns up to limit resources of an operation, the ones checked
// longest ago first.
func (s *Store) Resources(name string, limit int) ([]Resource, error) {
	var out []Resource
	err := scan(s.db, func(row *sql.Rows) error {
		var r Resource
		var updated, checked int64
		if err := row.Scan(&r.Name, &r.ID, &r.TransactionID, &r.OperationID, &r.State, &updated, &checked); err != nil {
			return err
		}
		r.UpdatedAt = time.Unix(0, updated).UTC()
		if checked != 0 {
			r.CheckedAt = time.Unix(0, checked).UTC()
		}
		out = append(out, r)
		return nil
	}, `SELECT name, id, transaction_id, operation_id, state, updated_at, checked_at FROM resources
		WHERE name = ? ORDER BY checked_at, transaction_id, operation_id LIMIT ?`, name, limit)
	return out, err
}

// Checked records when sweep last looked at a resource.
func (s *Store) Checked(r Resource, at time.Time) error {
	return s.one(`UPDATE resources SET checked_at = ? WHERE transaction_id = ? AND operation_id = ?`,
		at.UnixNano(), r.TransactionID, r.OperationID)
}

// KnownIDs is every ID that makegood ever created with this operation, undone
// or not.
func (s *Store) KnownIDs(name string) (map[string]bool, error) {
	ids, err := s.ids(`SELECT id FROM resources WHERE name = ?`, name)
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, err
}
