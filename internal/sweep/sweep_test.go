package sweep

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alpkeskin/makegood/internal/catalog"
	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/executor"
	"github.com/alpkeskin/makegood/internal/store"
	"github.com/alpkeskin/makegood/internal/testpg"
)

// cloud is a small service with servers, for sweep to look at.
type cloud struct {
	mu      sync.Mutex
	servers []server
	broken  string // a body for the list, in place of the servers
	denied  bool
}

type server struct{ ID, Name string }

func (c *cloud) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.denied:
		w.WriteHeader(http.StatusUnauthorized)
	case r.Method == "GET" && r.URL.Query().Has("name"):
		items := []map[string]string{}
		for _, s := range c.servers {
			if s.Name == r.URL.Query().Get("name") {
				items = append(items, map[string]string{"id": s.ID, "name": s.Name})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "more": false})
	case r.Method == "GET":
		if c.broken != "" {
			io.WriteString(w, c.broken)
			return
		}
		items := []map[string]string{}
		for _, s := range c.servers {
			items = append(items, map[string]string{"id": s.ID, "name": s.Name})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "more": false})
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (c *cloud) add(id, name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.servers = append(c.servers, server{id, name})
}

const catalogYAML = `operations:
  server.create:
    effect: compensatable
    input: { required: [name], properties: { name: { type: string } } }
    request: { method: POST, url: CLOUD/servers, json: { name: "${input.name}" } }
    output: { id: "${response.id}" }
    check: { operation: server.find, input: { name: "${input.name}" }, found: output.id, settle: 1m }
    compensate: { operation: server.delete, input: { id: "${output.id}" } }
    inventory: { operation: server.list, items: output.items, id: id, match: { name: name } }
  server.find:
    effect: none
    input: { required: [name], properties: { name: { type: string } } }
    request: { method: GET, url: "CLOUD/servers?name=${input.name}" }
    output: { id: "${response.items.0.id}" }
  server.list:
    effect: none
    request: { method: GET, url: "CLOUD/servers?tag=makegood" }
    output: { items: "${response.items}" }
  server.delete:
    effect: irreversible
    safe_to_repeat: true
    input: { required: [id], properties: { id: { type: string } } }
    request: { method: DELETE, url: "CLOUD/servers/${input.id}" }
`

type world struct {
	t     *testing.T
	cloud *cloud
	st    *store.Store
	c     *catalog.Catalog
	now   time.Time
	op    string    // what record makes; server.create when empty
	sent  time.Time // when recorded operations without an outcome were sent; the real time when zero
	sw    *Sweeper
}

func newWorld(t *testing.T) *world { return newWorldWith(t, catalogYAML) }

func newWorldWith(t *testing.T, yaml string) *world {
	w := &world{t: t, cloud: &cloud{}, now: time.Now().Add(time.Hour)}
	srv := httptest.NewServer(w.cloud)
	t.Cleanup(srv.Close)
	path := filepath.Join(t.TempDir(), "catalog.yaml")
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(yaml, "CLOUD", srv.URL)), 0o600); err != nil {
		t.Fatal(err)
	}
	var err error
	if w.c, err = catalog.Load(path); err != nil {
		t.Fatal(err)
	}
	database := testpg.Database(t)
	if w.st, err = store.Open(database); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.st.Close() })
	w.sw = New(w.st, w.c, executor.NewHTTP(), Config{Every: time.Hour}, func() time.Time { return w.now }, slog.New(slog.DiscardHandler))
	return w
}

// record saves a finished transaction that created a server.
func (w *world) record(id, name string, op engine.OpState, tx engine.TxState) {
	w.t.Helper()
	o, err := w.c.Operation("s", cmp.Or(w.op, "server.create"), json.RawMessage(fmt.Sprintf(`{"name":%q}`, name)))
	if err != nil {
		w.t.Fatal(err)
	}
	t, err := engine.New("tx_"+name+id, engine.Options{Owner: "bot"}, []engine.Operation{o}, time.Now())
	if err != nil {
		w.t.Fatal(err)
	}
	t.Operations[0].State, t.State = op, tx
	if id != "" {
		t.Operations[0].Output = json.RawMessage(`{"id":"` + id + `"}`)
	} else {
		t.Operations[0].Forward.Attempts = []engine.Attempt{{ID: "s/f1", StartedAt: cmp.Or(w.sent, time.Now())}}
	}
	if err := w.st.Create(t, t.TakeEvents(), time.Time{}); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) findings() map[string]store.Finding {
	w.t.Helper()
	list, _, err := w.st.Findings(store.FindingFilter{Limit: 100})
	if err != nil {
		w.t.Fatal(err)
	}
	out := map[string]store.Finding{}
	for _, f := range list {
		out[f.ResourceID] = f
	}
	return out
}

func TestSweepFindsAllFour(t *testing.T) {
	w := newWorld(t)
	// a: settle was too short, and a second server with the same name exists
	w.record("srv_1", "a", engine.OpSucceeded, engine.Completed)
	w.cloud.add("srv_1", "a")
	w.cloud.add("srv_2", "a")
	// b: undone, but the delete did nothing
	w.record("srv_3", "b", engine.OpCompensated, engine.Compensated)
	w.cloud.add("srv_3", "b")
	// c: deleted behind makegood's back
	w.record("srv_4", "c", engine.OpSucceeded, engine.Completed)
	// d: made around makegood
	w.cloud.add("srv_5", "d")
	// e: its transaction is still running, and the server is not there yet
	w.record("srv_6", "e", engine.OpSucceeded, engine.Running)

	r := w.sw.Pass(context.Background())
	if len(r.Errors) > 0 {
		t.Fatalf("errors: %v", r.Errors)
	}
	got := w.findings()
	if got["srv_3"].Kind != "still_there" || got["srv_3"].State != "open" || got["srv_4"].Kind != "missing" || got["srv_4"].State != "open" {
		t.Errorf("re-check: %+v", got)
	}
	if got["srv_5"].State != "pending" || got["srv_2"].State != "pending" {
		t.Errorf("listed items open at the first sighting: %+v", got)
	}
	if _, ok := got["srv_6"]; ok {
		t.Error("a running transaction was reported")
	}

	w.now = w.now.Add(time.Minute)
	r = w.sw.Pass(context.Background())
	got = w.findings()
	if f := got["srv_2"]; f.Kind != "duplicate" || f.State != "open" || f.OtherID != "srv_1" || f.TransactionID != "tx_asrv_1" || f.MatchedBy != "inventory" {
		t.Errorf("duplicate: %+v", f)
	}
	if f := got["srv_5"]; f.Kind != "unknown" || f.State != "open" {
		t.Errorf("unknown: %+v", f)
	}
	if r.Opened != 2 || len(got) != 4 {
		t.Errorf("opened %d, findings %+v", r.Opened, got)
	}

	// srv_4 comes back, srv_5 goes away
	w.cloud.add("srv_4", "c")
	w.cloud.mu.Lock()
	w.cloud.servers = slices.DeleteFunc(w.cloud.servers, func(s server) bool { return s.ID == "srv_5" })
	w.cloud.mu.Unlock()
	w.now = w.now.Add(time.Minute)
	w.sw.Pass(context.Background())
	got = w.findings()
	if got["srv_4"].State != "gone" || got["srv_5"].State != "gone" {
		t.Errorf("not gone: %+v", got)
	}
}

func TestSweepWithABrokenList(t *testing.T) {
	for name, body := range map[string]string{
		"not a list": `{"items":{"id":"srv_1"}}`,
		"no ids":     `{"items":[{"name":"a"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.cloud.broken = body
			r := w.sw.Pass(context.Background())
			if len(r.Errors) != 1 || len(w.findings()) != 0 {
				t.Errorf("errors %v, findings %+v", r.Errors, w.findings())
			}
			if last := w.sw.Last(); len(last.Errors) != 1 || !last.At.Equal(w.now) {
				t.Errorf("last %+v", last)
			}
		})
	}
}

func (w *world) twice() Report {
	w.t.Helper()
	w.sw.Pass(context.Background())
	w.now = w.now.Add(2 * time.Minute)
	return w.sw.Pass(context.Background())
}

func (w *world) def() *catalog.Definition { d, _ := w.c.Get("server.create"); return d }

// noneOpen allows what sweep has only noted so far.
func (w *world) noneOpen() {
	w.t.Helper()
	for id, f := range w.findings() {
		if f.State != "pending" {
			w.t.Errorf("%s %s (recorded %s) is %s", f.Kind, id, f.OtherID, f.State)
		}
	}
}

func (w *world) none() {
	w.t.Helper()
	for _, f := range w.findings() {
		w.t.Errorf("%s %s (recorded %s) is %s", f.Kind, f.ResourceID, f.OtherID, f.State)
	}
}

func (w *world) remove(id string) {
	w.cloud.mu.Lock()
	defer w.cloud.mu.Unlock()
	w.cloud.servers = slices.DeleteFunc(w.cloud.servers, func(s server) bool { return s.ID == id })
}

// The check finds the first of the two for both; both are makegood's.
func TestTwoRecordedWithOneName(t *testing.T) {
	for _, inventory := range []bool{true, false} {
		w := newWorld(t)
		if !inventory {
			w.def().Inventory = nil
		}
		for _, id := range []string{"srv_1", "srv_2"} {
			w.record(id, "a", engine.OpSucceeded, engine.Completed)
			w.cloud.add(id, "a")
		}
		w.twice()
		w.none()
	}
}

// What an unsettled operation may have made is not a leftover.
func TestUnsettledIsNotReported(t *testing.T) {
	for _, match := range []bool{true, false} {
		w := newWorld(t)
		if !match {
			w.def().Inventory.Match = nil
		}
		w.record("", "a", engine.OpUnknown, engine.RequiresAttention)
		w.cloud.add("srv_1", "a")
		if r := w.twice(); len(r.Errors) == 0 {
			t.Error("nothing says that an item was held back")
		}
		w.noneOpen()
	}
}

func TestRecheckHoldsBackUnsettled(t *testing.T) {
	w := newWorld(t)
	w.def().Inventory = nil
	w.record("srv_2", "a", engine.OpSucceeded, engine.Completed)
	w.record("", "a", engine.OpUnknown, engine.RequiresAttention)
	w.cloud.add("srv_1", "a")
	w.cloud.add("srv_2", "a")
	w.twice()
	w.noneOpen()
}

func TestDuplicateWithoutMatchOpensOnce(t *testing.T) {
	w := newWorld(t)
	w.def().Inventory.Match = nil
	w.record("srv_1", "a", engine.OpSucceeded, engine.Completed)
	w.cloud.add("srv_0", "a")
	w.cloud.add("srv_1", "a")
	opened := 0
	for range 4 {
		opened += w.sw.Pass(context.Background()).Opened
		w.now = w.now.Add(2 * time.Minute)
	}
	got := w.findings()
	if f := got["srv_0"]; opened != 1 || len(got) != 1 || f.Kind != "duplicate" || f.State != "open" || f.MatchedBy != "check" {
		t.Errorf("opened %d times: %+v", opened, got)
	}
	w.remove("srv_0")
	w.sw.Pass(context.Background())
	if f := w.findings()["srv_0"]; f.State != "gone" {
		t.Errorf("removed, but %s", f.State)
	}
}

func TestDuplicateWithoutInventoryCloses(t *testing.T) {
	w := newWorld(t)
	w.def().Inventory = nil
	w.record("srv_1", "a", engine.OpSucceeded, engine.Completed)
	w.cloud.add("srv_0", "a")
	w.cloud.add("srv_1", "a")
	w.sw.Pass(context.Background())
	if f := w.findings()["srv_0"]; f.State != "open" {
		t.Fatalf("%+v", f)
	}
	w.remove("srv_0")
	w.sw.Pass(context.Background())
	if f := w.findings()["srv_0"]; f.State != "gone" {
		t.Errorf("removed, but %s", f.State)
	}
}

func TestCancelledPassKeepsItsPlace(t *testing.T) {
	w := newWorld(t)
	w.record("srv_1", "a", engine.OpSucceeded, engine.Completed)
	ctx, stop := context.WithCancel(context.Background())
	stop()
	w.sw.Pass(ctx)
	if rows, err := w.st.Resources("server.create", 10); err != nil || !rows[0].CheckedAt.IsZero() {
		t.Errorf("counted as checked: %+v %v", rows, err)
	}
}

// An undo that failed, or did nothing, brings the finding back.
func TestUndoThatDidNotHelp(t *testing.T) {
	for state, wait := range map[engine.TxState]bool{engine.Failed: false, engine.Completed: true, engine.RequiresAttention: false} {
		t.Run(string(state), func(t *testing.T) {
			w := newWorld(t)
			w.cloud.add("srv_9", "x")
			w.twice()
			f := w.findings()["srv_9"]
			undo, err := engine.New("tx_undo", engine.Options{Owner: "sweep"}, []engine.Operation{{ID: "undo", Name: "server.delete"}}, w.now)
			if err != nil {
				t.Fatal(err)
			}
			undo.State = state
			if undo.State.Final() {
				undo.CompletedAt = w.now
			}
			if err := w.st.CreateUndo(f.Seq, "ops", w.now)(undo, undo.TakeEvents(), time.Time{}); err != nil {
				t.Fatal(err)
			}
			if r := w.sw.Pass(context.Background()); r.Opened != 0 && wait {
				t.Error("reopened before settle, when the list may lag behind")
			}
			w.now = w.now.Add(2 * time.Minute)
			w.sw.Pass(context.Background())
			f = w.findings()["srv_9"]
			want := "open"
			if !state.Final() {
				want = "resolved" // still at work, or asking a person already
			}
			if f.State != want || f.UndoTransaction != "tx_undo" || want == "open" && f.Decision != "" {
				t.Errorf("%+v", f)
			}
		})
	}
}

func TestIgnoredStaysIgnored(t *testing.T) {
	w := newWorld(t)
	w.cloud.add("srv_0", "a")
	w.twice()
	if err := w.st.DecideFinding(w.findings()["srv_0"].Seq, "ignore", "ops", "", w.now); err != nil {
		t.Fatal(err)
	}
	w.record("srv_1", "a", engine.OpSucceeded, engine.Completed) // now it looks like a duplicate
	w.cloud.add("srv_1", "a")
	if r := w.twice(); r.Opened != 0 {
		t.Errorf("reported again: %+v", w.findings())
	}
}

// Two operations make the same kind of thing and share the list.
func TestOperationsThatShareAList(t *testing.T) {
	w := newWorldWith(t, catalogYAML+`  server.clone:
    effect: compensatable
    input: { required: [name], properties: { name: { type: string } } }
    request: { method: POST, url: CLOUD/clone, json: { name: "${input.name}" } }
    output: { id: "${response.id}" }
    check: { operation: server.find, input: { name: "${input.name}" }, found: output.id, settle: 1m }
    compensate: { operation: server.delete, input: { id: "${output.id}" } }
    inventory: { operation: server.list, items: output.items, id: id }
`)
	w.record("srv_1", "a", engine.OpSucceeded, engine.Completed)
	w.cloud.add("srv_1", "a")
	w.twice()
	w.none()
	w.cloud.add("srv_9", "x")
	w.twice()
	if list, total, err := w.st.Findings(store.FindingFilter{Limit: 10}); err != nil || total != 1 {
		t.Errorf("one item, findings %+v %v", list, err)
	}
}

// Names as IDs come back: made and undone by one, then made again by another.
func TestNameThatCameBack(t *testing.T) {
	w := newWorld(t)
	w.def().Inventory = nil
	w.record("web", "web", engine.OpCompensated, engine.Compensated)
	w.cloud.add("web", "web")
	w.record("web", "web ", engine.OpSucceeded, engine.Completed) // the same ID, live
	w.cloud.add("web", "web ")
	w.twice()
	w.none()
}

// A service may change what it was given, so the name in the list can differ
// from the one an operation without an outcome asked for.
func TestUnsettledUnderAnotherName(t *testing.T) {
	for _, list := range []bool{true, false} {
		w := newWorld(t)
		w.record("", "Web", engine.OpUnknown, engine.RequiresAttention)
		w.cloud.add("srv_1", "web")
		if !list {
			w.def().Inventory = nil
			w.record("srv_2", "web", engine.OpSucceeded, engine.Completed)
			w.cloud.add("srv_2", "web")
		}
		if r := w.twice(); len(r.Errors) == 0 {
			t.Errorf("list %v: nothing says that an item was held back", list)
		}
		w.noneOpen()
	}
}

func TestFailedChecksSayWhy(t *testing.T) {
	w := newWorld(t)
	w.def().Inventory = nil
	w.record("srv_1", "a", engine.OpSucceeded, engine.Completed)
	w.cloud.denied = true
	if r := w.sw.Pass(context.Background()); len(r.Errors) != 1 || !strings.Contains(r.Errors[0], "401") {
		t.Errorf("%q", r.Errors)
	}
}

// Something that was there before an operation was sent is not its work, so a
// busy makegood still reports it.
func TestLaterOperationsHoldNothingBack(t *testing.T) {
	for _, list := range []bool{true, false} {
		w := newWorld(t)
		if !list {
			w.def().Inventory = nil
			w.record("srv_2", "web", engine.OpSucceeded, engine.Completed)
		}
		w.record("", "Web", engine.OpUnknown, engine.RequiresAttention)
		w.cloud.add("srv_1", "web")
		w.cloud.add("srv_2", "web")
		if r := w.sw.Pass(context.Background()); len(r.Errors) != 1 || !strings.Contains(r.Errors[0], "tx_Web") {
			t.Errorf("does not say what to settle: %q", r.Errors)
		}
		w.noneOpen()

		tx, err := w.st.Load("tx_Web")
		if err != nil {
			t.Fatal(err)
		}
		tx.Operations[0].State, tx.State = engine.OpFailed, engine.Failed
		if err := w.st.Save(tx, nil, time.Time{}); err != nil {
			t.Fatal(err)
		}
		w.now = w.now.Add(time.Minute)
		w.sent = w.now
		w.record("", "other", engine.OpUnknown, engine.RequiresAttention)
		w.now = w.now.Add(time.Hour)
		w.sw.Pass(context.Background())
		if f := w.findings()["srv_1"]; f.State != "open" {
			t.Errorf("list %v: held back by an operation that came later: %+v", list, f)
		}
	}
}

// Without a list a duplicate opens at once, so an operation that was sent a
// moment ago counts too.
func TestDuplicateOfAnOperationJustSent(t *testing.T) {
	w := newWorld(t)
	w.def().Inventory = nil
	w.record("srv_2", "web", engine.OpSucceeded, engine.Completed)
	w.sent = w.now.Add(-time.Second)
	w.record("", "Web", engine.OpUnknown, engine.RequiresAttention)
	w.cloud.add("srv_1", "web")
	w.cloud.add("srv_2", "web")
	w.sw.Pass(context.Background())
	w.noneOpen()
}

// edit changes a saved transaction, like the runner would.
func (w *world) edit(id string, change func(*engine.Transaction, *engine.Operation)) {
	w.t.Helper()
	tx, err := w.st.Load(id)
	if err != nil {
		w.t.Fatal(err)
	}
	change(tx, &tx.Operations[0])
	if err := w.st.Save(tx, nil, time.Time{}); err != nil {
		w.t.Fatal(err)
	}
}

// Made for sure, but the reply lacked the ID: a person has to add it, or
// closes the matter without one.
func TestMadeWithoutAnID(t *testing.T) {
	for _, state := range []engine.TxState{engine.RequiresAttention, engine.Completed} {
		w := newWorld(t)
		w.record("", "a", engine.OpSucceeded, state)
		w.cloud.add("srv_1", "a")
		w.twice()
		w.noneOpen()
	}
}

// A stop during the create skips the state SUCCEEDED. When the undo then
// fails and a person keeps the server, it is still makegood's.
func TestKeptAfterAFailedUndo(t *testing.T) {
	w := newWorld(t)
	w.record("", "a", engine.OpRunning, engine.Running)
	w.edit("tx_a", func(tx *engine.Transaction, op *engine.Operation) {
		op.State, op.Output, tx.State = engine.OpCompensationFailed, json.RawMessage(`{"id":"srv_1"}`), engine.PartiallyFailed
	})
	w.cloud.add("srv_1", "a")
	w.twice()
	w.none()
}

// Work can be older than the check in its catalog entry.
func TestUnsettledFromBeforeTheCheck(t *testing.T) {
	w := newWorld(t)
	check, inventory := w.def().Check, w.def().Inventory
	w.def().Check, w.def().Inventory = nil, nil
	w.record("", "a", engine.OpUnknown, engine.RequiresAttention)
	w.def().Check, w.def().Inventory = check, inventory
	w.cloud.add("srv_1", "a")
	w.twice()
	w.noneOpen()
}

func TestRenamedOperationIsStillKnown(t *testing.T) {
	w := newWorld(t)
	w.record("srv_1", "a", engine.OpSucceeded, engine.Completed)
	w.cloud.add("srv_1", "a")
	tx, err := w.st.Load("tx_asrv_1")
	if err != nil {
		t.Fatal(err)
	}
	tx.ID, tx.Operations[0].Name, tx.Operations[0].Output = "tx_old", "vm.create", json.RawMessage(`{"id":"srv_2"}`)
	if err := w.st.Create(tx, nil, time.Time{}); err != nil {
		t.Fatal(err)
	}
	w.cloud.add("srv_2", "b")
	w.twice()
	w.none()
}

// withClone adds server.clone, a copy of server.create.
func withClone(change func(string) string) string {
	i, j := strings.Index(catalogYAML, "  server.create:"), strings.Index(catalogYAML, "  server.find:")
	return catalogYAML + change(strings.Replace(catalogYAML[i:j], "server.create", "server.clone", 1))
}

// The same thing can be made in two ways that share only how it is deleted.
func TestOperationsThatShareTheirUndo(t *testing.T) {
	w := newWorldWith(t, withClone(func(clone string) string {
		lines := strings.Split(clone, "\n")
		lines = slices.DeleteFunc(lines, func(l string) bool { return strings.Contains(l, "inventory:") })
		return strings.Replace(strings.Join(lines, "\n"), "server.find", "server.look", 1) +
			"  server.look:\n    effect: none\n    input: { required: [name], properties: { name: { type: string } } }\n" +
			"    request: { method: GET, url: \"CLOUD/servers?name=${input.name}\" }\n    output: { id: \"${response.items.0.id}\" }\n"
	}))
	w.op = "server.clone"
	w.record("srv_1", "a", engine.OpSucceeded, engine.Completed)
	w.cloud.add("srv_1", "a")
	w.twice()
	w.none()
}

func TestIgnoredStaysIgnoredForSiblings(t *testing.T) {
	w := newWorldWith(t, withClone(func(s string) string { return s }))
	w.cloud.add("srv_1", "a")
	w.cloud.add("srv_9", "a")
	if _, err := w.st.Sighted(store.Finding{Kind: "unknown", Operation: "server.create", ResourceID: "srv_9"}, w.now, 0); err != nil {
		t.Fatal(err)
	}
	if err := w.st.DecideFinding(w.findings()["srv_9"].Seq, "ignore", "ann", "", w.now); err != nil {
		t.Fatal(err)
	}
	w.op = "server.clone"
	w.record("srv_1", "a", engine.OpSucceeded, engine.Completed)
	w.record("", "z", engine.OpUnknown, engine.RequiresAttention)
	if r := w.twice(); r.Opened != 0 || len(r.Errors) != 0 {
		t.Errorf("an ignored server is back: %+v", r)
	}
	list, _, _ := w.st.Findings(store.FindingFilter{Limit: 10})
	if len(list) != 1 || list[0].Decision != "ignore" {
		t.Errorf("%+v", list)
	}
}

// Some operation is always on its way. That must not keep a finding closed
// whose undo did nothing.
func TestUndoThatDidNotHelpOnABusyServer(t *testing.T) {
	for _, end := range []engine.TxState{engine.Failed, engine.Completed} {
		w := newWorld(t)
		w.cloud.add("srv_1", "a")
		w.twice()
		seq := w.findings()["srv_1"].Seq
		w.now = w.now.Add(time.Hour)
		tx, err := engine.New("tx_undo", engine.Options{Owner: "sweep", Key: "k"}, []engine.Operation{{ID: "undo", Name: "server.delete"}}, w.now)
		if err != nil {
			t.Fatal(err)
		}
		tx.State, tx.CompletedAt = end, w.now
		if err := w.st.CreateUndo(seq, "ann", w.now)(tx, nil, time.Time{}); err != nil {
			t.Fatal(err)
		}
		for i := range 3 {
			w.now = w.now.Add(time.Hour)
			w.sent = w.now.Add(-time.Second)
			name := fmt.Sprint("busy", i)
			w.record("", name, engine.OpRunning, engine.Running)
			w.sw.Pass(context.Background())
			w.edit("tx_"+name, func(tx *engine.Transaction, op *engine.Operation) {
				tx.State, op.State = engine.Failed, engine.OpFailed
			})
		}
		if f := w.findings()["srv_1"]; f.State != "open" {
			t.Errorf("undo %s: %+v", end, f)
		}
	}
}

func TestMissingAgain(t *testing.T) {
	w := newWorld(t)
	w.record("srv_1", "a", engine.OpSucceeded, engine.Completed)
	w.twice()
	if err := w.st.DecideFinding(w.findings()["srv_1"].Seq, "acknowledge", "ann", "", w.now); err != nil {
		t.Fatal(err)
	}
	w.cloud.add("srv_1", "a")
	w.twice()
	w.remove("srv_1")
	w.twice()
	if f := w.findings()["srv_1"]; f.State != "open" || f.Decision != "" {
		t.Errorf("%+v", f)
	}
}

// A duplicate that one operation's check found is the same thing in the list
// that another operation reads first: one finding, not two.
func TestDuplicateInASharedList(t *testing.T) {
	w := newWorldWith(t, catalogYAML+`  server.clone:
    effect: compensatable
    input: { required: [name], properties: { name: { type: string } } }
    request: { method: POST, url: CLOUD/clone, json: { name: "${input.name}" } }
    output: { id: "${response.id}" }
    check: { operation: server.find, input: { name: "${input.name}" }, found: output.id, settle: 1m }
    compensate: { operation: server.delete, input: { id: "${output.id}" } }
    inventory: { operation: server.list, items: output.items, id: id }
`)
	w.record("srv_1", "a", engine.OpSucceeded, engine.Completed)
	w.cloud.add("srv_0", "a") // what the check finds first
	w.cloud.add("srv_1", "a")
	opened := 0
	for range 3 {
		opened += w.sw.Pass(context.Background()).Opened
		w.now = w.now.Add(2 * time.Minute)
	}
	list, _, err := w.st.Findings(store.FindingFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	list = slices.DeleteFunc(list, func(f store.Finding) bool { return f.State == "gone" })
	if opened != 1 || len(list) != 1 || list[0].Kind != "duplicate" || list[0].MatchedBy != "check" || list[0].ResourceID != "srv_0" {
		t.Errorf("want one duplicate srv_0, opened %d: %+v", opened, list)
	}
}

// When the check finds what another record of makegood's has, it says nothing
// about this one: a missing finding stays as it was.
func TestMissingStaysWhenTheNameIsReused(t *testing.T) {
	w := newWorld(t)
	w.record("srv_100", "x", engine.OpSucceeded, engine.Completed)
	w.twice()
	if f := w.findings()["srv_100"]; f.Kind != "missing" || f.State != "open" {
		t.Fatalf("deleted, but %+v", f)
	}
	w.record("srv_200", "x", engine.OpSucceeded, engine.Completed)
	w.cloud.add("srv_200", "x")
	w.twice()
	if f := w.findings()["srv_100"]; f.Kind != "missing" || f.State != "open" {
		t.Errorf("the name came back with another ID, and %+v", f)
	}
}
