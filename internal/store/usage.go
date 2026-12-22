package store

import (
	"database/sql"
	"encoding/json"

	"github.com/alpkeskin/makegood/internal/engine"
)

// Usage returns what counts towards the limits of a client on a day, which is
// written like 2026-12-22 and is one in UTC.
func (s *Store) Usage(client, day string) ([]engine.Usage, error) {
	return usage(s.db, client, day, "", "")
}

// usage leaves out the row of one operation.
func usage(q querier, client, day, txID, opID string) ([]engine.Usage, error) {
	var out []engine.Usage
	err := scan(q, func(row *sql.Rows) error {
		var u engine.Usage
		var amounts string
		if err := row.Scan(&u.Operation, &amounts); err != nil {
			return err
		}
		out = append(out, u)
		return json.Unmarshal([]byte(amounts), &out[len(out)-1].Amounts)
	}, `SELECT operation, amounts FROM usage WHERE client = ? AND day = ? AND NOT (transaction_id = ? AND operation_id = ?)
		ORDER BY transaction_id, operation_id`, client, day, txID, opID)
	return out, err
}

// writeUsage gives back what had no effect, then takes what the first sends in
// this write need. Nothing else looks at limits, so that a result can always be
// saved.
func writeUsage(q dbtx, tx *engine.Transaction) error {
	for i := range tx.Operations {
		if op := &tx.Operations[i]; op.FreesLimit() {
			if _, err := q.Exec(`DELETE FROM usage WHERE transaction_id = ? AND operation_id = ?`, tx.ID, op.ID); err != nil {
				return err
			}
		}
	}
	// shortcut: every first send reads the client's whole day, 15 ms for 10,000 rows; read it once per write when many start together
	for _, r := range tx.Reservations {
		used, err := usage(q, r.Client, r.Day, tx.ID, r.OperationID)
		if err != nil {
			return err
		}
		if err := r.Fits(used); err != nil {
			return err
		}
		if r.AskOnly {
			continue
		}
		amounts, err := json.Marshal(r.Amounts)
		if err != nil {
			return err
		}
		if _, err := q.Exec(`INSERT INTO usage (transaction_id, operation_id, client, day, operation, amounts) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (transaction_id, operation_id) DO UPDATE SET client = excluded.client, day = excluded.day,
				operation = excluded.operation, amounts = excluded.amounts`,
			tx.ID, r.OperationID, r.Client, r.Day, r.Operation, string(amounts)); err != nil {
			return err
		}
	}
	return nil
}
