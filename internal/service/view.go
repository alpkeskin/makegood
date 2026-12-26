package service

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/alpkeskin/makegood/internal/catalog"
	"github.com/alpkeskin/makegood/internal/engine"
)

// Transaction is what clients see. Sensitive fields are masked.
type Transaction struct {
	ID           string            `json:"id"`
	Key          string            `json:"key,omitempty"`
	ParentID     string            `json:"parent_id,omitempty"`
	Client       string            `json:"client"`
	State        engine.TxState    `json:"state"`
	Reason       string            `json:"reason,omitempty"`
	Guidance     string            `json:"guidance,omitempty"`
	Metadata     map[string]string `json:"metadata,omitempty"`
	CreatedAt    time.Time         `json:"created_at"`
	CompletedAt  time.Time         `json:"completed_at,omitzero"`
	DurationMS   int64             `json:"duration_ms,omitempty"`
	WaitingSince time.Time         `json:"waiting_since,omitzero"`
	ErasedAt     time.Time         `json:"erased_at,omitzero"` // its details were removed
	Operations   []Operation       `json:"operations,omitempty"`
	Decisions    []string          `json:"decisions,omitempty"` // what the person asking can do now
}

type Operation struct {
	ID                   string          `json:"id"`
	Operation            string          `json:"operation"`
	State                engine.OpState  `json:"state"`
	Guidance             string          `json:"guidance,omitempty"`
	Effect               engine.Effect   `json:"effect"`
	Description          string          `json:"description,omitempty"` // for people, like the two below
	Decisions            []string        `json:"decisions,omitempty"`
	Outputs              []string        `json:"outputs,omitempty"`   // names a person gives when resolving as applied
	Approvals            int             `json:"approvals,omitempty"` // how many people have to approve, if more than one
	ApprovedBy           []string        `json:"approved_by,omitempty"`
	DependsOn            []string        `json:"depends_on,omitempty"`
	Input                json.RawMessage `json:"input,omitempty"`
	Output               json.RawMessage `json:"output,omitempty"`
	Error                string          `json:"error,omitempty"`
	Kept                 bool            `json:"kept,omitempty"`
	Repeats              *engine.Repeat  `json:"repeats,omitempty"` // earlier work of this client that did the same
	Attempts             []Attempt       `json:"attempts,omitempty"`
	CompensationAttempts []Attempt       `json:"compensation_attempts,omitempty"`
}

type Attempt struct {
	engine.Attempt
	DurationMS int64 `json:"duration_ms"`
}

// Clean keeps text that came from agents from controlling a terminal or a
// message, and from reading differently than it is, such as by turning its
// direction around.
func Clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.In(r, unicode.C, unicode.Zl, unicode.Zp) {
			return '?'
		}
		return r
	}, s)
}

func viewTx(who Identity, tx *engine.Transaction) *Transaction {
	v := &Transaction{ID: tx.ID, Key: tx.Key, ParentID: tx.ParentID, Client: tx.Owner, State: tx.State, Reason: tx.Reason,
		Metadata: tx.Metadata, CreatedAt: tx.CreatedAt, CompletedAt: tx.CompletedAt,
		WaitingSince: tx.WaitingSince, ErasedAt: tx.ErasedAt}
	if !tx.CompletedAt.IsZero() {
		v.DurationMS = tx.CompletedAt.Sub(tx.CreatedAt).Milliseconds()
	}
	for i := range tx.Operations {
		op := &tx.Operations[i]
		o := viewOp(op)
		if who.seesAll() {
			o.Description, o.Outputs = catalog.Description(op), op.Outputs
		}
		// Someone who approved has answered; the question is now for another.
		if who.may(op.Name) && !(op.State == engine.OpAwaitingApproval && slices.Contains(op.ApprovedBy, who.Name)) {
			o.Decisions = tx.OpDecisions(op)
		}
		v.Operations = append(v.Operations, *o)
	}
	if who.mayAll(tx) {
		v.Decisions = tx.Decisions()
	}
	return v
}

// asks reports whether it waits for an answer of the person it was made for.
// Pausing and undoing are always possible, so they are no question.
func (tx *Transaction) asks() bool {
	return slices.Contains(tx.Decisions, "commit") || slices.Contains(tx.Decisions, "resume") ||
		slices.ContainsFunc(tx.Operations, func(op Operation) bool { return len(op.Decisions) > 0 })
}

// Resumed tells an agent what it has found when its key was already in use.
func (tx *Transaction) Resumed() string {
	switch {
	case !tx.ErasedAt.IsZero():
		return "This task was already dealt with: an earlier transaction with this key ended as " + string(tx.State) + ", and its details have been removed since. Nothing new was started. Do not run its operations again."
	case tx.State == engine.Completed:
		return "This task is already finished: the transaction with this key was committed earlier. Nothing new was started. Do not run its operations again; report their results."
	case tx.State.Final():
		return "An earlier transaction with this key ended as " + string(tx.State) + ". Nothing new was started. Look at its operations first. Begin with a new key only if the task should be tried again."
	case tx.State == engine.Compensating:
		return "This transaction was begun earlier with this key and is now being undone. It takes no more operations."
	case len(tx.Operations) == 0:
		return "This transaction was begun earlier with this key. Nothing has been run in it yet. Continue with it."
	}
	return "This transaction was begun earlier with this key, and the operations listed belong to it. Do not run them again. Run only what is still missing, then commit."
}

func viewOp(op *engine.Operation) *Operation {
	input, output := catalog.Masked(op)
	return &Operation{ID: op.ID, Operation: op.Name, State: op.State, Guidance: guidance(op), Effect: op.Policy.Effect,
		DependsOn: op.DependsOn, Approvals: op.Approvals, ApprovedBy: op.ApprovedBy, Input: input, Output: output, Error: op.Error, Kept: op.Kept, Repeats: op.Repeats,
		Attempts: viewAttempts(op.Forward.Attempts), CompensationAttempts: viewAttempts(op.Undo.Attempts)}
}

func viewAttempts(in []engine.Attempt) []Attempt {
	var out []Attempt
	for _, a := range in {
		v := Attempt{Attempt: a}
		if !a.EndedAt.IsZero() {
			v.DurationMS = a.EndedAt.Sub(a.StartedAt).Milliseconds()
		}
		out = append(out, v)
	}
	return out
}

// guidance tells an agent what to do when the state alone invites a mistake.
func guidance(op *engine.Operation) string {
	g := stateGuidance(op)
	if r := op.Repeats; r != nil {
		g = strings.TrimSpace(g + " This client already asked for the same in transaction " + r.TransactionID + ", where it was " + string(r.State) + ". If you did not mean to do it again, say so.")
	}
	return g
}

func stateGuidance(op *engine.Operation) string {
	switch {
	case op.Forward.Stuck:
		return "It is not known whether this took effect. Do not retry it or do it another way. A person has to find out."
	case op.State == engine.OpUnknown:
		return "It is not known yet whether this took effect. Do not retry it or do it another way. makegood is finding out; ask for the status later."
	case op.State == engine.OpRunning, op.State == engine.OpRetryWait:
		return "This is still in progress. Do not send it again; ask for the status later."
	case op.State == engine.OpAwaitingApproval:
		return "A person has to approve this. Do not send it again; ask for the status later."
	case op.OutputMissing:
		return "This took effect, but the reply lacked a declared output. Do not retry it. A person has to supply the output."
	}
	return ""
}
