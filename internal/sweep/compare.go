package sweep

import (
	"time"

	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/store"
)

// recheck compares a recorded resource with what its check found. It returns
// the kind of finding, the ID it is about and, for a duplicate, the recorded
// ID; an empty kind means all is as recorded.
func recheck(state, recorded string, found bool, foundID string) (kind, id, other string) {
	switch {
	case state == "live" && !found:
		return "missing", recorded, ""
	case state == "live" && foundID != "" && foundID != recorded:
		return "duplicate", foundID, recorded
	case state == "undone" && found && (foundID == "" || foundID == recorded):
		return "still_there", recorded, ""
	}
	return "", "", ""
}

// skip reports whether a resource cannot be checked now: its transaction is
// gone, erased or still running, or the work may still be on its way.
func skip(r store.Resource, tx *engine.Transaction, now time.Time, settle time.Duration) bool {
	return tx == nil || !tx.ErasedAt.IsZero() || !tx.State.Final() || now.Sub(r.UpdatedAt) < settle
}
