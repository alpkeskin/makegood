package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/alpkeskin/makegood/internal/engine"
)

// List finds one item in what a check read, for services that cannot search
// for exactly one thing.
type List struct {
	Items  string            `yaml:"items" json:"items"`   // the output that holds the list
	More   string            `yaml:"more" json:"more"`     // the output that says the list was cut off
	Match  map[string]string `yaml:"match" json:"match"`   // field of an item to the value it must have
	Output map[string]string `yaml:"output" json:"output"` // output of the checked operation to a field of the item
	// Doubt lists values of a field with which an item that matches proves
	// nothing, such as a payment that failed.
	Doubt map[string][]any `yaml:"doubt" json:"doubt,omitempty"`
}

const (
	sentAfter  = "sent.after"
	sentBefore = "sent.before"
	// clockSpare is how far the clocks of makegood and a service may be apart.
	clockSpare = 5 * time.Minute
)

func (d *Definition) validateList(target *Definition) error {
	l := d.Check.List
	for name, output := range map[string]string{"items": l.Items, "more": l.More} {
		field, ok := strings.CutPrefix(output, "output.")
		if _, declared := target.Output[field]; !ok || !declared {
			why := ""
			if name == "more" {
				why = ", the one that says the list was cut off. Without it, an item that was not read looks like one that does not exist"
			}
			return fmt.Errorf("%s is %q, but must name an output of %s%s", name, output, target.Name, why)
		}
	}
	if len(l.Match) == 0 {
		return errors.New(`match is needed, such as { metadata.ref: "${input.ref}" }`)
	}
	for field, value := range l.Match {
		if err := itemField(field); err != nil {
			return fmt.Errorf("match: %w", err)
		}
		if paths, err := Lookups(value); err == nil && len(paths) == 0 {
			return fmt.Errorf("match: %s must use input, or every item would fit", field)
		}
		if err := d.checkLookups(value, "input"); err != nil {
			return fmt.Errorf("match: %w", err)
		}
	}
	for name, field := range l.Output {
		if err := itemField(field); err != nil {
			return fmt.Errorf("output.%s: %w", name, err)
		}
	}
	for field, values := range l.Doubt {
		if err := itemField(field); err != nil {
			return fmt.Errorf("doubt: %w", err)
		}
		if len(values) == 0 || slices.ContainsFunc(values, func(v any) bool { return ItemText(v) == "" }) {
			return fmt.Errorf("doubt: %s needs a list of values, such as [failed, canceled]", field)
		}
	}
	for name := range d.Output {
		if _, ok := l.Output[name]; !ok {
			return fmt.Errorf("output must also have %s, which is needed when the check finds the effect", name)
		}
	}
	field, ok := strings.CutPrefix(d.Check.Found, "output.")
	if _, declared := l.Output[field]; !ok || !declared {
		return fmt.Errorf("found is %q, but must name something in the list's output, such as output.id", d.Check.Found)
	}
	return nil
}

func itemField(path string) error {
	if slices.Contains(strings.Split(path, "."), "") || strings.ContainsAny(path, "${}") {
		return fmt.Errorf("%q must be a field of an item, such as metadata.ref", path)
	}
	return nil
}

// sentWindow is the time in which the effect of a run can have appeared.
func sentWindow(run engine.Run, settle time.Duration) (map[string]any, error) {
	var first, last time.Time
	for _, a := range run.Attempts {
		if a.Check {
			continue
		}
		if first.IsZero() {
			first = a.StartedAt
		}
		if last = a.EndedAt; last.IsZero() {
			last = a.StartedAt
		}
	}
	if first.IsZero() {
		return nil, errors.New("nothing was sent that a check could look for")
	}
	unix := func(t time.Time) json.Number { return json.Number(strconv.FormatInt(t.Unix(), 10)) }
	return map[string]any{"after": unix(first.Add(-clockSpare)), "before": unix(last.Add(settle + clockSpare))}, nil
}

func usesSent(template any) bool {
	paths, _ := Lookups(template)
	return slices.ContainsFunc(paths, func(p string) bool { return strings.HasPrefix(p, "sent.") })
}

// values fills in match. An empty value is refused: nothing would ever equal
// it, and "not found" would be taken for "did not happen".
func (l *List) values(input any) (map[string]any, error) {
	out := map[string]any{}
	for field, template := range l.Match {
		v, err := Render(template, map[string]any{"input": input})
		if err != nil || itemText(v) == "" {
			return nil, fmt.Errorf("the value for %s in the check's list must be text or a number, and not empty", field)
		}
		out[field] = v
	}
	return out, nil
}

// search completes a call whose check searches a list.
func (c *Call) search(l *Link, input json.RawMessage) error {
	v, err := decode(input)
	if err != nil {
		return err
	}
	if c.Match, err = l.List.values(v); err != nil {
		return err
	}
	same, err := decode(c.Input)
	if err != nil {
		return err
	}
	fields := same.(map[string]any) // completeInput made it
	maps.DeleteFunc(fields, func(name string, _ any) bool { return usesSent(l.Input[name]) })
	for field, v := range c.Match {
		fields["match "+field] = itemText(v)
	}
	c.Same, err = json.Marshal(fields)
	return err
}

// itemText is ItemText with one way to write each number: a service may turn
// 12.0 into 12.
func itemText(v any) string {
	if n, ok := v.(json.Number); ok {
		return string(engine.CanonicalJSON(json.RawMessage(n)))
	}
	return ItemText(v)
}

// Pick finds the item of a list check in the output of its call, and returns
// the outputs of the checked operation. ok is false when the list does not say
// whether the item is there: that must never look like "not there". response is
// what the output was read from.
func (c *Call) Pick(output json.RawMessage, response any, saysNo func(any) bool) (found map[string]any, ok bool, why string) {
	v, _ := decode(output)
	out, _ := v.(map[string]any)
	items, isList := out[strings.TrimPrefix(c.List.Items, "output.")].([]any)
	if !isList {
		return nil, false, "the check returned no list"
	}
	field := func(item any, path string) any {
		m, _ := item.(map[string]any)
		v, _ := lookup(path, m)
		return v
	}
	same := func(have, want any) bool {
		// Also as written: a service may keep a number as text.
		return itemText(have) == itemText(want) || ItemText(have) != "" && ItemText(have) == ItemText(want)
	}
	doubt := ""
	for _, item := range items {
		fits := true
		for path, want := range c.Match {
			fits = fits && same(field(item, path), want)
		}
		if !fits {
			continue
		}
		unsure := false
		for path, values := range c.List.Doubt {
			if slices.ContainsFunc(values, func(v any) bool { return same(field(item, path), v) }) {
				unsure, doubt = true, path
			}
		}
		if unsure {
			continue // it may be an earlier one, and the one looked for comes later
		}
		found = map[string]any{}
		for name, path := range c.List.Output {
			found[name] = field(item, path)
		}
		if id := strings.TrimPrefix(c.Found, "output."); saysNo(found[id]) {
			return nil, false, "the check found the item, but it has no " + c.List.Output[id]
		}
		return found, true, ""
	}
	more := strings.TrimPrefix(c.List.More, "output.")
	switch {
	case doubt != "":
		return nil, false, "the check found the item, but its " + doubt + " is one that leaves doubt"
	case !saysNo(out[more]):
		return nil, false, "the check did not find it, but the list was cut off"
	case !answers(c.Def.Output[more], response):
		return nil, false, "the check did not find it, and the reply does not say whether the list was cut off"
	}
	return nil, true, ""
}

// answers reports whether the reply has the fields that a template reads, also
// if they are null. A place after the end of a list is an answer too: a page
// without a last item is not full.
func answers(template string, response any) bool {
	paths, _ := Lookups(template)
	return !slices.ContainsFunc(paths, func(p string) bool {
		cur := response
		for _, key := range strings.Split(p, ".")[1:] {
			switch c := cur.(type) {
			case map[string]any:
				v, ok := c[key]
				if !ok {
					return true
				}
				cur = v
			case []any:
				i, err := strconv.Atoi(key)
				if err != nil {
					return true
				}
				if i >= len(c) {
					return false
				}
				cur = c[i]
			default:
				return true
			}
		}
		return false
	})
}
