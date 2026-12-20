package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// A draft must be usable as it is: import, serve, and run one of its tools.
func TestImportAndRun(t *testing.T) {
	var made atomic.Int32
	server := sdk.NewServer(&sdk.Implementation{Name: "issues"}, nil)
	tool := func(name string, readOnly bool, schema map[string]any) {
		server.AddTool(&sdk.Tool{Name: name, Description: "Line one: \"a\"\n# line two ${x}", InputSchema: schema, Annotations: &sdk.ToolAnnotations{ReadOnlyHint: readOnly, IdempotentHint: !readOnly}},
			func(context.Context, *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
				if !readOnly {
					made.Add(1)
				}
				return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: `{"id":7}`}}}, nil
			})
	}
	tool("create/issue", false, map[string]any{"$schema": "http://json-schema.org/draft-07/schema#", "type": "object", "required": []string{"title"}, "properties": map[string]any{"title": map[string]any{"type": "string", "default": "2024-01-01"}}})
	tool("list", true, map[string]any{"type": "object"})
	tool("create_issue", false, map[string]any{"type": "object"})
	tool(strings.Repeat("long", 20), false, map[string]any{"type": "object"})
	s := httptest.NewServer(sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, nil))
	defer s.Close()

	code, draft, errs := run(t, "import", "gh", "--url", s.URL)
	if code != 0 {
		t.Fatal(errs)
	}
	if strings.Count(draft, "effect: none") != 1+1 || !strings.Contains(draft, "safe_to_repeat: true") { // one in the comment
		t.Error(draft)
	}
	if strings.Count(errs, "left out") != 2 {
		t.Error(errs)
	}
	cfg, _, stop := live(t, draft)
	defer stop()
	tx := post(t, cfg, "/v1/transactions", `{"operations":[{"id":"a","operation":"gh.create_issue","input":{"title":"x"}}]}`)
	id, _ := tx["id"].(string)
	if id == "" {
		t.Fatal(tx)
	}
	out := ""
	for range 200 {
		if _, out, _ = run(t, "show", id, "--config", cfg); strings.Contains(out, "COMPLETED") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(out, "COMPLETED") || made.Load() != 1 {
		t.Fatalf("made %d\n%s", made.Load(), out)
	}
}

func TestImportMistakes(t *testing.T) {
	for want, args := range map[string][]string{
		"usage":            {"x"},
		"usage: makegood ": {"x", "--url", "http://a/", "--", "prog"},
		"NAME is":          {"a.b", "--url", "http://a/"},
		"bearer must be":   {"x", "--url", "http://a/", "--bearer", "my-secret"},
		"API_KEY must be":  {"x", "--env", "API_KEY=my-secret", "--", "prog"},
		"cannot read":      {"x", "--", "makegood-no-such-program"},
	} {
		code, out, errs := run(t, append([]string{"import"}, args...)...)
		if code == 0 || out != "" || !strings.Contains(errs, want) || strings.Contains(errs, "my-secret") {
			t.Errorf("%v: %d %s", args, code, errs)
		}
	}
}

func TestSeveralCatalogs(t *testing.T) {
	dir := t.TempDir()
	op := `operations: { NAME: { effect: none, request: { method: GET, url: "http://a/" } } }`
	write(t, filepath.Join(dir, "a.yaml"), strings.Replace(op, "NAME", "one", 1))
	write(t, filepath.Join(dir, "b.yaml"), strings.Replace(op, "NAME", "two", 1))
	write(t, filepath.Join(dir, "token"), "0123456789abcdef")
	path := filepath.Join(dir, "makegood.yaml")
	write(t, path, "catalog: [a.yaml, b.yaml]\nclients: [{ name: a, role: agent, token: file:token }]\n")
	if code, out, errs := run(t, "validate", "--config", path); code != 0 || !strings.Contains(out, "one") || !strings.Contains(out, "two") {
		t.Fatalf("%s%s", out, errs)
	}
	write(t, path, "catalog: []\n")
	if code, _, errs := run(t, "validate", "--config", path); code == 0 || !strings.Contains(errs, "at least one file") {
		t.Fatal(errs)
	}
}
