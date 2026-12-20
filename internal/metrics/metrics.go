// Package metrics shows Prometheus how makegood is doing.
package metrics

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/alpkeskin/makegood/internal/catalog"
	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/executor"
	"github.com/alpkeskin/makegood/internal/notify"
	"github.com/alpkeskin/makegood/internal/store"
)

type call struct{ operation, outcome string }

type total struct {
	count   int
	seconds float64
}

// Calls counts what other systems answered since the start.
type Calls struct {
	next executor.Executor
	mu   sync.Mutex
	done map[call]total
}

func Count(next executor.Executor) *Calls { return &Calls{next: next, done: map[call]total{}} }

func (c *Calls) Do(ctx context.Context, what catalog.Call) engine.Result {
	start := time.Now()
	res := c.next.Do(ctx, what)
	c.mu.Lock()
	defer c.mu.Unlock()
	k := call{what.Def.Name, string(res.Outcome)}
	t := c.done[k]
	c.done[k] = total{t.count + 1, t.seconds + time.Since(start).Seconds()}
	return res
}

// Handler writes the Prometheus text format.
func Handler(st *store.Store, calls *Calls, n *notify.Notifier, version string, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		states, err := st.Count(store.ListFilter{})
		var since time.Time
		if err == nil {
			since, err = st.WaitingSince()
		}
		if err != nil {
			log.Error("metrics", "error", err)
			http.Error(w, "the database cannot be read", http.StatusInternalServerError)
			return
		}
		var b strings.Builder
		family := func(name, kind, help string) { fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, kind) }

		family("makegood_build_info", "gauge", "The running version.")
		fmt.Fprintf(&b, "makegood_build_info{version=%s} 1\n", quote(version))

		family("makegood_transactions", "gauge", "Transactions by state.")
		for _, s := range engine.TxStates() {
			fmt.Fprintf(&b, "makegood_transactions{state=%s} %d\n", quote(strings.ToLower(string(s))), states[s])
		}
		family("makegood_oldest_question_seconds", "gauge", "How long the longest waiting transaction has waited for a person. 0 for none.")
		age := 0.0
		if !since.IsZero() {
			age = max(0, time.Since(since).Seconds())
		}
		fmt.Fprintf(&b, "makegood_oldest_question_seconds %.0f\n", age)

		calls.mu.Lock()
		keys := make([]call, 0, len(calls.done))
		for k := range calls.done {
			keys = append(keys, k)
		}
		slices.SortFunc(keys, func(a, b call) int {
			return strings.Compare(a.operation+"\n"+a.outcome, b.operation+"\n"+b.outcome)
		})
		family("makegood_calls_total", "counter", "Finished calls to other systems by outcome.")
		for _, k := range keys {
			fmt.Fprintf(&b, "makegood_calls_total{operation=%s,outcome=%s} %d\n", quote(k.operation), quote(k.outcome), calls.done[k].count)
		}
		family("makegood_calls_seconds_total", "counter", "Time spent in those calls.")
		for _, k := range keys {
			fmt.Fprintf(&b, "makegood_calls_seconds_total{operation=%s,outcome=%s} %.3f\n", quote(k.operation), quote(k.outcome), calls.done[k].seconds)
		}
		calls.mu.Unlock()

		family("makegood_notification_failures", "gauge", "Failed attempts in a row per channel. 0 when the last one worked.")
		for _, c := range n.Status() {
			fmt.Fprintf(&b, "makegood_notification_failures{channel=%s} %d\n", quote(c.Name), c.Failures)
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = w.Write([]byte(b.String()))
	})
}

func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s) + `"`
}
