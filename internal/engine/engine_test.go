package engine

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

var (
	applied    = Result{Outcome: Applied, Output: json.RawMessage(`{"id":"x"}`)}
	notApplied = Result{Outcome: NotApplied, Error: "HTTP 429"}
	rejected   = Result{Outcome: Rejected, Error: "HTTP 400"}
	unknown    = Result{Outcome: Unknown, Error: "timeout"}
	found      = Result{Outcome: Applied, Found: true, Output: json.RawMessage(`{"id":"found"}`)}
	notFound   = Result{Outcome: Applied}
)

var retry3 = Retry{MaxAttempts: 3, Initial: time.Second, Max: time.Minute}

// plain has an effect, a compensation and no way to resolve an unknown outcome.
func plain() Policy {
	return Policy{Effect: Compensatable, HasCompensate: true, Retry: retry3}
}

func op(id string, p Policy, deps ...string) Operation {
	return Operation{ID: id, Name: "svc." + id, Input: json.RawMessage(`{"for":"` + id + `"}`), DependsOn: deps,
		Policy: p, Compensation: Policy{Effect: Unspecified, Retry: retry3}}
}

type sim struct {
	t    *testing.T
	tx   *Transaction
	now  time.Time
	open map[string]Start // operation ID to its running attempt
	wake time.Time
	log  []Event
	prep Prepare

	asked []string // every Plan.Asked so far
}

func submit(t *testing.T, opt Options, ops ...Operation) *sim {
	t.Helper()
	tx, err := New("tx1", opt, ops, t0)
	if err != nil {
		t.Fatal(err)
	}
	s := &sim{t: t, tx: tx, now: t0, open: map[string]Start{}, prep: func(*Transaction, *Operation) error { return nil }}
	return s.step()
}

func (s *sim) step() *sim {
	s.t.Helper()
	plan := Decide(s.tx, s.now, s.prep)
	for _, st := range plan.Start {
		if _, dup := s.open[st.OperationID]; dup {
			s.t.Fatalf("second attempt for %s while one is running", st.OperationID)
		}
		s.open[st.OperationID] = st
	}
	s.wake = plan.WakeAt
	s.asked = append(s.asked, plan.Asked...)
	s.log = append(s.log, s.tx.TakeEvents()...)
	return s
}

func (s *sim) reply(opID string, r Result) *sim {
	s.t.Helper()
	st, ok := s.open[opID]
	if !ok {
		s.t.Fatalf("%s has no running attempt; open: %v, state %s", opID, s.open, s.tx.State)
	}
	delete(s.open, opID)
	if err := Record(s.tx, opID, st.AttemptID, r, s.now); err != nil {
		s.t.Fatal(err)
	}
	return s.step()
}

func (s *sim) after(d time.Duration) *sim { s.t.Helper(); s.now = s.now.Add(d); return s.step() }

func (s *sim) do(err error) *sim {
	s.t.Helper()
	if err != nil {
		s.t.Fatal(err)
	}
	return s.step()
}

func (s *sim) want(st TxState) *sim {
	s.t.Helper()
	if s.tx.State != st {
		s.t.Fatalf("transaction is %s (%s), want %s", s.tx.State, s.tx.Reason, st)
	}
	return s
}

func (s *sim) wantOp(id string, st OpState) *sim {
	s.t.Helper()
	if got := s.tx.Op(id).State; got != st {
		s.t.Fatalf("%s is %s, want %s", id, got, st)
	}
	return s
}

func (s *sim) wantOpen(ids ...string) *sim {
	s.t.Helper()
	var got []string
	for id := range s.open {
		got = append(got, id)
	}
	slices.Sort(got)
	slices.Sort(ids)
	if !slices.Equal(got, ids) {
		s.t.Fatalf("running %v, want %v", got, ids)
	}
	return s
}

func (s *sim) wantKind(id string, compensation, check bool) *sim {
	s.t.Helper()
	st := s.open[id]
	if st.Compensation != compensation || st.Check != check {
		s.t.Fatalf("%s attempt is %+v, want compensation=%v check=%v", id, st, compensation, check)
	}
	return s
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("error %v, want code %s", err, code)
	}
}

func TestTransitionTables(t *testing.T) {
	tx := map[TxState][]TxState{
		Created:           {Running, Waiting, Cancelled},
		Running:           {Waiting, Completed, Compensating, Failed, PartiallyFailed, Cancelled, RequiresAttention},
		Waiting:           {Running, Compensating, Failed, Cancelled},
		Compensating:      {Compensated, RequiresAttention},
		RequiresAttention: {Running, Compensating, Completed, PartiallyFailed},
	}
	for _, from := range txStates {
		for _, to := range txStates {
			if want := slices.Contains(tx[from], to); CanMove(from, to) != want {
				t.Errorf("%s to %s: got %v, want %v", from, to, !want, want)
			}
		}
		if from.Final() != (len(tx[from]) == 0) {
			t.Errorf("%s: Final() = %v", from, from.Final())
		}
	}
	ops := map[OpState][]OpState{
		OpPending:            {OpAwaitingApproval, OpRunning, OpFailed, OpSkipped},
		OpAwaitingApproval:   {OpPending, OpFailed, OpSkipped},
		OpRunning:            {OpSucceeded, OpFailed, OpRetryWait, OpUnknown},
		OpRetryWait:          {OpRunning, OpFailed},
		OpUnknown:            {OpRunning, OpSucceeded, OpFailed, OpRetryWait},
		OpFailed:             {OpPending},
		OpSucceeded:          {OpCompensating},
		OpCompensating:       {OpCompensated, OpCompensationFailed},
		OpCompensationFailed: {OpCompensating},
	}
	for _, from := range opStates {
		for _, to := range opStates {
			if want := slices.Contains(ops[from], to); CanMoveOp(from, to) != want {
				t.Errorf("%s to %s: got %v, want %v", from, to, !want, want)
			}
		}
	}
}

func TestSequentialAndParallel(t *testing.T) {
	s := submit(t, Options{}, op("a", plain()), op("b", plain(), "a"), op("c", plain(), "a"), op("d", plain(), "b", "c"))
	s.want(Running).wantOpen("a")
	s.reply("a", applied).wantOpen("b", "c")
	s.reply("c", applied).wantOpen("b")
	s.reply("b", applied).wantOpen("d").want(Running)
	s.reply("d", applied).want(Completed)
	if s.tx.CompletedAt.IsZero() || !s.wake.IsZero() {
		t.Fatalf("completed at %v, wake %v", s.tx.CompletedAt, s.wake)
	}
	if s.log[0].Type != "transaction.created" || s.log[len(s.log)-1].Type != "transaction.completed" {
		t.Fatalf("events %v", s.log)
	}
}

func TestSubmitRejectsBadGraphs(t *testing.T) {
	for name, ops := range map[string][]Operation{
		"cycle":        {op("a", plain(), "b"), op("b", plain(), "a")},
		"missing dep":  {op("a", plain(), "zz")},
		"duplicate id": {op("a", plain()), op("a", plain())},
		"bad id":       {op("a/b", plain())},
	} {
		if _, err := New("t", Options{}, ops, t0); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	a, b := op("a", plain()), op("b", plain())
	b.Name, b.Input = a.Name, a.Input
	_, err := New("t", Options{}, []Operation{a, b}, t0)
	wantCode(t, err, "duplicate_operation")
	b.AllowRepeat = true
	if _, err := New("t", Options{}, []Operation{a, b}, t0); err != nil {
		t.Fatal(err)
	}
}

func TestRetryBackoffThenFail(t *testing.T) {
	s := submit(t, Options{}, op("a", plain()))
	s.reply("a", notApplied).wantOp("a", OpRetryWait).wantOpen()
	if !s.wake.Equal(t0.Add(time.Second)) {
		t.Fatalf("wake %v", s.wake)
	}
	s.after(999 * time.Millisecond).wantOpen()
	s.after(time.Millisecond).wantOpen("a").reply("a", notApplied)
	s.after(time.Second).wantOpen()
	s.after(time.Second).wantOpen("a").reply("a", notApplied)
	s.wantOp("a", OpFailed).want(Failed)
}

func TestBackoffIsCapped(t *testing.T) {
	r := Retry{MaxAttempts: 100, Initial: time.Second, Max: 10 * time.Second}
	for n, want := range map[int]time.Duration{1: time.Second, 2: 2 * time.Second, 4: 8 * time.Second, 5: 10 * time.Second, 90: 10 * time.Second} {
		if got := r.backoff(n); got != want {
			t.Errorf("backoff(%d) = %v, want %v", n, got, want)
		}
	}
}

func TestRejectedIsNotRetried(t *testing.T) {
	submit(t, Options{}, op("a", plain())).reply("a", rejected).wantOpen().want(Failed)
}

func TestUnknownWithoutAWayToResolveNeedsAttention(t *testing.T) {
	s := submit(t, Options{}, op("a", plain()), op("b", plain(), "a")).reply("a", unknown)
	s.wantOp("a", OpUnknown).want(RequiresAttention).after(24 * time.Hour).wantOpen()
	wantCode(t, RetryOperation(s.tx, "a", "op", s.now), "outcome_unknown")

	s.do(Resolve(s.tx, "a", ResolvedApplied, json.RawMessage(`{"id":"h"}`), "op", s.now))
	s.wantOp("a", OpSucceeded).want(Running).wantOpen("b").reply("b", applied).want(Completed)
	if string(s.tx.Op("a").Output) != `{"id":"h"}` {
		t.Fatalf("output %s", s.tx.Op("a").Output)
	}
}

func TestResolveNotAppliedRetries(t *testing.T) {
	s := submit(t, Options{}, op("a", plain())).reply("a", unknown).want(RequiresAttention)
	s.do(Resolve(s.tx, "a", ResolvedNotApplied, nil, "op", s.now)).wantOp("a", OpRetryWait).want(Running)
	s.after(time.Minute).wantOpen("a").reply("a", applied).want(Completed)
}

func TestUnknownWithKeyResendsUntilTTL(t *testing.T) {
	p := plain()
	p.Idempotent, p.KeyTTL = true, time.Hour
	s := submit(t, Options{}, op("a", p)).reply("a", unknown).wantOp("a", OpUnknown).want(Running)
	s.after(time.Second).wantOpen("a").wantKind("a", false, false).reply("a", applied).want(Completed)

	s = submit(t, Options{}, op("a", p)).reply("a", unknown)
	s.after(time.Hour).wantOpen().want(RequiresAttention)
}

func TestSafeToRepeatResends(t *testing.T) {
	p := plain()
	p.SafeToRepeat = true
	s := submit(t, Options{}, op("a", p)).reply("a", unknown)
	s.after(48*time.Hour).wantOpen("a").reply("a", applied).want(Completed)
}

// A resend that was itself refused says nothing about the first request.
func TestRefusedResendDoesNotSettleTheFirstRequest(t *testing.T) {
	for _, second := range []Result{notApplied, rejected} {
		p := plain()
		p.SafeToRepeat = true
		p.Retry.MaxAttempts = 2
		s := submit(t, Options{}, op("a", p)).reply("a", unknown).after(time.Second).reply("a", second)
		s.wantOp("a", OpUnknown).want(RequiresAttention)
	}
}

func TestEffectNoneIsAlwaysRetried(t *testing.T) {
	p := Policy{Effect: None, Retry: retry3}
	s := submit(t, Options{}, op("a", p)).reply("a", unknown)
	s.after(time.Second).wantOpen("a").reply("a", unknown).after(2*time.Second).reply("a", unknown)
	s.wantOp("a", OpFailed).want(Failed)
}

func checked() Policy {
	p := plain()
	p.HasCheck, p.Settle, p.CheckRetry = true, 2*time.Minute, retry3
	return p
}

func TestCheckFound(t *testing.T) {
	s := submit(t, Options{}, op("a", checked())).reply("a", unknown).wantOpen("a").wantKind("a", false, true)
	s.reply("a", found).want(Completed)
	if string(s.tx.Op("a").Output) != `{"id":"found"}` {
		t.Fatalf("output %s", s.tx.Op("a").Output)
	}
}

func TestCheckNotFoundCountsOnlyAfterSettle(t *testing.T) {
	s := submit(t, Options{}, op("a", checked())).reply("a", unknown)
	s.now = s.now.Add(3 * time.Minute) // the check started early, its late answer proves nothing
	s.reply("a", notFound).wantOp("a", OpUnknown).wantOpen("a").wantKind("a", false, true)
	s.reply("a", notFound).wantOp("a", OpRetryWait)
	s.after(time.Minute).wantOpen("a").wantKind("a", false, false).reply("a", applied).want(Completed)

	s = submit(t, Options{}, op("a", checked())).reply("a", unknown).reply("a", notFound)
	if !s.wake.Equal(t0.Add(2 * time.Minute)) {
		t.Fatalf("wake %v", s.wake)
	}
}

func TestFailingCheckNeedsAttention(t *testing.T) {
	s := submit(t, Options{}, op("a", checked())).reply("a", unknown)
	s.reply("a", unknown).after(time.Second).reply("a", rejected).after(2*time.Second).reply("a", notApplied)
	s.wantOpen().want(RequiresAttention)
}

func TestKeyIsPreferredToCheck(t *testing.T) {
	p := checked()
	p.Idempotent, p.KeyTTL = true, time.Hour
	s := submit(t, Options{}, op("a", p)).reply("a", unknown).wantOpen()
	s.after(time.Second).wantKind("a", false, false).wantOpen("a")
}

// When undoing, sending the request again could cause the effect we are undoing.
func TestCheckIsPreferredToResendWhileStopping(t *testing.T) {
	p := checked()
	p.Idempotent, p.KeyTTL = true, time.Hour
	s := submit(t, Options{}, op("a", p))
	s.do(Cancel(s.tx, "op", s.now)).reply("a", unknown).wantOpen("a").wantKind("a", false, true)
	s.reply("a", notFound).after(2*time.Minute).reply("a", notFound).wantOp("a", OpFailed).want(Cancelled)
}

func TestMissingOutputNeedsAttention(t *testing.T) {
	s := submit(t, Options{}, op("a", plain()), op("b", plain(), "a"))
	s.reply("a", Result{Outcome: Applied, OutputMissing: true}).wantOp("a", OpSucceeded).want(RequiresAttention).wantOpen()
	s.do(Resolve(s.tx, "a", ResolvedApplied, json.RawMessage(`{"id":"h"}`), "op", s.now)).wantOpen("b")
}

func TestCompensationOrder(t *testing.T) {
	none := Policy{Effect: None, Retry: retry3}
	// c depends on a only through b, which has nothing to undo.
	s := submit(t, Options{}, op("a", plain()), op("b", none, "a"), op("c", plain(), "b"), op("x", plain()), op("z", plain(), "c", "x"))
	s.reply("a", applied).reply("b", applied)
	s.now = s.now.Add(time.Second)
	s.reply("c", applied)
	s.now = s.now.Add(time.Second)
	s.reply("x", applied)
	s.reply("z", rejected).want(Compensating)
	s.wantOpen("x").wantKind("x", true, false).reply("x", applied)
	s.wantOpen("c").reply("c", applied).wantOpen("a").reply("a", applied)
	s.want(Compensated).wantOp("a", OpCompensated).wantOp("b", OpSucceeded).wantOp("z", OpFailed)
}

func TestFailureWaitsForRunningWorkAndSkipsTheRest(t *testing.T) {
	s := submit(t, Options{}, op("a", plain()), op("b", plain()), op("c", plain(), "b"))
	s.reply("a", rejected).want(Running).wantOpen("b").wantOp("c", OpSkipped)
	s.reply("b", unknown).want(RequiresAttention).wantOpen()
	s.do(Resolve(s.tx, "b", ResolvedApplied, nil, "op", s.now)).want(Compensating).wantOpen("b").reply("b", applied).want(Compensated)
}

func TestFailedCompensationContinuesByDefault(t *testing.T) {
	run := func(opt Options) *sim {
		s := submit(t, opt, op("a", plain()), op("b", plain(), "a"), op("c", plain(), "b"))
		return s.reply("a", applied).reply("b", applied).reply("c", rejected).reply("b", rejected)
	}
	s := run(Options{}).wantOpen("a").reply("a", applied).want(RequiresAttention).wantOp("b", OpCompensationFailed)
	s.do(RetryOperation(s.tx, "b", "op", s.now)).want(Compensating).reply("b", applied).want(Compensated)

	s = run(Options{OnCompensationFailure: StopOnFailure}).wantOpen().want(RequiresAttention).wantOp("a", OpSucceeded)
	s.do(Resolve(s.tx, "b", ResolvedCompensated, nil, "op", s.now)).wantOpen("a").reply("a", applied).want(Compensated)
}

func TestUnknownCompensationIsNotRepeated(t *testing.T) {
	s := submit(t, Options{}, op("a", plain()), op("b", plain(), "a")).reply("a", applied).reply("b", rejected)
	s.reply("a", unknown).want(RequiresAttention).after(time.Hour).wantOpen()
	s.do(Resolve(s.tx, "a", ResolvedApplied, nil, "op", s.now)).wantOp("a", OpCompensated).want(Compensated)
}

func TestEffectWithoutCompensationIsNeverCompensated(t *testing.T) {
	p := plain()
	p.Effect, p.HasCompensate = Irreversible, false
	s := submit(t, Options{}, op("a", p), op("b", plain(), "a")).reply("a", applied).reply("b", rejected)
	s.want(RequiresAttention).wantOpen()
	s.do(Resolve(s.tx, "a", ResolvedKept, nil, "op", s.now)).want(PartiallyFailed)
}

func TestOnFailureKeep(t *testing.T) {
	s := submit(t, Options{OnFailure: Keep}, op("a", plain()), op("b", plain(), "a"), op("c", plain(), "b"))
	s.reply("a", applied).reply("b", rejected).want(PartiallyFailed).wantOp("c", OpSkipped).wantOpen()
	submit(t, Options{OnFailure: Keep}, op("a", plain())).reply("a", rejected).want(Failed)
}

func TestOnFailurePause(t *testing.T) {
	s := submit(t, Options{OnFailure: PauseOnFailure}, op("a", plain()), op("b", plain(), "a"))
	s.reply("a", rejected).want(Waiting).wantOp("b", OpPending)
	wantCode(t, Resume(s.tx, "op", s.now), "operation_failed")
	s.do(RetryOperation(s.tx, "a", "op", s.now)).wantOpen("a").reply("a", applied).reply("b", applied).want(Completed)

	s = submit(t, Options{OnFailure: PauseOnFailure}, op("a", plain()), op("b", plain(), "a")).reply("a", applied).reply("b", rejected)
	s.do(Compensate(s.tx, "op", s.now)).wantOpen("a").reply("a", applied).want(Compensated)
}

func TestManualRetryGetsAFreshBudget(t *testing.T) {
	s := submit(t, Options{OnFailure: PauseOnFailure}, op("a", plain()))
	for range 3 {
		s.reply("a", notApplied).after(time.Minute)
	}
	s.want(Waiting).do(RetryOperation(s.tx, "a", "op", s.now)).wantOpen("a").reply("a", notApplied).wantOp("a", OpRetryWait)
}

func TestApproval(t *testing.T) {
	needs := func() *sim {
		s := &sim{t: t, now: t0, open: map[string]Start{}, prep: func(_ *Transaction, o *Operation) error { o.NeedsApproval = o.ID == "a"; return nil }}
		s.tx, _ = New("tx1", Options{}, []Operation{op("a", plain()), op("b", plain())}, t0)
		return s.step()
	}
	s := needs().wantOpen("b").want(Running).reply("b", applied).want(Waiting).wantOp("a", OpAwaitingApproval)
	s.after(1000 * time.Hour).want(Waiting)
	s.do(Approve(s.tx, "a", "boss", s.now)).wantOpen("a").reply("a", applied).want(Completed)
	wantCode(t, Approve(s.tx, "a", "boss", s.now), "not_awaiting_approval")

	s = needs().reply("b", applied)
	s.do(Reject(s.tx, "a", "too much", "boss", s.now)).wantOp("a", OpFailed).wantOpen("b").reply("b", applied).want(Compensated)

	s = needs().reply("b", applied)
	s.do(Cancel(s.tx, "agent", s.now)).wantOp("a", OpSkipped)
	wantCode(t, Approve(s.tx, "a", "boss", s.now), "not_awaiting_approval")
}

func TestPrepareFailureFailsTheOperationWithoutACall(t *testing.T) {
	s := &sim{t: t, now: t0, open: map[string]Start{}, prep: func(*Transaction, *Operation) error { return errors.New("bad input") }}
	s.tx, _ = New("tx1", Options{}, []Operation{op("a", plain())}, t0)
	s.step().wantOpen().want(Failed)
}

func interactive(t *testing.T) *sim {
	return submit(t, Options{IdleTimeout: 15 * time.Minute}).want(Created)
}

func (s *sim) add(o Operation) *sim {
	s.t.Helper()
	_, _, err := AddOperation(s.tx, o, s.now)
	return s.do(err)
}

func TestInteractiveCommit(t *testing.T) {
	s := interactive(t)
	wantCode(t, Commit(s.tx, nil, "a", s.now), "nothing_to_commit")
	s.add(op("a", plain())).wantOpen("a").want(Running)
	wantCode(t, Commit(s.tx, nil, "a", s.now), "operation_unfinished")
	s.reply("a", applied).want(Running).add(op("b", plain())).reply("b", rejected).want(Running)
	wantCode(t, Commit(s.tx, nil, "a", s.now), "operation_failed")
	wantCode(t, Commit(s.tx, []string{"a", "b"}, "a", s.now), "not_failed")
	s.do(Commit(s.tx, []string{"b"}, "a", s.now)).want(Completed)
	if err := Commit(s.tx, nil, "a", s.now); err != nil {
		t.Fatalf("repeated commit: %v", err)
	}
	wantCode(t, Cancel(s.tx, "a", s.now), "transaction_finished")
}

func TestAddOperationDuplicates(t *testing.T) {
	s := interactive(t).add(op("a", plain())).reply("a", applied)

	again := op("a", plain())
	again.Input = json.RawMessage(` { "for" : "a" } `)
	got, isNew, err := AddOperation(s.tx, again, s.now)
	if err != nil || isNew || got.State != OpSucceeded {
		t.Fatalf("got %+v new=%v err=%v", got, isNew, err)
	}
	changed := op("a", plain())
	changed.Input = json.RawMessage(`{"for":"other"}`)
	_, _, err = AddOperation(s.tx, changed, s.now)
	wantCode(t, err, "operation_conflict")

	renamed := op("a2", plain())
	renamed.Name, renamed.Input = again.Name, again.Input
	_, _, err = AddOperation(s.tx, renamed, s.now)
	wantCode(t, err, "duplicate_operation")
	var e *Error
	if errors.As(err, &e); e.OperationID != "a" {
		t.Fatalf("earlier operation not named: %+v", e)
	}
	renamed.AllowRepeat = true
	s.add(renamed).wantOpen("a2")

	// Large numbers must not be confused by float rounding.
	n1, n2 := op("n1", plain()), op("n2", plain())
	n1.Name, n2.Name = "n", "n"
	n1.Input, n2.Input = json.RawMessage(`{"id":9007199254740993}`), json.RawMessage(`{"id":9007199254740992}`)
	s.add(n1).add(n2)
}

func TestReadsMayRepeat(t *testing.T) {
	p := Policy{Effect: None, Retry: retry3}
	a, b := op("a", p), op("b", p)
	b.Name, b.Input = a.Name, a.Input
	interactive(t).add(a).reply("a", applied).add(b).wantOpen("b")
}

func TestAbandonedInteractiveTransactionCompensates(t *testing.T) {
	s := interactive(t).add(op("a", plain()))
	s.after(time.Hour).want(Running) // a call in progress is not idleness
	s.reply("a", applied)
	if want := s.now.Add(15 * time.Minute); !s.wake.Equal(want) {
		t.Fatalf("wake %v, want %v", s.wake, want)
	}
	s.after(15*time.Minute - time.Second).want(Running)
	s.after(time.Second).want(Compensating).reply("a", applied).want(Compensated)
	_, _, err := AddOperation(s.tx, op("b", plain()), s.now)
	wantCode(t, err, "transaction_finished")

	interactive(t).after(15 * time.Minute).want(Cancelled)
}

func TestInteractiveNeedsAttentionBlocksNewWork(t *testing.T) {
	s := interactive(t).add(op("a", plain())).reply("a", unknown).want(RequiresAttention)
	_, _, err := AddOperation(s.tx, op("b", plain()), s.now)
	wantCode(t, err, "requires_attention")
	wantCode(t, Commit(s.tx, nil, "a", s.now), "operation_unfinished")
	s.after(time.Hour).want(RequiresAttention)
}

func TestPauseHoldsNewCalls(t *testing.T) {
	s := submit(t, Options{}, op("a", plain()), op("b", plain(), "a"))
	s.do(Pause(s.tx, "op", s.now)).want(Waiting).reply("a", applied).wantOpen().want(Waiting)
	s.do(Resume(s.tx, "op", s.now)).wantOpen("b").want(Running).reply("b", applied).want(Completed)
	wantCode(t, Pause(s.tx, "op", s.now), "transaction_finished")
}

func TestCancelBeforeAnyEffect(t *testing.T) {
	s := submit(t, Options{}, op("a", plain())).reply("a", notApplied)
	s.do(Cancel(s.tx, "op", s.now)).want(Cancelled).wantOp("a", OpFailed)
	if err := Cancel(s.tx, "op", s.now); err != nil {
		t.Fatalf("repeated cancel: %v", err)
	}
}

func TestRecoverMarksRunningAttemptsUnknown(t *testing.T) {
	s := submit(t, Options{}, op("a", plain()), op("b", checked()))
	if !Recover(s.tx, s.now) {
		t.Fatal("nothing recovered")
	}
	s.open = map[string]Start{}
	s.step().wantOp("a", OpUnknown).wantOpen("b").wantKind("b", false, true).want(RequiresAttention)
	if Recover(&Transaction{State: Completed}, s.now) {
		t.Fatal("recovered a finished transaction")
	}
}

func TestLateResultIsRefused(t *testing.T) {
	s := submit(t, Options{}, op("a", plain()))
	st := s.open["a"]
	s.reply("a", applied)
	if err := Record(s.tx, "a", st.AttemptID, unknown, s.now); err == nil {
		t.Fatal("closed attempt accepted a second result")
	}
}

func TestTransactionSurvivesJSON(t *testing.T) {
	s := submit(t, Options{}, op("a", checked())).reply("a", unknown)
	b, err := json.Marshal(s.tx)
	if err != nil {
		t.Fatal(err)
	}
	var back Transaction
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	s.tx = &back
	s.reply("a", found).want(Completed)
}

func TestFailureWhilePausedWaitsForResume(t *testing.T) {
	s := submit(t, Options{}, op("a", plain()), op("b", plain())).reply("a", applied)
	s.do(Pause(s.tx, "op", s.now)).reply("b", rejected).want(Waiting).wantOpen()
	s.do(Resume(s.tx, "op", s.now)).want(Compensating).wantOpen("a")
}

func TestUnknownWorkIsResolvedBeforeCompensationStarts(t *testing.T) {
	s := submit(t, Options{}, op("a", plain()), op("b", checked()), op("c", plain()))
	s.reply("a", applied).reply("b", unknown).reply("c", rejected)
	s.want(Running).wantOpen("b").wantKind("b", false, true)
	s.reply("b", found).want(Compensating)
}

func TestSameJSONComparesNumbersByValue(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		same bool
	}{
		{"20", "20.0", true}, {"20", "2e1", true}, {"20", "0.2E+2", true}, {"0", "-0.0", true}, {"-5", "-5.00", true},
		{"0.1", "0.10", true}, {"1", "10", false}, {"1", "-1", false}, {"1", `"1"`, false},
		{"9007199254740993", "9007199254740992", false}, {"1e999999999999999999999", "1e999999999999999999998", false},
	} {
		if SameJSON(json.RawMessage(`{"n":`+tc.a+`}`), json.RawMessage(`{"n":`+tc.b+`}`)) != tc.same {
			t.Errorf("%s and %s: want same=%v", tc.a, tc.b, tc.same)
		}
	}
}

func TestResolveAppliedNeedsTheDeclaredOutputs(t *testing.T) {
	a := op("a", plain())
	a.Outputs = []string{"id"}
	s := submit(t, Options{}, a, op("b", plain(), "a")).reply("a", unknown)
	for _, out := range []string{``, `{}`, `{"idd":"x"}`, `"x"`, `null`} {
		err := Resolve(s.tx, "a", ResolvedApplied, json.RawMessage(out), "op", s.now)
		wantCode(t, err, "output_needed")
	}
	s.wantOp("a", OpUnknown)
	// Someone who really cannot find the value can say so.
	s.do(Resolve(s.tx, "a", ResolvedApplied, json.RawMessage(`{"id":null}`), "op", s.now)).wantOpen("b")

	s = submit(t, Options{}, a).reply("a", Result{Outcome: Applied, OutputMissing: true})
	wantCode(t, Resolve(s.tx, "a", ResolvedApplied, nil, "op", s.now), "output_needed")
}

// The output was missing when undoing began. Supplying it makes a retry work.
func TestMissingOutputCanBeSuppliedAfterAFailedCompensation(t *testing.T) {
	a := op("a", plain())
	a.Outputs = []string{"id"}
	s := submit(t, Options{}, a)
	s.do(Cancel(s.tx, "op", s.now)).reply("a", Result{Outcome: Applied, OutputMissing: true}).reply("a", rejected)
	s.wantOp("a", OpCompensationFailed).want(RequiresAttention)
	s.do(Resolve(s.tx, "a", ResolvedApplied, json.RawMessage(`{"id":"T1"}`), "op", s.now))
	s.do(RetryOperation(s.tx, "a", "op", s.now)).reply("a", applied).want(Compensated)
}

func TestKeepingAnUnknownCompensationLetsTheRestContinue(t *testing.T) {
	for _, policy := range []string{"", StopOnFailure} {
		s := submit(t, Options{OnCompensationFailure: policy}, op("a", plain()), op("b", plain(), "a"), op("c", plain(), "b"))
		s.reply("a", applied).reply("b", applied).reply("c", rejected).reply("b", unknown)
		s.do(Resolve(s.tx, "b", ResolvedKept, nil, "op", s.now)).wantOpen("a").reply("a", applied).want(PartiallyFailed)
	}
}

func TestCompensationsNeverOverlap(t *testing.T) {
	s := submit(t, Options{}, op("a", plain()), op("b", plain()), op("c", plain(), "a", "b"))
	s.reply("b", applied)
	s.now = s.now.Add(time.Second)
	s.reply("a", applied).reply("c", rejected).reply("a", rejected).wantOpen("b")
	s.do(RetryOperation(s.tx, "a", "op", s.now)).wantOpen("b")
	s.reply("b", applied).wantOpen("a").reply("a", applied).want(Compensated)
}

func TestResumeOfAnEmptyTransactionIsNotWaiting(t *testing.T) {
	s := interactive(t)
	s.do(Pause(s.tx, "op", s.now)).want(Waiting).do(Resume(s.tx, "op", s.now)).want(Running)
	s.add(op("a", plain())).wantOpen("a")
}

// A person said yes while the agent was away. Undoing that unasked would
// surprise them, so they decide what happens next.
func TestWorkApprovedWhileTheAgentIsAwayIsLeftToAPerson(t *testing.T) {
	approvedLate := func(r Result) *sim {
		s := interactive(t)
		s.prep = func(_ *Transaction, o *Operation) error { o.NeedsApproval = o.ID == "pay"; return nil }
		s.add(op("note", plain())).reply("note", applied).add(op("pay", plain())).want(Waiting)
		s.after(3 * time.Hour).want(Waiting)
		return s.do(Approve(s.tx, "pay", "boss", s.now)).reply("pay", r)
	}
	s := approvedLate(applied).after(15*time.Minute - time.Second).want(Running)
	s.after(time.Second).want(RequiresAttention).wantOpen()
	if !strings.Contains(s.tx.Reason, "pay") || !s.wake.IsZero() {
		t.Fatalf("reason %q, wake %v", s.tx.Reason, s.wake)
	}
	s.after(100 * time.Hour).want(RequiresAttention)
	s.do(Commit(s.tx, nil, "boss", s.now)).want(Completed)

	s = approvedLate(applied).after(time.Hour).want(RequiresAttention)
	s.do(Compensate(s.tx, "boss", s.now)).want(Compensating).reply("pay", applied).reply("note", applied).want(Compensated)

	s = approvedLate(applied).after(time.Hour)
	s.do(Pause(s.tx, "boss", s.now)).want(Waiting).do(Resume(s.tx, "boss", s.now)).want(Running).after(time.Hour).want(RequiresAttention)

	// The agent comes back, continues and leaves again: now it is abandoned.
	s = approvedLate(applied).after(time.Hour).add(op("more", plain())).want(Running)
	if s.tx.Reason != "" {
		t.Fatalf("stale reason %q", s.tx.Reason)
	}
	s.reply("more", applied).after(time.Hour).want(Compensating)

	// Nothing was achieved by the approval, so there is nothing to keep.
	approvedLate(rejected).after(time.Hour).want(Compensating)
}

func (s *sim) wantReason(want string) *sim {
	s.t.Helper()
	if s.tx.Reason != want {
		s.t.Fatalf("%s because %q, want %q", s.tx.State, s.tx.Reason, want)
	}
	return s
}

func TestReasonSaysWhatIsNeededNow(t *testing.T) {
	const doubt = "the outcome of operation a is unknown"
	stuck := func() *sim {
		return submit(t, Options{}, op("a", plain())).reply("a", unknown).want(RequiresAttention).wantReason(doubt)
	}
	s := stuck()
	s.do(Pause(s.tx, "op", s.now)).wantReason(doubt)
	s.do(Resume(s.tx, "op", s.now)).want(RequiresAttention).wantReason(doubt)

	s = stuck()
	s.do(Pause(s.tx, "op", s.now))
	s.do(Resolve(s.tx, "a", ResolvedApplied, nil, "op", s.now)).want(Waiting).wantReason("paused by op")

	s = stuck()
	s.do(Cancel(s.tx, "agent", s.now)).want(RequiresAttention).wantReason(doubt)
	s.do(Resolve(s.tx, "a", ResolvedNotApplied, nil, "op", s.now)).want(Cancelled).wantReason("cancelled by agent")
}

func TestExpiredKeyIsReplacedAfterAnAnswer(t *testing.T) {
	p := plain()
	p.Idempotent, p.KeyTTL = true, time.Hour
	for wait, want := range map[time.Duration]int{time.Minute: 0, 2 * time.Hour: 1} {
		s := submit(t, Options{}, op("a", p))
		s.reply("a", notApplied)
		s.after(wait).wantOpen("a")
		if got := s.tx.Op("a").Forward.KeyFrom; got != want {
			t.Errorf("sent again after %v: key from attempt %d, want %d", wait, got, want)
		}
	}
	// The same after a person found out that nothing happened.
	s := submit(t, Options{}, op("a", p)).reply("a", unknown).after(2 * time.Hour).want(RequiresAttention)
	s.do(Resolve(s.tx, "a", ResolvedNotApplied, nil, "op", s.now)).after(time.Minute).wantOpen("a")
	if got := s.tx.Op("a").Forward.KeyFrom; got != 1 {
		t.Errorf("key from attempt %d, want 1", got)
	}
}

func TestDecisionsOfferedToAPerson(t *testing.T) {
	check := func(name string, s *sim, id string, wantOp, wantTx []string) {
		t.Helper()
		if got := s.tx.OpDecisions(s.tx.Op(id)); !slices.Equal(got, wantOp) {
			t.Errorf("%s: operation offers %v, want %v", name, got, wantOp)
		}
		if got := s.tx.Decisions(); !slices.Equal(got, wantTx) {
			t.Errorf("%s: transaction offers %v, want %v", name, got, wantTx)
		}
	}
	open := []string{"pause", "compensate"}
	check("running", submit(t, Options{}, op("a", plain())), "a", nil, open)
	check("unknown", submit(t, Options{}, op("a", plain())).reply("a", unknown), "a", []string{"applied", "not_applied"}, open)
	check("no output", submit(t, Options{}, op("a", plain())).reply("a", Result{Outcome: Applied, OutputMissing: true}), "a", []string{"applied"}, open)
	check("paused on failure", submit(t, Options{OnFailure: PauseOnFailure}, op("a", plain())).reply("a", rejected), "a", []string{"retry"}, []string{"compensate"})
	check("done", submit(t, Options{}, op("a", plain())).reply("a", applied), "a", nil, nil)

	needs := op("a", plain())
	needs.Prepared, needs.NeedsApproval = true, true
	check("approval", submit(t, Options{}, needs), "a", []string{"approve", "reject"}, open)

	s := submit(t, Options{}, op("a", plain()))
	check("paused", s.do(Pause(s.tx, "op", s.now)), "a", nil, []string{"resume", "compensate"})

	undoing := func() *sim {
		return submit(t, Options{}, op("a", plain()), op("b", plain(), "a")).reply("a", applied).reply("b", rejected).wantKind("a", true, false)
	}
	check("undoing", undoing(), "a", nil, nil)
	check("undo unknown", undoing().reply("a", unknown), "a", []string{"applied", "not_applied", "kept"}, nil)
	check("undo failed", undoing().reply("a", rejected), "a", []string{"retry", "compensated", "kept"}, nil)

	final := plain()
	final.HasCompensate = false
	check("cannot be undone", submit(t, Options{}, op("a", final), op("b", plain(), "a")).reply("a", applied).reply("b", rejected), "a", []string{"compensated", "kept"}, nil)
}
