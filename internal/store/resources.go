package store

import (
	"database/sql"
	"encoding/json"
	"slices"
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

// savedIDOutput finds the ID output of an operation accepted before version
// 0.3 in the definition that was saved with it.
func savedIDOutput(op *engine.Operation) string {
	var d struct {
		Main struct {
			Check struct {
				Found string `json:"found"`
			} `json:"check"`
		} `json:"main"`
	}
	if json.Unmarshal(op.Definition, &d) != nil {
		return ""
	}
	name, _ := strings.CutPrefix(d.Main.Check.Found, "output.")
	return name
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
		state := map[engine.OpState]string{engine.OpSucceeded: "live", engine.OpCompensating: "live",
			engine.OpCompensationFailed: "live", engine.OpCompensated: "undone"}[op.State]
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
// longest ago first. Without the details of its transaction a resource cannot
// be checked, so those that retention erased are left out.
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
	}, `SELECT r.name, r.id, r.transaction_id, r.operation_id, r.state, r.updated_at, r.checked_at FROM resources AS r
		JOIN transactions AS t ON t.id = r.transaction_id
		WHERE r.name = ? AND t.erased = 0 ORDER BY r.checked_at, r.transaction_id, r.operation_id LIMIT ?`, name, limit)
	return out, err
}

// Checked records when sweep last looked at a resource.
func (s *Store) Checked(r Resource, at time.Time) error {
	return s.one(`UPDATE resources SET checked_at = ? WHERE transaction_id = ? AND operation_id = ?`,
		at.UnixNano(), r.TransactionID, r.OperationID)
}

// KnownIDs is every ID that makegood ever created with these operations, and
// whether it is live. An ID can come back when names serve as IDs.
func (s *Store) KnownIDs(names ...string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, name := range names {
		if err := scan(s.db, func(row *sql.Rows) error {
			var id string
			var live bool
			if err := row.Scan(&id, &live); err != nil {
				return err
			}
			out[id] = out[id] || live
			return nil
		}, `SELECT id, max(CASE state WHEN 'live' THEN 1 ELSE 0 END) FROM resources WHERE name = ? GROUP BY id`, name); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// KnownID reports whether makegood ever created this ID with one of these
// operations, and whether it is live.
func (s *Store) KnownID(id string, names ...string) (recorded, live bool, err error) {
	for _, name := range names {
		var n, l int
		if err := s.db.QueryRow(`SELECT count(*), coalesce(max(CASE state WHEN 'live' THEN 1 ELSE 0 END), 0) FROM resources
			WHERE name = ? AND id = ?`, name, id).Scan(&n, &l); err != nil {
			return false, false, err
		}
		recorded, live = recorded || n > 0, live || l > 0
	}
	return recorded, live, nil
}

// MaybeMade reports whether an operation made something, or may have, that no
// record names: its outcome is open, or its reply lacked the ID.
func MaybeMade(op *engine.Operation) bool {
	switch op.State {
	case engine.OpRunning, engine.OpRetryWait, engine.OpUnknown:
		return true
	case engine.OpSucceeded, engine.OpCompensating, engine.OpCompensationFailed:
		return resourceID(op) == ""
	}
	return false
}

const unnamed = `o.state IN ('SUCCEEDED', 'COMPENSATING', 'COMPENSATION_FAILED') AND NOT EXISTS
	(SELECT 1 FROM resources AS r WHERE r.transaction_id = o.transaction_id AND r.operation_id = o.id)`

// Unsettled lists the transactions that are not over and in which one of these
// operations is MaybeMade.
func (s *Store) Unsettled(names ...string) ([]string, error) {
	return s.withOperation(`t.final = 0 AND (o.state IN ('RUNNING', 'RETRY_WAIT', 'UNKNOWN') OR `+unnamed+`)`, names)
}

// Unnamed lists the transactions that ended without the ID of what one of
// these operations made, such as when a person did not know it.
func (s *Store) Unnamed(names ...string) ([]string, error) {
	return s.withOperation(`t.final = 1 AND t.erased = 0 AND `+unnamed, names)
}

func (s *Store) withOperation(where string, names []string) ([]string, error) {
	var out []string
	for _, name := range names {
		ids, err := s.ids(`SELECT DISTINCT o.transaction_id FROM operations AS o JOIN transactions AS t ON t.id = o.transaction_id
			WHERE o.name = ? AND `+where, name)
		if err != nil {
			return nil, err
		}
		out = append(out, ids...)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// MakerNames lists every operation name with a record or with open work,
// whether or not the catalog still has it.
func (s *Store) MakerNames() ([]string, error) {
	return s.ids(`SELECT DISTINCT name FROM resources UNION
		SELECT DISTINCT o.name FROM operations AS o JOIN transactions AS t ON t.id = o.transaction_id WHERE t.final = 0`)
}
