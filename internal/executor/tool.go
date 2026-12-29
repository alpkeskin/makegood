package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/alpkeskin/makegood/internal/catalog"
	"github.com/alpkeskin/makegood/internal/engine"
)

// maxStream limits everything an MCP server sends in one HTTP reply.
const maxStream = 16 << 20

// callTool runs one tool on an MCP server.
// shortcut: every call opens its own session, which costs a start of the program and loses what a server keeps in memory; keep sessions when a server needs that.
func (h *HTTP) callTool(ctx context.Context, c catalog.Call) engine.Result {
	tool, timeout := c.Def.Tool, time.Duration(c.Def.Timeout)
	arguments, err := toolArguments(c)
	if err != nil {
		return engine.Result{Outcome: engine.Rejected, Error: "tool not called: " + err.Error()}
	}
	transport, err := h.transport(ctx, tool.Server, timeout)
	if err != nil {
		return engine.Result{Outcome: engine.Rejected, Error: "tool not called: " + err.Error()}
	}
	session, err := newClient().Connect(ctx, transport, nil)
	if err != nil {
		msg := err.Error()
		if ctx.Err() != nil {
			msg = "not ready within " + timeout.String()
		}
		return engine.Result{Outcome: engine.NotApplied, Error: "could not connect to the MCP server: " + msg}
	}
	defer func() { go session.Close() }() // a program may take seconds to stop

	res, err := session.CallTool(ctx, &sdk.CallToolParams{Name: tool.Name, Arguments: arguments})
	if err != nil {
		// Only these two replies prove that the tool did not run. The SDK's own
		// errors do not: it also calls a lost connection "rejected".
		var reply *jsonrpc.Error
		if errors.As(err, &reply) && (reply.Code == jsonrpc.CodeMethodNotFound || reply.Code == jsonrpc.CodeInvalidParams) {
			return engine.Result{Outcome: engine.Rejected, Error: fmt.Sprintf("the MCP server refused the call (%d)", reply.Code)}
		}
		msg := "no usable reply from the MCP server"
		if ctx.Err() != nil {
			msg = "no reply within " + timeout.String()
		}
		return engine.Result{Outcome: engine.Unknown, Error: msg}
	}
	if res.NeedsInput() {
		return engine.Result{Outcome: engine.Unknown, Error: "the tool asked for more input, which makegood cannot give"}
	}
	if res.IsError {
		r := engine.Result{Outcome: engine.Unknown, Error: "the tool reported an error"}
		if tool.OnError != "" {
			r.Outcome = tool.OnError
		}
		return r
	}
	body, isJSON := toolBody(res)
	return read(c, engine.Result{Outcome: engine.Applied}, body, isJSON)
}

// toolArguments is nil-safe JSON with numbers exactly as they were written.
func toolArguments(c catalog.Call) (any, error) {
	if c.Def.Tool.Arguments == nil {
		return c.Input, nil
	}
	var input any
	d := json.NewDecoder(bytes.NewReader(c.Input))
	d.UseNumber()
	if err := d.Decode(&input); err != nil {
		return nil, err
	}
	return catalog.Render(c.Def.Tool.Arguments, map[string]any{"input": input})
}

// toolBody is what templates see as the response: structured content, or the
// text, read as JSON when it is JSON.
func toolBody(res *sdk.CallToolResult) (body any, isJSON bool) {
	if res.StructuredContent != nil {
		raw, err := json.Marshal(res.StructuredContent)
		if err != nil || len(raw) > maxResponse {
			return nil, false
		}
		return res.StructuredContent, true
	}
	var parts []string
	for _, c := range res.Content {
		if t, ok := c.(*sdk.TextContent); ok {
			parts = append(parts, t.Text)
		}
	}
	text := strings.Join(parts, "\n")
	if text == "" || len(text) > maxResponse {
		return nil, false
	}
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	if d.Decode(&body) == nil {
		if _, err := d.Token(); err == io.EOF {
			return body, true
		}
	}
	return text, false
}

func newClient() *sdk.Client {
	return sdk.NewClient(&sdk.Implementation{Name: "makegood"}, &sdk.ClientOptions{Capabilities: &sdk.ClientCapabilities{}})
}

func (h *HTTP) transport(ctx context.Context, s *catalog.Server, timeout time.Duration) (sdk.Transport, error) {
	if len(s.Command) > 0 {
		cmd := exec.CommandContext(ctx, s.Command[0], s.Command[1:]...)
		// The program gets only what the catalog gives it, not the credentials
		// of other services.
		for _, name := range []string{"PATH", "HOME", "USER", "LOGNAME", "SHELL", "LANG", "TMPDIR",
			"APPDATA", "LOCALAPPDATA", "USERPROFILE", "HOMEDRIVE", "HOMEPATH", "SYSTEMROOT", "SYSTEMDRIVE", "TEMP", "PATHEXT", "COMSPEC"} {
			if v, ok := os.LookupEnv(name); ok {
				cmd.Env = append(cmd.Env, name+"="+v)
			}
		}
		for k, v := range s.Env {
			value, err := headerValue(v, nil, fromEnv)
			if err != nil {
				return nil, fmt.Errorf("env %s: %w", k, err)
			}
			cmd.Env = append(cmd.Env, k+"="+value)
		}
		return &sdk.CommandTransport{Command: cmd, TerminateDuration: time.Second}, nil
	}
	headers := http.Header{}
	for k, v := range s.Headers {
		value, err := headerValue(v, nil, fromEnv)
		if err != nil {
			return nil, fmt.Errorf("header %s: %w", k, err)
		}
		headers.Set(k, value)
	}
	if s.Bearer != "" {
		token, err := headerValue(s.Bearer, nil, fromEnv)
		if err != nil {
			return nil, err
		}
		headers.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Transport: withHeaders{h.client.Transport, headers}, CheckRedirect: h.client.CheckRedirect, Timeout: timeout}
	return &sdk.StreamableClientTransport{Endpoint: s.URL, HTTPClient: client, MaxRetries: -1, DisableStandaloneSSE: true}, nil
}

type withHeaders struct {
	next    http.RoundTripper
	headers http.Header
}

func (w withHeaders) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, v := range w.headers {
		r.Header[k] = v
	}
	resp, err := w.next.RoundTrip(r)
	if err == nil {
		resp.Body = struct {
			io.Reader
			io.Closer
		}{io.LimitReader(resp.Body, maxStream), resp.Body}
	}
	return resp, err
}

// Tools lists what an MCP server offers.
func (h *HTTP) Tools(ctx context.Context, s *catalog.Server) ([]*sdk.Tool, error) {
	transport, err := h.transport(ctx, s, time.Minute)
	if err != nil {
		return nil, err
	}
	if c, ok := transport.(*sdk.CommandTransport); ok {
		c.Command.Stderr = os.Stderr // where programs say why they do not start
	}
	session, err := newClient().Connect(ctx, transport, nil)
	if err != nil {
		return nil, err
	}
	defer session.Close()
	var out []*sdk.Tool
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			return nil, err
		}
		out = append(out, tool)
	}
	return out, nil
}
