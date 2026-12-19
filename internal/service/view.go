package service

import (
	"encoding/json"
	"time"

	"github.com/alpkeskin/makegood/internal/catalog"
	"github.com/alpkeskin/makegood/internal/engine"
)

// Transaction is what clients see. Sensitive fields are masked.
type Transaction struct {
	ID          string            `json:"id"`
	Key         string            `json:"key,omitempty"`
	ParentID    string            `json:"parent_id,omitempty"`
	Client      string            `json:"client"`
	State       engine.TxState    `json:"state"`
	Reason      string            `json:"reason,omitempty"`
	Guidance    string            `json:"guidance,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
	CreatedAt   time.Time         `json:"created_at"`
	CompletedAt time.Time         `json:"completed_at,omitzero"`
	DurationMS  int64             `json:"duration_ms,omitempty"`
	Operations  []Operation       `json:"operations,omitempty"`
	Decisions   []string          `json:"decisions,omitempty"` // for operators: what a person can do now
}

type Operation struct {
	ID                   string          `json:"id"`
	Operation            string          `json:"operation"`
	State                engine.OpState  `json:"state"`
	Guidance             string          `json:"guidance,omitempty"`
	Effect               engine.Effect   `json:"effect"`
	Description          string          `json:"description,omitempty"` // for operators, like the two below
	Decisions            []string        `json:"decisions,omitempty"`
	Outputs              []string        `json:"outputs,omitempty"` // names a person gives when resolving as applied
	DependsOn            []string        `json:"depends_on,omitempty"`
	Input                json.RawMessage `json:"input,omitempty"`
	Output               json.RawMessage `json:"output,omitempty"`
	Error                string          `json:"error,omitempty"`
	Kept                 bool            `json:"kept,omitempty"`
	Attempts             []Attempt       `json:"attempts,omitempty"`
	CompensationAttempts []Attempt       `json:"compensation_attempts,omitempty"`
}

type Attempt struct {
	engine.Attempt
	DurationMS int64 `json:"duration_ms"`
}

func viewTx(who Identity, tx *engine.Transaction) *Transaction {
	v := &Transaction{ID: tx.ID, Key: tx.Key, ParentID: tx.ParentID, Client: tx.Owner, State: tx.State, Reason: tx.Reason,
		Metadata: tx.Metadata, CreatedAt: tx.CreatedAt, CompletedAt: tx.CompletedAt}
	if !tx.CompletedAt.IsZero() {
		v.DurationMS = tx.CompletedAt.Sub(tx.CreatedAt).Milliseconds()
	}
	for i := range tx.Operations {
		op := &tx.Operations[i]
		o := viewOp(op)
		if who.Operator {
			o.Description, o.Decisions, o.Outputs = catalog.Description(op), tx.OpDecisions(op), op.Outputs
		}
		v.Operations = append(v.Operations, *o)
	}
	if who.Operator {
		v.Decisions = tx.Decisions()
	}
	return v
}

// Resumed tells an agent what it has found when its key was already in use.
func (tx *Transaction) Resumed() string {
	switch {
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
		DependsOn: op.DependsOn, Input: input, Output: output, Error: op.Error, Kept: op.Kept,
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
