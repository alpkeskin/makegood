package engine

import (
	"fmt"
	"slices"
	"time"
)

var txStates = []TxState{Created, Running, Waiting, Compensating, RequiresAttention,
	Completed, Compensated, Failed, PartiallyFailed, Cancelled}

var opStates = []OpState{OpPending, OpAwaitingApproval, OpRunning, OpRetryWait, OpUnknown, OpSucceeded,
	OpFailed, OpSkipped, OpCompensating, OpCompensated, OpCompensationFailed}

var txMoves = map[TxState][]TxState{
	Created:           {Running, Waiting, Cancelled},
	Running:           {Waiting, Completed, Compensating, Failed, PartiallyFailed, Cancelled, RequiresAttention},
	Waiting:           {Running, Compensating, Failed, Cancelled},
	Compensating:      {Compensated, RequiresAttention},
	RequiresAttention: {Running, Compensating, Completed, PartiallyFailed},
}

var opMoves = map[OpState][]OpState{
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

func CanMove(from, to TxState) bool   { return slices.Contains(txMoves[from], to) }
func CanMoveOp(from, to OpState) bool { return slices.Contains(opMoves[from], to) }

// TxStates lists every state.
func TxStates() []TxState { return slices.Clone(txStates) }

func (s TxState) Valid() bool { return slices.Contains(txStates, s) }

// Final reports whether the transaction can never change again.
func (s TxState) Final() bool { return len(txMoves[s]) == 0 }

var txEvents = map[TxState]string{
	Running:           "transaction.started",
	Waiting:           "transaction.waiting",
	Compensating:      "transaction.compensating",
	RequiresAttention: "transaction.requires_attention",
	Completed:         "transaction.completed",
	Compensated:       "transaction.compensated",
	Failed:            "transaction.failed",
	PartiallyFailed:   "transaction.partially_failed",
	Cancelled:         "transaction.cancelled",
}

// move takes the transaction to a state. One change can cross two allowed
// steps, such as an approval granted for work that has already been cancelled
// elsewhere; the step in between is then recorded as well.
func (tx *Transaction) move(to TxState, now time.Time) {
	if tx.State == to {
		return
	}
	if !CanMove(tx.State, to) {
		via := slices.IndexFunc(txMoves[tx.State], func(s TxState) bool { return CanMove(s, to) })
		if via < 0 {
			panic(fmt.Sprintf("engine: transaction %s cannot move from %s to %s", tx.ID, tx.State, to))
		}
		tx.move(txMoves[tx.State][via], now)
	}
	from := tx.State
	tx.State = to
	if to != Waiting && to != RequiresAttention {
		tx.WaitingSince = time.Time{}
	} else if tx.WaitingSince.IsZero() {
		tx.WaitingSince = now
	}
	typ := txEvents[to]
	if to == Running && from != Created {
		typ = "transaction.resumed"
	}
	var data map[string]any
	if tx.Reason != "" && to != Running && to != Completed {
		data = map[string]any{"reason": tx.Reason}
	}
	if to.Final() {
		tx.CompletedAt = now
	}
	tx.emit(now, "", typ, data)
}

func (tx *Transaction) moveOp(op *Operation, to OpState, now time.Time) {
	if op.State == to {
		return
	}
	if !CanMoveOp(op.State, to) {
		panic(fmt.Sprintf("engine: operation %s/%s cannot move from %s to %s", tx.ID, op.ID, op.State, to))
	}
	op.State = to
	tx.LastActivity = now
	switch to {
	case OpSucceeded, OpFailed, OpSkipped:
		op.FinishedAt = now
	}
}
