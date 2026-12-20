package catalog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const github = `
servers:
  github: { url: "https://mcp.example.com/mcp", bearer: env:GH_TOKEN }
  files: { command: [npx, server], env: { API_KEY: env:FILES_KEY, MODE: fast } }
operations:
`

func TestToolOperations(t *testing.T) {
	c, err := load(t, github+`
  issue.create: { input: { required: [title], properties: { title: { type: string } } }, tool: { server: github, name: create_issue, arguments: { title: "${input.title}" } } }
  file.read: { effect: none, tool: { server: files, name: read } }
`)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.EnvVars(), ","); got != "FILES_KEY,GH_TOKEN" {
		t.Errorf("env %s", got)
	}
	// Accepted work must not depend on the servers section of a later catalog.
	op, err := c.Operation("a", "file.read", nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err := read(&op)
	if err != nil || s.Main.Tool.Server.Command[0] != "npx" {
		t.Fatalf("%+v %v", s.Main.Tool, err)
	}
	if strings.Contains(string(op.Definition), "GH_TOKEN") {
		t.Error("the definition holds a server it does not use")
	}
	if names, _ := EnvVars(&op); strings.Join(names, ",") != "FILES_KEY" {
		t.Errorf("env of accepted work: %v", names)
	}
}

func TestToolMistakes(t *testing.T) {
	for body, want := range map[string]string{
		`x: { tool: { server: nope, name: a } }`:                                               `no server "nope"`,
		`x: { tool: { server: github } }`:                                                      "name",
		`x: { tool: { server: github, name: a }, request: { method: GET, url: "http://a/" } }`: "not both",
		`x: {}`: "request or tool",
		`x: { tool: { server: github, name: a }, idempotency: { header: K, ttl: 1h } }`: "idempotency",
		`x: { tool: { server: github, name: a }, status: { 404: applied } }`:            "status",
		`x: { tool: { server: github, name: a, on_error: applied } }`:                   "on_error",
		`x: { tool: { server: github, name: a, arguments: { q: "${input.q}" } } }`:      "neither required",
	} {
		if _, err := load(t, github+"  "+body+"\n"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s\n got %v, want %q", body, err, want)
		}
	}
	for server, want := range map[string]string{
		`{ }`:                                    "url or command",
		`{ url: "https://a/mcp", command: [x] }`: "url or command",
		`{ url: "ftp://a/mcp" }`:                 "http",
		`{ url: "https://a/${input.x}" }`:        "template",
		`{ url: "https://a/mcp", headers: { X-Api-Key: secret } }`: "env:",
		`{ command: [x], env: { API_TOKEN: secret } }`:             "env:",
		`{ command: [x], bearer: env:T }`:                          "command",
		`{ url: "https://a/mcp", env: { A: b } }`:                  "env",
		`{ command: [""] }`:                                        "command",
	} {
		_, err := load(t, "servers:\n  s: "+server+"\noperations:\n  x: { tool: { server: s, name: a } }\n")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s\n got %v, want %q", server, err, want)
		}
	}
}

func TestSeveralFiles(t *testing.T) {
	dir := t.TempDir()
	file := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	a := file("a.yaml", `operations: { x.make: { effect: compensatable, compensate: { operation: y.drop }, request: { method: POST, url: "http://a/" } } }`)
	b := file("b.yaml", `operations: { y.drop: { effect: irreversible, request: { method: POST, url: "http://b/" } } }`)
	c, err := Load(a, b)
	if err != nil || len(c.Names()) != 2 || !c.Hidden("y.drop") {
		t.Fatalf("%v", err)
	}
	if _, err := c.Operation("1", "x.make", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(a, b, file("c.yaml", `operations: { y.drop: { request: { method: POST, url: "http://c/" } } }`)); err == nil || !strings.Contains(err.Error(), "c.yaml:1") || !strings.Contains(err.Error(), "b.yaml") {
		t.Fatalf("an operation defined twice: %v", err)
	}
	s := "servers: { s: { command: [x] } }\noperations: { %: { tool: { server: s, name: a } } }"
	if _, err := Load(file("d.yaml", strings.Replace(s, "%", "p", 1)), file("e.yaml", strings.Replace(s, "%", "q", 1))); err == nil || !strings.Contains(err.Error(), "server s") {
		t.Fatalf("a server defined twice: %v", err)
	}
}
