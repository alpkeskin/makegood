// Package engine holds the transaction rules. It decides what happens next and
// never touches the network, the database or the clock.
package engine

import (
	"encoding/json"
	"time"
)

type TxState string

const (
	Created           TxState = "CREATED"
	Running           TxState = "RUNNING"
	Waiting           TxState = "WAITING"
	Compensating      TxState = "COMPENSATING"
	RequiresAttention TxState = "REQUIRES_ATTENTION"
	Completed         TxState = "COMPLETED"
	Compensated       TxState = "COMPENSATED"
	Failed            TxState = "FAILED"
	PartiallyFailed   TxState = "PARTIALLY_FAILED"
	Cancelled         TxState = "CANCELLED"
)

type OpState string

const (
	OpPending            OpState = "PENDING"
	OpAwaitingApproval   OpState = "AWAITING_APPROVAL"
	OpRunning            OpState = "RUNNING"
	OpRetryWait          OpState = "RETRY_WAIT"
	OpUnknown            OpState = "UNKNOWN"
	OpSucceeded          OpState = "SUCCEEDED"
	OpFailed             OpState = "FAILED"
	OpSkipped            OpState = "SKIPPED"
	OpCompensating       OpState = "COMPENSATING"
	OpCompensated        OpState = "COMPENSATED"
	OpCompensationFailed OpState = "COMPENSATION_FAILED"
)

type Effect string

const (
	None          Effect = "none"
	Reversible    Effect = "reversible"
	Compensatable Effect = "compensatable"
	Irreversible  Effect = "irreversible"
	Unspecified   Effect = "unspecified"
)

// Outcome is what one call tells us about its effect.
type Outcome string

const (
	Applied    Outcome = "applied"
	NotApplied Outcome = "not_applied" // certain, and worth trying again
	Rejected   Outcome = "rejected"    // certain, and trying again will not help
	Unknown    Outcome = "unknown"
)

type Result struct {
	Outcome       Outcome
	Output        json.RawMessage
	OutputMissing bool // applied, but a declared output was not in the reply
	Found         bool // checks only: the effect was seen
	Status        int
	Error         string
}

type Retry struct {
	MaxAttempts int           `json:"max_attempts"`
	Initial     time.Duration `json:"initial"`
	Max         time.Duration `json:"max"`
}

func (r Retry) backoff(attempt int) time.Duration {
	d := r.Initial
	for i := 1; i < attempt && d < r.Max; i++ {
		d *= 2
	}
	return min(d, r.Max)
}

// Policy is what the engine needs to know about a catalog operation. It is
// saved with the operation, so later catalog edits do not change running work.
type Policy struct {
	Effect        Effect        `json:"effect"`
	Idempotent    bool          `json:"idempotent,omitempty"`
	KeyTTL        time.Duration `json:"key_ttl,omitempty"`
	SafeToRepeat  bool          `json:"safe_to_repeat,omitempty"`
	HasCheck      bool          `json:"has_check,omitempty"`
	Settle        time.Duration `json:"settle,omitempty"`
	CheckRetry    Retry         `json:"check_retry"`
	HasCompensate bool          `json:"has_compensate,omitempty"`
	Retry         Retry         `json:"retry"`
}

type Attempt struct {
	ID        string    `json:"id"`
	Check     bool      `json:"check,omitempty"`
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at,omitzero"`
	Outcome   Outcome   `json:"outcome,omitempty"`
	Found     bool      `json:"found,omitempty"`
	Status    int       `json:"status,omitempty"`
	Error     string    `json:"error,omitempty"`
}

// Run is one effectful call with its retries and checks. An operation has one
// for going forward and one for compensating, and both follow the same rules.
type Run struct {
	// KeyFrom is the number of attempts made before the idempotency key last
	// changed, because a person asked for a retry or the key had expired.
	KeyFrom int `json:"key_from,omitempty"`

	Attempts  []Attempt `json:"attempts,omitempty"`
	Allowed   int       `json:"allowed,omitempty"`   // sends permitted so far; a manual retry raises it
	Uncertain bool      `json:"uncertain,omitempty"` // a request was sent and its effect is not known
	Stuck     bool      `json:"stuck,omitempty"`     // only a person can settle the outcome
	NextAt    time.Time `json:"next_at,omitzero"`
	CheckAt   time.Time `json:"check_at,omitzero"`
}

type Operation struct {
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	Input         json.RawMessage `json:"input"`
	DependsOn     []string        `json:"depends_on,omitempty"`
	AllowRepeat   bool            `json:"allow_repeat,omitempty"`
	Policy        Policy          `json:"policy"`
	Compensation  Policy          `json:"compensation"`
	Definition    json.RawMessage `json:"definition,omitempty"` // opaque to the engine
	Outputs       []string        `json:"outputs,omitempty"`    // names of the declared outputs
	IDOutput      string          `json:"id_output,omitempty"`  // the output that names what it created, from the check's found
	State         OpState         `json:"state"`
	Prepared      bool            `json:"prepared,omitempty"`     // input is final
	MaskedInput   [][]string      `json:"masked_input,omitempty"` // fields filled from sensitive outputs
	UniqueValue   string          `json:"unique_value,omitempty"`
	NeedsApproval bool            `json:"needs_approval,omitempty"`
	Approvals     int             `json:"approvals,omitempty"` // how many different people have to approve, if more than one
	ApprovedBy    []string        `json:"approved_by,omitempty"`
	Approved      bool            `json:"approved,omitempty"`
	Output        json.RawMessage `json:"output,omitempty"`
	OutputMissing bool            `json:"output_missing,omitempty"`
	Kept          bool            `json:"kept,omitempty"` // a person decided to leave the effect in place
	Error         string          `json:"error,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	FinishedAt    time.Time       `json:"finished_at,omitzero"`
	Forward       Run             `json:"forward"`
	Undo          Run             `json:"undo"`
	CallHash      string          `json:"call_hash,omitempty"` // owned by the store
	Repeats       *Repeat         `json:"repeats,omitempty"`   // set by the store
}

// Repeat is earlier work of the same client that did the same. It never
// changes what happens: a daily task looks like this too.
type Repeat struct {
	TransactionID string  `json:"transaction_id"`
	Key           string  `json:"key,omitempty"`
	OperationID   string  `json:"operation_id"`
	State         OpState `json:"state"` // when it was noticed
}

// HoldsUnique reports whether the operation still blocks others from using its
// unique value.
func (o *Operation) HoldsUnique() bool {
	if o.UniqueValue == "" {
		return false
	}
	switch o.State {
	case OpFailed, OpSkipped, OpCompensated:
		return false
	}
	return true
}

// hasEffect reports whether a completed effect is still in place.
func (o *Operation) hasEffect() bool {
	if o.Policy.Effect == None {
		return false
	}
	return o.State == OpSucceeded || o.State == OpCompensating || o.State == OpCompensationFailed
}

// Values for Options.OnFailure and Options.OnCompensationFailure.
const (
	CompensateOnFailure = "compensate"
	PauseOnFailure      = "pause"
	Keep                = "keep"

	ContinueOnFailure = "continue"
	StopOnFailure     = "stop"
)

type Options struct {
	Key                   string            `json:"key,omitempty"`
	ParentID              string            `json:"parent_id,omitempty"`
	Owner                 string            `json:"owner,omitempty"`
	Fingerprint           string            `json:"fingerprint,omitempty"` // of the request that created it
	Metadata              map[string]string `json:"metadata,omitempty"`
	OnFailure             string            `json:"on_failure,omitempty"`
	OnCompensationFailure string            `json:"on_compensation_failure,omitempty"`
	IdleTimeout           time.Duration     `json:"idle_timeout,omitempty"`
}

// Why a transaction stopped going forward.
const (
	stopFailure    = "failure"
	stopKeep       = "keep"
	stopCancel     = "cancel"
	stopCompensate = "compensate"
	stopAbandoned  = "abandoned"
)

type Transaction struct {
	ID string `json:"id"`
	Options
	State          TxState     `json:"state"`
	Committed      bool        `json:"committed"` // no more operations will be added
	Stop           string      `json:"stop,omitempty"`
	Paused         bool        `json:"paused,omitempty"`
	PausedOnFailed bool        `json:"paused_on_failed,omitempty"`
	AcceptFailed   []string    `json:"accept_failed,omitempty"`
	Reason         string      `json:"reason,omitempty"`
	HeldReason     string      `json:"held_reason,omitempty"` // why it was stopped or paused
	HeldBy         string      `json:"held_by,omitempty"`     // who stopped the client
	CreatedAt      time.Time   `json:"created_at"`
	CompletedAt    time.Time   `json:"completed_at,omitzero"`
	LastActivity   time.Time   `json:"last_activity"`
	WaitingSince   time.Time   `json:"waiting_since,omitzero"` // when it began to need a person
	ErasedAt       time.Time   `json:"erased_at,omitzero"`     // when its details were removed
	Operations     []Operation `json:"operations,omitempty"`

	Reservations []Reservation `json:"-"` // what the next save has to reserve
	Version      int64         `json:"-"` // owned by the store
	events       []Event
}

func (tx *Transaction) Op(id string) *Operation {
	for i := range tx.Operations {
		if tx.Operations[i].ID == id {
			return &tx.Operations[i]
		}
	}
	return nil
}

type Event struct {
	OperationID string         `json:"operation_id,omitempty"`
	Type        string         `json:"type"`
	Time        time.Time      `json:"time"`
	Data        map[string]any `json:"data,omitempty"`
}

// TakeEvents returns the events produced since the last call.
func (tx *Transaction) TakeEvents() []Event {
	e := tx.events
	tx.events = nil
	return e
}

func (tx *Transaction) emit(now time.Time, opID, typ string, data map[string]any) {
	tx.events = append(tx.events, Event{OperationID: opID, Type: typ, Time: now, Data: data})
}

// Error is a request the rules refuse.
type Error struct {
	Code        string
	Message     string
	OperationID string
}

func (e *Error) Error() string { return e.Message }
