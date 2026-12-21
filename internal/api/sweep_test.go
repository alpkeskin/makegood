package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/service"
	"github.com/alpkeskin/makegood/internal/store"
	"github.com/alpkeskin/makegood/internal/sweep"
)

type fakeSweeper struct{ passes int }

func (f *fakeSweeper) Pass(context.Context) sweep.Report {
	f.passes++
	return sweep.Report{At: time.Unix(1, 0), Checked: 3, Errors: []string{}}
}
func (f *fakeSweeper) Last() sweep.Report { return sweep.Report{Checked: 2, Errors: []string{}} }

func sweepServer(t *testing.T) (*server, *fakeSweeper) {
	s := newServerWith(t, "testdata/sweep.yaml")
	f := &fakeSweeper{}
	s.svc.Sweep = f
	return s, f
}

func (s *server) finding(kind, operation, id string) string {
	s.t.Helper()
	if _, err := s.st.Sighted(store.Finding{Kind: kind, Operation: operation, ResourceID: id}, time.Now(), 0); err != nil {
		s.t.Fatal(err)
	}
	list, _, err := s.st.Findings(store.FindingFilter{Limit: 100})
	if err != nil {
		s.t.Fatal(err)
	}
	for _, f := range list {
		if f.ResourceID == id {
			return fmt.Sprint(f.Seq)
		}
	}
	s.t.Fatal("no finding")
	return ""
}

func TestSweepAccess(t *testing.T) {
	s, f := sweepServer(t)
	seq := s.finding("unknown", "server.create", "srv_9")
	s.want(s.do("tok-a", "GET", "/v1/sweep", ""), 403, "forbidden")
	r := s.want(s.do("tok-view", "GET", "/v1/sweep", ""), 200, "")
	if r.get("last.checked") != 2.0 || r.get("total") != 1.0 || r.get("findings.0.can_undo") != true || r.get("findings.0.kind") != "unknown" {
		t.Errorf("%s", r.Body)
	}
	s.want(s.do("tok-view", "POST", "/v1/sweep/findings/"+seq+"/ignore", ""), 403, "forbidden")
	s.want(s.do("tok-view", "POST", "/v1/sweep/run", ""), 403, "forbidden")
	if r := s.want(s.do("tok-op", "POST", "/v1/sweep/run", ""), 200, ""); r.get("checked") != 3.0 || f.passes != 1 {
		t.Errorf("run: %s", r.Body)
	}
	s.want(s.do("tok-op", "POST", "/v1/sweep/findings/999/ignore", ""), 404, "finding_not_found")

	s.svc.Sweep = nil
	s.want(s.do("tok-op", "GET", "/v1/sweep", ""), 404, "sweep_off")
}

func TestSweepDecisions(t *testing.T) {
	s, _ := sweepServer(t)
	missing := s.finding("missing", "server.create", "srv_1")
	s.want(s.do("tok-op", "POST", "/v1/sweep/findings/"+missing+"/undo", ""), 400, "invalid_request")
	r := s.want(s.do("tok-op", "POST", "/v1/sweep/findings/"+missing+"/acknowledge", ""), 200, "")
	if r.get("state") != "resolved" || r.get("decided_by") != "ops" {
		t.Errorf("%s", r.Body)
	}
	s.want(s.do("tok-op", "POST", "/v1/sweep/findings/"+missing+"/acknowledge", ""), 409, "decided")

	note := s.finding("unknown", "note.create", "n1")
	s.want(s.do("tok-op", "POST", "/v1/sweep/findings/"+note+"/undo", ""), 400, "invalid_request")
	s.want(s.do("tok-op", "POST", "/v1/sweep/findings/"+note+"/maybe", ""), 400, "invalid_request")

	entries, _, err := s.st.AuditLog(store.AuditFilter{Types: []string{"sweep.acknowledge"}, Accounts: true, Limit: 10})
	if err != nil || len(entries) != 1 || entries[0].By != "ops" {
		t.Errorf("audit %+v %v", entries, err)
	}
}

func TestSweepUndoTwiceMakesOneTransaction(t *testing.T) {
	s, _ := sweepServer(t)
	seq := s.finding("unknown", "server.create", "srv_9")
	var wg sync.WaitGroup
	ids := make([]any, 2)
	for i := range ids {
		wg.Go(func() {
			r := s.do("tok-op", "POST", "/v1/sweep/findings/"+seq+"/undo", "")
			if r.Status != 200 {
				t.Errorf("%d %s", r.Status, r.Body)
			}
			ids[i] = r.get("undo_transaction")
		})
	}
	wg.Wait()
	if ids[0] == nil || ids[0] != ids[1] {
		t.Fatalf("transactions %v", ids)
	}
	tx := s.until(ids[0].(string), engine.Completed)
	if tx.get("operations.0.operation") != "server.delete" || tx.get("operations.0.input.id") != "srv_9" || tx.get("key") != "sweep-"+seq {
		t.Errorf("%s", tx.Body)
	}
}

func TestSweepIsNotAClientName(t *testing.T) {
	st, err := store.Open(t.TempDir() + "/x.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	auth := service.NewAuth(map[string]service.Identity{"tok": {Name: "sweep", Role: service.Agent}}, st, slog.New(slog.DiscardHandler))
	if err := auth.CheckNames(); err == nil || !strings.Contains(err.Error(), "sweep") {
		t.Errorf("a client called sweep: %v", err)
	}
}

func (s *server) noUndo(seq string) {
	s.t.Helper()
	if id, err := s.st.FindKey("sweep", "sweep-"+seq); err == nil {
		s.t.Errorf("undo ran anyway: %s", id)
	}
}

// A page can be old: someone else may have decided, or the finding closed.
func TestSweepUndoOnlyWhatIsOpen(t *testing.T) {
	s, _ := sweepServer(t)
	ignored := s.finding("unknown", "server.create", "srv_1")
	s.want(s.do("tok-op", "POST", "/v1/sweep/findings/"+ignored+"/ignore", ""), 200, "")
	s.want(s.do("tok-op", "POST", "/v1/sweep/findings/"+ignored+"/undo", ""), 409, "decided")
	s.noUndo(ignored)

	gone := s.finding("unknown", "server.create", "srv_2")
	if err := s.st.NotSighted("unknown", "server.create", nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	s.want(s.do("tok-op", "POST", "/v1/sweep/findings/"+gone+"/undo", ""), 409, "decided")
	s.noUndo(gone)
}

func TestSweepUndoAgainstIgnore(t *testing.T) {
	s, _ := sweepServer(t)
	for i := range 10 {
		seq := s.finding("unknown", "server.create", fmt.Sprint("srv_", i))
		var wg sync.WaitGroup
		for _, d := range []string{"undo", "ignore"} {
			wg.Go(func() { s.do("tok-op", "POST", "/v1/sweep/findings/"+seq+"/"+d, "") })
		}
		wg.Wait()
		r := s.do("tok-op", "GET", "/v1/sweep?limit=100", "")
		_, err := s.st.FindKey("sweep", "sweep-"+seq)
		n, _ := strconv.ParseInt(seq, 10, 64)
		f, _ := s.st.Finding(n)
		if (err == nil) != (f.Decision == "undo") {
			t.Fatalf("decision %q, but undo transaction: %v; %s", f.Decision, err, r.Body)
		}
	}
}

// Recorded after sweep looked: it is makegood's own and not a leftover.
func TestSweepDoesNotUndoARecordedResource(t *testing.T) {
	s, _ := sweepServer(t)
	seq := s.finding("unknown", "server.create", "T1") // the ID the stand-in answers with
	tx := s.want(s.do("tok-a", "POST", "/v1/transactions", `{"operations":[{"operation":"server.create","input":{"name":"a"}}]}`), 201, "")
	s.until(tx.get("id").(string), engine.Completed)
	s.want(s.do("tok-op", "POST", "/v1/sweep/findings/"+seq+"/undo", ""), 409, "recorded")
	s.noUndo(seq)
}

// The first undo keeps its key, so the next one needs its own.
func TestSweepUndoAgainAfterItDidNotHelp(t *testing.T) {
	s, _ := sweepServer(t)
	seq := s.finding("unknown", "server.create", "srv_9")
	undo := func() any {
		return s.want(s.do("tok-op", "POST", "/v1/sweep/findings/"+seq+"/undo", ""), 200, "").get("undo_transaction")
	}
	first := undo()
	n, _ := strconv.ParseInt(seq, 10, 64)
	if err := s.st.Reopen(n, time.Now()); err != nil {
		t.Fatal(err)
	}
	if second := undo(); second == first || second == nil {
		t.Errorf("first %v, second %v", first, second)
	}
}

// Where names are IDs, an operation may just have made the thing again.
func TestSweepUndoWaitsForAnOpenOperation(t *testing.T) {
	for id, name := range map[string]string{"web": "web", "my-web": "My Web", "org/web": "web"} {
		s, _ := sweepServer(t)
		seq := s.finding("still_there", "server.create", id)
		op, err := s.svc.Catalog().Operation("s", "server.create", json.RawMessage(`{"name":"`+name+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		tx, err := engine.New("tx_open", engine.Options{Owner: "bot"}, []engine.Operation{op}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		tx.State, tx.Operations[0].State = engine.RequiresAttention, engine.OpUnknown
		if err := s.st.Create(tx, nil, time.Time{}); err != nil {
			t.Fatal(err)
		}
		if r := s.want(s.do("tok-op", "POST", "/v1/sweep/findings/"+seq+"/undo", ""), 409, "unsettled"); !strings.Contains(r.Body, "tx_open") {
			t.Error(r.Body)
		}
		s.noUndo(seq)
	}
}
