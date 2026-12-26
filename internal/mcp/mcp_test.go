package mcp

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/alpkeskin/makegood/internal/catalog"
	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/executor"
	"github.com/alpkeskin/makegood/internal/runner"
	"github.com/alpkeskin/makegood/internal/service"
	"github.com/alpkeskin/makegood/internal/store"
	"github.com/alpkeskin/makegood/internal/testpg"
)

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

func setup(t *testing.T, reply engine.Result, limits ...engine.Limit) func(token string) (*sdk.ClientSession, error) {
	t.Helper()
	c, err := catalog.Load("../api/testdata/catalog.yaml")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(testpg.Database(t))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	run, err := runner.New(st, executor.Func(func(context.Context, catalog.Call) engine.Result { return reply }), time.Now, log)
	if err != nil {
		t.Fatal(err)
	}
	run.Limits = map[string][]engine.Limit{"agent-a": limits}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { run.Run(ctx); close(done) }()
	auth := service.NewAuth(map[string]service.Identity{"a": {Name: "agent-a", Role: service.Agent}, "b": {Name: "agent-b", Role: service.Agent}, "op": {Name: "ops", Role: service.Operator},
		"v": {Name: "eve", Role: service.Viewer},
		"t": {Name: "ticker", Role: service.Agent, Operations: []string{"ticket.*"}}}, nil, log)
	svc := service.New(st, run, c, time.Now)
	svc.Limits = run.Limits
	h := httptest.NewServer(auth.Require(New(svc, "test", log)))
	t.Cleanup(func() { h.Close(); cancel(); <-done; st.Close() })
	return func(token string) (*sdk.ClientSession, error) {
		client := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil)
		s, err := client.Connect(ctx, &sdk.StreamableClientTransport{Endpoint: h.URL, HTTPClient: &http.Client{Transport: bearer(token)}, MaxRetries: -1}, nil)
		if err == nil {
			t.Cleanup(func() { s.Close() })
		}
		return s, err
	}
}

func call(t *testing.T, s *sdk.ClientSession, tool string, args map[string]any) (map[string]any, string, bool) {
	t.Helper()
	r, err := s.CallTool(context.Background(), &sdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	var text strings.Builder
	for _, c := range r.Content {
		text.WriteString(c.(*sdk.TextContent).Text + "\n")
	}
	b, _ := json.Marshal(r.StructuredContent)
	var v map[string]any
	_ = json.Unmarshal(b, &v)
	return v, text.String(), r.IsError
}

var worked = engine.Result{Outcome: engine.Applied, Output: json.RawMessage(`{"id":"T1","secret":"hunter2"}`)}

func TestBeginRunCommit(t *testing.T) {
	connect := setup(t, worked)
	s, err := connect("a")
	if err != nil {
		t.Fatal(err)
	}
	tx, _, _ := call(t, s, "makegood_begin", map[string]any{"key": "case-7"})
	id, _ := tx["id"].(string)
	input := map[string]any{"title": "t", "email": "a@b.test"}
	r, text, isErr := call(t, s, "ticket_create", map[string]any{"transaction_id": id, "input": input})
	if isErr || r["operation"].(map[string]any)["state"] != "SUCCEEDED" || !strings.Contains(text, "T1") {
		t.Fatalf("%v %s", r, text)
	}
	if strings.Contains(text, "hunter2") || strings.Contains(text, "a@b.test") {
		t.Fatalf("sensitive value shown: %s", text)
	}
	if _, text, isErr = call(t, s, "ticket_create", map[string]any{"transaction_id": id, "operation_id": "again", "input": input}); !isErr || !strings.Contains(text, "duplicate_operation") {
		t.Fatal(text)
	}

	// An agent that lost its context finds its way back with the key.
	s2, _ := connect("a")
	if back, _, _ := call(t, s2, "makegood_begin", map[string]any{"key": "case-7"}); back["id"] != id || len(back["operations"].([]any)) != 1 {
		t.Fatalf("%v", back)
	}
	// Another client does not.
	s3, _ := connect("b")
	if _, text, isErr := call(t, s3, "makegood_status", map[string]any{"transaction_id": id}); !isErr || !strings.Contains(text, "transaction_not_found") {
		t.Fatal(text)
	}
	if tx, text, isErr := call(t, s, "makegood_commit", map[string]any{"transaction_id": id}); isErr || tx["state"] != "COMPLETED" {
		t.Fatal(text)
	}
}

func TestUnknownOutcomeAndRollback(t *testing.T) {
	s, err := setup(t, engine.Result{Outcome: engine.Unknown, Error: "timeout"})("a")
	if err != nil {
		t.Fatal(err)
	}
	tx, _, _ := call(t, s, "makegood_begin", nil)
	_, text, _ := call(t, s, "ticket_create", map[string]any{"transaction_id": tx["id"], "input": map[string]any{"title": "t"}})
	if !strings.HasPrefix(text, "It is not known whether this took effect. Do not retry") {
		t.Fatal(text)
	}
	if _, text, isErr := call(t, s, "makegood_rollback", map[string]any{"transaction_id": tx["id"]}); isErr {
		t.Fatal(text)
	}
}

func TestFailureIsAnError(t *testing.T) {
	s, _ := setup(t, engine.Result{Outcome: engine.Rejected, Error: "HTTP 400"})("a")
	tx, _, _ := call(t, s, "makegood_begin", nil)
	if _, text, isErr := call(t, s, "ticket_create", map[string]any{"transaction_id": tx["id"], "input": map[string]any{"title": "t"}}); !isErr || !strings.Contains(text, "HTTP 400") {
		t.Fatal(text)
	}
	if _, text, isErr := call(t, s, "ticket_create", map[string]any{"transaction_id": tx["id"], "inptu": 1}); !isErr || !strings.Contains(text, "inptu") {
		t.Fatal(text)
	}
}

func TestLimitRefusalReadsAsOverHTTP(t *testing.T) {
	s, err := setup(t, worked, engine.Limit{Operations: []string{"ticket.create"}, Runs: 1})("a")
	if err != nil {
		t.Fatal(err)
	}
	tx, _, _ := call(t, s, "makegood_begin", nil)
	ticket := func(title string) (map[string]any, string, bool) {
		return call(t, s, "ticket_create", map[string]any{"transaction_id": tx["id"], "input": map[string]any{"title": title}})
	}
	ticket("one")
	r, text, isErr := ticket("two")
	e, _ := r["error"].(map[string]any)
	if !isErr || e["code"] != "limit_reached" || e["operation_id"] != "op2" ||
		e["message"] != "the daily limit of 1 runs is reached; it starts again at 00:00 UTC" {
		t.Fatal(text)
	}
}

func TestToolList(t *testing.T) {
	connect := setup(t, worked)
	// Only a list on an agent shortens the tools.
	for _, token := range []string{"op", "v", "a"} {
		checkFullToolList(t, connect, token)
	}
}

func checkFullToolList(t *testing.T, connect func(string) (*sdk.ClientSession, error), token string) {
	t.Helper()
	s, err := connect(token)
	if err != nil {
		t.Fatal(err)
	}
	list, err := s.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
		if tool.Name == "ticket_create" {
			b, _ := json.Marshal(tool.InputSchema)
			if !strings.HasPrefix(tool.Description, "Open a support ticket.") || !strings.Contains(string(b), `"title":{"type":"string"}`) {
				t.Errorf("%s %s", tool.Description, b)
			}
		}
	}
	slices.Sort(names)
	// Even an operator token gets no tool for decisions that belong to people.
	want := []string{"makegood_begin", "makegood_commit", "makegood_preview", "makegood_rollback", "makegood_status", "payment_refund", "ticket_create"}
	if !slices.Equal(names, want) {
		t.Fatalf("%s: %v", token, names)
	}
}

func TestToolListIsLimited(t *testing.T) {
	s, err := setup(t, worked)("t")
	if err != nil {
		t.Fatal(err)
	}
	list, err := s.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	want := []string{"makegood_begin", "makegood_commit", "makegood_preview", "makegood_rollback", "makegood_status", "ticket_create"}
	if !slices.Equal(names, want) {
		t.Fatalf("%v", names)
	}
}

func TestTokenIsRequired(t *testing.T) {
	if _, err := setup(t, worked)("wrong"); err == nil {
		t.Fatal("connected without a valid token")
	}
}

// An agent that finds its work already there must not wonder where it came from.
func TestBeginSaysWhenTheTransactionAlreadyExisted(t *testing.T) {
	connect := setup(t, worked)
	s, err := connect("a")
	if err != nil {
		t.Fatal(err)
	}
	again := func(key string, want ...string) {
		t.Helper()
		tx, _, _ := call(t, s, "makegood_begin", map[string]any{"key": key})
		got, _ := tx["guidance"].(string)
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("guidance %q lacks %q", got, w)
			}
		}
	}
	tx, _, _ := call(t, s, "makegood_begin", map[string]any{"key": "k"})
	if tx["guidance"] != nil {
		t.Fatalf("a new transaction needs no explanation: %v", tx["guidance"])
	}
	again("k", "Nothing has been run")
	// Nobody remembers the exact words they used for the notes.
	if back, text, isErr := call(t, s, "makegood_begin", map[string]any{"key": "k", "metadata": map[string]any{"task": "other words"}, "idle_timeout": "30m"}); isErr || back["id"] != tx["id"] {
		t.Fatal(text)
	}
	call(t, s, "ticket_create", map[string]any{"transaction_id": tx["id"], "input": map[string]any{"title": "x"}})
	again("k", "Do not run them again", "commit")
	call(t, s, "makegood_commit", map[string]any{"transaction_id": tx["id"]})
	again("k", "already finished", "Do not run")

	tx, _, _ = call(t, s, "makegood_begin", map[string]any{"key": "gone"})
	call(t, s, "makegood_rollback", map[string]any{"transaction_id": tx["id"]})
	again("gone", "CANCELLED", "new key")
}

func TestPreviewTool(t *testing.T) {
	connect := setup(t, worked, engine.Limit{Operations: []string{"payment.*"}, Sum: map[string]float64{"input.amount": 500}})
	args := func(amount int) map[string]any {
		return map[string]any{"operation": "payment.refund", "input": map[string]any{"payment": "p1", "amount": amount}}
	}
	for _, token := range []string{"a", "op"} {
		s, err := connect(token)
		if err != nil {
			t.Fatal(err)
		}
		v, text, failed := call(t, s, "makegood_preview", args(200))
		if failed || v["ok"] != true || !strings.Contains(text, `"approvals":1`) || strings.Contains(text, "api.test") {
			t.Errorf("%s: %s", token, text)
		}
	}
	s, _ := connect("a")
	if v, text, failed := call(t, s, "makegood_preview", args(900)); failed || v["ok"] != false || !strings.Contains(text, "limit_reached") {
		t.Error(text)
	}
}
