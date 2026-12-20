package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSweepSetting(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "makegood.yaml")
	for text, want := range map[string]string{
		"sweep: { every: 30m, limit: 100 }": "",
		"sweep: { every: 30s }":             "at least 1m",
		"sweep: { every: 1h, limit: -1 }":   "limit",
		"sweep: { limit: 10 }":              "every",
	} {
		if err := os.WriteFile(cfg, []byte(text+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := loadConfig(cfg)
		switch {
		case want == "" && (err != nil || c.Sweep == nil || c.Sweep.Every != 30*time.Minute || c.Sweep.Limit != 100):
			t.Errorf("%s: %+v %v", text, c, err)
		case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
			t.Errorf("%s: %v", text, err)
		}
	}
}

func TestSweepCommand(t *testing.T) {
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			fmt.Fprint(w, `{"id":"srv_1"}`)
			return
		}
		fmt.Fprint(w, `{"items":[]}`) // forgot it
	}))
	defer cloud.Close()
	catalog := strings.ReplaceAll(`operations:
  server.create:
    effect: compensatable
    input: { required: [name], properties: { name: { type: string } } }
    request: { method: POST, url: CLOUD/servers, json: { name: "${input.name}" } }
    output: { id: "${response.id}" }
    check: { operation: server.find, input: { name: "${input.name}" }, found: output.id, settle: 1ms }
    compensate: { operation: server.delete, input: { id: "${output.id}" } }
  server.find:
    effect: none
    input: { required: [name], properties: { name: { type: string } } }
    request: { method: GET, url: "CLOUD/servers?name=${input.name}" }
    output: { id: "${response.items.0.id}" }
  server.delete:
    effect: irreversible
    safe_to_repeat: true
    input: { required: [id], properties: { id: { type: string } } }
    request: { method: DELETE, url: "CLOUD/servers/${input.id}" }
`, "CLOUD", cloud.URL)
	cfg, _, _ := liveWith(t, catalog, "sweep: { every: 1h }\n")

	_, out, _ := run(t, "sweep", "--config", cfg)
	if !strings.Contains(out, "No differences.") {
		t.Errorf("%s", out)
	}
	id, _ := post(t, cfg, "/v1/transactions", `{"operations":[{"operation":"server.create","input":{"name":"a"}}]}`)["id"].(string)
	for range 500 {
		var tx struct{ State string }
		if _, o, _ := run(t, "show", id, "--json", "--config", cfg); json.Unmarshal([]byte(o), &tx) == nil && tx.State == "COMPLETED" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	code, out, errs := run(t, "sweep", "--config", cfg)
	if code != 0 || !strings.Contains(out, "KIND") || !strings.Contains(out, "missing") || !strings.Contains(out, "srv_1") || !strings.Contains(out, id) {
		t.Errorf("%d %s %s", code, out, errs)
	}
}
