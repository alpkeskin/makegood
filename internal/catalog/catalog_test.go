package catalog

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alpkeskin/makegood/internal/engine"
)

func load(t *testing.T, yaml string) (*Catalog, error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "catalog.yaml")
	if err := os.WriteFile(p, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(p)
}

func design(t *testing.T) *Catalog {
	t.Helper()
	c, err := Load("testdata/design.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestLoadDesignExample(t *testing.T) {
	c := design(t)
	op, err := c.Operation("r1", "payment.refund", json.RawMessage(`{"payment_id":"p1","amount":10}`))
	if err != nil {
		t.Fatal(err)
	}
	want := engine.Policy{Effect: engine.Irreversible, Idempotent: true, KeyTTL: 24 * time.Hour,
		Retry: engine.Retry{MaxAttempts: 5, Initial: time.Second, Max: time.Minute}}
	if op.Policy != want {
		t.Errorf("policy %+v", op.Policy)
	}
	op, _ = c.Operation("t1", "ticket.create", nil)
	if !op.Policy.HasCheck || op.Policy.Settle != 2*time.Minute || !op.Policy.HasCompensate || !op.Compensation.SafeToRepeat {
		t.Errorf("policy %+v, compensation %+v", op.Policy, op.Compensation)
	}
	if got := c.EnvVars(); strings.Join(got, ",") != "PAYMENT_TOKEN,TICKET_TOKEN" {
		t.Errorf("env %v", got)
	}
	if d, _ := c.Get("ticket.find"); !c.Hidden(d.Name) {
		t.Error("a check-only operation should be hidden")
	}
	if c.Hidden("ticket.create") {
		t.Error("ticket.create should be visible")
	}
	if _, err := c.Operation("x", "nope", nil); err == nil {
		t.Error("unknown operation accepted")
	}
}

const get = `
  look:
    effect: none
    input: { type: object, required: [id], properties: { id: { type: string } } }
    request: { method: GET, url: "https://api.test/x/${input.id}" }
    output: { id: "${response.id}" }
`

func TestLoadRejects(t *testing.T) {
	for name, tc := range map[string]struct{ yaml, want string }{
		"unknown field":        {"operations:\n  a:\n    request: { method: GET, url: https://x.test }\n    retrys: 3\n", "line 4"},
		"missing compensate":   {"operations:\n  a:\n    effect: compensatable\n    request: { method: POST, url: https://x.test }\n", "catalog.yaml:2: a: effect compensatable needs compensate"},
		"absent compensate":    {"operations:\n  a:\n    request: { method: POST, url: https://x.test }\n    compensate: { operation: zz }\n", "zz"},
		"absent check":         {"operations:\n  a:\n    request: { method: POST, url: https://x.test }\n    check: { operation: zz, found: output.id, settle: 1m }\n", "zz"},
		"templated host":       {"operations:\n  a:\n    input: { required: [h], properties: { h: {} } }\n    request: { method: GET, url: \"https://${input.h}/x\" }\n", "host"},
		"templated host part":  {"operations:\n  a:\n    input: { required: [h], properties: { h: {} } }\n    request: { method: GET, url: \"https://x.test${input.h}\" }\n", "host"},
		"url password":         {"operations:\n  a:\n    request: { method: GET, url: \"https://u:p@x.test/\" }\n", "credentials"},
		"scheme":               {"operations:\n  a:\n    request: { method: GET, url: \"file:///etc/passwd\" }\n", "http"},
		"plain bearer":         {"operations:\n  a:\n    request: { method: GET, url: https://x.test, bearer: secret123 }\n", "env:"},
		"plain secret header":  {"operations:\n  a:\n    request: { method: GET, url: https://x.test, headers: { X-Api-Key: secret123 } }\n", "env:"},
		"check without settle": {"operations:" + get + "  a:\n    input: { required: [id], properties: { id: {} } }\n    request: { method: POST, url: https://x.test }\n    check: { operation: look, input: { id: \"${input.id}\" }, found: output.id }\n", "settle"},
		"check with effect":    {"operations:\n  w:\n    request: { method: POST, url: https://x.test }\n    output: { id: \"${response.id}\" }\n  a:\n    request: { method: POST, url: https://x.test }\n    check: { operation: w, found: output.id, settle: 1m }\n", "effect none"},
		"found not declared":   {"operations:" + get + "  a:\n    input: { required: [id], properties: { id: {} } }\n    request: { method: POST, url: https://x.test }\n    check: { operation: look, input: { id: \"${input.id}\" }, found: output.zz, settle: 1m }\n", "zz"},
		"key without ttl":      {"operations:\n  a:\n    request: { method: POST, url: https://x.test }\n    idempotency: { header: K }\n", "ttl"},
		"optional input used":  {"operations:\n  a:\n    input: { properties: { n: {} } }\n    request: { method: POST, url: https://x.test, json: { n: \"${input.n}\" } }\n", "required"},
		"unknown scope":        {"operations:\n  a:\n    request: { method: POST, url: https://x.test, json: { n: \"${env.HOME}\" } }\n", "env.HOME"},
		"open template":        {"operations:\n  a:\n    request: { method: POST, url: https://x.test, json: { n: \"${input.n\" } }\n", "${"},
		"bad effect":           {"operations:\n  a:\n    effect: maybe\n    request: { method: POST, url: https://x.test }\n", "maybe"},
		"bad status":           {"operations:\n  a:\n    request: { method: POST, url: https://x.test }\n    status: { 404: fine }\n", "fine"},
		"reply applied":        {"operations:\n  a:\n    request: { method: POST, url: https://x.test }\n    reply: [{ present: [\"${response.e}\"], outcome: applied }]\n", "reply 1: outcome \"applied\""},
		"reply bad outcome":    {"operations:\n  a:\n    request: { method: POST, url: https://x.test }\n    reply: [{ present: [\"${response.e}\"], outcome: fine }]\n", "fine"},
		"reply no fields":      {"operations:\n  a:\n    request: { method: POST, url: https://x.test }\n    reply: [{ present: [], outcome: unknown }]\n", "present, absent or equals"},
		"reply equals scope":   {"operations:\n  a:\n    input: { required: [x], properties: { x: {} } }\n    request: { method: POST, url: https://x.test }\n    reply: [{ equals: { \"${input.x}\": 1 }, outcome: unknown }]\n", "equals can only use response"},
		"reply equals date":    {"operations:\n  a:\n    request: { method: POST, url: https://x.test }\n    reply: [{ equals: { \"${response.d}\": 2026-01-01 }, outcome: unknown }]\n", "date"},
		"reply absent scope":   {"operations:\n  a:\n    input: { required: [x], properties: { x: {} } }\n    request: { method: POST, url: https://x.test }\n    reply: [{ absent: [\"${input.x}\"], outcome: unknown }]\n", "absent can only use response"},
		"reply scope":          {"operations:\n  a:\n    input: { required: [x], properties: { x: {} } }\n    request: { method: POST, url: https://x.test }\n    reply: [{ present: [\"${input.x}\"], outcome: unknown }]\n", "response"},
		"reply plain text":     {"operations:\n  a:\n    request: { method: POST, url: https://x.test }\n    reply: [{ present: [error], outcome: unknown }]\n", "${"},
		"tool name clash":      {"operations:\n  a.b:\n    request: { method: POST, url: https://x.test }\n  a_b:\n    request: { method: POST, url: https://x.test }\n", "a_b"},
		"undone input":         {"operations:" + get + "  a:\n    request: { method: POST, url: https://x.test }\n    compensate: { operation: look, input: { id: \"${output.id}\" } }\n", "output.id"},
		"missing call input":   {"operations:" + get + "  a:\n    request: { method: POST, url: https://x.test }\n    compensate: { operation: look }\n", "id"},
		"negative duration":    {"operations:\n  a:\n    request: { method: POST, url: https://x.test }\n    timeout: -1s\n", "timeout"},
		"empty":                {"", "no operations"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := load(t, tc.yaml)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want it to contain %q", err, tc.want)
			}
			if strings.Contains(err.Error(), "secret123") {
				t.Fatalf("error leaks the credential: %v", err)
			}
		})
	}
}

func scope(t *testing.T, s string) map[string]any {
	t.Helper()
	v, err := decode(json.RawMessage(s))
	if err != nil {
		t.Fatal(err)
	}
	return v.(map[string]any)
}

func TestRender(t *testing.T) {
	sc := scope(t, `{"input":{"n":9007199254740993,"s":"x","o":{"k":[1,"two"]},"z":null}}`)
	out, err := Render(map[string]any{"n": "${input.n}", "s": "a-${input.s}-${input.n}", "o": "${input.o}", "two": "${input.o.k.1}", "lit": 5, "l": []any{"${input.s}"}}, sc)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	if string(b) != `{"l":["x"],"lit":5,"n":9007199254740993,"o":{"k":[1,"two"]},"s":"a-x-9007199254740993","two":"two"}` {
		t.Fatalf("got %s", b)
	}
	for _, bad := range []string{"${input.missing}", "${input.o.k.9}", "${input.o.k.-1}", "x${input.o}", "x${input.z}", "${input.s.deep}"} {
		if v, err := Render(bad, sc); err == nil {
			t.Errorf("%s rendered %v", bad, v)
		}
	}
	// Values are data. A template inside one is not expanded.
	if v, _ := Render("${input.s}", map[string]any{"input": map[string]any{"s": "${input.n}"}}); v != "${input.n}" {
		t.Errorf("value was expanded: %v", v)
	}
}

func TestRenderURL(t *testing.T) {
	const tpl = "https://api.test/t/${input.id}/close?ref=${input.ref}"
	got, err := RenderURL(tpl, scope(t, `{"input":{"id":"a/b?c#d e","ref":"1&x=2/ü"}}`))
	if err != nil || got != "https://api.test/t/a%2Fb%3Fc%23d%20e/close?ref=1%26x%3D2%2F%C3%BC" {
		t.Fatalf("got %s, %v", got, err)
	}
	for _, id := range []string{"..", ".", ""} {
		if got, err := RenderURL(tpl, map[string]any{"input": map[string]any{"id": id, "ref": "x"}}); err == nil {
			t.Errorf("id %q gave %s", id, got)
		}
	}
}

func TestPrepare(t *testing.T) {
	c := design(t)
	tx := &engine.Transaction{ID: "t"}
	prep := func(input string) (engine.Operation, error) {
		op, err := c.Operation("r", "payment.refund", json.RawMessage(input))
		if err != nil {
			t.Fatal(err)
		}
		return op, Prepare(tx, &op)
	}
	op, err := prep(`{"payment_id":"p1","amount":5000}`)
	if err != nil || op.NeedsApproval || op.UniqueValue != "p1" {
		t.Fatalf("%+v %v", op, err)
	}
	if op, _ := prep(`{"payment_id":"p1","amount":5000.01}`); !op.NeedsApproval {
		t.Error("amount above the limit needs approval")
	}
	for _, bad := range []string{`{"payment_id":"p1"}`, `{"payment_id":"p1","amount":"9999"}`, `[]`, `null`, ``, `{"payment_id":`} {
		if _, err := prep(bad); err == nil {
			t.Errorf("input %q accepted", bad)
		}
	}
}

func TestApprovalIsNeededWhenTheAmountCannotBeRead(t *testing.T) {
	c, err := load(t, "operations:\n  a:\n    input: { properties: { amount: {} } }\n    request: { method: POST, url: https://x.test }\n    approval_above: { input.amount: 10 }\n")
	if err != nil {
		t.Fatal(err)
	}
	for input, want := range map[string]bool{`{}`: true, `{"amount":"5"}`: true, `{"amount":5}`: false, `{"amount":1e3}`: true} {
		op, _ := c.Operation("a", "a", json.RawMessage(input))
		if err := Prepare(&engine.Transaction{}, &op); err != nil || op.NeedsApproval != want {
			t.Errorf("%s: approval %v (%v), want %v", input, op.NeedsApproval, err, want)
		}
	}
}

func TestDefaultsAreApplied(t *testing.T) {
	c, err := load(t, "operations:\n  a:\n    input: { type: object, properties: { n: { type: integer, default: 7 } } }\n    request: { method: POST, url: https://x.test, json: { n: \"${input.n}\" } }\n")
	if err != nil {
		t.Fatal(err)
	}
	op, _ := c.Operation("a", "a", nil)
	if err := Prepare(&engine.Transaction{}, &op); err != nil || string(op.Input) != `{"n":7}` {
		t.Fatalf("input %s, %v", op.Input, err)
	}
}

func TestSubmittedInputsUseEarlierOutputs(t *testing.T) {
	c := design(t)
	create, _ := c.Operation("mk", "ticket.create", json.RawMessage(`{"ref":"r","title":"costs ${amount}"}`))
	closeOp, _ := c.Operation("cl", "ticket.close", json.RawMessage(`{"id":"${operations.mk.output.id}"}`))

	// Interactive input is data from the agent and is never expanded.
	if err := Prepare(&engine.Transaction{}, &create); err != nil || !strings.Contains(string(create.Input), "${amount}") {
		t.Fatalf("%s %v", create.Input, err)
	}

	ops := []engine.Operation{create, closeOp}
	if err := CheckReferences(ops); err == nil {
		t.Error("a bad template and a missing depends_on were accepted")
	}
	create.Input = json.RawMessage(`{"ref":"r","title":"t"}`)
	if err := CheckReferences([]engine.Operation{create, closeOp}); err == nil {
		t.Error("missing depends_on accepted")
	}
	mid, _ := c.Operation("mid", "ticket.find", json.RawMessage(`{"ref":"r"}`))
	mid.DependsOn, closeOp.DependsOn = []string{"mk"}, []string{"mid"}
	if err := CheckReferences([]engine.Operation{create, mid, closeOp}); err != nil {
		t.Errorf("indirect dependency refused: %v", err)
	}
	closeOp.Input = json.RawMessage(`{"id":"${operations.mk.output.zz}"}`)
	if err := CheckReferences([]engine.Operation{create, mid, closeOp}); err == nil {
		t.Error("undeclared output accepted")
	}

	closeOp.Input = json.RawMessage(`{"id":"${operations.mk.output.id}"}`)
	create.Output = json.RawMessage(`{"id":"T9"}`)
	tx := &engine.Transaction{Committed: true, Operations: []engine.Operation{create}}
	if err := Prepare(tx, &closeOp); err != nil || string(closeOp.Input) != `{"id":"T9"}` {
		t.Fatalf("%s %v", closeOp.Input, err)
	}
}

func TestCallFor(t *testing.T) {
	c := design(t)
	op, _ := c.Operation("mk", "ticket.create", json.RawMessage(`{"ref":"r","title":"t"}`))
	op.Output = json.RawMessage(`{"id":"T9"}`)
	call, err := CallFor("tx", &op, engine.Start{OperationID: "mk", Check: true})
	if err != nil || call.Def.Name != "ticket.find" || string(call.Input) != `{"ref":"r"}` || call.Found != "output.id" {
		t.Fatalf("check %+v %v", call, err)
	}
	call, err = CallFor("tx", &op, engine.Start{OperationID: "mk", Compensation: true})
	if err != nil || call.Def.Name != "ticket.close" || string(call.Input) != `{"id":"T9"}` {
		t.Fatalf("compensation %+v %v", call, err)
	}
	op.Output = nil
	if _, err = CallFor("tx", &op, engine.Start{OperationID: "mk", Compensation: true}); err == nil {
		t.Fatal("compensation without the output it needs was built")
	}

	// Keys are stable per call and differ between forward and compensation.
	ref, _ := c.Operation("r", "payment.refund", json.RawMessage(`{"payment_id":"p","amount":1}`))
	a, _ := CallFor("tx", &ref, engine.Start{AttemptID: "r/f1"})
	b, _ := CallFor("tx", &ref, engine.Start{AttemptID: "r/f2"})
	if a.Key == "" || a.Key != b.Key || a.Key == idempotencyKey("tx", "r", true, 0) || a.Key == idempotencyKey("tx2", "r", false, 0) {
		t.Fatalf("keys %q %q", a.Key, b.Key)
	}
}

func TestMask(t *testing.T) {
	c, err := load(t, "operations:\n  a:\n    input: { properties: { card: {}, n: {} } }\n    request: { method: POST, url: https://x.test }\n    output: { tok: \"${response.t}\" }\n    sensitive: [input.card, output.tok]\n")
	if err != nil {
		t.Fatal(err)
	}
	op, _ := c.Operation("a", "a", json.RawMessage(`{"card":"4242","n":1}`))
	op.Output = json.RawMessage(`{"tok":"s"}`)
	in, out := Masked(&op)
	if string(in) != `{"card":"***","n":1}` || string(out) != `{"tok":"***"}` {
		t.Fatalf("%s %s", in, out)
	}
	if !strings.Contains(string(op.Input), "4242") {
		t.Fatal("masking changed the stored input")
	}
}

func TestLoadRejectsWhatWouldFailLater(t *testing.T) {
	for name, tc := range map[string]struct{ yaml, want string }{
		"check lacks an output": {"operations:" + get + "  a:\n    input: { required: [id], properties: { id: {} } }\n    request: { method: POST, url: https://x.test }\n    output: { ticket: \"${response.id}\" }\n    check: { operation: look, input: { id: \"${input.id}\" }, found: output.id, settle: 1m }\n", "ticket"},
		"unknown sensitive in":  {"operations:\n  a:\n    input: { properties: { card: {} } }\n    request: { method: POST, url: https://x.test }\n    sensitive: [input.crad]\n", "crad"},
		"unknown nested":        {"operations:\n  a:\n    input: { properties: { people: { type: array, items: { properties: { email: {} } } } } }\n    request: { method: POST, url: https://x.test }\n    sensitive: [input.people.emial]\n", "emial"},
		"unknown sensitive out": {"operations:\n  a:\n    request: { method: POST, url: https://x.test }\n    sensitive: [output.tok]\n", "tok"},
		"unknown approval":      {"operations:\n  a:\n    request: { method: POST, url: https://x.test }\n    approval_above: { input.amuont: 5 }\n", "amuont"},
	} {
		if _, err := load(t, tc.yaml); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestMaskInsideLists(t *testing.T) {
	c, err := load(t, "operations:\n  a:\n    input: { properties: { people: { type: array, items: { properties: { email: {} } } } } }\n    request: { method: POST, url: https://x.test }\n    sensitive: [input.people.email]\n")
	if err != nil {
		t.Fatal(err)
	}
	op, _ := c.Operation("a", "a", json.RawMessage(`{"people":[{"email":"a@b.test"},{"email":"c@d.test"}]}`))
	if in, _ := Masked(&op); string(in) != `{"people":[{"email":"***"},{"email":"***"}]}` {
		t.Fatalf("%s", in)
	}
}

func TestLinkErrorsDoNotLeakSensitiveInput(t *testing.T) {
	c, err := load(t, `
operations:
  del:
    input: { required: [email], properties: { email: { type: string, maxLength: 3 } } }
    request: { method: POST, url: https://x.test }
  add:
    effect: compensatable
    input: { required: [email], properties: { email: { type: string } } }
    request: { method: POST, url: https://x.test }
    sensitive: [input.email]
    compensate: { operation: del, input: { email: "${input.email}" } }
`)
	if err != nil {
		t.Fatal(err)
	}
	op, _ := c.Operation("a", "add", json.RawMessage(`{"email":"ann@b.test"}`))
	if _, err := CallFor("t", &op, engine.Start{Compensation: true}); err == nil || strings.Contains(err.Error(), "ann") {
		t.Fatalf("%v", err)
	}
}

func TestSensitiveOutputStaysHiddenInTheNextInput(t *testing.T) {
	c, err := load(t, `
operations:
  mk:
    request: { method: POST, url: https://x.test }
    output: { tok: "${response.t}", id: "${response.id}" }
    sensitive: [output.tok]
  use:
    input: { properties: { a: { type: object }, b: {}, n: { type: integer } } }
    request: { method: POST, url: https://x.test }
`)
	if err != nil {
		t.Fatal(err)
	}
	mk, _ := c.Operation("mk", "mk", nil)
	mk.Output = json.RawMessage(`{"tok":"s3cret","id":"T1"}`)
	tx := &engine.Transaction{Committed: true, Operations: []engine.Operation{mk}}
	use, _ := c.Operation("u", "use", json.RawMessage(`{"a":{"x.y":["pre ${operations.mk.output.tok}"]},"b":"${operations.mk.output.id}"}`))
	if err := Prepare(tx, &use); err != nil {
		t.Fatal(err)
	}
	if in, _ := Masked(&use); string(in) != `{"a":{"x.y":"***"},"b":"T1"}` || !strings.Contains(string(use.Input), "s3cret") {
		t.Fatalf("shown %s, stored %s", in, use.Input)
	}
	list, _ := c.Operation("l", "use", json.RawMessage(`[{"b":"${operations.mk.output.tok}"}]`))
	list.DependsOn = []string{"mk"}
	if err := CheckReferences([]engine.Operation{mk, list}); err == nil {
		t.Error("an input that is not an object was accepted")
	}
	if err := Prepare(tx, &list); err == nil {
		t.Error("an input that is not an object was prepared")
	}
	if in, _ := Masked(&list); strings.Contains(string(in), "s3cret") { // must not panic either
		t.Errorf("shown %s", in)
	}
	bad, _ := c.Operation("v", "use", json.RawMessage(`{"n":"${operations.mk.output.tok}"}`))
	if err := Prepare(tx, &bad); err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("%v", err)
	}
}

func TestUniqueIgnoresHowANumberIsWritten(t *testing.T) {
	c, err := load(t, "operations:\n  a:\n    input: { required: [id], properties: { id: { type: integer } } }\n    request: { method: POST, url: https://x.test }\n    unique: \"${input.id}\"\n")
	if err != nil {
		t.Fatal(err)
	}
	value := func(n string) string {
		op, _ := c.Operation("a", "a", json.RawMessage(`{"id":`+n+`}`))
		if err := Prepare(&engine.Transaction{}, &op); err != nil {
			t.Fatal(err)
		}
		return op.UniqueValue
	}
	if value("10") != value("10.0") || value("10") != value("1e1") || value("10") == value("1") || value("9007199254740993") == value("9007199254740992") {
		t.Fatalf("%s %s %s", value("10"), value("10.0"), value("1e1"))
	}
}

// Constants are saved as JSON with the operation and read again for the call.
func TestConstantsSurviveBeingSaved(t *testing.T) {
	c, err := load(t, `operations:
  a:
    effect: irreversible
    input: { properties: { account: { type: integer, default: 9007199254740993 } } }
    request: { method: POST, url: https://x.test, json: { big: 9007199254740993, limit: 1000000, share: 0.5, day: "2024-06-01", to: "${input.account}" } }
    reply: [{ equals: { "${response.code}": 9007199254740993 }, outcome: rejected }]
`)
	if err != nil {
		t.Fatal(err)
	}
	op, err := c.Operation("o", "a", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := Prepare(&engine.Transaction{}, &op); err != nil {
		t.Fatal(err)
	}
	if string(op.Input) != `{"account":9007199254740993}` {
		t.Errorf("default became %s", op.Input)
	}
	call, err := CallFor("tx", &op, engine.Start{})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"big": "9007199254740993", "limit": "1000000", "share": "0.5", "day": "2024-06-01"} {
		if got := fmt.Sprint(call.Def.Request.JSON.(map[string]any)[name]); got != want {
			t.Errorf("%s became %s, want %s", name, got, want)
		}
	}
	if got := fmt.Sprint(call.Def.Reply[0].Equals["${response.code}"]); got != "9007199254740993" {
		t.Errorf("reply value became %s", got)
	}
}

func TestLoadRejectsValuesThatWouldChange(t *testing.T) {
	const a = "operations:\n  a:\n    request: { method: POST, url: https://x.test, "
	for name, tc := range map[string]struct{ yaml, want string }{
		"date":          {a + "json: { v: [2024-06-01] } }\n", "quotes"},
		"date in form":  {a + "form: { v: 2024-06-01 } }\n", "quotes"},
		"huge number":   {a + "json: { v: 123456789012345678901234567890 } }\n", "quotes"},
		"not a number":  {a + "json: { v: .nan } }\n", "quotes"},
		"number as key": {a + "json: { 1: x } }\n", "key 1"},
		"default":       {"operations:\n  a:\n    input: { properties: { d: { default: 2024-06-01 } } }\n    request: { method: POST, url: https://x.test }\n", "quotes"},
		"link input":    {"operations:\n  a:\n    request: { method: POST, url: https://x.test }\n    compensate: { operation: a, input: { d: 2024-06-01 } }\n", "quotes"},
	} {
		if _, err := load(t, tc.yaml); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

func TestApprovalLooksInsideLists(t *testing.T) {
	c, err := load(t, `operations:
  a:
    input: { properties: { items: { type: array, items: { type: object, properties: { amount: {} } } } } }
    request: { method: POST, url: https://x.test }
    approval_above: { input.items.amount: 500 }
`)
	if err != nil {
		t.Fatal(err)
	}
	for input, want := range map[string]bool{
		`{"items":[{"amount":1},{"amount":500}]}`: false,
		`{"items":[{"amount":1},{"amount":501}]}`: true,
		`{"items":[{"amount":1},{}]}`:             true,
		`{"items":[{"amount":"9"}]}`:              true,
		`{"items":[]}`:                            true,
		`{}`:                                      true,
	} {
		op, err := c.Operation("o", "a", json.RawMessage(input))
		if err != nil {
			t.Fatal(err)
		}
		if err := Prepare(&engine.Transaction{}, &op); err != nil {
			t.Fatal(err)
		}
		if op.NeedsApproval != want {
			t.Errorf("%s: approval %v, want %v", input, op.NeedsApproval, want)
		}
	}
}

func TestIDOutputComesFromTheCheck(t *testing.T) {
	c := design(t)
	op, err := c.Operation("t1", "ticket.create", nil)
	if err != nil {
		t.Fatal(err)
	}
	if op.IDOutput != "id" {
		t.Errorf("IDOutput %q", op.IDOutput)
	}
	if op, _ = c.Operation("r1", "payment.refund", nil); op.IDOutput != "" {
		t.Errorf("without a check: %q", op.IDOutput)
	}
}
