package engine

import (
	"testing"
	"time"
)

func (s *sim) hold(by string) *sim { s.t.Helper(); Hold(s.tx, by, s.now); return s.step() }

func (s *sim) wantHeld(by string) *sim {
	s.t.Helper()
	if want := "the client was stopped by " + by; s.want(Waiting).tx.Reason != want {
		s.t.Fatalf("reason %q, want %q", s.tx.Reason, want)
	}
	return s
}

func (s *sim) wantNoWake() *sim {
	s.t.Helper()
	if !s.wake.IsZero() {
		s.t.Fatalf("wake %v, want none", s.wake)
	}
	return s
}

func keyed() Policy {
	p := plain()
	p.Idempotent, p.KeyTTL = true, 24*time.Hour
	return p
}

func TestHeldSendsNothing(t *testing.T) {
	s := submit(t, Options{}, op("a", plain()), op("b", plain(), "a"))
	prepared := 0
	s.prep = func(*Transaction, *Operation) error { prepared++; return nil }
	s.hold("ann").wantHeld("ann").wantOpen("a")
	s.reply("a", applied).wantOp("a", OpSucceeded).wantOp("b", OpPending).wantOpen().wantHeld("ann").wantNoWake()
	if prepared != 0 {
		t.Fatal("b was prepared while held")
	}
	s.hold("").want(Running).wantOpen("b").reply("b", applied).want(Completed)
}

func TestHeldAsksForNoApproval(t *testing.T) {
	s := submit(t, Options{}, op("a", plain()), op("b", plain(), "a"))
	s.prep = func(_ *Transaction, o *Operation) error { o.NeedsApproval = true; return nil }
	s.hold("ann").reply("a", applied).wantOp("b", OpPending)
	s.hold("").wantOp("b", OpAwaitingApproval).want(Waiting)
	if s.tx.Reason != "" {
		t.Fatalf("reason %q after lifting", s.tx.Reason)
	}
	s.hold("ann").do(Approve(s.tx, "b", "bob", s.now)).wantOpen().wantHeld("ann")
	s.hold("").wantOpen("b")
}

func TestHeldRetryWaits(t *testing.T) {
	s := submit(t, Options{}, op("a", plain())).reply("a", notApplied).hold("ann").wantNoWake()
	s.after(time.Hour).wantOp("a", OpRetryWait).wantOpen().wantHeld("ann").wantNoWake()
	s.hold("").want(Running).wantOpen("a").wantKind("a", false, false).reply("a", applied).want(Completed)
}

func TestHeldUnknownIsLookedUp(t *testing.T) {
	p := checked()
	p.Idempotent, p.KeyTTL = true, 24*time.Hour
	s := submit(t, Options{}, op("a", p), op("b", plain(), "a")).hold("ann")
	s.reply("a", unknown).wantOpen("a").wantKind("a", false, true)
	s.reply("a", found).wantOp("a", OpSucceeded).wantOpen().wantHeld("ann")

	// Certainly not applied: the repeat waits for the stop to end.
	s = submit(t, Options{}, op("a", p)).hold("ann").reply("a", unknown).reply("a", notFound)
	s.after(2*time.Minute).wantKind("a", false, true).reply("a", notFound).wantOp("a", OpRetryWait)
	s.after(time.Hour).wantOpen().hold("").wantOpen("a").wantKind("a", false, false)
}

func TestHeldUnknownWithoutCheckWaits(t *testing.T) {
	s := submit(t, Options{}, op("a", keyed())).reply("a", unknown).hold("ann")
	s.after(time.Hour).wantOp("a", OpUnknown).wantOpen().wantHeld("ann").wantNoWake()
	s.hold("").wantOpen("a").wantKind("a", false, false).reply("a", applied).want(Completed)
}

func TestHeldUndoGoesOn(t *testing.T) {
	s := submit(t, Options{}, op("a", plain()), op("b", plain(), "a")).hold("ann").reply("a", applied)
	s.do(Compensate(s.tx, "bob", s.now)).want(Compensating).wantOpen("a").wantKind("a", true, false)
	s.reply("a", applied).want(Compensated)
}

func TestHeldUndoSettlesFirst(t *testing.T) {
	s := submit(t, Options{}, op("a", keyed())).reply("a", unknown).hold("ann").after(time.Minute).wantOpen()
	s.do(Compensate(s.tx, "bob", s.now)).wantOpen("a").wantKind("a", false, false)
	s.reply("a", applied).wantOpen("a").wantKind("a", true, false).reply("a", applied).want(Compensated)
}

func oneDone(t *testing.T) *sim {
	t.Helper()
	return interactive(t).add(op("a", plain())).reply("a", applied)
}

func TestHeldIsNotIdle(t *testing.T) {
	s := oneDone(t).hold("ann").wantNoWake()
	s.after(10*time.Hour).wantOp("a", OpSucceeded).wantHeld("ann")
	s.hold("").want(Running).wantOpen()
	s.after(14 * time.Minute).want(Running).wantOpen()
	s.after(time.Minute).want(Compensating).wantOpen("a").wantKind("a", true, false)
}

func TestHeldCommittedWorkCompletes(t *testing.T) {
	s := oneDone(t).hold("ann").wantHeld("ann")
	s.do(Commit(s.tx, nil, "agent", s.now)).want(Completed)
	if s.tx.Reason != "" {
		t.Fatalf("reason %q", s.tx.Reason)
	}
}

func TestHoldAgainChangesNothing(t *testing.T) {
	s := oneDone(t).hold("ann")
	active, events := s.tx.LastActivity, len(s.log)
	s.after(time.Hour).hold("ann").wantHeld("ann").hold("bob").wantHeld("bob")
	if !s.tx.LastActivity.Equal(active) || len(s.log) != events {
		t.Fatalf("activity %v, events %v", s.tx.LastActivity, s.log[events:])
	}
	s.hold("")
	lifted := s.tx.LastActivity
	s.after(time.Minute).hold("")
	if !lifted.Equal(s.now.Add(-time.Minute)) || !s.tx.LastActivity.Equal(lifted) {
		t.Fatalf("activity %v, lifted %v", s.tx.LastActivity, lifted)
	}

	s.do(Commit(s.tx, nil, "agent", s.now)).want(Completed).hold("ann")
	if s.tx.HeldBy != "" {
		t.Fatal("a final transaction was held")
	}
}

func TestHeldFromOtherStates(t *testing.T) {
	// Created, without work.
	submit(t, Options{}).want(Created).hold("ann").wantHeld("ann").hold("").want(Running)

	// A question for a person stays one, and the answer leads to waiting.
	s := submit(t, Options{}, op("a", plain()), op("b", plain(), "a")).reply("a", unknown).want(RequiresAttention)
	s.hold("ann").want(RequiresAttention).hold("").want(RequiresAttention).hold("ann")
	s.do(Resolve(s.tx, "a", ResolvedApplied, nil, "bob", s.now)).wantHeld("ann").wantOpen().hold("").wantOpen("b")

	// Left idle after an approval: the idle clock starts again after the stop.
	s = oneDone(t)
	s.tx.Op("a").Approved = true
	s.after(15 * time.Minute).want(RequiresAttention).hold("ann").wantHeld("ann")
	s.hold("").want(Running).after(15 * time.Minute).want(RequiresAttention)

	// Paused as well: each ends on its own.
	s = submit(t, Options{}, op("a", plain()), op("b", plain(), "a"))
	s.do(Pause(s.tx, "bob", s.now)).hold("ann").reply("a", applied).wantHeld("ann").hold("").want(Waiting).wantOpen()
	if s.tx.Reason != "paused by bob" {
		t.Fatalf("reason %q", s.tx.Reason)
	}
	s.hold("ann").do(Resume(s.tx, "bob", s.now)).wantHeld("ann").wantOpen().hold("").wantOpen("b")

	// A failure while held is undone at once.
	s = submit(t, Options{}, op("a", plain()), op("b", plain(), "a")).reply("a", applied).hold("ann")
	s.reply("b", rejected).want(Compensating).wantOpen("a").hold("").reply("a", applied).want(Compensated)

	// Kept on failure: a repeat still waits, and lifting settles it.
	s = submit(t, Options{OnFailure: Keep}, op("a", keyed()), op("b", plain())).reply("a", unknown).hold("ann")
	s.reply("b", rejected).after(time.Hour).wantOpen()
	s.hold("").wantOpen("a").reply("a", applied).want(PartiallyFailed)
}

// After a failure with on_failure keep, the rest settles without being undone.
func TestHeldKeepWaits(t *testing.T) {
	failed := func(p Policy, first Result) *sim {
		s := submit(t, Options{OnFailure: Keep}, op("a", p), op("b", plain()), op("c", plain()))
		return s.reply("c", applied).reply("a", first).hold("ann").reply("b", rejected)
	}
	reason := func(s *sim) {
		t.Helper()
		if s.tx.Reason != "operation b failed" {
			t.Fatalf("reason %q", s.tx.Reason)
		}
	}

	s := failed(plain(), notApplied).wantHeld("ann").wantOp("a", OpRetryWait)
	s.after(time.Hour).wantHeld("ann").wantOpen()
	reason(s.hold("").wantOp("a", OpFailed).want(PartiallyFailed))

	s = failed(keyed(), unknown).wantHeld("ann").wantOp("a", OpUnknown)
	s.after(time.Hour).wantHeld("ann").wantOpen()
	reason(s.hold("").want(Running).wantOpen("a"))
	s.reply("a", applied).want(PartiallyFailed)

	s = failed(checked(), unknown).wantHeld("ann").wantOpen("a").wantKind("a", false, true)
	reason(s.reply("a", found).wantOp("a", OpSucceeded).want(PartiallyFailed))

	// Nothing took effect.
	s = submit(t, Options{OnFailure: Keep}, op("a", plain()), op("b", plain())).reply("a", notApplied).hold("ann")
	s.reply("b", rejected).wantHeld("ann").hold("").want(Failed)
	s = submit(t, Options{OnFailure: Keep}, op("a", checked()), op("b", plain())).reply("a", unknown).hold("ann")
	s.reply("b", rejected).wantHeld("ann").reply("a", notFound).wantHeld("ann")
	s.after(2*time.Minute).reply("a", notFound).wantOp("a", OpFailed).want(Failed)
}
