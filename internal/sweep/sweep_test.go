package sweep

import (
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
}

type server struct{ ID, Name string }

func (c *cloud) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case r.Method == "GET" && r.URL.Query().Has("name"):
		items := []map[string]string{}
		for _, s := range c.servers {
			if s.Name == r.URL.Query().Get("name") {
				items = append(items, map[string]string{"id": s.ID, "name": s.Name})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
	case r.Method == "GET":
		if c.broken != "" {
			io.WriteString(w, c.broken)
			return
		}
		items := []map[string]string{}
		for _, s := range c.servers {
			items = append(items, map[string]string{"id": s.ID, "name": s.Name})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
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
	sw    *Sweeper
}

func newWorld(t *testing.T) *world {
	w := &world{t: t, cloud: &cloud{}, now: time.Now().Add(time.Hour)}
	srv := httptest.NewServer(w.cloud)
	t.Cleanup(srv.Close)
	path := filepath.Join(t.TempDir(), "catalog.yaml")
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(catalogYAML, "CLOUD", srv.URL)), 0o600); err != nil {
		t.Fatal(err)
	}
	var err error
	if w.c, err = catalog.Load(path); err != nil {
		t.Fatal(err)
	}
	database := filepath.Join(t.TempDir(), "x.db")
	if testpg.On() {
		database = testpg.URL(t)
	}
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
	o, err := w.c.Operation("s", "server.create", json.RawMessage(fmt.Sprintf(`{"name":%q}`, name)))
	if err != nil {
		w.t.Fatal(err)
	}
	t, err := engine.New("tx_"+id, engine.Options{Owner: "bot"}, []engine.Operation{o}, time.Now())
	if err != nil {
		w.t.Fatal(err)
	}
	t.Operations[0].State, t.Operations[0].Output, t.State = op, json.RawMessage(`{"id":"`+id+`"}`), tx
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
	if f := got["srv_2"]; f.Kind != "duplicate" || f.State != "open" || f.OtherID != "srv_1" || f.TransactionID != "tx_srv_1" {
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
