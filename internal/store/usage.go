package store

import (
	"database/sql"
	"encoding/json"

	"github.com/alpkeskin/makegood/internal/engine"
)

// Usage returns what counts towards the limits of a client on a day, which is
// written like 2026-12-22 and is one in UTC.
func (s *Store) Usage(client, day string) ([]engine.Usage, error) {
	return usage(s.db, client, day)
}

func usage(q querier, client, day string) ([]engine.Usage, error) {
	var out []engine.Usage
	err := scan(q, func(row *sql.Rows) error {
		var u engine.Usage
		var amounts string
		if err := row.Scan(&u.Operation, &amounts); err != nil {
			return err
		}
		out = append(out, u)
		return json.Unmarshal([]byte(amounts), &out[len(out)-1].Amounts)
	}, `SELECT operation, amounts FROM usage WHERE client = ? AND day = ? ORDER BY transaction_id, operation_id`, client, day)
	return out, err
}

// writeUsage gives back what had no effect, then takes what the first sends in
// this write need. Nothing else looks at limits, so that a result can always be
// saved.
func writeUsage(q dbtx, tx *engine.Transaction) error {
	free := func(opID string) error {
		_, err := q.Exec(`DELETE FROM usage WHERE transaction_id = ? AND operation_id = ?`, tx.ID, opID)
		return err
	}
	for i := range tx.Operations {
		if op := &tx.Operations[i]; op.FreesLimit() {
			if err := free(op.ID); err != nil {
				return err
			}
		}
	}
	for _, r := range tx.Reservations { // their own rows do not count against them
		if err := free(r.OperationID); err != nil {
			return err
		}
	}
	type clientDay struct{ client, day string }
	read := map[clientDay][]engine.Usage{} // once per write: many can start together, while everyone waits
	// shortcut: every start adds up the day again, 3 ms for 10,000 rows; keep running sums when 100 at once are too slow
	for _, r := range tx.Reservations {
		k := clientDay{r.Client, r.Day}
		used, ok := read[k]
		if !ok {
			var err error
			if used, err = usage(q, r.Client, r.Day); err != nil {
				return err
			}
			read[k] = used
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
		if _, err := q.Exec(`INSERT INTO usage (transaction_id, operation_id, client, day, operation, amounts) VALUES (?, ?, ?, ?, ?, ?)`,
			tx.ID, r.OperationID, r.Client, r.Day, r.Operation, string(amounts)); err != nil {
			return err
		}
		read[k] = append(used, r.Usage)
	}
	return nil
}
