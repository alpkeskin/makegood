package cli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func address(t *testing.T, cfg string) string {
	raw, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(string(raw), "listen: ")
	addr, _, _ := strings.Cut(rest, "\n")
	return "http://" + addr
}

func TestUserCommands(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer api.Close()
	cfg, logs, _ := live(t, `operations: { ping: { request: { method: POST, url: "`+api.URL+`" } } }`)
	for _, step := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"user", "list"}, 0, "Nobody yet"},
		{[]string{"user", "add", "Alice", "--role", "admin"}, 0, "First password of alice: "},
		{[]string{"user", "add", "alice"}, 1, "already a person"},
		{[]string{"user", "add", "ops"}, 1, "client in the configuration"},
		{[]string{"user", "set", "alice", "--role", "approver", "--operations", "ping"}, 0, "ping"},
		{[]string{"user", "set", "alice"}, 2, "--role"},
		{[]string{"user", "disable", "alice"}, 0, "disabled"},
		{[]string{"user", "enable", "alice"}, 0, "first password"},
		{[]string{"user", "password", "alice"}, 0, "First password"},
		{[]string{"user", "password", "bob"}, 1, "no person called bob"},
		{[]string{"user", "remove", "alice"}, 2, "no user remove"},
		{[]string{"user"}, 2, "usage"},
		{[]string{"user", "add"}, 2, "usage"},
	} {
		code, out, errs := run(t, append(step.args, "--config", cfg)...)
		if code != step.code || !strings.Contains(out+errs, step.want) {
			t.Errorf("%v: %d %s%s", step.args, code, out, errs)
		}
	}

	// The password works at once, and is not in the log.
	_, out, _ := run(t, "user", "add", "bob", "--config", cfg)
	_, rest, _ := strings.Cut(out, "bob: ")
	password, _, _ := strings.Cut(rest, "\n")
	resp, err := http.Post(address(t, cfg)+"/session", "application/json", strings.NewReader(`{"name":"bob","password":"`+password+`"}`))
	if err != nil || resp.StatusCode != 204 {
		t.Fatal(resp, err)
	}
	if strings.Contains(logs.String(), password) {
		t.Error("the log has the password")
	}
}

func TestMetrics(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer api.Close()
	cfg, _, _ := live(t, `operations: { ping: { request: { method: POST, url: "`+api.URL+`" } } }`)
	id := post(t, cfg, "/v1/transactions", `{}`)["id"].(string)
	post(t, cfg, "/v1/transactions/"+id+"/operations", `{"operation":"ping"}`)
	post(t, cfg, "/v1/transactions/"+id+"/commit", `{}`)
	get := func(token string) (int, string) {
		req, _ := http.NewRequest("GET", address(t, cfg)+"/metrics", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, _ := get(""); code != 401 {
		t.Errorf("without a token: %d", code)
	}
	if code, _ := get("agent-agent-agent-agent"); code != 403 {
		t.Errorf("as an agent: %d", code)
	}
	code, body := get("operator-operator-operator")
	for _, want := range []string{`makegood_transactions{state="completed"} 1`, `makegood_calls_total{operation="ping",outcome="applied"} 1`, "makegood_oldest_question_seconds 0\n"} {
		if code != 200 || !strings.Contains(body, want+"") {
			t.Errorf("%d, %q is missing in %s", code, want, body)
		}
	}
}

func TestNotifyConfig(t *testing.T) {
	t.Setenv("MG_HOOK", "https://hooks.example.com/x")
	t.Setenv("MG_EMPTY", "")
	dir := t.TempDir()
	if code, _, errs := run(t, "init", dir); code != 0 {
		t.Fatal(errs)
	}
	path := filepath.Join(dir, "makegood.yaml")
	base, _ := os.ReadFile(path)
	const public = "public_url: https://mg.example.com\n"
	mail := "type: email, smtp: \"mail.example.com:587\", from: mg@example.com"
	for body, want := range map[string]string{
		public + "notify: [{ name: a, type: slack, url: env:MG_HOOK, operations: [\"payment.*\"], remind_after: 4h }]": "",
		public + "notify: [{ name: a, " + mail + ", to: [a@example.com] }]":                                            "",
		"notify: [{ name: a, type: slack, url: env:MG_HOOK }]":                                                         "public_url",
		public + "notify: [{ name: a, type: slack, url: \"https://hooks.example.com/x\" }]":                            "file: or env:",
		public + "notify: [{ name: a, type: slack, url: env:MG_EMPTY }]":                                               "is empty",
		public + "notify: [{ name: a, type: sms }]":                                                                    "type must be",
		public + "notify: [{ name: a, type: slack, url: env:MG_HOOK, remind_after: 5s }]":                              "at least 1m",
		public + "notify: [{ name: a, type: slack, url: env:MG_HOOK, operations: [x.y] }]":                             "no operation",
		public + "notify: [{ name: a, " + mail + ", to: [\"A <a@example.com>\"] }]":                                    "plain mail address",
		public + "notify: [{ name: a, " + mail + " }]":                                                                 "to is empty",
		"retention_days: -1": "retention_days",
	} {
		write(t, path, string(base)+body+"\n")
		code, _, errs := run(t, "validate", "--config", path)
		if want == "" && code != 0 || want != "" && (code != 1 || !strings.Contains(errs, want)) {
			t.Errorf("%s: %d %s", body, code, errs)
		}
	}
}
