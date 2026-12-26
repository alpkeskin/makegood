// Package mcp offers transactions to agents as MCP tools.
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/alpkeskin/makegood/internal/catalog"
	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/service"
)

const instructions = `makegood runs operations on external systems as one transaction.
1. Call makegood_begin. Use a key that names the task, so you can find the transaction again.
2. Run operations with the other tools, passing the transaction_id.
3. Finish with makegood_commit, or undo everything with makegood_rollback.
If an outcome is unknown, do not repeat the operation and do not look for another way to do it. makegood finds out what happened.
If an operation is refused with unique_conflict, it was already done or is in progress. Do not change the input to get around that. If the error has a transaction_id, look at that transaction with makegood_status and go on from there.
A transaction that is left alone is rolled back.`

// New returns the MCP endpoint. It must sit behind service.Auth.
func New(svc *service.Service, version string, log *slog.Logger) http.Handler {
	var mu sync.Mutex
	servers := map[string]*sdk.Server{} // by client, whose name is unique
	return sdk.NewStreamableHTTPHandler(func(r *http.Request) *sdk.Server {
		who, ok := service.IdentityFrom(r.Context())
		if !ok {
			return nil
		}
		mu.Lock()
		defer mu.Unlock()
		if servers[who.Name] == nil {
			servers[who.Name] = newServer(svc, who, version, log)
		}
		return servers[who.Name]
		// Access is checked by token. The SDK's Host check would only break
		// setups behind a reverse proxy.
	}, &sdk.StreamableHTTPOptions{Stateless: true, JSONResponse: true, DisableLocalhostProtection: true})
}

func object(required []string, properties map[string]any) map[string]any {
	s := map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func text(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

var txID = text("The id returned by makegood_begin.")

type server struct {
	*sdk.Server
	log *slog.Logger
}

func newServer(svc *service.Service, who service.Identity, version string, log *slog.Logger) *sdk.Server {
	s := server{sdk.NewServer(&sdk.Implementation{Name: "makegood", Version: version}, &sdk.ServerOptions{Instructions: instructions}), log}

	add(s, &sdk.Tool{Name: "makegood_begin",
		Description: "Start a transaction. Calling it again with the same key returns the same transaction and what has been done so far.",
		Annotations: &sdk.ToolAnnotations{DestructiveHint: new(bool)},
		InputSchema: object(nil, map[string]any{
			"key":          text("Names this task, such as refund-order-123. Use the same key to find the transaction again."),
			"metadata":     map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Notes for people who look at the transaction later."},
			"idle_timeout": text("Roll back after this long without activity, such as 15m."),
		}),
	}, func(_ context.Context, a struct {
		Key         string            `json:"key"`
		Metadata    map[string]string `json:"metadata"`
		IdleTimeout string            `json:"idle_timeout"`
	}) (any, error) {
		tx, created, err := svc.Begin(who, service.BeginRequest{Key: a.Key, Metadata: a.Metadata, IdleTimeout: a.IdleTimeout})
		if err == nil && !created {
			tx.Guidance = tx.Resumed()
		}
		return tx, err
	})

	type byID struct {
		TransactionID string `json:"transaction_id"`
	}
	onlyID := object([]string{"transaction_id"}, map[string]any{"transaction_id": txID})
	add(s, &sdk.Tool{Name: "makegood_status", Description: "Show a transaction: every operation, its state and its output.",
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true}, InputSchema: onlyID,
	}, func(_ context.Context, a byID) (any, error) { return svc.Get(who, a.TransactionID) })

	add(s, &sdk.Tool{Name: "makegood_commit",
		Description: "Finish a transaction. Refused while an operation is unfinished, or has failed without being named in accept_failed. The work is done only when this returns COMPLETED.",
		Annotations: &sdk.ToolAnnotations{IdempotentHint: true, DestructiveHint: new(bool)},
		InputSchema: object([]string{"transaction_id"}, map[string]any{"transaction_id": txID,
			"accept_failed": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "IDs of failed operations that the task can do without."}}),
	}, func(_ context.Context, a struct {
		TransactionID string   `json:"transaction_id"`
		AcceptFailed  []string `json:"accept_failed"`
	}) (any, error) {
		return svc.Commit(who, a.TransactionID, a.AcceptFailed)
	})

	add(s, &sdk.Tool{Name: "makegood_rollback",
		Description: "Stop a transaction and compensate what it has done. This continues in the background; makegood_status shows the result.",
		Annotations: &sdk.ToolAnnotations{IdempotentHint: true}, InputSchema: onlyID,
	}, func(_ context.Context, a byID) (any, error) { return svc.Cancel(who, a.TransactionID) })

	var names []string
	for _, name := range svc.Catalog().Names() {
		if !svc.Catalog().Hidden(name) && (who.Role != service.Agent || who.Runs(name)) {
			addOperation(s, svc, who, name)
			names = append(names, name)
		}
	}
	if len(names) > 0 {
		addPreview(s, svc, who, names)
	}
	return s.Server
}

func addPreview(s server, svc *service.Service, who service.Identity, names []string) {
	add(s, &sdk.Tool{Name: "makegood_preview",
		Description: "Ask what an operation would do now, without doing it: whether it would be refused and why, how many people would have to approve it, and whether it can be undone. It needs no transaction. The answer can change before you run the operation.",
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: true},
		InputSchema: object([]string{"operation", "input"}, map[string]any{
			"operation": map[string]any{"type": "string", "enum": names},
			"input":     map[string]any{"type": "object", "description": "The same input that the tool of this operation takes."}}),
	}, func(_ context.Context, a struct {
		Operation string          `json:"operation"`
		Input     json.RawMessage `json:"input"`
	}) (any, error) {
		p, err := svc.Preview(who, service.PreviewRequest{BeginRequest: service.BeginRequest{
			Operations: []service.OperationRequest{{Operation: a.Operation, Input: a.Input}}}})
		if err != nil {
			return nil, err
		}
		for i := range p.Operations {
			p.Operations[i].Request = nil // an agent has no use for it, whatever its token
		}
		return p, nil
	})
}

func addOperation(s server, svc *service.Service, who service.Identity, name string) {
	def, _ := svc.Catalog().Get(name)
	description := def.Description
	if description == "" {
		description = "Run " + name + "."
	}
	switch def.Effect {
	case engine.None:
	case engine.Reversible, engine.Compensatable:
		description += " Can be compensated if the transaction is rolled back."
	default:
		if def.Compensate == nil {
			description += " Cannot be undone, so run it last."
		}
	}
	schema := object([]string{"transaction_id", "input"}, map[string]any{
		"transaction_id": txID,
		"input":          def.Input,
		"operation_id":   text("Optional name for this step. Sending the same one again returns the recorded result."),
		"allow_repeat":   map[string]any{"type": "boolean", "description": "Set only if running the same operation with the same input twice is really intended."},
	})
	if defs, ok := def.Input["$defs"]; ok {
		schema["$defs"] = defs // references start at the root of the tool's schema
	}
	add(s, &sdk.Tool{Name: catalog.ToolName(name), Description: description, InputSchema: schema,
		Annotations: &sdk.ToolAnnotations{Title: name, ReadOnlyHint: def.Effect == engine.None},
	}, func(ctx context.Context, a struct {
		TransactionID string          `json:"transaction_id"`
		Input         json.RawMessage `json:"input"`
		OperationID   string          `json:"operation_id"`
		AllowRepeat   bool            `json:"allow_repeat"`
	}) (any, error) {
		return svc.Run(ctx, who, a.TransactionID, service.OperationRequest{ID: a.OperationID, Operation: name, Input: a.Input, AllowRepeat: a.AllowRepeat})
	})
}

// add registers a tool. Refusals are results the agent can read, not protocol
// errors.
func add[A any](s server, tool *sdk.Tool, f func(context.Context, A) (any, error)) {
	s.AddTool(tool, func(ctx context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		var args A
		if raw := req.Params.Arguments; len(raw) > 0 {
			d := json.NewDecoder(bytes.NewReader(raw))
			d.DisallowUnknownFields()
			if err := d.Decode(&args); err != nil {
				return result(map[string]any{"error": &service.Error{Code: "invalid_request", Message: "the arguments are not valid: " + err.Error()}}, true, ""), nil
			}
		}
		v, err := f(ctx, args)
		if err != nil {
			var e *service.Error
			if !errors.As(err, &e) {
				s.log.Error("tool failed", "tool", tool.Name, "error", err)
				e = &service.Error{Code: "internal", Message: "something went wrong inside makegood"}
			}
			return result(map[string]any{"error": e}, true, ""), nil
		}
		if r, ok := v.(*service.RunResult); ok {
			return result(r, r.Operation.State == engine.OpFailed, r.Operation.Guidance), nil
		}
		return result(v, false, ""), nil
	})
}

func result(v any, isError bool, guidance string) *sdk.CallToolResult {
	b, _ := json.Marshal(v)
	r := &sdk.CallToolResult{IsError: isError, StructuredContent: json.RawMessage(b)}
	if guidance != "" {
		r.Content = append(r.Content, &sdk.TextContent{Text: guidance})
	}
	r.Content = append(r.Content, &sdk.TextContent{Text: string(b)})
	return r
}
