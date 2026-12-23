package store

import (
	"database/sql"
	"errors"
	"time"
)

// Everyone is the client of a stop that holds for all clients.
const Everyone = "*"

// SweepOwner owns the transactions that undo what sweep found. A stop of
// everyone leaves them alone, because a person asked for them.
const SweepOwner = "sweep"

var ErrNotStopped = errors.New("the client is not stopped")

// Stop holds the forward work of a client.
type Stop struct {
	Client string    `json:"client"`
	By     string    `json:"by"`
	Reason string    `json:"reason,omitempty"`
	At     time.Time `json:"at"`
}

func (s *Store) Stops() ([]Stop, error) {
	var out []Stop
	err := scan(s.db, func(row *sql.Rows) error {
		var st Stop
		var at int64
		if err := row.Scan(&st.Client, &st.By, &st.Reason, &at); err != nil {
			return err
		}
		st.At = time.Unix(0, at).UTC()
		out = append(out, st)
		return nil
	}, `SELECT client, stopped_by, reason, at FROM stops ORDER BY client`)
	return out, err
}

// SetStop stops a client. One that is already stopped stays as it is.
func (s *Store) SetStop(st Stop) error {
	q, err := s.begin()
	if err != nil {
		return err
	}
	defer q.Rollback()
	res, err := q.Exec(`INSERT INTO stops (client, stopped_by, reason, at) VALUES (?, ?, ?, ?) ON CONFLICT (client) DO NOTHING`,
		st.Client, st.By, st.Reason, st.At.UnixNano())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	return finishStop(q, "client.stopped", st)
}

// LiftStop lets a client go on. Lifting the stop of everyone leaves those of
// single clients.
func (s *Store) LiftStop(client, by string, now time.Time) error {
	q, err := s.begin()
	if err != nil {
		return err
	}
	defer q.Rollback()
	st := Stop{Client: client, By: by, At: now}
	err = q.QueryRow(`DELETE FROM stops WHERE client = ? RETURNING reason`, client).Scan(&st.Reason)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotStopped
	}
	if err != nil {
		return err
	}
	return finishStop(q, "client.started", st)
}

// finishStop records the change and makes the unfinished transactions due, so
// that the runner looks at them again, also after a crash.
func finishStop(q dbtx, typ string, st Stop) error {
	if err := writeAudit(q, AuditEntry{Time: st.At, By: st.By, Type: typ,
		Data: map[string]any{"client": st.Client, "reason": st.Reason}}); err != nil {
		return err
	}
	if _, err := q.Exec(`UPDATE transactions SET due_at = ?1 WHERE final = 0 AND (owner = ?2 OR ?2 = ?3 AND owner <> ?4)`,
		st.At.UnixNano(), st.Client, Everyone, SweepOwner); err != nil {
		return err
	}
	return q.Commit()
}
