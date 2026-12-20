package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var validID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// New creates a transaction. With operations it is submitted and runs by
// itself. Without, it is interactive and waits for AddOperation and Commit.
func New(id string, opt Options, ops []Operation, now time.Time) (*Transaction, error) {
	tx := &Transaction{ID: id, Options: opt, State: Created, Committed: len(ops) > 0, CreatedAt: now, LastActivity: now}
	for _, op := range ops {
		if tx.Op(op.ID) != nil {
			return nil, &Error{"invalid_operation", "operation ID " + op.ID + " is used twice", op.ID}
		}
		if err := tx.append(op, now); err != nil {
			return nil, err
		}
	}
	if err := tx.checkGraph(); err != nil {
		return nil, err
	}
	tx.events = slices.Insert(tx.events, 0, Event{Type: "transaction.created", Time: now})
	return tx, nil
}

func (tx *Transaction) append(op Operation, now time.Time) error {
	if !validID.MatchString(op.ID) {
		return &Error{"invalid_operation", fmt.Sprintf("operation ID %q must be 1 to 64 letters, digits, '_' or '-'", op.ID), op.ID}
	}
	if !op.AllowRepeat && op.Policy.Effect != None {
		for i := range tx.Operations {
			if old := &tx.Operations[i]; sameCall(old, &op) {
				return &Error{"duplicate_operation", fmt.Sprintf("operation %s already ran %s with the same input and is %s; set allow_repeat to run it again", old.ID, old.Name, old.State), old.ID}
			}
		}
	}
	op.State, op.CreatedAt = OpPending, now
	tx.Operations = append(tx.Operations, op)
	tx.LastActivity = now
	tx.emit(now, op.ID, "operation.added", map[string]any{"name": op.Name})
	return nil
}

func (tx *Transaction) checkGraph() error {
	const visiting, done = 1, 2
	mark := map[string]int{}
	var visit func(id string) error
	visit = func(id string) error {
		op := tx.Op(id)
		mark[id] = visiting
		for _, d := range op.DependsOn {
			if tx.Op(d) == nil {
				return &Error{"invalid_operation", "operation " + id + " depends on " + d + ", which does not exist", id}
			}
			if mark[d] == visiting {
				return &Error{"invalid_operation", "operations " + id + " and " + d + " depend on each other", id}
			}
			if mark[d] == 0 {
				if err := visit(d); err != nil {
					return err
				}
			}
		}
		mark[id] = done
		return nil
	}
	for i := range tx.Operations {
		if id := tx.Operations[i].ID; mark[id] == 0 {
			if err := visit(id); err != nil {
				return err
			}
		}
	}
	return nil
}

func sameCall(a, b *Operation) bool { return a.Name == b.Name && SameJSON(a.Input, b.Input) }

// SameJSON compares two documents by value. Key order, white space and the way a
// number is written do not matter.
func SameJSON(a, b json.RawMessage) bool { return bytes.Equal(CanonicalJSON(a), CanonicalJSON(b)) }

// CanonicalJSON writes a document in one fixed way. Invalid JSON is returned as is.
func CanonicalJSON(raw json.RawMessage) []byte {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return raw
	}
	out, _ := json.Marshal(sameNumbers(v))
	return out
}

// sameNumbers rewrites every number so that equal ones look equal. It works on
// the digits, because converting could round large numbers.
func sameNumbers(v any) any {
	switch v := v.(type) {
	case map[string]any:
		for k := range v {
			v[k] = sameNumbers(v[k])
		}
	case []any:
		for i := range v {
			v[i] = sameNumbers(v[i])
		}
	case json.Number:
		return canonicalNumber(string(v))
	}
	return v
}

func canonicalNumber(s string) json.Number {
	digits, negative := strings.CutPrefix(s, "-")
	exp := 0
	if i := strings.IndexAny(digits, "eE"); i >= 0 {
		n, err := strconv.Atoi(digits[i+1:])
		if err != nil || n > 1e9 || n < -1e9 {
			return json.Number(s)
		}
		digits, exp = digits[:i], n
	}
	whole, fraction, _ := strings.Cut(digits, ".")
	digits = strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		return "0"
	}
	trimmed := strings.TrimRight(digits, "0")
	exp += len(digits) - len(trimmed) - len(fraction)
	if exp != 0 {
		trimmed += "e" + strconv.Itoa(exp)
	}
	if negative {
		trimmed = "-" + trimmed
	}
	return json.Number(trimmed)
}

// AddOperation adds work to an interactive transaction. If the same operation
// was added before, it returns that one and false.
func AddOperation(tx *Transaction, op Operation, now time.Time) (*Operation, bool, error) {
	if old := tx.Op(op.ID); old != nil {
		if !sameCall(old, &op) {
			return nil, false, &Error{"operation_conflict", "operation " + op.ID + " already exists with a different name or input", op.ID}
		}
		return old, false, nil
	}
	if err := tx.open(); err != nil {
		return nil, false, err
	}
	switch {
	case tx.Committed:
		return nil, false, &Error{"transaction_committed", "this transaction was submitted as a whole and takes no more operations", ""}
	case tx.Paused:
		return nil, false, &Error{"transaction_paused", "the transaction is paused", ""}
	case tx.needsPerson():
		return nil, false, &Error{"requires_attention", "the transaction needs a person to decide before it can continue: " + tx.Reason, ""}
	case len(op.DependsOn) > 0:
		return nil, false, &Error{"invalid_operation", "depends_on is only for transactions submitted as a whole", op.ID}
	}
	if err := tx.append(op, now); err != nil {
		return nil, false, err
	}
	return tx.Op(op.ID), true, nil
}

// open refuses work on a transaction that is finished or being undone.
func (tx *Transaction) open() error {
	if tx.State.Final() {
		return &Error{"transaction_finished", "the transaction is already " + string(tx.State), ""}
	}
	if tx.Stop != "" {
		return &Error{"transaction_stopping", "the transaction is stopping: " + tx.Reason, ""}
	}
	return nil
}

func Commit(tx *Transaction, acceptFailed []string, by string, now time.Time) error {
	if tx.State == Completed || tx.Committed && tx.Stop == "" {
		return nil
	}
	if err := tx.open(); err != nil {
		return err
	}
	if len(tx.Operations) == 0 {
		return &Error{"nothing_to_commit", "the transaction has no operations; cancel it instead", ""}
	}
	for _, id := range acceptFailed {
		if op := tx.Op(id); op == nil || op.State != OpFailed {
			return &Error{"not_failed", "operation " + id + " is named in accept_failed but has not failed", id}
		}
	}
	for i := range tx.Operations {
		op := &tx.Operations[i]
		if !settled(op.State) || op.OutputMissing {
			return &Error{"operation_unfinished", "operation " + op.ID + " is " + string(op.State) + "; wait for it before committing", op.ID}
		}
		if op.State == OpFailed && !slices.Contains(acceptFailed, op.ID) {
			return &Error{"operation_failed", "operation " + op.ID + " failed; roll back, or name it in accept_failed", op.ID}
		}
	}
	tx.Committed, tx.AcceptFailed, tx.LastActivity = true, acceptFailed, now
	tx.emit(now, "", "transaction.committed", map[string]any{"by": by, "accept_failed": acceptFailed})
	return nil
}

func Cancel(tx *Transaction, by string, now time.Time) error {
	return tx.requestStop(stopCancel, "cancelled by "+by, by, now)
}

func Compensate(tx *Transaction, by string, now time.Time) error {
	return tx.requestStop(stopCompensate, "compensation requested by "+by, by, now)
}

func (tx *Transaction) requestStop(why, reason, by string, now time.Time) error {
	if tx.State == Cancelled || tx.State == Compensated || !tx.State.Final() && tx.undoing() {
		return nil
	}
	if tx.State.Final() {
		return tx.open()
	}
	tx.stop(why, reason)
	tx.emit(now, "", "transaction.stop_requested", map[string]any{"by": by})
	return nil
}

func Pause(tx *Transaction, by string, now time.Time) error {
	if err := tx.open(); err != nil {
		return err
	}
	if !tx.Paused {
		tx.Paused, tx.HeldReason = true, "paused by "+by
		tx.emit(now, "", "transaction.paused", map[string]any{"by": by})
	}
	return nil
}

func Resume(tx *Transaction, by string, now time.Time) error {
	if err := tx.open(); err != nil {
		return err
	}
	if tx.PausedOnFailed {
		return &Error{"operation_failed", "an operation failed; retry it, or compensate the transaction", tx.firstFailed().ID}
	}
	if tx.Paused {
		tx.Paused, tx.Reason, tx.LastActivity = false, "", now
		tx.emit(now, "", "transaction.resume_requested", map[string]any{"by": by})
	}
	return nil
}

func (tx *Transaction) find(id string) (*Operation, error) {
	if op := tx.Op(id); op != nil {
		return op, nil
	}
	return nil, &Error{"operation_not_found", "there is no operation " + id, id}
}

func (tx *Transaction) awaiting(id string) (*Operation, error) {
	op, err := tx.find(id)
	if err == nil && op.State != OpAwaitingApproval {
		return nil, &Error{"not_awaiting_approval", "operation " + id + " is " + string(op.State) + ", not waiting for approval", id}
	}
	return op, err
}

func Approve(tx *Transaction, opID, by string, now time.Time) error {
	op, err := tx.awaiting(opID)
	if err != nil {
		return err
	}
	if slices.Contains(op.ApprovedBy, by) {
		return &Error{"already_approved", "you approved operation " + opID + " already; it needs another person as well", opID}
	}
	op.ApprovedBy = append(op.ApprovedBy, by)
	if len(op.ApprovedBy) < op.Approvals {
		tx.LastActivity = now
		tx.emit(now, opID, "operation.approval_added", map[string]any{"by": by})
		return nil
	}
	op.Approved = true
	tx.moveOp(op, OpPending, now)
	tx.emit(now, opID, "operation.approved", map[string]any{"by": by})
	return nil
}

func Reject(tx *Transaction, opID, reason, by string, now time.Time) error {
	op, err := tx.awaiting(opID)
	if err != nil {
		return err
	}
	data := map[string]any{"by": by}
	if reason != "" {
		data["reason"] = reason
	}
	tx.emit(now, opID, "operation.rejected", data)
	tx.fail(op, strings.TrimSuffix("rejected by "+by+": "+reason, ": "), now)
	return nil
}

// RetryOperation gives a failed operation or compensation a fresh set of
// attempts. It never repeats an unknown outcome; that has to be resolved first.
func RetryOperation(tx *Transaction, opID, by string, now time.Time) error {
	op, err := tx.find(opID)
	if err != nil {
		return err
	}
	if tx.State.Final() {
		return tx.open()
	}
	switch {
	case op.Forward.Stuck || op.Undo.Stuck:
		return &Error{"outcome_unknown", "the outcome of " + opID + " is unknown; find out what happened and resolve it first", opID}
	case op.State == OpFailed && tx.Stop == "":
		op.Forward.retry(op.Policy, now)
		tx.moveOp(op, OpPending, now)
		if tx.PausedOnFailed {
			tx.Paused, tx.PausedOnFailed, tx.Reason = false, false, ""
		}
	case op.State == OpCompensationFailed && !op.Kept:
		op.Undo.retry(op.Compensation, now)
		tx.moveOp(op, OpCompensating, now)
	default:
		return &Error{"not_retryable", "operation " + opID + " is " + string(op.State) + " and cannot be retried", opID}
	}
	op.Error = ""
	tx.emit(now, opID, "operation.retry_requested", map[string]any{"by": by})
	return nil
}

// What a person found out, for Resolve.
const (
	ResolvedApplied     = "applied"     // the call in doubt took effect
	ResolvedNotApplied  = "not_applied" // the call in doubt did not take effect
	ResolvedCompensated = "compensated" // the effect was undone by hand
	ResolvedKept        = "kept"        // the effect stays, knowingly
)

func Resolve(tx *Transaction, opID, found string, output json.RawMessage, by string, now time.Time) error {
	op, err := tx.find(opID)
	if err != nil {
		return err
	}
	if tx.State.Final() {
		return tx.open()
	}
	nothing := &Error{"nothing_to_resolve", fmt.Sprintf("operation %s is %s and cannot be resolved as %q", opID, op.State, found), opID}
	switch found {
	case ResolvedApplied, ResolvedNotApplied:
		yes := found == ResolvedApplied
		if yes && (op.Forward.Stuck || !op.Undo.Stuck && op.OutputMissing) {
			if err := needOutputs(op, output); err != nil {
				return err
			}
		}
		switch {
		case op.Forward.Stuck && yes:
			op.Forward.Stuck, op.Forward.Uncertain = false, false
			tx.succeed(op, output, false, now)
		case op.Forward.Stuck:
			tx.notAppliedForward(op, op.Forward.notApplied(op.Policy, now), now)
		case op.Undo.Stuck && yes:
			op.Undo.Stuck, op.Undo.Uncertain = false, false
			tx.undone(op, now)
		case op.Undo.Stuck:
			if op.Undo.notApplied(op.Compensation, now) == Rejected {
				tx.failUndo(op, op.Error, now)
			}
		case op.OutputMissing && yes:
			op.Output, op.OutputMissing, tx.LastActivity = output, false, now
		default:
			return nothing
		}
	case ResolvedCompensated:
		if !tx.leftover(op) {
			return nothing
		}
		op.Undo.Stuck, op.Undo.Uncertain = false, false
		if op.State != OpCompensating {
			tx.moveOp(op, OpCompensating, now)
		}
		tx.undone(op, now)
	case ResolvedKept:
		if !tx.leftover(op) {
			return nothing
		}
		op.Kept = true
		if op.State == OpCompensating {
			op.Undo.Stuck, op.Undo.Uncertain = false, false
			tx.failUndo(op, "the outcome of the compensation is unknown", now)
		}
	default:
		return &Error{"invalid_resolution", "resolution must be applied, not_applied, compensated or kept", opID}
	}
	tx.emit(now, opID, "operation.resolved", map[string]any{"by": by, "found": found})
	return nil
}

// leftover reports whether an effect can be resolved as undone by hand or kept:
// only when undoing has reached what it can do.
func (tx *Transaction) leftover(op *Operation) bool {
	return tx.undoing() && !tx.forwardActive() && op.hasEffect() &&
		(op.State == OpCompensationFailed || op.Undo.Stuck || op.State == OpSucceeded && !op.Policy.HasCompensate)
}

// Decisions lists what a person can sensibly do with the transaction now.
// Commit is offered only when the agent left approved work behind; until then
// it is up to the agent.
func (tx *Transaction) Decisions() (out []string) {
	if tx.State.Final() || tx.Stop != "" {
		return nil
	}
	switch {
	case tx.Paused && !tx.PausedOnFailed:
		out = append(out, "resume")
	case tx.State == RequiresAttention && !tx.needsPerson():
		out = append(out, "commit")
	case !tx.Paused:
		out = append(out, "pause")
	}
	return append(out, "compensate")
}

// OpDecisions lists what a person can do about one operation now.
func (tx *Transaction) OpDecisions(op *Operation) []string {
	switch {
	case tx.State.Final() || op.Kept:
		return nil
	case op.State == OpAwaitingApproval:
		return []string{"approve", "reject"}
	case op.Forward.Stuck:
		return []string{ResolvedApplied, ResolvedNotApplied}
	case op.Undo.Stuck:
		return []string{ResolvedApplied, ResolvedNotApplied, ResolvedKept}
	case op.OutputMissing && tx.Stop == "":
		return []string{ResolvedApplied}
	case op.State == OpCompensationFailed:
		return []string{"retry", ResolvedCompensated, ResolvedKept}
	case tx.leftover(op):
		return []string{ResolvedCompensated, ResolvedKept}
	case op.State == OpFailed && tx.PausedOnFailed:
		return []string{"retry"}
	}
	return nil
}

// needOutputs makes sure a person does not forget what later steps and the
// compensation rely on. A value nobody can find is given as null.
func needOutputs(op *Operation, output json.RawMessage) error {
	var given map[string]json.RawMessage
	_ = json.Unmarshal(output, &given)
	for _, name := range op.Outputs {
		if _, ok := given[name]; !ok {
			return &Error{"output_needed", fmt.Sprintf("operation %s declares the outputs %s; give all of them, with null for one that cannot be found", op.ID, strings.Join(op.Outputs, ", ")), op.ID}
		}
	}
	return nil
}

func (tx *Transaction) succeed(op *Operation, output json.RawMessage, missing bool, now time.Time) {
	op.Output, op.OutputMissing, op.Error = output, missing, ""
	tx.moveOp(op, OpSucceeded, now)
	tx.emit(now, op.ID, "operation.completed", nil)
}

func (tx *Transaction) undone(op *Operation, now time.Time) {
	op.Error = ""
	tx.moveOp(op, OpCompensated, now)
	tx.emit(now, op.ID, "compensation.completed", nil)
}

func (tx *Transaction) notAppliedForward(op *Operation, o Outcome, now time.Time) {
	if o == Rejected || tx.Stop != "" {
		tx.fail(op, op.Error, now)
		return
	}
	tx.moveOp(op, OpRetryWait, now)
	tx.emit(now, op.ID, "operation.retry_scheduled", map[string]any{"at": op.Forward.NextAt, "error": op.Error})
}

// Record stores the result of a call that Decide started.
func Record(tx *Transaction, opID, attemptID string, res Result, now time.Time) error {
	op, err := tx.find(opID)
	if err != nil {
		return err
	}
	if a := op.Forward.open(); a != nil && a.ID == attemptID {
		tx.recordForward(op, a, res, now)
		return nil
	}
	if a := op.Undo.open(); a != nil && a.ID == attemptID {
		tx.recordUndo(op, a, res, now)
		return nil
	}
	return &Error{"attempt_closed", "attempt " + attemptID + " is not running", opID}
}

func (tx *Transaction) recordForward(op *Operation, a *Attempt, res Result, now time.Time) {
	if res.Error != "" {
		op.Error = res.Error
	}
	switch o := op.Forward.record(a, op.Policy, res, now); o {
	case Applied:
		tx.succeed(op, res.Output, res.OutputMissing && op.Policy.Effect != None, now)
	case NotApplied, Rejected:
		tx.notAppliedForward(op, o, now)
	default:
		tx.LastActivity = now
		if !a.Check {
			tx.moveOp(op, OpUnknown, now)
			tx.emit(now, op.ID, "operation.outcome_unknown", map[string]any{"attempt": a.ID, "error": res.Error})
		} else {
			tx.emit(now, op.ID, "operation.check_inconclusive", map[string]any{"attempt": a.ID, "error": res.Error})
		}
	}
}

func (tx *Transaction) recordUndo(op *Operation, a *Attempt, res Result, now time.Time) {
	if res.Error != "" {
		op.Error = res.Error
	}
	switch op.Undo.record(a, op.Compensation, res, now) {
	case Applied:
		tx.undone(op, now)
	case NotApplied:
		tx.emit(now, op.ID, "compensation.retry_scheduled", map[string]any{"at": op.Undo.NextAt, "error": op.Error})
	case Rejected:
		tx.failUndo(op, op.Error, now)
	default:
		tx.emit(now, op.ID, pick(a.Check, "compensation.check_inconclusive", "compensation.outcome_unknown"), map[string]any{"attempt": a.ID, "error": res.Error})
	}
}

// Refuse fails an operation whose start could not be saved, such as when its
// unique value is taken.
func Refuse(tx *Transaction, opID, reason string, now time.Time) error {
	op, err := tx.find(opID)
	if err != nil {
		return err
	}
	if op.State != OpPending {
		return &Error{"not_pending", "operation " + opID + " is " + string(op.State), opID}
	}
	tx.fail(op, reason, now)
	return nil
}

// Recover marks attempts that were running when the process died. Nobody knows
// whether they took effect. It reports whether anything changed.
func Recover(tx *Transaction, now time.Time) bool {
	changed := false
	res := Result{Outcome: Unknown, Error: "makegood stopped during the attempt"}
	for i := range tx.Operations {
		op := &tx.Operations[i]
		for _, r := range []*Run{&op.Forward, &op.Undo} {
			if a := r.open(); a != nil {
				_ = Record(tx, op.ID, a.ID, res, now)
				changed = true
			}
		}
	}
	return changed
}
