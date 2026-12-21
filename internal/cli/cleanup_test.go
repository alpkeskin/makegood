package cli

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/store"
	"github.com/alpkeskin/makegood/internal/testpg"
)

func TestCleanUpRemovesOnlyWhatIsOldEnough(t *testing.T) {
	st, err := store.Open(testpg.Database(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for id, days := range map[string]int{"recent": 2, "old": 10} {
		at := time.Now().UTC().AddDate(0, 0, -days)
		tx, err := engine.New(id, engine.Options{}, nil, at)
		if err != nil {
			t.Fatal(err)
		}
		if err := engine.Cancel(tx, "bot", at); err != nil {
			t.Fatal(err)
		}
		engine.Decide(tx, at, nil)
		if err := st.Create(tx, tx.TakeEvents(), time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	once, cancel := context.WithCancel(context.Background())
	cancel() // it still makes one pass
	erased := func(id string) bool {
		tx, err := st.Load(id)
		if err != nil {
			t.Fatal(err)
		}
		return !tx.ErasedAt.IsZero()
	}
	cleanUp(once, st, 0, slog.New(slog.DiscardHandler))
	if erased("old") {
		t.Fatal("0 days must keep everything")
	}
	cleanUp(once, st, 5, slog.New(slog.DiscardHandler))
	if erased("recent") || !erased("old") {
		t.Errorf("recent erased: %v, old erased: %v", erased("recent"), erased("old"))
	}
}
