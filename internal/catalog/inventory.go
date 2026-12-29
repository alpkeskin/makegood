package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/alpkeskin/makegood/internal/engine"
)

// Inventory lists what exists at the service, so that sweep can find what
// makegood's records do not know.
type Inventory struct {
	Operation string            `yaml:"operation" json:"operation"`
	Items     string            `yaml:"items" json:"items"` // the output that holds the list
	ID        string            `yaml:"id" json:"id"`       // the field of an item that matches the check's found
	Match     map[string]string `yaml:"match" json:"match,omitempty"`
}

func (c *Catalog) validateInventory(d *Definition) error {
	inv := d.Inventory
	if inv == nil {
		return nil
	}
	if d.Check == nil {
		return errors.New("inventory needs check, whose found names the ID that items are compared with")
	}
	target, ok := c.ops[inv.Operation]
	switch {
	case !ok:
		return fmt.Errorf("inventory: there is no operation %q", inv.Operation)
	case target.Effect != engine.None:
		return fmt.Errorf("inventory: %s must have effect none", target.Name)
	}
	if required, _ := target.Input["required"].([]any); len(required) > 0 {
		return fmt.Errorf("inventory: %s must not need input", target.Name)
	}
	field, ok := strings.CutPrefix(inv.Items, "output.")
	if _, declared := target.Output[field]; !ok || !declared {
		return fmt.Errorf("inventory: items is %q, but must name an output of %s, such as output.items", inv.Items, target.Name)
	}
	if inv.ID == "" {
		return errors.New("inventory: id is needed, the field of an item that holds its ID")
	}
	for item, input := range inv.Match {
		if _, ok := d.Check.Input[input]; item == "" || !ok {
			return fmt.Errorf("inventory: match %q: %q must be an input of the check", item, input)
		}
		if usesSent(d.Check.Input[input]) {
			return fmt.Errorf("inventory: match %q: %q is a time, which no two checks have in common", item, input)
		}
	}
	return nil
}

// Swept lists the operations that sweep looks at: those with a check.
func (c *Catalog) Swept() []string {
	var out []string
	for name, d := range c.ops {
		if d.Check != nil {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// Siblings lists the operations that make the same kind of thing as this one,
// itself included: they share its check, its list or its compensation.
func (c *Catalog) Siblings(name string) []string {
	d := c.ops[name]
	var out []string
	for other, o := range c.ops {
		if other == name || o.Check != nil && o.Check.Operation == d.Check.Operation ||
			o.Inventory != nil && d.Inventory != nil && o.Inventory.Operation == d.Inventory.Operation ||
			o.Compensate != nil && d.Compensate != nil && o.Compensate.Operation == d.Compensate.Operation {
			out = append(out, other)
		}
	}
	slices.Sort(out)
	return out
}

// InventoryCall is the call that lists what exists for an operation.
func InventoryCall(c *Catalog, name string) (Call, error) {
	d, ok := c.ops[name]
	if !ok || d.Inventory == nil {
		return Call{}, fmt.Errorf("%s has no inventory", name)
	}
	target := c.ops[d.Inventory.Operation]
	input, err := target.completeInput(nil, false)
	return Call{Def: target, Input: input}, err
}

// ReadItems takes the list out of an inventory call's output.
func ReadItems(d *Definition, out json.RawMessage) ([]map[string]any, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(out, &fields); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(fields[strings.TrimPrefix(d.Inventory.Items, "output.")]))
	dec.UseNumber()
	var items []map[string]any
	if err := dec.Decode(&items); err != nil || items == nil {
		return nil, fmt.Errorf("%s: %s is not a list of objects", d.Inventory.Operation, d.Inventory.Items)
	}
	return items, nil
}

// ItemText is a field of an item as text: strings and numbers, else empty.
func ItemText(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	case float64:
		return fmt.Sprint(v)
	}
	return ""
}

// CanUndo reports whether an operation can be undone knowing only the ID of
// what it created.
func (c *Catalog) CanUndo(name string) bool {
	d, ok := c.ops[name]
	if !ok || d.Compensate == nil || d.Check == nil {
		return false
	}
	paths, err := Lookups(d.Compensate.Input)
	return err == nil && !slices.ContainsFunc(paths, func(p string) bool { return p != d.Check.Found })
}

// UndoOperation is the compensation of an operation, for the thing with this
// ID, as an operation of its own.
func (c *Catalog) UndoOperation(name, id string) (engine.Operation, error) {
	if !c.CanUndo(name) {
		return engine.Operation{}, fmt.Errorf("%s cannot be undone from an ID alone", name)
	}
	d := c.ops[name]
	target := c.ops[d.Compensate.Operation]
	// A number if the input wants one, the way the original output would be.
	var value any = id
	for key, template := range d.Compensate.Input {
		props, _ := target.Input["properties"].(map[string]any)
		prop, _ := props[key].(map[string]any)
		if template == "${"+d.Check.Found+"}" && (prop["type"] == "integer" || prop["type"] == "number") {
			if n := json.Number(id); n.String() != "" {
				if _, err := n.Float64(); err == nil {
					value = n
				}
			}
		}
	}
	output, err := json.Marshal(map[string]any{strings.TrimPrefix(d.Check.Found, "output."): value})
	if err != nil {
		return engine.Operation{}, err
	}
	input, err := linkInput(d.Compensate, target, nil, output, nil, false)
	if err != nil {
		return engine.Operation{}, err
	}
	return c.Operation("undo", target.Name, input)
}

// FoundValue is the ID in an operation's output, as text, or empty.
func FoundValue(op *engine.Operation, out json.RawMessage) string {
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	var fields map[string]any
	if op.IDOutput == "" || dec.Decode(&fields) != nil {
		return ""
	}
	return ItemText(fields[op.IDOutput])
}
