package catalog

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/alpkeskin/makegood/internal/engine"
)

// snapshot is the definition an operation was accepted with, and the ones it
// needs for checking and compensating.
type snapshot struct {
	Main      *Definition `json:"main"`
	Check     *Definition `json:"check,omitempty"`
	Undo      *Definition `json:"undo,omitempty"`
	UndoCheck *Definition `json:"undo_check,omitempty"`
}

func (c *Catalog) policy(d *Definition) engine.Policy {
	p := engine.Policy{
		Effect:        d.Effect,
		SafeToRepeat:  d.SafeToRepeat || d.Effect == engine.None,
		HasCompensate: d.Compensate != nil,
		Retry:         engine.Retry{MaxAttempts: d.Retry.MaxAttempts, Initial: time.Duration(d.Retry.Initial), Max: time.Duration(d.Retry.Max)},
	}
	if d.Idempotency != nil {
		p.Idempotent, p.KeyTTL = true, time.Duration(d.Idempotency.TTL)
	}
	if d.Check != nil {
		p.HasCheck, p.Settle = true, time.Duration(d.Check.Settle)
		p.CheckRetry = c.policy(c.ops[d.Check.Operation]).Retry
	}
	return p
}

// Operation builds an operation from the catalog's current definition.
func (c *Catalog) Operation(id, name string, input json.RawMessage) (engine.Operation, error) {
	d, ok := c.ops[name]
	if !ok {
		return engine.Operation{}, &engine.Error{Code: "unknown_operation", Message: fmt.Sprintf("there is no operation %q in the catalog", name), OperationID: id}
	}
	if len(input) == 0 {
		input = json.RawMessage("{}")
	}
	op := engine.Operation{ID: id, Name: name, Input: input, Policy: c.policy(d)}
	s := snapshot{Main: d}
	if d.Check != nil {
		s.Check = c.ops[d.Check.Operation]
	}
	if d.Compensate != nil {
		s.Undo = c.ops[d.Compensate.Operation]
		op.Compensation = c.policy(s.Undo)
		if s.Undo.Check != nil {
			s.UndoCheck = c.ops[s.Undo.Check.Operation]
		}
	}
	var err error
	op.Definition, err = json.Marshal(s)
	return op, err
}

func read(op *engine.Operation) (snapshot, error) {
	var s snapshot
	err := json.Unmarshal(op.Definition, &s)
	return s, err
}

// HasTemplates reports whether an input still waits for other operations.
func HasTemplates(input json.RawMessage) bool { return strings.Contains(string(input), "${") }

// Prepare makes an operation's input final. It implements engine.Prepare.
func Prepare(tx *engine.Transaction, op *engine.Operation) error {
	s, err := read(op)
	if err != nil {
		return err
	}
	raw := op.Input
	if tx.Committed && HasTemplates(raw) {
		t, err := decode(raw)
		if err != nil {
			return err
		}
		outputs := map[string]any{}
		for i := range tx.Operations {
			o := &tx.Operations[i]
			if out, err := decode(o.Output); err == nil {
				outputs[o.ID] = map[string]any{"output": out}
			}
		}
		v, err := Render(t, map[string]any{"operations": outputs})
		if err != nil {
			return err
		}
		if raw, err = json.Marshal(v); err != nil {
			return err
		}
	}
	if raw, err = s.Main.completeInput(raw); err != nil {
		return err
	}
	input, _ := decode(raw)
	scope := map[string]any{"input": input}
	if s.Main.Unique != "" {
		seg, _ := segments(s.Main.Unique)
		if op.UniqueValue, err = join(seg, scope, nil); err != nil {
			return fmt.Errorf("unique: %w", err)
		}
	}
	op.Input = raw
	op.NeedsApproval = false
	for path, limit := range s.Main.ApprovalAbove {
		// An amount that is absent or not a number may mean "everything".
		v, err := lookup(path, scope)
		n, isNumber := v.(json.Number)
		amount, convErr := n.Float64()
		if err != nil || !isNumber || convErr != nil || amount > limit {
			op.NeedsApproval = true
		}
	}
	return nil
}

// CheckReferences validates the templates in the inputs of a submitted
// transaction, before anything runs.
func CheckReferences(ops []engine.Operation) error {
	byID := map[string]*engine.Operation{}
	for i := range ops {
		byID[ops[i].ID] = &ops[i]
	}
	var dependsOn func(op *engine.Operation, id string, seen map[string]bool) bool
	dependsOn = func(op *engine.Operation, id string, seen map[string]bool) bool {
		return slices.ContainsFunc(op.DependsOn, func(d string) bool {
			if d == id {
				return true
			}
			if seen[d] || byID[d] == nil {
				return false
			}
			seen[d] = true
			return dependsOn(byID[d], id, seen)
		})
	}
	for i := range ops {
		op := &ops[i]
		if !HasTemplates(op.Input) {
			continue
		}
		bad := func(format string, a ...any) error {
			return &engine.Error{Code: "invalid_input", Message: "operation " + op.ID + ": " + fmt.Sprintf(format, a...), OperationID: op.ID}
		}
		v, err := decode(op.Input)
		if err != nil {
			return bad("input is not valid JSON")
		}
		paths, err := Lookups(v)
		if err != nil {
			return bad("%v", err)
		}
		for _, p := range paths {
			part := strings.Split(p, ".")
			if len(part) < 4 || part[0] != "operations" || part[2] != "output" {
				return bad("${%s} must look like ${operations.ID.output.FIELD}", p)
			}
			if !dependsOn(op, part[1], map[string]bool{}) {
				return bad("${%s} needs %s in depends_on", p, part[1])
			}
			if from := byID[part[1]]; from != nil {
				s, err := read(from)
				if err != nil {
					return err
				}
				if _, ok := s.Main.Output[part[3]]; !ok {
					return bad("%s does not declare output %s", from.Name, part[3])
				}
			}
		}
	}
	return nil
}

// Call is one request, ready for the executor.
type Call struct {
	Def   *Definition
	Input json.RawMessage
	Key   string // idempotency key, the same for every attempt of one call
	Found string // checks only: the output that proves the effect
}

// idempotencyKey cannot collide, because IDs never contain a dot.
func idempotencyKey(txID, opID string, compensation bool) string {
	if compensation {
		return txID + "." + opID + ".compensate"
	}
	return txID + "." + opID
}

// CallFor builds the call for an attempt. An error means nothing can be sent.
func CallFor(txID string, op *engine.Operation, start engine.Start) (Call, error) {
	s, err := read(op)
	if err != nil {
		return Call{}, err
	}
	def, input := s.Main, op.Input
	if start.Compensation {
		if input, err = linkInput(s.Main.Compensate, s.Undo, op.Input, op.Output); err != nil {
			return Call{}, fmt.Errorf("compensation input: %w", err)
		}
		def = s.Undo
	}
	call := Call{Def: def, Input: input, Key: idempotencyKey(txID, op.ID, start.Compensation)}
	if start.Check {
		target := s.Check
		if start.Compensation {
			target = s.UndoCheck
		}
		call = Call{Def: target, Found: def.Check.Found}
		if call.Input, err = linkInput(def.Check, target, input, nil); err != nil {
			return Call{}, fmt.Errorf("check input: %w", err)
		}
	}
	return call, nil
}

func linkInput(l *Link, target *Definition, input, output json.RawMessage) (json.RawMessage, error) {
	scope := map[string]any{}
	for name, raw := range map[string]json.RawMessage{"input": input, "output": output} {
		if len(raw) > 0 {
			v, err := decode(raw)
			if err != nil {
				return nil, err
			}
			scope[name] = v
		}
	}
	if l.Input == nil {
		return target.completeInput(nil)
	}
	v, err := Render(l.Input, scope)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return target.completeInput(raw)
}

// ReadOutput picks the declared outputs from a response. Fields that are absent
// or null are set to null and reported as missing.
func (d *Definition) ReadOutput(response any) (out json.RawMessage, missing bool) {
	if len(d.Output) == 0 {
		return nil, false
	}
	values := map[string]any{}
	for name, t := range d.Output {
		v, err := Render(t, map[string]any{"response": response})
		if err != nil {
			v = nil
		}
		values[name] = v
		missing = missing || v == nil
	}
	out, _ = json.Marshal(values)
	return out, missing
}

// Masked returns input and output with sensitive fields hidden.
func Masked(op *engine.Operation) (input, output json.RawMessage) {
	s, err := read(op)
	if err != nil {
		return nil, nil
	}
	return mask(op.Input, "input.", s.Main.Sensitive), mask(op.Output, "output.", s.Main.Sensitive)
}

func mask(raw json.RawMessage, prefix string, paths []string) json.RawMessage {
	v, err := decode(raw)
	if err != nil {
		return raw
	}
	hit := false
	for _, p := range paths {
		if p, ok := strings.CutPrefix(p, prefix); ok {
			hide(v, strings.Split(p, "."))
			hit = true
		}
	}
	if !hit {
		return raw
	}
	out, _ := json.Marshal(v)
	return out
}

func hide(v any, path []string) {
	m, ok := v.(map[string]any)
	if !ok {
		return
	}
	if child, ok := m[path[0]]; ok {
		if len(path) == 1 {
			m[path[0]] = "***"
		} else {
			hide(child, path[1:])
		}
	}
}
