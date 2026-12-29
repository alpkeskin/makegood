package executor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/alpkeskin/makegood/internal/catalog"
	"github.com/alpkeskin/makegood/internal/engine"
)

func listCall(d *catalog.Definition) catalog.Call {
	return catalog.Call{Def: d, Input: json.RawMessage(`{}`), Found: "output.id", Outputs: []string{"id", "url"},
		List: &catalog.List{Items: "output.items", More: "output.more", Output: map[string]string{"id": "id", "url": "links.0"},
			Doubt: map[string][]any{"state": {"canceled", "failed"}}},
		Match: map[string]any{"meta.ref": json.Number("12.0"), "by": "bot"}}
}

func TestListCheck(t *testing.T) {
	const mine, other = `{"id":9007199254740993,"by":"bot","meta":{"ref":12},"links":["u"]}`, `{"id":1,"by":"bot","meta":{"ref":13}}`
	const no, yes, unsure = "not there", "found", "no answer"
	for body, want := range map[string]string{
		`{"items":[` + other + `,` + mine + `],"has_more":false}`: yes,
		`{"items":[` + mine + `],"has_more":true}`:                yes,
		`{"items":[{"id":2,"by":"bot","meta":{"ref":"12.0"}}]}`:   yes,
		`{"items":[],"has_more":null}`:                            no,
		`{"items":[]}`:                                            unsure, // it does not say whether that is all
		`{"items":[` + other + `]}`:                               unsure,
		`{"items":[{"id":3,"by":"bot","meta":{"ref":12},"state":"failed"}],"has_more":false}`:             unsure, // it is there, but it did not work
		`{"items":[{"id":3,"by":"bot","meta":{"ref":12},"state":"failed"},` + mine + `],"has_more":true}`: yes,
		`{"items":[` + other + `],"has_more":false}`:                                                      no,
		`{"items":[],"has_more":""}`: no,
		`{"items":[{"id":1,"by":"bot"},{"id":1,"by":"bot","meta":null},7],"has_more":false}`: no, // others may lack the field
		`{"items":[{"id":1,"by":"eve","meta":{"ref":12}}],"has_more":false}`:                 no, // every field has to fit
		`{"items":[` + other + `],"has_more":true}`:                                          unsure,
		`{"items":[],"has_more":"next-page"}`:                                                unsure,
		`{"items":null,"has_more":false}`:                                                    unsure,
		`{"items":{"a":1}}`:                                                                  unsure,
		`{"has_more":false}`:                                                                 unsure,
		`{}`:                                                                                 unsure,
		`[]`:                                                                                 unsure,
		`{"ok":false,"items":[]}`:                                                            unsure,
		`{"items":[{"by":"bot","meta":{"ref":12}}]}`:                                         unsure, // it is there, but which one is it?
		`<html>maintenance`:                                                                  unsure,
		``:                                                                                   unsure,
		`{"items":[],"pad":"` + strings.Repeat("x", maxResponse) + `"}`: unsure,
	} {
		url := serve(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, body) })
		d := def(url)
		d.Effect, d.Output = engine.None, map[string]string{"items": "${response.items}", "more": "${response.has_more}"}
		d.Reply = []catalog.ReplyRule{{Equals: map[string]any{"${response.ok}": false}, Outcome: engine.Unknown}}
		r := NewHTTP().Do(context.Background(), listCall(d))
		got := map[bool]string{true: yes, false: no}[r.Found]
		if r.Outcome != engine.Applied {
			got = unsure
		}
		if len(body) > 90 {
			body = body[:90]
		}
		if got != want || got == unsure && r.Error == "" {
			t.Errorf("%s: %s, want %s: %+v", body, got, want, r)
		}
		if strings.Contains(r.Error, "12") {
			t.Errorf("shows the value: %s", r.Error)
		}
		if strings.Contains(body, "9007199254740993") && string(r.Output) != `{"id":9007199254740993,"url":"u"}` {
			t.Errorf("output %s", r.Output)
		}
	}
}

// A plain list has no field for it, but a full page has a last item.
func TestListCheckOnAFullPage(t *testing.T) {
	for body, want := range map[string]engine.Outcome{`[{"id":1}]`: engine.Applied, `[{"id":1},{"id":2}]`: engine.Unknown} {
		url := serve(t, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, body) })
		d := def(url)
		d.Effect, d.Output = engine.None, map[string]string{"items": "${response}", "more": "${response.1.id}"}
		if r := NewHTTP().Do(context.Background(), listCall(d)); r.Outcome != want || r.Found {
			t.Errorf("%s: %+v", body, r)
		}
	}
}

func TestListCheckWithATool(t *testing.T) {
	d, _ := toolDef(t, "notes", nil)
	d.Effect, d.Output = engine.None, map[string]string{"items": "${response.items}", "more": "${response.more}"}
	c := listCall(d)
	c.Match = map[string]any{"ref": "r1"}
	if r := NewHTTP().Do(context.Background(), c); r.Outcome != engine.Applied || !r.Found || string(r.Output) != `{"id":"n1","url":null}` {
		t.Errorf("%+v %s", r, r.Output)
	}
	c.Match = map[string]any{"ref": "r2"}
	if r := NewHTTP().Do(context.Background(), c); r.Outcome != engine.Applied || r.Found {
		t.Errorf("%+v", r)
	}
}
