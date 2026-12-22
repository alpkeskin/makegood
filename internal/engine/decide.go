package engine

import (
	"slices"
	"time"
)

// Start is a call to make. Its attempt is already recorded as running, so the
// transaction must be saved before the call is made.
type Start struct {
	OperationID  string
	AttemptID    string
	Compensation bool
	Check        bool
	First        bool // the operation was PENDING when this send was decided
}

type Plan struct {
	Start  []Start
	Asked  []string  // operations that now begin to wait for approval
	WakeAt time.Time // when to call Decide again if nothing else happens; zero for never
}

func (p *Plan) wake(t time.Time) {
	if p.WakeAt.IsZero() || t.Before(p.WakeAt) {
		p.WakeAt = t
	}
}

// Prepare makes an operation's input final and sets NeedsApproval and
// UniqueValue. It runs once, when the operations it depends on are done.
type Prepare func(*Transaction, *Operation) error

// Decide advances the transaction as far as it can go at this moment.
func Decide(tx *Transaction, now time.Time, prepare Prepare) Plan {
	var p Plan
	if tx.State.Final() {
		return p
	}
	tx.checkIdle(now, &p)
	for changed := true; changed; {
		changed = tx.reactToFailure(now)
		for i := range tx.Operations {
			changed = tx.forward(&tx.Operations[i], now, prepare, &p) || changed
		}
	}
	if tx.undoing() && !tx.forwardActive() {
		tx.compensateNext(now, &p)
	}
	tx.settle(now)
	// One that was skipped in this same decision does not wait after all.
	p.Asked = slices.DeleteFunc(p.Asked, func(id string) bool { return tx.Op(id).State != OpAwaitingApproval })
	if tx.State.Final() {
		p.WakeAt = time.Time{}
	}
	return p
}

func (tx *Transaction) undoing() bool { return tx.Stop != "" && tx.Stop != stopKeep }

func (tx *Transaction) checkIdle(now time.Time, p *Plan) {
	if tx.Committed || tx.Stop != "" || tx.Paused || tx.held() || tx.IdleTimeout <= 0 || tx.needsPerson() {
		return
	}
	if !tx.allSettled() {
		return
	}
	if !tx.idle(now) {
		p.wake(tx.LastActivity.Add(tx.IdleTimeout))
		return
	}
	if tx.approvedWhileAway() != nil {
		return // settle hands it to a person
	}
	tx.stop(stopAbandoned, "no activity for "+tx.IdleTimeout.String())
}

// approvedWhileAway finds work a person approved and the agent has not followed
// up on. They did not ask for it to be undone, so an idle transaction waits for
// a person instead.
func (tx *Transaction) approvedWhileAway() *Operation {
	var found *Operation
	for i := range tx.Operations {
		if op := &tx.Operations[i]; op.Approved && op.State == OpSucceeded && op.hasEffect() {
			found = op
		} else if found != nil && op.CreatedAt.After(found.FinishedAt) {
			found = nil
		}
	}
	return found
}

func (tx *Transaction) idle(now time.Time) bool {
	return !tx.Committed && tx.IdleTimeout > 0 && !now.Before(tx.LastActivity.Add(tx.IdleTimeout))
}

func settled(s OpState) bool { return s == OpSucceeded || s == OpFailed || s == OpSkipped }

func (tx *Transaction) allSettled() bool {
	return !tx.any(func(o *Operation) bool { return !settled(o.State) })
}

func (tx *Transaction) stop(why, reason string) {
	tx.Stop, tx.HeldReason = why, reason
	tx.Paused, tx.PausedOnFailed = false, false
}

func (tx *Transaction) firstFailed() *Operation {
	for i := range tx.Operations {
		if op := &tx.Operations[i]; op.State == OpFailed && !slices.Contains(tx.AcceptFailed, op.ID) {
			return op
		}
	}
	return nil
}

func (tx *Transaction) reactToFailure(now time.Time) bool {
	if !tx.Committed || tx.Stop != "" || tx.Paused {
		return false
	}
	op := tx.firstFailed()
	if op == nil {
		return false
	}
	reason := "operation " + op.ID + " failed"
	switch tx.OnFailure {
	case PauseOnFailure:
		tx.Paused, tx.PausedOnFailed, tx.HeldReason = true, true, reason
	case Keep:
		tx.stop(stopKeep, reason)
	default:
		tx.stop(stopFailure, reason)
	}
	return true
}

// needsPerson reports whether forward work is blocked on a human answer.
func (tx *Transaction) needsPerson() bool {
	for i := range tx.Operations {
		op := &tx.Operations[i]
		if op.Forward.Stuck || op.OutputMissing && tx.Stop == "" {
			return true
		}
	}
	return false
}

// forward advances one operation and reports whether its state changed in a way
// that can affect others.
func (tx *Transaction) forward(op *Operation, now time.Time, prepare Prepare, p *Plan) bool {
	switch op.State {
	case OpPending, OpAwaitingApproval:
		if tx.Stop != "" {
			tx.moveOp(op, OpSkipped, now)
			tx.emit(now, op.ID, "operation.skipped", nil)
			return true
		}
		if op.State == OpAwaitingApproval || tx.Paused || tx.held() || tx.needsPerson() || !tx.dependenciesDone(op) {
			return false
		}
		if !op.Prepared {
			if err := prepare(tx, op); err != nil {
				tx.fail(op, err.Error(), now)
				return true
			}
			op.Prepared = true
		}
		if op.NeedsApproval && !op.Approved {
			tx.moveOp(op, OpAwaitingApproval, now)
			p.Asked = append(p.Asked, op.ID)
			tx.emit(now, op.ID, "operation.approval_required", map[string]any{"name": op.Name})
			return true
		}
	case OpRetryWait, OpUnknown:
		if op.Forward.Stuck || op.Forward.open() != nil || tx.held() && !op.Forward.Uncertain {
			return false
		}
	default:
		return false
	}

	// While held a repeat has to wait, so a check is preferred as well.
	kind, at := op.Forward.next(op.Policy, tx.Stop != "" || tx.held(), now)
	if tx.held() && kind == stepSend || tx.Paused && (kind == stepSend || kind == stepCheck) {
		return false
	}
	switch kind {
	case stepWait:
		p.wake(at)
	case stepSend, stepCheck:
		if op.Forward.Allowed == 0 {
			op.Forward.Allowed = op.Policy.Retry.MaxAttempts
		}
		first := op.State == OpPending
		if kind == stepSend {
			tx.moveOp(op, OpRunning, now)
		}
		a := op.Forward.start(kind == stepCheck, op.ID+"/f", now)
		p.Start = append(p.Start, Start{OperationID: op.ID, AttemptID: a.ID, Check: a.Check, First: first})
		tx.emit(now, op.ID, pick(a.Check, "operation.check_started", "operation.started"), map[string]any{"attempt": a.ID, "name": op.Name})
	case stepFail:
		tx.fail(op, op.Error, now)
		return true
	case stepStuck:
		op.Forward.Stuck = true
		return true
	}
	return false
}

func pick(cond bool, a, b string) string {
	if cond {
		return a
	}
	return b
}

func (tx *Transaction) fail(op *Operation, reason string, now time.Time) {
	op.Error = reason
	tx.moveOp(op, OpFailed, now)
	tx.emit(now, op.ID, "operation.failed", map[string]any{"error": reason})
}

func (tx *Transaction) dependenciesDone(op *Operation) bool {
	for _, d := range op.DependsOn {
		if tx.Op(d).State != OpSucceeded {
			return false
		}
	}
	return true
}

func (tx *Transaction) forwardActive() bool {
	return slices.ContainsFunc(tx.Operations, func(o Operation) bool {
		return o.State == OpRunning || o.State == OpRetryWait || o.State == OpUnknown
	})
}

// compensateNext keeps at most one compensation going, in reverse dependency
// order with the latest completion first.
func (tx *Transaction) compensateNext(now time.Time, p *Plan) {
	if tx.any(func(o *Operation) bool { return o.Undo.open() != nil }) {
		return
	}
	blocked := false
	for i := range tx.Operations {
		op := &tx.Operations[i]
		if op.State == OpCompensating && !op.Undo.Stuck && tx.undo(op, now, p) {
			return
		}
		blocked = blocked || op.State == OpCompensationFailed && !op.Kept || op.State == OpCompensating
	}
	if blocked && tx.OnCompensationFailure == StopOnFailure {
		return
	}
	var pick *Operation
	for i := range tx.Operations {
		op := &tx.Operations[i]
		if !canUndo(op) || tx.dependentCanUndo(op.ID, map[string]bool{}) {
			continue
		}
		if pick == nil || !op.FinishedAt.Before(pick.FinishedAt) {
			pick = op
		}
	}
	if pick == nil {
		return
	}
	tx.moveOp(pick, OpCompensating, now)
	pick.Undo.Allowed = pick.Compensation.Retry.MaxAttempts
	tx.undo(pick, now, p)
}

func canUndo(op *Operation) bool {
	return op.State == OpSucceeded && op.hasEffect() && op.Policy.HasCompensate && !op.Kept
}

func (tx *Transaction) dependentCanUndo(id string, seen map[string]bool) bool {
	for i := range tx.Operations {
		op := &tx.Operations[i]
		if seen[op.ID] || !slices.Contains(op.DependsOn, id) {
			continue
		}
		seen[op.ID] = true
		if canUndo(op) || tx.dependentCanUndo(op.ID, seen) {
			return true
		}
	}
	return false
}

// undo advances one compensation and reports whether it is still in progress.
func (tx *Transaction) undo(op *Operation, now time.Time, p *Plan) bool {
	kind, at := op.Undo.next(op.Compensation, false, now)
	switch kind {
	case stepWait:
		p.wake(at)
	case stepSend, stepCheck:
		a := op.Undo.start(kind == stepCheck, op.ID+"/c", now)
		p.Start = append(p.Start, Start{OperationID: op.ID, AttemptID: a.ID, Compensation: true, Check: a.Check})
		tx.emit(now, op.ID, pick(a.Check, "compensation.check_started", "compensation.started"), map[string]any{"attempt": a.ID})
	case stepFail:
		tx.failUndo(op, op.Error, now)
		return false
	case stepStuck:
		op.Undo.Stuck = true
		return false
	}
	return true
}

func (tx *Transaction) failUndo(op *Operation, reason string, now time.Time) {
	op.Error = reason
	tx.moveOp(op, OpCompensationFailed, now)
	tx.emit(now, op.ID, "compensation.failed", map[string]any{"error": reason})
}

// settle derives the transaction state from its operations.
func (tx *Transaction) settle(now time.Time) {
	if tx.needsPerson() {
		for i := range tx.Operations {
			switch op := &tx.Operations[i]; {
			case op.Forward.Stuck:
				tx.Reason = "the outcome of operation " + op.ID + " is unknown"
			case op.OutputMissing && tx.Stop == "":
				tx.Reason = "operation " + op.ID + " succeeded but its reply lacked a declared output"
			}
		}
		tx.move(RequiresAttention, now)
		return
	}
	if tx.Stop != "" || tx.Paused {
		tx.Reason = tx.HeldReason
	}
	switch {
	case tx.held() && !(tx.Committed && tx.allSettled()):
		tx.Reason = "the client was stopped by " + tx.HeldBy
		tx.move(Waiting, now)
	case tx.Stop == "":
		tx.settleForward(now)
	case tx.forwardActive():
		tx.move(Running, now)
	case tx.Stop == stopKeep:
		if tx.any(func(o *Operation) bool { return o.hasEffect() }) {
			tx.move(PartiallyFailed, now)
		} else {
			tx.move(Failed, now)
		}
	default:
		tx.settleUndo(now)
	}
}

func (tx *Transaction) any(f func(*Operation) bool) bool {
	for i := range tx.Operations {
		if f(&tx.Operations[i]) {
			return true
		}
	}
	return false
}

func (tx *Transaction) settleForward(now time.Time) {
	switch {
	case tx.Paused:
		tx.move(Waiting, now)
	case len(tx.Operations) == 0 && tx.State != Waiting:
	case tx.forwardActive():
		tx.Reason = ""
		tx.move(Running, now)
	case tx.any(func(o *Operation) bool { return o.State == OpAwaitingApproval }):
		tx.move(Waiting, now)
	case tx.Committed:
		tx.Reason = ""
		tx.move(Completed, now)
	case tx.idle(now) && tx.approvedWhileAway() != nil:
		tx.Reason = "operation " + tx.approvedWhileAway().ID + " was approved, but the agent did not continue; commit or compensate"
		tx.move(RequiresAttention, now)
	default:
		tx.Reason = ""
		tx.move(Running, now)
	}
}

func (tx *Transaction) settleUndo(now time.Time) {
	var progress, left, kept, undone bool
	for i := range tx.Operations {
		op := &tx.Operations[i]
		switch {
		case op.State == OpCompensating && !op.Undo.Stuck:
			progress = true
		case op.Kept:
			kept = true
		case op.hasEffect():
			left = true
		case op.State == OpCompensated:
			undone = true
		}
	}
	switch {
	case progress:
		tx.move(Compensating, now)
	case left:
		tx.Reason = "some effects could not be compensated"
		tx.move(RequiresAttention, now)
	case kept:
		tx.move(PartiallyFailed, now)
	case undone:
		tx.move(Compensated, now)
	case tx.Stop == stopFailure:
		tx.move(Failed, now)
	default:
		tx.move(Cancelled, now)
	}
}
