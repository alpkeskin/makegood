package catalog

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/alpkeskin/makegood/internal/engine"
)

// A service that can only list. CHECK is the check of note.add.
const listCatalog = `operations:
  note.list:
    effect: none
    input:
      required: [box]
      properties: { box: { type: string }, after: { type: integer }, before: { type: integer }, limit: { type: integer, default: 100 } }
    request: { method: GET, url: "https://api.test/notes?box=${input.box}&limit=${input.limit}" }
    output: { items: "${response.items}", more: "${response.has_more}" }
  note.add:
    effect: compensatable
    input: { required: [box, ref, text], properties: { box: { type: string }, ref: { type: [string, number] }, text: { type: string } } }
    request: { method: POST, url: https://api.test/notes, json: { box: "${input.box}", meta: { ref: "${input.ref}" }, text: "${input.text}" } }
    output: { id: "${response.id}" }
    check: CHECK
    compensate: { operation: note.remove, input: { box: "${input.box}", id: "${output.id}" } }
  note.remove:
    effect: irreversible
    input: { required: [box, id], properties: { box: { type: string }, id: { type: string } } }
    request: { method: DELETE, url: "https://api.test/notes/${input.id}" }
    check:
      operation: note.list
      input: { box: "${input.box}", after: "${sent.after}", before: "${sent.before}" }
      list: { items: output.items, more: output.more, match: { removed: "${input.id}" }, output: { event: event } }
      found: output.event
      settle: 1m
`

const goodCheck = `{ operation: note.list, input: { box: "${input.box}", after: "${sent.after}", before: "${sent.before}" },
      list: { items: output.items, more: output.more, match: { meta.ref: "${input.ref}" }, output: { id: id } }, found: output.id, settle: 2m }`

func TestListCheckMistakes(t *testing.T) {
	for name, tc := range map[string]struct{ from, to, want string }{
		"no more":             {"more: output.more, ", "", "more"},
		"more not declared":   {"more: output.more", "more: output.zz", "more"},
		"items not declared":  {"items: output.items", "items: output.zz", "items"},
		"no match":            {`match: { meta.ref: "${input.ref}" }, `, "", "match"},
		"match without field": {`meta.ref: "${input.ref}"`, `"": "${input.ref}"`, "match"},
		"match a template":    {`meta.ref: "${input.ref}"`, `"${x}": "${input.ref}"`, "match"},
		"match with output":   {`meta.ref: "${input.ref}"`, `meta.ref: "${output.id}"`, "input"},
		"match with sent":     {`meta.ref: "${input.ref}"`, `meta.ref: "${sent.after}"`, "input"},
		"match a constant":    {`meta.ref: "${input.ref}"`, `meta.ref: fixed`, "input"},
		"output not covered":  {"output: { id: id }", "output: { other: id }", "id"},
		"found not in list":   {"found: output.id", "found: output.items", "found"},
		"unknown time":        {"${sent.after}", "${sent.now}", "sent.now"},
		"sent without list":   {goodCheck[strings.Index(goodCheck, "list:"):strings.Index(goodCheck, "found:")], "", "sent"},
	} {
		t.Run(name, func(t *testing.T) {
			bad := strings.Replace(goodCheck, tc.from, tc.to, 1)
			if bad == goodCheck {
				t.Fatal("nothing replaced")
			}
			_, err := load(t, strings.Replace(listCatalog, "CHECK", bad, 1))
			if err == nil || !strings.Contains(err.Error(), "note.add") || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want it to contain %q", err, tc.want)
			}
		})
	}
	undo := `compensate: { operation: note.remove, input: { box: "${input.box}", id: "${output.id}" }`
	yaml := strings.Replace(strings.Replace(listCatalog, "CHECK", goodCheck, 1), undo, undo+`, list: { items: output.items }`, 1)
	if _, err := load(t, yaml); err == nil || !strings.Contains(err.Error(), "list belong") {
		t.Errorf("list on compensate: %v", err)
	}
}

func TestListCheckCall(t *testing.T) {
	c, err := load(t, strings.Replace(listCatalog, "CHECK", goodCheck, 1))
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Unix(1_800_000_000, 0)
	at := func(minutes int) time.Time { return t0.Add(time.Duration(minutes) * time.Minute) }
	op, err := c.Operation("a", "note.add", json.RawMessage(`{"box":"b","ref":12.0,"text":"hi"}`))
	if err != nil {
		t.Fatal(err)
	}
	op.Output = json.RawMessage(`{"id":"n1"}`)
	if _, err := CallFor("tx", &op, engine.Start{Check: true}); err == nil {
		t.Error("a check before anything was sent")
	}
	// Two requests with a check in between: the window covers both.
	op.Forward.Attempts = []engine.Attempt{{StartedAt: at(0), EndedAt: at(1)}, {Check: true, StartedAt: at(2), EndedAt: at(2)}, {StartedAt: at(3), EndedAt: at(4)}, {Check: true, StartedAt: at(20)}}
	call, err := CallFor("tx", &op, engine.Start{Check: true})
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf(`{"after":%d,"before":%d,"box":"b","limit":100}`, at(-5).Unix(), at(4+2+5).Unix())
	if string(call.Input) != want || call.List == nil || call.Match["meta.ref"] != json.Number("12.0") {
		t.Errorf("input %s, want %s; match %v", call.Input, want, call.Match)
	}
	if want := `{"box":"b","limit":100,"match meta.ref":"12"}`; string(call.Same) != want {
		t.Errorf("same %s, want %s", call.Same, want)
	}
	// The check of the undo has its own window and settle.
	op.Undo.Attempts = []engine.Attempt{{StartedAt: at(60), EndedAt: at(61)}}
	call, err = CallFor("tx", &op, engine.Start{Check: true, Compensation: true})
	want = fmt.Sprintf(`{"after":%d,"before":%d,"box":"b","limit":100}`, at(55).Unix(), at(61+1+5).Unix())
	if err != nil || string(call.Input) != want || call.Match["removed"] != "n1" {
		t.Errorf("undo: %s %v %v, want %s", call.Input, call.Match, err, want)
	}
}

// Without a value to look for, "not found" would say nothing, so such work is
// refused before anything is sent.
func TestListCheckNeedsAValue(t *testing.T) {
	c, err := load(t, strings.Replace(listCatalog, "CHECK", goodCheck, 1))
	if err != nil {
		t.Fatal(err)
	}
	op, _ := c.Operation("a", "note.add", json.RawMessage(`{"box":"b","ref":"","text":"private"}`))
	if err := Prepare(&engine.Transaction{}, &op); err == nil || !strings.Contains(err.Error(), "meta.ref") {
		t.Errorf("accepted an empty reference: %v", err)
	}
	op.Forward.Attempts = []engine.Attempt{{StartedAt: time.Now(), EndedAt: time.Now()}}
	if _, err := CallFor("tx", &op, engine.Start{Check: true}); err == nil {
		t.Error("looked for an empty reference")
	}
}

func TestOtherChecksCompareTheirInput(t *testing.T) {
	op, _ := design(t).Operation("mk", "ticket.create", json.RawMessage(`{"ref":"r","title":"t"}`))
	call, err := CallFor("tx", &op, engine.Start{Check: true})
	if err != nil || string(call.Same) != string(call.Input) {
		t.Errorf("%s %s %v", call.Same, call.Input, err)
	}
}
