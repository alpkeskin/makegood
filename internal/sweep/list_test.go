package sweep

import (
	"context"
	"encoding/json"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/alpkeskin/makegood/internal/engine"
)

var listYAML = strings.NewReplacer(
	`    check: { operation: server.find, input: { name: "${input.name}" }, found: output.id, settle: 1m }
`, `    check:
      operation: server.search
      input: { zone: a, after: "${sent.after}", before: "${sent.before}" }
      list: { items: output.items, more: output.more, match: { name: "${input.name}" }, output: { id: id } }
      found: output.id
      settle: 1m
`, `    inventory: { operation: server.list, items: output.items, id: id, match: { name: name } }
`, "", `  server.find:
`, `  server.search:
    effect: none
    input: { properties: { zone: {}, after: {}, before: {} } }
    request: { method: GET, url: CLOUD/servers }
    output: { items: "${response.items}", more: "${response.more}" }
  server.find:
`).Replace(catalogYAML)

// sentAt records a server whose request went out at a time.
func (w *world) sentAt(id, name string, at time.Time, op engine.OpState, tx engine.TxState) {
	w.t.Helper()
	w.record(id, name, op, tx)
	w.edit("tx_"+name+id, func(_ *engine.Transaction, o *engine.Operation) {
		o.Forward.Attempts = []engine.Attempt{{ID: "s/f1", StartedAt: at, EndedAt: at}}
	})
}

func TestSweepWithListChecks(t *testing.T) {
	w := newWorldWith(t, listYAML)
	at := time.Now()
	w.sentAt("srv_1", "a", at, engine.OpSucceeded, engine.Completed)
	w.sentAt("srv_2", "gone", at, engine.OpSucceeded, engine.Completed)
	w.sentAt("srv_3", "twice", at, engine.OpSucceeded, engine.Completed)
	w.cloud.add("srv_1", "a")
	w.cloud.add("srv_9", "twice") // the newest first, as many services do
	w.cloud.add("srv_3", "twice")
	r := w.sw.Pass(context.Background())
	got := w.findings()
	if len(r.Errors) != 0 || len(got) != 2 || got["srv_2"].Kind != "missing" || got["srv_9"].Kind != "duplicate" || got["srv_9"].OtherID != "srv_3" || got["srv_9"].MatchedBy != "check" {
		t.Errorf("%v %+v", r.Errors, got)
	}
}

// The times in a check's input always differ. What was asked for counts.
func TestTheSameRequestWithListChecks(t *testing.T) {
	w := newWorldWith(t, listYAML)
	for i, name := range []string{"a", "b", "c"} {
		w.sentAt("", name, time.Now().Add(time.Duration(i)*time.Hour), engine.OpUnknown, engine.RequiresAttention)
	}
	w.edit("tx_c", func(_ *engine.Transaction, o *engine.Operation) { o.Input = json.RawMessage(`{"name":"a"}`) })
	in, err := w.sw.inputs([]string{"tx_a", "tx_b", "tx_c"}, []string{"server.create"})
	if err != nil || len(in) != 3 {
		t.Fatal(in, err)
	}
	if a, b, again := texts(in[0].input), texts(in[1].input), texts(in[2].input); !maps.Equal(a, again) || maps.Equal(a, b) || len(a) == 0 {
		t.Errorf("%v %v %v", a, b, again)
	}
}
