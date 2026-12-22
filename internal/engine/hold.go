package engine

import "time"

// Hold says who stopped the client that owns the transaction, or "" when nobody
// did. It can be called again at any time.
func Hold(tx *Transaction, by string, now time.Time) {
	if tx.State.Final() || tx.HeldBy == by {
		return
	}
	tx.HeldBy = by
	if by == "" {
		// The agent could not work during the stop, so that time was not idle.
		tx.LastActivity, tx.Reason = now, ""
	}
}

// held reports whether forward requests have to wait. Undoing goes on.
func (tx *Transaction) held() bool { return tx.HeldBy != "" && !tx.undoing() }
