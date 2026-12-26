// Package catalog loads the operations a developer allows agents to run.
package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"maps"
	"math"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"go.yaml.in/yaml/v3"

	"github.com/alpkeskin/makegood/internal/engine"
)

// Duration is written as "30s" or "24h".
type Duration time.Duration

func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	*d = Duration(v)
	return err
}

func (d Duration) MarshalText() ([]byte, error) { return []byte(time.Duration(d).String()), nil }

type Request struct {
	Method  string            `yaml:"method" json:"method"`
	URL     string            `yaml:"url" json:"url"`
	Bearer  string            `yaml:"bearer" json:"bearer,omitempty"`
	Headers map[string]string `yaml:"headers" json:"headers,omitempty"`
	JSON    any               `yaml:"json" json:"json,omitempty"`
	Form    map[string]any    `yaml:"form" json:"form,omitempty"`
}

// Server is an MCP server whose tools can be operations. It is reached at a URL
// or started as a program.
type Server struct {
	URL     string            `yaml:"url" json:"url,omitempty"`
	Bearer  string            `yaml:"bearer" json:"bearer,omitempty"`
	Headers map[string]string `yaml:"headers" json:"headers,omitempty"`
	Command []string          `yaml:"command" json:"command,omitempty"`
	Env     map[string]string `yaml:"env" json:"env,omitempty"`
}

// Tool is a tool on an MCP server, called in place of a request.
type Tool struct {
	ServerName string         `yaml:"server" json:"server_name"`
	Server     *Server        `yaml:"-" json:"server"` // a copy, so accepted work keeps it
	Name       string         `yaml:"name" json:"name"`
	Arguments  map[string]any `yaml:"arguments" json:"arguments,omitempty"` // the whole input if left out
	OnError    engine.Outcome `yaml:"on_error" json:"on_error,omitempty"`
}

type Link struct {
	Operation string         `yaml:"operation" json:"operation"`
	Input     map[string]any `yaml:"input" json:"input,omitempty"`
	Found     string         `yaml:"found" json:"found,omitempty"`
	Settle    Duration       `yaml:"settle" json:"settle,omitempty"`
	List      *List          `yaml:"list" json:"list,omitempty"`
}

// ReplyRule turns a reply that would count as succeeded into Outcome when every
// field in Present is there, every field in Absent is not, and every field in
// Equals has its value.
type ReplyRule struct {
	Present []string       `yaml:"present" json:"present,omitempty"`
	Absent  []string       `yaml:"absent" json:"absent,omitempty"`
	Equals  map[string]any `yaml:"equals" json:"equals,omitempty"`
	Outcome engine.Outcome `yaml:"outcome" json:"outcome"`
}

type Idempotency struct {
	Header string   `yaml:"header" json:"header"`
	TTL    Duration `yaml:"ttl" json:"ttl"`
}

type Retry struct {
	MaxAttempts int      `yaml:"max_attempts" json:"max_attempts"`
	Initial     Duration `yaml:"initial" json:"initial"`
	Max         Duration `yaml:"max" json:"max"`
}

// Definition is one operation in the catalog.
type Definition struct {
	Name          string                 `yaml:"-" json:"name"`
	Description   string                 `yaml:"description" json:"description,omitempty"`
	Effect        engine.Effect          `yaml:"effect" json:"effect"`
	Expose        bool                   `yaml:"expose" json:"expose,omitempty"`
	Input         map[string]any         `yaml:"input" json:"input"`
	Request       Request                `yaml:"request" json:"request"`
	Tool          *Tool                  `yaml:"tool" json:"tool,omitempty"`
	Output        map[string]string      `yaml:"output" json:"output,omitempty"`
	Status        map[int]engine.Outcome `yaml:"status" json:"status,omitempty"`
	Reply         []ReplyRule            `yaml:"reply" json:"reply,omitempty"`
	SafeToRepeat  bool                   `yaml:"safe_to_repeat" json:"safe_to_repeat,omitempty"`
	Idempotency   *Idempotency           `yaml:"idempotency" json:"idempotency,omitempty"`
	Check         *Link                  `yaml:"check" json:"check,omitempty"`
	Compensate    *Link                  `yaml:"compensate" json:"compensate,omitempty"`
	Inventory     *Inventory             `yaml:"inventory" json:"inventory,omitempty"`
	Unique        string                 `yaml:"unique" json:"unique,omitempty"`
	ApprovalAbove map[string]float64     `yaml:"approval_above" json:"approval_above,omitempty"`
	SecondAbove   map[string]float64     `yaml:"second_approval_above" json:"second_approval_above,omitempty"`
	Retry         Retry                  `yaml:"retry" json:"retry"`
	Timeout       Duration               `yaml:"timeout" json:"timeout"`
	Sensitive     []string               `yaml:"sensitive" json:"sensitive,omitempty"`
}

type Catalog struct {
	ops map[string]*Definition
}

func (c *Catalog) Get(name string) (*Definition, bool) {
	d, ok := c.ops[name]
	return d, ok
}

func (c *Catalog) Names() []string { return slices.Sorted(maps.Keys(c.ops)) }

// Hidden reports whether an operation exists only to check, compensate or list
// for others.
func (c *Catalog) Hidden(name string) bool {
	if c.ops[name].Expose {
		return false
	}
	for _, d := range c.ops {
		if d.Check != nil && d.Check.Operation == name || d.Compensate != nil && d.Compensate.Operation == name ||
			d.Inventory != nil && d.Inventory.Operation == name {
			return true
		}
	}
	return false
}

// DeclaresInput reports whether an operation's input can have numbers to add
// up at a field, such as input.amount. It is stricter than declares: a limit on
// anything else would refuse every run.
func (c *Catalog) DeclaresInput(operation, field string) bool {
	d, ok := c.ops[operation]
	path := strings.Split(field, ".")[1:]
	return ok && !slices.Contains(path, "") && declares(d.Input, path) && numberAt(d.Input, path)
}

// numberAt follows a path that declares accepted. What the schema leaves open
// gets the benefit of the doubt.
func numberAt(schema map[string]any, path []string) bool {
	for schema["items"] != nil {
		items, ok := schema["items"].(map[string]any)
		if !ok {
			return true
		}
		schema = items
	}
	if len(path) == 0 {
		return mayBe(schema, "number", "integer", "array")
	}
	if !mayBe(schema, "object", "array") {
		return false
	}
	props, _ := schema["properties"].(map[string]any)
	field, ok := props[path[0]].(map[string]any)
	return !ok || numberAt(field, path[1:])
}

// mayBe reports whether a schema allows one of the types, or names none.
func mayBe(schema map[string]any, types ...string) bool {
	switch t := schema["type"].(type) {
	case string:
		return slices.Contains(types, t)
	case []any:
		return slices.ContainsFunc(t, func(x any) bool { s, _ := x.(string); return slices.Contains(types, s) })
	}
	return true
}

// EnvVars lists the environment variables that hold credentials.
func (c *Catalog) EnvVars() []string { return envVars(maps.Values(c.ops)) }

func envVars(defs iter.Seq[*Definition]) []string {
	set := map[string]bool{}
	for d := range defs {
		values := append(slices.Collect(maps.Values(d.Request.Headers)), d.Request.Bearer)
		if d.Tool != nil {
			values = slices.AppendSeq(values, maps.Values(d.Tool.Server.Headers))
			values = append(slices.AppendSeq(values, maps.Values(d.Tool.Server.Env)), d.Tool.Server.Bearer)
		}
		for _, v := range values {
			if name, ok := strings.CutPrefix(v, "env:"); ok {
				set[name] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(set))
}

// Load reads a catalog from one or more files, which can refer to each other.
func Load(paths ...string) (*Catalog, error) {
	c := &Catalog{ops: map[string]*Definition{}}
	servers := map[string]*Server{}
	where := map[string]string{} // file and line of each operation
	var order []string
	var errs []error
	fail := func(name string, err error) {
		errs = append(errs, fmt.Errorf("%s: %s: %w", where[name], name, err))
	}
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var file struct {
			Servers    map[string]*Server     `yaml:"servers"`
			Operations map[string]*Definition `yaml:"operations"`
		}
		dec := yaml.NewDecoder(bytes.NewReader(raw))
		dec.KnownFields(true)
		if err := dec.Decode(&file); err != nil && !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if len(file.Operations) == 0 {
			return nil, fmt.Errorf("%s: no operations are defined", path)
		}
		for _, name := range slices.Sorted(maps.Keys(file.Servers)) {
			if servers[name] != nil {
				errs = append(errs, fmt.Errorf("%s: server %s is already defined in another file", path, name))
			} else if err := file.Servers[name].validate(); err != nil {
				errs = append(errs, fmt.Errorf("%s: server %s: %w", path, name, err))
			}
			servers[name] = file.Servers[name]
		}
		var lines struct {
			Operations yaml.Node `yaml:"operations"`
		}
		_ = yaml.Unmarshal(raw, &lines)
		for i, nodes := 0, lines.Operations.Content; i+1 < len(nodes); i += 2 {
			name, at := nodes[i].Value, fmt.Sprintf("%s:%d", path, nodes[i].Line)
			if earlier, taken := where[name]; taken {
				errs = append(errs, fmt.Errorf("%s: %s is already defined at %s", at, name, earlier))
				continue
			}
			where[name], c.ops[name] = at, file.Operations[name]
			order = append(order, name)
		}
	}
	for _, name := range order {
		d := c.ops[name]
		if d == nil {
			fail(name, errors.New("the definition is empty"))
			continue
		}
		d.Name = name
		d.setDefaults()
		if d.Tool != nil {
			if d.Tool.Server = servers[d.Tool.ServerName]; d.Tool.Server == nil {
				fail(name, fmt.Errorf("tool: there is no server %q", d.Tool.ServerName))
				continue
			}
		}
		if err := d.validate(); err != nil {
			fail(name, err)
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	tools := map[string]string{}
	for _, name := range order {
		err := c.validateLinks(c.ops[name])
		if other, taken := tools[ToolName(name)]; taken {
			err = errors.Join(err, fmt.Errorf("the name is too close to %s; '.' and '_' are the same in MCP tool names", other))
		}
		tools[ToolName(name)] = name
		if err != nil {
			fail(name, err)
		}
	}
	return c, errors.Join(errs...)
}

// ToolName is the operation's name as an MCP tool, where dots are not allowed.
func ToolName(name string) string { return strings.ReplaceAll(name, ".", "_") }

func (d *Definition) setDefaults() {
	if d.Effect == "" {
		d.Effect = engine.Unspecified
	}
	if d.Input == nil {
		d.Input = map[string]any{}
	}
	if d.Input["type"] == nil {
		d.Input["type"] = "object"
	}
	if d.Timeout == 0 {
		d.Timeout = Duration(30 * time.Second)
	}
	if d.Retry.MaxAttempts == 0 {
		d.Retry.MaxAttempts = 3
	}
	if d.Retry.Initial == 0 {
		d.Retry.Initial = Duration(time.Second)
	}
	if d.Retry.Max == 0 {
		d.Retry.Max = max(Duration(time.Minute), d.Retry.Initial)
	}
}

var (
	validName    = regexp.MustCompile(`^[A-Za-z0-9_-]+(\.[A-Za-z0-9_-]+)*$`)
	validEnv     = regexp.MustCompile(`^env:[A-Za-z_][A-Za-z0-9_]*$`)
	secretHeader = regexp.MustCompile(`(?i)auth|token|secret|key|cookie|password|signature`)
)

func (d *Definition) validate() error {
	if !validName.MatchString(d.Name) || len(d.Name) > 60 {
		return errors.New("a name is up to 60 letters, digits, '_' or '-', with dots between parts")
	}
	if strings.HasPrefix(d.Name, "makegood") {
		return errors.New("names starting with makegood are reserved")
	}
	switch d.Effect {
	case engine.Reversible, engine.Compensatable:
		if d.Compensate == nil {
			return fmt.Errorf("effect %s needs compensate", d.Effect)
		}
	case engine.None, engine.Irreversible:
		if d.Compensate != nil {
			return fmt.Errorf("effect %s cannot have compensate", d.Effect)
		}
	case engine.Unspecified:
	default:
		return fmt.Errorf("effect %q is not one of none, reversible, compensatable, irreversible", d.Effect)
	}
	if d.Timeout < 0 || d.Retry.MaxAttempts < 0 || d.Retry.Initial < 0 || d.Retry.Max < d.Retry.Initial {
		return errors.New("timeout and retry values must be positive, and retry.max at least retry.initial")
	}
	if d.Idempotency != nil && (d.Idempotency.Header == "" || d.Idempotency.TTL <= 0) {
		return errors.New("idempotency needs a header and a ttl, the time the service remembers a key")
	}
	for code, o := range d.Status {
		switch o {
		case engine.Applied, engine.NotApplied, engine.Rejected, engine.Unknown:
		default:
			return fmt.Errorf("status %d: %q is not one of applied, not_applied, rejected, unknown", code, o)
		}
	}
	for i, rule := range d.Reply {
		if err := rule.validate(); err != nil {
			return fmt.Errorf("reply %d: %w", i+1, err)
		}
	}
	constants := []any{d.Input, d.Request.JSON, d.Request.Form}
	if d.Tool != nil {
		constants = append(constants, d.Tool.Arguments)
	}
	for _, l := range []*Link{d.Check, d.Compensate} {
		if l != nil {
			constants = append(constants, l.Input)
		}
	}
	if err := checkConstants(constants); err != nil {
		return err
	}
	if _, err := d.schema(); err != nil {
		return fmt.Errorf("input: %w", err)
	}
	uses := []any{d.Request.URL, d.Request.JSON, d.Request.Form, d.Unique}
	hasRequest := !reflect.DeepEqual(d.Request, Request{})
	switch {
	case d.Tool != nil && hasRequest:
		return errors.New("use request or tool, not both")
	case d.Tool != nil:
		if err := d.validateTool(); err != nil {
			return err
		}
		uses = append(uses, d.Tool.Arguments)
	case !hasRequest:
		return errors.New("request or tool is needed")
	default:
		if err := d.Request.validate(); err != nil {
			return fmt.Errorf("request: %w", err)
		}
	}
	for _, v := range d.Request.Headers {
		uses = append(uses, v)
	}
	if err := d.checkLookups(uses, "input"); err != nil {
		return err
	}
	for k, v := range d.Output {
		paths, err := Lookups(v)
		if err != nil {
			return fmt.Errorf("output.%s: %w", k, err)
		}
		for _, p := range paths {
			if p != "response" && !strings.HasPrefix(p, "response.") {
				return fmt.Errorf("output.%s can only use response, not %s", k, p)
			}
		}
	}
	for field, limits := range map[string]map[string]float64{"approval_above": d.ApprovalAbove, "second_approval_above": d.SecondAbove} {
		for p := range limits {
			if !strings.HasPrefix(p, "input.") {
				return fmt.Errorf("%s: %s must start with input.", field, p)
			}
			if !declares(d.Input, strings.Split(p, ".")[1:]) {
				return fmt.Errorf("%s: %s is not declared in input", field, p)
			}
		}
	}
	for _, p := range d.Sensitive {
		if !strings.HasPrefix(p, "input.") && !strings.HasPrefix(p, "output.") {
			return fmt.Errorf("sensitive: %s must start with input. or output.", p)
		}
		parts := strings.Split(p, ".")
		_, isOutput := d.Output[parts[1]]
		if parts[0] == "output" && !isOutput || parts[0] == "input" && !declares(d.Input, parts[1:]) {
			return fmt.Errorf("sensitive: %s is not declared", p)
		}
	}
	return nil
}

// checkConstants refuses what YAML reads as something JSON cannot repeat
// exactly. It would reach the service changed, without anyone noticing.
func checkConstants(v any) error {
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			if err := checkConstants(x); err != nil {
				return fmt.Errorf("%s: %w", k, err)
			}
		}
	case []any:
		for _, x := range v {
			if err := checkConstants(x); err != nil {
				return err
			}
		}
	case map[any]any:
		for k := range v {
			if _, ok := k.(string); !ok {
				return fmt.Errorf("key %v must be text; write it in quotes", k)
			}
		}
	case time.Time:
		return errors.New("YAML reads this as a date; write it in quotes")
	case float64:
		if !(math.Abs(v) < 1<<63) {
			return errors.New("this number cannot be kept exactly; write it in quotes")
		}
	}
	return nil
}

// declares reports whether a schema has a field. Parts it cannot look into, such
// as references, get the benefit of the doubt below the first level.
func declares(schema map[string]any, path []string) bool {
	for depth, name := range path {
		for schema["items"] != nil {
			items, ok := schema["items"].(map[string]any)
			if !ok {
				return true
			}
			schema = items
		}
		props, ok := schema["properties"].(map[string]any)
		if !ok {
			return depth > 0
		}
		field, ok := props[name]
		if !ok {
			return false
		}
		if schema, ok = field.(map[string]any); !ok {
			return true
		}
	}
	return true
}

func (r *Request) validate() error {
	if !slices.Contains([]string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"}, r.Method) {
		return fmt.Errorf("method %q is not supported", r.Method)
	}
	seg, err := segments(r.URL)
	if err != nil {
		return err
	}
	// The address must be complete before the first value is filled in.
	scheme, rest, _ := strings.Cut(seg[0], "://")
	if scheme != "http" && scheme != "https" {
		return errors.New("url must start with http:// or https://")
	}
	if host, _, ended := strings.Cut(strings.Replace(rest, "?", "/", 1), "/"); host == "" || len(seg) > 1 && !ended {
		return errors.New("url must name its host; templates are not allowed there")
	}
	if u, err := url.Parse(seg[0]); err != nil {
		return errors.New("url is not valid")
	} else if u.User != nil {
		return errors.New("url must not contain credentials; use bearer or headers with env:")
	}
	if strings.Contains(r.URL, "#") {
		return errors.New("url must not contain a fragment")
	}
	if r.Bearer != "" && !validEnv.MatchString(r.Bearer) {
		return errors.New("bearer must be env: and the name of an environment variable")
	}
	if err := checkSecrets("header", r.Headers); err != nil {
		return err
	}
	if r.JSON != nil && r.Form != nil {
		return errors.New("use json or form, not both")
	}
	return nil
}

// checkSecrets refuses credentials written into the catalog.
func checkSecrets(what string, values map[string]string) error {
	for k, v := range values {
		if (strings.HasPrefix(v, "env:") || secretHeader.MatchString(k)) && !validEnv.MatchString(v) {
			return fmt.Errorf("%s %s must be env: and the name of an environment variable", what, k)
		}
	}
	return nil
}

func (d *Definition) validateTool() error {
	switch {
	case d.Tool.Name == "":
		return errors.New("tool: name is needed, the tool's name on the server")
	case d.Idempotency != nil:
		return errors.New("idempotency needs a request; MCP has no keys for tool calls")
	case len(d.Status) > 0:
		return errors.New("status needs a request; use tool.on_error")
	}
	switch d.Tool.OnError {
	case "", engine.NotApplied, engine.Rejected, engine.Unknown:
		return nil
	}
	return fmt.Errorf("tool: on_error %q is not one of not_applied, rejected, unknown", d.Tool.OnError)
}

func (s *Server) validate() error {
	if s == nil || (s.URL == "") == (len(s.Command) == 0) {
		return errors.New("either url or command is needed")
	}
	if len(s.Command) > 0 {
		if s.Command[0] == "" {
			return errors.New("command must start with a program")
		}
		if s.Bearer != "" || len(s.Headers) > 0 {
			return errors.New("bearer and headers do not work with command; use env")
		}
		return checkSecrets("env", s.Env)
	}
	if len(s.Env) > 0 {
		return errors.New("env only works with command")
	}
	for _, v := range append(slices.Collect(maps.Values(s.Headers)), s.URL) {
		if strings.Contains(v, "${") {
			return errors.New("templates are not allowed in a server")
		}
	}
	r := Request{Method: "POST", URL: s.URL, Bearer: s.Bearer, Headers: s.Headers}
	return r.validate()
}

// checkLookups makes sure templates only use values that will be there.
func (d *Definition) checkLookups(template any, scopes ...string) error {
	paths, err := Lookups(template)
	if err != nil {
		return err
	}
	required, _ := d.Input["required"].([]any)
	props, _ := d.Input["properties"].(map[string]any)
	for _, p := range paths {
		parts := strings.Split(p, ".")
		if !slices.Contains(scopes, parts[0]) || len(parts) < 2 {
			return fmt.Errorf("template ${%s} must use %s", p, strings.Join(scopes, " or "))
		}
		if parts[0] == "sent" {
			if p != sentAfter && p != sentBefore {
				return fmt.Errorf("template ${%s} must be ${%s} or ${%s}", p, sentAfter, sentBefore)
			}
			continue
		}
		if parts[0] == "output" {
			if _, ok := d.Output[parts[1]]; !ok {
				return fmt.Errorf("template ${%s} uses an output that is not declared", p)
			}
			continue
		}
		prop, _ := props[parts[1]].(map[string]any)
		if _, hasDefault := prop["default"]; !hasDefault && !slices.Contains(required, any(parts[1])) {
			return fmt.Errorf("template ${%s} uses an input that is neither required nor has a default", p)
		}
	}
	return nil
}

func (c *Catalog) validateLinks(d *Definition) error {
	link := func(what string, l *Link, scopes ...string) (*Definition, error) {
		target, ok := c.ops[l.Operation]
		if !ok {
			return nil, fmt.Errorf("%s: there is no operation %q", what, l.Operation)
		}
		if err := d.checkLookups(l.Input, scopes...); err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		required, _ := target.Input["required"].([]any)
		for _, r := range required {
			if _, ok := l.Input[fmt.Sprint(r)]; !ok {
				return nil, fmt.Errorf("%s: %s requires input %v", what, l.Operation, r)
			}
		}
		return target, nil
	}
	if d.Compensate != nil {
		if d.Compensate.Found != "" || d.Compensate.Settle != 0 || d.Compensate.List != nil {
			return errors.New("compensate: found, settle and list belong to check")
		}
		if _, err := link("compensate", d.Compensate, "input", "output"); err != nil {
			return err
		}
	}
	if d.Check != nil {
		scopes := []string{"input"}
		if d.Check.List != nil {
			scopes = append(scopes, "sent")
		}
		target, err := link("check", d.Check, scopes...)
		if err != nil {
			return err
		}
		if target.Effect != engine.None {
			return fmt.Errorf("check: %s must have effect none", target.Name)
		}
		if d.Check.Settle <= 0 {
			return errors.New("check: settle is needed, the longest time a lost request can still take effect")
		}
		if d.Check.List != nil {
			if err := d.validateList(target); err != nil {
				return fmt.Errorf("check: list: %w", err)
			}
			return c.validateInventory(d)
		}
		field, ok := strings.CutPrefix(d.Check.Found, "output.")
		if _, declared := target.Output[field]; !ok || !declared {
			return fmt.Errorf("check: found is %q, but must name an output of %s, such as output.id", d.Check.Found, target.Name)
		}
		for name := range d.Output {
			if _, ok := target.Output[name]; !ok {
				return fmt.Errorf("check: %s must also declare the output %s, which is needed when the check finds the effect", target.Name, name)
			}
		}
	}
	return c.validateInventory(d)
}

func (d *Definition) schema() (*jsonschema.Resolved, error) {
	raw, err := json.Marshal(d.Input)
	if err != nil {
		return nil, err
	}
	var s jsonschema.Schema
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	return s.Resolve(&jsonschema.ResolveOptions{ValidateDefaults: true})
}

// errMismatch stands in for details that could show a sensitive value.
var errMismatch = errors.New("input does not match the schema; details are withheld because sensitive fields are involved")

// completeInput applies defaults and validates. secret withholds details.
// shortcut: defaults inside nested objects are not applied, extend when a catalog needs them.
func (d *Definition) completeInput(raw json.RawMessage, secret bool) (json.RawMessage, error) {
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	v, err := decode(raw)
	if err != nil {
		return nil, fmt.Errorf("input is not valid JSON: %w", err)
	}
	exact, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("input must be a JSON object")
	}
	schema, err := d.schema()
	if err != nil {
		return nil, err
	}
	var plain map[string]any
	if err := json.Unmarshal(raw, &plain); err != nil {
		return nil, errors.New("input has a number that is out of range")
	}
	err = schema.ApplyDefaults(&plain)
	if err == nil {
		err = schema.Validate(plain)
	}
	if err != nil {
		if secret || len(d.Sensitive) > 0 {
			return nil, errMismatch
		}
		return nil, fmt.Errorf("input does not match the schema: %w", err)
	}
	props, _ := d.Input["properties"].(map[string]any)
	for k, v := range plain {
		if p, _ := props[k].(map[string]any); p["default"] != nil {
			v = p["default"] // plain has rounded large numbers
		}
		if _, given := exact[k]; !given {
			exact[k] = v
		}
	}
	return json.Marshal(exact)
}

// validate allows only outcomes that make makegood more careful: a rule that
// turned a failure into a success could cause a duplicate.
func (r ReplyRule) validate() error {
	switch r.Outcome {
	case engine.Rejected, engine.NotApplied, engine.Unknown:
	default:
		return fmt.Errorf("outcome %q is not one of rejected, not_applied, unknown", r.Outcome)
	}
	if len(r.Present)+len(r.Absent)+len(r.Equals) == 0 {
		return errors.New("needs at least one field in present, absent or equals, such as ${response.error}")
	}
	if err := checkConstants(r.Equals); err != nil {
		return fmt.Errorf("equals: %w", err)
	}
	for name, fields := range map[string][]string{"present": r.Present, "absent": r.Absent, "equals": slices.Sorted(maps.Keys(r.Equals))} {
		for _, f := range fields {
			seg, err := segments(f)
			if err != nil {
				return err
			}
			if len(seg) != 3 || seg[0] != "" || seg[2] != "" {
				return fmt.Errorf("%s: %q must be one field, such as ${response.error}", name, f)
			}
			if seg[1] != "response" && !strings.HasPrefix(seg[1], "response.") {
				return fmt.Errorf("%s can only use response, not %s", name, seg[1])
			}
		}
	}
	return nil
}

// Fields lists the paths a rule looks at, without ${}.
func (r ReplyRule) Fields() []string {
	var out []string
	for _, f := range slices.Concat(r.Present, r.Absent, slices.Sorted(maps.Keys(r.Equals))) {
		out = append(out, strings.TrimSuffix(strings.TrimPrefix(f, "${"), "}"))
	}
	return out
}
