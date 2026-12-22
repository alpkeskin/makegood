package catalog

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/alpkeskin/makegood/internal/engine"
)

const servers = `operations:
  server.create:
    effect: compensatable
    input: { required: [name], properties: { name: { type: string } } }
    request: { method: POST, url: https://x.test/servers, json: { name: "${input.name}" } }
    output: { id: "${response.id}" }
    check: { operation: server.find, input: { name: "${input.name}" }, found: output.id, settle: 1m }
    compensate: { operation: server.delete, input: { id: "${output.id}" } }
    inventory: { operation: server.list, items: output.items, id: id, match: { name: name } }
  server.find:
    effect: none
    input: { required: [name], properties: { name: { type: string } } }
    request: { method: GET, url: "https://x.test/servers?name=${input.name}" }
    output: { id: "${response.items.0.id}" }
  server.list:
    effect: none
    request: { method: GET, url: "https://x.test/servers?tag=makegood" }
    output: { items: "${response.items}" }
  server.delete:
    effect: irreversible
    safe_to_repeat: true
    input: { required: [id], properties: { id: { type: integer } } }
    request: { method: DELETE, url: "https://x.test/servers/${input.id}" }
  note.create:
    effect: compensatable
    input: { required: [name], properties: { name: { type: string } } }
    request: { method: POST, url: https://x.test/notes, json: { name: "${input.name}" } }
    output: { id: "${response.id}" }
    check: { operation: note.find, input: { name: "${input.name}" }, found: output.id, settle: 1m }
    compensate: { operation: note.delete, input: { name: "${input.name}", id: "${output.id}" } }
  note.find:
    effect: none
    input: { required: [name], properties: { name: { type: string } } }
    request: { method: GET, url: "https://x.test/notes?name=${input.name}" }
    output: { id: "${response.0.id}" }
  note.delete:
    effect: irreversible
    input: { required: [name, id], properties: { name: { type: string }, id: { type: string } } }
    request: { method: DELETE, url: "https://x.test/notes/${input.id}" }
`

func TestInventory(t *testing.T) {
	c, err := load(t, servers)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.Swept(), ","); got != "note.create,server.create" {
		t.Errorf("swept %s", got)
	}
	if !c.Hidden("server.list") {
		t.Error("an inventory-only operation should be hidden")
	}
	call, err := InventoryCall(c, "server.create")
	if err != nil || call.Def.Name != "server.list" || string(call.Input) != "{}" {
		t.Fatalf("%+v %v", call, err)
	}
	if _, err := InventoryCall(c, "note.create"); err == nil {
		t.Error("an inventory call without inventory")
	}

	d, _ := c.Get("server.create")
	items, err := ReadItems(d, json.RawMessage(`{"items":[{"id":7,"name":"a"},{"id":"srv_8"},{"name":"no id"}]}`))
	if err != nil || len(items) != 3 {
		t.Fatalf("%v %v", items, err)
	}
	if ItemText(items[0]["id"]) != "7" || ItemText(items[1]["id"]) != "srv_8" || ItemText(items[2]["id"]) != "" {
		t.Errorf("ids %v", items)
	}
	for _, bad := range []string{`{"items":{"id":1}}`, `{"items":[1,2]}`, `{}`} {
		if _, err := ReadItems(d, json.RawMessage(bad)); err == nil {
			t.Errorf("read %s", bad)
		}
	}
}

func TestUndoFromAnID(t *testing.T) {
	c, err := load(t, servers)
	if err != nil {
		t.Fatal(err)
	}
	if !c.CanUndo("server.create") || c.CanUndo("note.create") || c.CanUndo("server.find") {
		t.Error("CanUndo")
	}
	op, err := c.UndoOperation("server.create", "17")
	if err != nil || op.Name != "server.delete" || string(op.Input) != `{"id":17}` {
		t.Fatalf("%s %s %v", op.Name, op.Input, err)
	}
	if _, err := c.UndoOperation("note.create", "n1"); err == nil {
		t.Error("undo that needs the original input")
	}
}

func TestInventoryRejects(t *testing.T) {
	head := strings.Split(servers, "  note.create:")[0]
	for name, tc := range map[string]struct{ from, to, want string }{
		"no check":         {"    check: { operation: server.find, input: { name: \"${input.name}\" }, found: output.id, settle: 1m }\n", "", "inventory needs check"},
		"absent":           {"inventory: { operation: server.list,", "inventory: { operation: zz,", "zz"},
		"with effect":      {"inventory: { operation: server.list,", "inventory: { operation: server.delete,", "effect none"},
		"needs input":      {"inventory: { operation: server.list,", "inventory: { operation: server.find,", "input"},
		"items undeclared": {"items: output.items", "items: output.zz", "items"},
		"no id":            {"id: id, match", "id: \"\", match", "id"},
		"match unknown":    {"match: { name: name }", "match: { name: size }", "size"},
	} {
		t.Run(name, func(t *testing.T) {
			yaml := strings.Replace(head, tc.from, tc.to, 1)
			if yaml == head {
				t.Fatal("nothing replaced")
			}
			_, err := load(t, yaml)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestFoundValue(t *testing.T) {
	op := &engine.Operation{IDOutput: "id"}
	for out, want := range map[string]string{`{"id":"srv_1"}`: "srv_1", `{"id":12345678901234567}`: "12345678901234567", `{"id":null}`: "", `{}`: "", ``: ""} {
		if got := FoundValue(op, json.RawMessage(out)); got != want {
			t.Errorf("%s: %q", out, got)
		}
	}
}

// An input schema without properties loads, so undo must not need them.
func TestUndoWithoutProperties(t *testing.T) {
	c, err := load(t, "operations:\n"+
		"  a.create:\n    effect: compensatable\n    input: {}\n    request: { method: POST, url: https://x.test }\n    output: { id: \"${response.id}\" }\n"+
		"    check: { operation: a.find, found: output.id, settle: 1m }\n    compensate: { operation: a.delete, input: { id: \"${output.id}\" } }\n"+
		"  a.find:\n    effect: none\n    input: {}\n    request: { method: GET, url: https://x.test }\n    output: { id: \"${response.id}\" }\n"+
		"  a.delete:\n    effect: irreversible\n    input: {}\n    request: { method: DELETE, url: https://x.test }\n")
	if err != nil {
		t.Fatal(err)
	}
	if op, err := c.UndoOperation("a.create", "7"); err != nil || !strings.Contains(string(op.Input), `"7"`) {
		t.Errorf("%s %v", op.Input, err)
	}
}
