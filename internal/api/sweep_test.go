package api

import (
	"context"
	"fmt"
	"log/slog"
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
