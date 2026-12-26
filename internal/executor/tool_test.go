package executor

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/alpkeskin/makegood/internal/catalog"
	"github.com/alpkeskin/makegood/internal/engine"
)

// The test binary is also an MCP server that is started as a program.
func TestMain(m *testing.M) {
	if os.Getenv("MG_MCP_SERVER") != "" {
		_ = toolServer(new(atomic.Int32)).Run(context.Background(), &sdk.StdioTransport{})
		return
	}
	os.Exit(m.Run())
}

func toolServer(effects *atomic.Int32) *sdk.Server {
	s := sdk.NewServer(&sdk.Implementation{Name: "test"}, nil)
	schema := map[string]any{"type": "object"}
	add := func(name string, f func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error)) {
		s.AddTool(&sdk.Tool{Name: name, InputSchema: schema}, f)
	}
	text := func(v string) *sdk.CallToolResult {
		return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: v}}}
	}
	add("echo", func(_ context.Context, r *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		effects.Add(1)
		return &sdk.CallToolResult{StructuredContent: map[string]any{"id": r.Params.Arguments}}, nil
	})
	add("json", func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return text(`{"id":12345678901234567890}`), nil
	})
	add("notes", func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return text(`{"items":[{"id":"n1","ref":"r1"}],"more":false}`), nil
	})
	add("words", func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return text("No results"), nil
	})
	add("env", func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		return text(strings.Join(os.Environ(), "\n")), nil
	})
	add("fail", func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		effects.Add(1)
		r := text("half done, card 4242")
		r.IsError = true
		return r, nil
	})
	add("hang", func(ctx context.Context, _ *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		effects.Add(1)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	return s
}

func toolDef(t *testing.T, name string, wrap func(http.Handler) http.Handler) (*catalog.Definition, *atomic.Int32) {
	effects := new(atomic.Int32)
	server := toolServer(effects)
	var h http.Handler = sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, nil)
	if wrap != nil {
		h = wrap(h)
	}
	url := serve(t, h.ServeHTTP)
	return &catalog.Definition{Name: "x", Timeout: catalog.Duration(2 * time.Second),
		Tool: &catalog.Tool{Name: name, Server: &catalog.Server{URL: url}}, Output: map[string]string{"id": "${response.id}"}}, effects
}

func TestToolResult(t *testing.T) {
	d, effects := toolDef(t, "echo", nil)
	if r := do(d, `{"n":12345678901234567890}`); r.Outcome != engine.Applied || string(r.Output) != `{"id":{"n":12345678901234567890}}` {
		t.Errorf("the whole input is the arguments: %+v %s", r, r.Output)
	}
	d.Tool.Arguments = map[string]any{"a": "${input.n}", "b": "x"}
	if r := do(d, `{"n":1}`); string(r.Output) != `{"id":{"a":1,"b":"x"}}` {
		t.Errorf("%+v %s", r, r.Output)
	}
	if effects.Load() != 2 {
		t.Errorf("%d calls", effects.Load())
	}
	d, _ = toolDef(t, "json", nil)
	if r := do(d, `{}`); string(r.Output) != `{"id":12345678901234567890}` {
		t.Errorf("JSON in text: %+v %s", r, r.Output)
	}
	d, _ = toolDef(t, "words", nil)
	d.Output = map[string]string{"id": "${response}"}
	if r := do(d, `{}`); string(r.Output) != `{"id":"No results"}` {
		t.Errorf("text: %+v %s", r, r.Output)
	}
	// Words cannot answer a check: "No results" would count as found.
	r := NewHTTP().Do(context.Background(), catalog.Call{Def: d, Input: json.RawMessage(`{}`), Found: "output.id"})
	if r.Outcome != engine.Unknown || r.Found {
		t.Errorf("check: %+v", r)
	}
}

func TestToolErrorProvesNothing(t *testing.T) {
	d, _ := toolDef(t, "fail", nil)
	if r := do(d, `{}`); r.Outcome != engine.Unknown || strings.Contains(r.Error, "4242") {
		t.Errorf("%+v", r)
	}
	d.Tool.OnError = engine.Rejected
	if r := do(d, `{}`); r.Outcome != engine.Rejected {
		t.Errorf("on_error: %+v", r)
	}
	d, _ = toolDef(t, "no_such_tool", nil)
	if r := do(d, `{}`); r.Outcome != engine.Rejected {
		t.Errorf("a tool that does not exist: %+v", r)
	}
}

func TestToolReplyLost(t *testing.T) {
	// The server does the work, then the connection drops.
	d, effects := toolDef(t, "echo", func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Mcp-Session-Id") == "" && r.Header.Get("Mcp-Method") != "tools/call" {
				next.ServeHTTP(w, r)
				return
			}
			rec := &discard{h: http.Header{}}
			next.ServeHTTP(rec, r)
			if rec.called {
				panic(http.ErrAbortHandler)
			}
			w.WriteHeader(http.StatusAccepted)
		})
	})
	if r := do(d, `{}`); r.Outcome != engine.Unknown {
		t.Errorf("%+v", r)
	}
	if effects.Load() != 1 {
		t.Errorf("the tool ran %d times", effects.Load())
	}

	d, effects = toolDef(t, "hang", nil)
	d.Timeout = catalog.Duration(300 * time.Millisecond)
	if r := do(d, `{}`); r.Outcome != engine.Unknown || !strings.Contains(r.Error, "300ms") || effects.Load() != 1 {
		t.Errorf("timeout: %+v, %d effects", r, effects.Load())
	}
}

type discard struct {
	h      http.Header
	called bool
}

func (d *discard) Header() http.Header         { return d.h }
func (d *discard) Write(b []byte) (int, error) { d.called = true; return len(b), nil }
func (d *discard) WriteHeader(int)             {}
func (d *discard) Flush()                      {}

func TestToolNeverCalled(t *testing.T) {
	d := &catalog.Definition{Timeout: catalog.Duration(2 * time.Second), Tool: &catalog.Tool{Name: "x", Server: &catalog.Server{URL: "http://127.0.0.1:1/mcp"}}}
	if r := do(d, `{}`); r.Outcome != engine.NotApplied {
		t.Errorf("no server: %+v", r)
	}
	d.Tool.Server = &catalog.Server{Command: []string{"makegood-no-such-program"}}
	if r := do(d, `{}`); r.Outcome != engine.NotApplied {
		t.Errorf("no program: %+v", r)
	}
	d.Tool.Server = &catalog.Server{URL: "http://127.0.0.1:1/mcp", Bearer: "env:MG_NOT_SET"}
	if r := do(d, `{}`); r.Outcome != engine.Rejected {
		t.Errorf("no credential: %+v", r)
	}
}

func TestToolCredential(t *testing.T) {
	t.Setenv("MG_TOKEN", "s3cret")
	d, _ := toolDef(t, "json", func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer s3cret" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	if r := do(d, `{}`); r.Outcome != engine.NotApplied {
		t.Errorf("without: %+v", r)
	}
	d.Tool.Server.Bearer = "env:MG_TOKEN"
	if r := do(d, `{}`); r.Outcome != engine.Applied {
		t.Errorf("with: %+v", r)
	}
}

func TestToolOfAProgram(t *testing.T) {
	t.Setenv("MG_OTHER_SECRET", "not-for-you")
	t.Setenv("MG_TOKEN", "s3cret")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	d := &catalog.Definition{Timeout: catalog.Duration(20 * time.Second), Output: map[string]string{"env": "${response}"},
		Tool: &catalog.Tool{Name: "env", Server: &catalog.Server{Command: []string{self}, Env: map[string]string{"MG_MCP_SERVER": "1", "API_KEY": "env:MG_TOKEN"}}}}
	r := do(d, `{}`)
	if r.Outcome != engine.Applied || !strings.Contains(string(r.Output), "API_KEY=s3cret") {
		t.Fatalf("%+v %s", r, r.Output)
	}
	if strings.Contains(string(r.Output), "not-for-you") {
		t.Error("the program sees credentials of other services")
	}
	tools, err := NewHTTP().Tools(context.Background(), d.Tool.Server)
	if err != nil || len(tools) != 7 {
		t.Errorf("%d tools, %v", len(tools), err)
	}
}

func TestToolReplyRule(t *testing.T) {
	d, _ := toolDef(t, "json", nil)
	d.Reply = []catalog.ReplyRule{{Present: []string{"${response.id}"}, Outcome: engine.Rejected}}
	if r := do(d, `{}`); r.Outcome != engine.Rejected {
		t.Fatalf("%+v", r)
	}
}
