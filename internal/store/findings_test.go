package store

import (
	"testing"
	"time"
)

func TestFindingWaitsForSettleBeforeItOpens(t *testing.T) {
	s, _ := open(t)
	f := Finding{Kind: "unknown", Operation: "server.create", ResourceID: "srv_9"}
	opened, err := s.Sighted(f, t0, time.Minute)
	must(t, err)
	if opened {
		t.Fatal("opened at the first sighting")
	}
	if list, total, _ := s.Findings(FindingFilter{States: []string{"open"}, Limit: 10}); total != 0 {
		t.Fatalf("open too early: %+v", list)
	}
	if opened, _ = s.Sighted(f, t0.Add(30*time.Second), time.Minute); opened {
		t.Fatal("opened before settle passed")
	}
	if opened, _ = s.Sighted(f, t0.Add(time.Minute), time.Minute); !opened {
		t.Fatal("not opened after settle")
	}
	if opened, _ = s.Sighted(f, t0.Add(2*time.Minute), time.Minute); opened {
		t.Fatal("opened twice")
	}
	list, total, err := s.Findings(FindingFilter{Limit: 10})
	must(t, err)
	if total != 1 || list[0].State != "open" || !list[0].FirstSeen.Equal(t0) || !list[0].LastSeen.Equal(t0.Add(2*time.Minute)) || list[0].OpenSeq == 0 {
		t.Errorf("%+v", list)
	}
}

func TestFindingWithoutSettleOpensAtOnce(t *testing.T) {
	s, _ := open(t)
	opened, err := s.Sighted(Finding{Kind: "missing", Operation: "server.create", ResourceID: "srv_1", TransactionID: "t1", OperationID: "a"}, t0, 0)
	must(t, err)
	if !opened {
		t.Fatal("not opened")
	}
}

func TestIgnoredFindingStaysResolved(t *testing.T) {
	s, _ := open(t)
	f := Finding{Kind: "unknown", Operation: "server.create", ResourceID: "srv_9"}
	_, _ = s.Sighted(f, t0, 0)
	list, _, _ := s.Findings(FindingFilter{Limit: 10})
	must(t, s.DecideFinding(list[0].Seq, "ignore", "alice", "", t0.Add(time.Minute)))
	if err := s.DecideFinding(list[0].Seq, "ignore", "bob", "", t0.Add(time.Minute)); err != ErrDecided {
		t.Errorf("decided twice: %v", err)
	}
	if opened, _ := s.Sighted(f, t0.Add(time.Hour), 0); opened {
		t.Error("an ignored finding opened again")
	}
	got, err := s.Finding(list[0].Seq)
	must(t, err)
	if got.State != "resolved" || got.Decision != "ignore" || got.DecidedBy != "alice" {
		t.Errorf("%+v", got)
	}
	entries, total, err := s.AuditLog(AuditFilter{Types: []string{"sweep.ignore"}, Accounts: true, Limit: 10})
	must(t, err)
	if total != 1 || entries[0].By != "alice" || entries[0].Operation != "server.create" || entries[0].Data["resource"] != "srv_9" {
		t.Errorf("audit: %+v", entries)
	}
	if _, err := s.Finding(999); err != ErrNoFinding {
		t.Errorf("a finding that does not exist: %v", err)
	}
}

func TestFindingNoLongerSeenIsGone(t *testing.T) {
	s, _ := open(t)
	for _, id := range []string{"srv_1", "srv_2"} {
		_, _ = s.Sighted(Finding{Kind: "missing", Operation: "server.create", ResourceID: id}, t0, 0)
	}
	_, _ = s.Sighted(Finding{Kind: "unknown", Operation: "server.create", ResourceID: "srv_3"}, t0, time.Minute)
	must(t, s.NotSighted("missing", "server.create", []string{"srv_2"}, t0.Add(time.Hour)))
	must(t, s.NotSighted("unknown", "server.create", nil, t0.Add(time.Hour)))
	list, _, _ := s.Findings(FindingFilter{Limit: 10})
	states := map[string]string{}
	for _, f := range list {
		states[f.ResourceID] = f.State
	}
	if states["srv_1"] != "gone" || states["srv_2"] != "open" || states["srv_3"] != "gone" {
		t.Errorf("%v", states)
	}
	if opened, _ := s.Sighted(Finding{Kind: "missing", Operation: "server.create", ResourceID: "srv_1"}, t0.Add(2*time.Hour), 0); !opened {
		t.Error("a finding that came back did not open again")
	}
}

func TestFindingsAfterFollowTheOrderTheyOpened(t *testing.T) {
	s, _ := open(t)
	_, _ = s.Sighted(Finding{Kind: "unknown", Operation: "o", ResourceID: "late"}, t0, time.Minute)
	_, _ = s.Sighted(Finding{Kind: "missing", Operation: "o", ResourceID: "early"}, t0, 0)
	_, _ = s.Sighted(Finding{Kind: "unknown", Operation: "o", ResourceID: "late"}, t0.Add(time.Minute), time.Minute)
	list, err := s.FindingsAfter(0, 10)
	must(t, err)
	if len(list) != 2 || list[0].ResourceID != "early" || list[1].ResourceID != "late" {
		t.Fatalf("%+v", list)
	}
	if rest, _ := s.FindingsAfter(list[0].OpenSeq, 10); len(rest) != 1 || rest[0].ResourceID != "late" {
		t.Errorf("%+v", rest)
	}
}

func TestFindingGoneForOneResource(t *testing.T) {
	s, _ := open(t)
	_, _ = s.Sighted(Finding{Kind: "missing", Operation: "o", ResourceID: "a"}, t0, 0)
	_, _ = s.Sighted(Finding{Kind: "missing", Operation: "o", ResourceID: "b"}, t0, 0)
	must(t, s.Gone([]string{"missing", "still_there"}, "o", "a", t0.Add(time.Hour)))
	if f := findingOf(t, s, "a"); f.State != "gone" {
		t.Errorf("a: %+v", f)
	}
	if f := findingOf(t, s, "b"); f.State != "open" {
		t.Errorf("b: %+v", f)
	}
}

func findingOf(t *testing.T, s *Store, id string) Finding {
	t.Helper()
	list, _, err := s.Findings(FindingFilter{Limit: 100})
	must(t, err)
	for _, f := range list {
		if f.ResourceID == id {
			return f
		}
	}
	t.Fatalf("no finding for %s", id)
	return Finding{}
}

func TestFindingKeepsHowItWasMatched(t *testing.T) {
	s, _ := open(t)
	f := Finding{Kind: "duplicate", Operation: "o", ResourceID: "a", OtherID: "b", MatchedBy: "inventory"}
	_, err := s.Sighted(f, t0, 0)
	must(t, err)
	if got := findingOf(t, s, "a"); got.MatchedBy != "inventory" {
		t.Errorf("%+v", got)
	}
	f.MatchedBy = "check"
	_, err = s.Sighted(f, t0, 0)
	must(t, err)
	if got := findingOf(t, s, "a"); got.MatchedBy != "check" {
		t.Errorf("%+v", got)
	}
}
