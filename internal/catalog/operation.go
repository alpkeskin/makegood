package catalog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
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
	op.Outputs = slices.Sorted(maps.Keys(d.Output))
	s := snapshot{Main: d}
	if d.Check != nil {
		s.Check = c.ops[d.Check.Operation]
		op.IDOutput = strings.TrimPrefix(d.Check.Found, "output.")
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

func (s *snapshot) definitions() []*Definition {
	return slices.DeleteFunc([]*Definition{s.Main, s.Check, s.Undo, s.UndoCheck}, func(d *Definition) bool { return d == nil })
}

// secret reports whether any definition involved has sensitive fields.
func (s *snapshot) secret() bool {
	return slices.ContainsFunc(s.definitions(), func(d *Definition) bool { return len(d.Sensitive) > 0 })
}

// EnvVars lists the environment variables an accepted operation still needs.
func EnvVars(op *engine.Operation) ([]string, error) {
	s, err := read(op)
	return envVars(slices.Values(s.definitions())), err
}

func read(op *engine.Operation) (snapshot, error) {
	var s snapshot
	d := json.NewDecoder(bytes.NewReader(op.Definition))
	d.UseNumber() // constants must reach the service as they were written
	err := d.Decode(&s)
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
		op.MaskedInput = secretFields(tx, t, nil)
		v, err := Render(t, map[string]any{"operations": outputs})
		if err != nil {
			return err
		}
		if raw, err = json.Marshal(v); err != nil {
			return err
		}
	}
	if raw, err = s.Main.completeInput(raw, len(op.MaskedInput) > 0); err != nil {
		return err
	}
	input, _ := decode(raw)
	if s.Main.Unique != "" {
		seg, _ := segments(s.Main.Unique)
		// 1 and 1.0 are the same target.
		same, _ := decode(engine.CanonicalJSON(raw))
		if op.UniqueValue, err = join(seg, map[string]any{"input": same}, nil); err != nil {
			return fmt.Errorf("unique: %w", err)
		}
	}
	if s.Main.Check != nil && s.Main.Check.List != nil {
		// Found out now: after a lost reply it would be too late.
		if _, err := s.Main.Check.List.values(input); err != nil {
			return fmt.Errorf("check: %w", err)
		}
	}
	op.Input = raw
	op.NeedsApproval, op.Approvals = overAny(input, s.Main.ApprovalAbove), 0
	if overAny(input, s.Main.SecondAbove) {
		op.NeedsApproval, op.Approvals = true, 2
	}
	return nil
}

func overAny(input any, limits map[string]float64) bool {
	for path, limit := range limits {
		if above(input, strings.Split(path, ".")[1:], limit) {
			return true
		}
	}
	return false
}

// above reports whether an amount, or any of them in a list, is over the limit.
// One that is absent or not a number may mean "everything", so it counts.
func above(v any, path []string, limit float64) bool {
	if list, ok := v.([]any); ok {
		return len(list) == 0 || slices.ContainsFunc(list, func(x any) bool { return above(x, path, limit) })
	}
	if len(path) == 0 {
		n, isNumber := v.(json.Number)
		amount, err := n.Float64()
		return !isNumber || err != nil || amount > limit
	}
	m, _ := v.(map[string]any)
	child, ok := m[path[0]]
	return !ok || above(child, path[1:], limit)
}

// secretFields lists the input fields whose template uses a sensitive output of
// another operation. A field that holds a list is listed as a whole.
func secretFields(tx *engine.Transaction, template any, at []string) (out [][]string) {
	switch t := template.(type) {
	case map[string]any:
		for k, v := range t {
			out = append(out, secretFields(tx, v, append(slices.Clone(at), k))...)
		}
	case []any:
		for _, v := range t {
			if len(secretFields(tx, v, at)) > 0 {
				return [][]string{at}
			}
		}
	case string:
		paths, _ := Lookups(t)
		for _, p := range paths {
			part := strings.SplitN(p, ".", 3) // operations, ID, output.FIELD...
			if len(part) < 3 || tx.Op(part[1]) == nil {
				continue
			}
			s, err := read(tx.Op(part[1]))
			if err != nil || slices.ContainsFunc(s.Main.Sensitive, func(f string) bool {
				return strings.HasPrefix(f+".", part[2]+".") || strings.HasPrefix(part[2]+".", f+".")
			}) {
				return [][]string{at}
			}
		}
	}
	return out
}

// CheckReferences validates the templates in the inputs of a submitted
// transaction, before anything runs.
func CheckReferences(ops []engine.Operation) error {
	if errs := References(ops); len(errs) > 0 {
		return errs[0]
	}
	return nil
}

// References is CheckReferences with one error for every operation that has one.
// Operations without a definition are left out.
func References(ops []engine.Operation) (errs []error) {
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
	check := func(op *engine.Operation) error {
		bad := func(format string, a ...any) error {
			return &engine.Error{Code: "invalid_input", Message: "operation " + op.ID + ": " + fmt.Sprintf(format, a...), OperationID: op.ID}
		}
		v, err := decode(op.Input)
		if err != nil {
			return bad("input is not valid JSON")
		}
		if _, ok := v.(map[string]any); !ok {
			return bad("input must be a JSON object")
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
			if from := byID[part[1]]; from != nil && from.Definition != nil {
				s, err := read(from)
				if err != nil {
					return err
				}
				if _, ok := s.Main.Output[part[3]]; !ok {
					return bad("%s does not declare output %s", from.Name, part[3])
				}
			}
		}
		return nil
	}
	for i := range ops {
		if ops[i].Definition == nil || !HasTemplates(ops[i].Input) {
			continue
		}
		if err := check(&ops[i]); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

// Call is one request, ready for the executor.
type Call struct {
	Def   *Definition
	Input json.RawMessage
	Key   string // idempotency key, the same for every attempt of one call
	Found string // checks only: the output that proves the effect
	// Outputs are, for checks only, the outputs the checked operation declares.
	Outputs []string
	// List and Match are for checks that search a list: where to look, and the
	// value that each field of the item must have.
	List  *List
	Match map[string]any
	// Same is, for checks only, what is equal for two checks of the same request.
	Same json.RawMessage
}

// idempotencyKey cannot collide, because IDs never contain a dot.
func idempotencyKey(txID, opID string, compensation bool, from int) string {
	key := txID + "." + opID
	if compensation {
		key += ".compensate"
	}
	if from > 0 {
		key += "." + strconv.Itoa(from)
	}
	return key
}

// CallFor builds the call for an attempt. An error means nothing can be sent.
func CallFor(txID string, op *engine.Operation, start engine.Start) (Call, error) {
	s, err := read(op)
	if err != nil {
		return Call{}, err
	}
	def, input, run := s.Main, op.Input, op.Forward
	secret := s.secret() || len(op.MaskedInput) > 0
	if start.Compensation {
		if input, err = linkInput(s.Main.Compensate, s.Undo, op.Input, op.Output, nil, secret); err != nil {
			return Call{}, fmt.Errorf("compensation input: %w", err)
		}
		def, run = s.Undo, op.Undo
	}
	call := Call{Def: def, Input: input, Key: idempotencyKey(txID, op.ID, start.Compensation, run.KeyFrom)}
	if start.Check {
		if def.Check == nil {
			return Call{}, fmt.Errorf("%s had no check when it was accepted", def.Name)
		}
		target := s.Check
		if start.Compensation {
			target = s.UndoCheck
		}
		call = Call{Def: target, Found: def.Check.Found, Outputs: slices.Sorted(maps.Keys(def.Output))}
		var sent map[string]any
		if def.Check.List != nil {
			if sent, err = sentWindow(run, time.Duration(def.Check.Settle)); err != nil {
				return Call{}, err
			}
		}
		if call.Input, err = linkInput(def.Check, target, input, nil, sent, secret); err != nil {
			return Call{}, fmt.Errorf("check input: %w", err)
		}
		call.Same = call.Input
		if call.List = def.Check.List; call.List != nil {
			if err := call.search(def.Check, input); err != nil {
				return Call{}, err
			}
		}
	}
	return call, nil
}

func linkInput(l *Link, target *Definition, input, output json.RawMessage, sent map[string]any, secret bool) (json.RawMessage, error) {
	scope := map[string]any{"sent": sent}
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
		return target.completeInput(nil, secret)
	}
	v, err := Render(l.Input, scope)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return target.completeInput(raw, secret)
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

// Description is what the catalog said about an operation when it was accepted.
func Description(op *engine.Operation) string {
	s, err := read(op)
	if err != nil {
		return ""
	}
	return s.Main.Description
}

// Masked returns input and output with sensitive fields hidden.
func Masked(op *engine.Operation) (input, output json.RawMessage) {
	s, err := read(op)
	if err != nil {
		return nil, nil
	}
	return mask(op.Input, append(under("input.", s.Main.Sensitive), op.MaskedInput...), stars), mask(op.Output, under("output.", s.Main.Sensitive), stars)
}

func stars(any) any { return "***" }

// Shown is a call whose sensitive input is hidden, to show the request. Only the
// values are: a template may need the fields inside.
func Shown(c Call) Call {
	var each func(v any) any
	each = func(v any) any {
		switch v := v.(type) {
		case map[string]any:
			for k := range v {
				v[k] = each(v[k])
			}
			return v
		case []any:
			for i := range v {
				v[i] = each(v[i])
			}
			return v
		}
		return "***"
	}
	c.Input = mask(c.Input, under("input.", c.Def.Sensitive), each)
	return c
}

func under(prefix string, paths []string) (out [][]string) {
	for _, p := range paths {
		if p, ok := strings.CutPrefix(p, prefix); ok {
			out = append(out, strings.Split(p, "."))
		}
	}
	return out
}

func mask(raw json.RawMessage, paths [][]string, by func(any) any) json.RawMessage {
	if len(paths) == 0 {
		return raw
	}
	v, err := decode(raw)
	if err != nil {
		return raw
	}
	for _, p := range paths {
		hide(v, p, by)
	}
	out, _ := json.Marshal(v)
	return out
}

func hide(v any, path []string, by func(any) any) {
	if len(path) == 0 {
		return // saved by an earlier version for an input that was not an object, and never filled in
	}
	if list, ok := v.([]any); ok {
		for _, x := range list {
			hide(x, path, by)
		}
		return
	}
	m, ok := v.(map[string]any)
	if !ok {
		return
	}
	if child, ok := m[path[0]]; ok {
		if len(path) == 1 {
			m[path[0]] = by(child)
		} else {
			hide(child, path[1:], by)
		}
	}
}
