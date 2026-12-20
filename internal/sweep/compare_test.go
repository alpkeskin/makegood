package sweep

import (
	"testing"
	"time"

	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/store"
)

func TestRecheck(t *testing.T) {
	for _, tc := range []struct {
		state, recorded string
		found           bool
		foundID         string
		kind, id, other string
	}{
		{"live", "srv_1", true, "srv_1", "", "", ""},
		{"live", "srv_1", false, "", "missing", "srv_1", ""},
		{"live", "srv_1", true, "srv_2", "duplicate", "srv_2", "srv_1"},
		{"undone", "srv_1", true, "srv_1", "still_there", "srv_1", ""},
		{"undone", "srv_1", true, "", "still_there", "srv_1", ""},
		{"undone", "srv_1", true, "srv_7", "", "", ""}, // the name is used again, by something else
		{"undone", "srv_1", false, "", "", "", ""},
	} {
		kind, id, other := recheck(tc.state, tc.recorded, tc.found, tc.foundID)
		if kind != tc.kind || id != tc.id || other != tc.other {
			t.Errorf("%+v: got %q %q %q", tc, kind, id, other)
		}
	}
}

func TestSkip(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	old := store.Resource{UpdatedAt: now.Add(-time.Hour)}
	done := &engine.Transaction{State: engine.Completed}
	running := &engine.Transaction{State: engine.Running}
	erased := &engine.Transaction{State: engine.Completed, ErasedAt: now}
	for name, tc := range map[string]struct {
		r    store.Resource
		tx   *engine.Transaction
		skip bool
	}{
		"ready":                 {old, done, false},
		"not final":             {old, running, true},
		"erased":                {old, erased, true},
		"younger than settle":   {store.Resource{UpdatedAt: now.Add(-time.Minute)}, done, true},
		"exactly settle ago":    {store.Resource{UpdatedAt: now.Add(-2 * time.Minute)}, done, false},
		"transaction not found": {old, nil, true},
	} {
		if got := skip(tc.r, tc.tx, now, 2*time.Minute); got != tc.skip {
			t.Errorf("%s: skip %v", name, got)
		}
	}
}
