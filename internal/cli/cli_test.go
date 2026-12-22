package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/service"

	"github.com/alpkeskin/makegood/internal/testpg"
)

type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) { b.mu.Lock(); defer b.mu.Unlock(); return b.b.Write(p) }
func (b *buffer) String() string              { b.mu.Lock(); defer b.mu.Unlock(); return b.b.String() }

func run(t *testing.T, args ...string) (code int, out, errs string) {
	t.Helper()
	var o, e buffer
	code = Run(context.Background(), args, &o, &e)
	return code, o.String(), e.String()
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestInit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new")
	if code, _, errs := run(t, "init", dir); code != 0 {
		t.Fatal(errs)
	}
	tokens := map[string]bool{}
	for _, f := range []string{"agent.token", "operator.token"} {
		info, err := os.Stat(filepath.Join(dir, f))
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %v", f, info.Mode())
		}
		b, _ := os.ReadFile(filepath.Join(dir, f))
		tokens[strings.TrimSpace(string(b))] = true
	}
	if len(tokens) != 2 || tokens[""] {
		t.Fatal("tokens are not distinct")
	}
	if code, out, errs := run(t, "validate", "--config", filepath.Join(dir, "makegood.yaml")); code != 0 || !strings.Contains(out, "payment.refund") {
		t.Fatalf("the example does not validate: %s%s", out, errs)
	}

	before, _ := os.ReadFile(filepath.Join(dir, "agent.token"))
	os.Remove(filepath.Join(dir, "makegood.yaml"))
	if code, _, errs := run(t, "init", dir); code == 0 || !strings.Contains(errs, "already exists") {
		t.Fatalf("init over existing files: %d %s", code, errs)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "agent.token"))
	if !bytes.Equal(before, after) {
		t.Fatal("init overwrote a file")
	}
	if _, err := os.Stat(filepath.Join(dir, "makegood.yaml")); err == nil {
		t.Fatal("init wrote some files although others existed")
	}
}

func TestUsage(t *testing.T) {
	if code, _, errs := run(t); code != 2 || !strings.Contains(errs, "makegood demo") {
		t.Fatalf("%d %s", code, errs)
	}
	if code, _, errs := run(t, "explode"); code != 2 || !strings.Contains(errs, "explode") {
		t.Fatalf("%d %s", code, errs)
	}
	if code, out, _ := run(t, "help"); code != 0 || !strings.Contains(out, "makegood demo") {
		t.Fatalf("%d %s", code, out)
	}
	if code, _, errs := run(t, "show"); code != 2 || !strings.Contains(errs, "TRANSACTION") {
		t.Fatalf("%d %s", code, errs)
	}
	if code, _, errs := run(t, "serve", "--config", "/nope/makegood.yaml"); code != 1 || !strings.Contains(errs, "makegood init") {
		t.Fatalf("%d %s", code, errs)
	}
}

func TestBadConfig(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "makegood.yaml")
	write(t, filepath.Join(dir, "catalog.yaml"), "operations:\n  a:\n    request: { method: POST, url: https://x.test, bearer: env:MG_TEST_MISSING }\n")
	write(t, filepath.Join(dir, "a.token"), "aaaaaaaaaaaaaaaaaaaa\n")
	write(t, filepath.Join(dir, "short.token"), "x\n")
	const head = "listen: 127.0.0.1:0\ndatabase: x.db\ncatalog: catalog.yaml\nclients:\n"
	for name, tc := range map[string]struct{ yaml, want string }{
		"unknown field":   {"listne: x\n", "listne"},
		"no clients":      {"catalog: catalog.yaml\n", "clients"},
		"bad role":        {head + "  - { name: a, role: boss, token: \"file:a.token\" }\n", "role"},
		"raw token":       {head + "  - { name: a, role: agent, token: supersecretvalue1234 }\n", "file: or env:"},
		"short token":     {head + "  - { name: a, role: agent, token: \"file:short.token\" }\n", "16"},
		"same token":      {head + "  - { name: a, role: agent, token: \"file:a.token\" }\n  - { name: b, role: operator, token: \"file:a.token\" }\n", "same token"},
		"same name":       {head + "  - { name: a, role: agent, token: \"file:a.token\" }\n  - { name: a, role: operator, token: \"file:a.token\" }\n", "twice"},
		"no operations":   {head + "  - { name: a, role: agent, token: \"file:a.token\", operations: [] }\n", "operations is empty"},
		"null operations": {head + "  - name: a\n    role: agent\n    token: file:a.token\n    operations:\n      # - a\n", "operations is empty"},
		"viewer runs":     {head + "  - { name: a, role: viewer, token: \"file:a.token\", operations: [a] }\n", "only for role agent"},
		"no match":        {head + "  - { name: a, role: agent, token: \"file:a.token\", operations: [\"nope.*\"] }\n", "no operation in the catalog matches"},
		"credential":      {head + "  - { name: a, role: agent, token: \"file:a.token\" }\n", "MG_TEST_MISSING"},
	} {
		write(t, cfg, tc.yaml)
		for _, command := range []string{"serve", "validate"} {
			code, _, errs := run(t, command, "--config", cfg)
			if code != 1 || !strings.Contains(errs, tc.want) || strings.Contains(errs, "supersecretvalue1234") {
				t.Errorf("%s, %s: %d %s", name, command, code, errs)
			}
		}
	}
}

func TestReservedClientNames(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "makegood.yaml")
	write(t, filepath.Join(dir, "catalog.yaml"), "operations:\n  a:\n    request: { method: POST, url: https://x.test }\n")
	write(t, filepath.Join(dir, "a.token"), "aaaaaaaaaaaaaaaaaaaa\n")
	for name, want := range map[string]string{
		"*":     "* stands for all clients in a stop; rename the client",
		"sweep": "sweep is a name makegood uses itself, for what sweep undoes; rename the client",
		"Sweep": "sweep is a name makegood uses itself, for what sweep undoes; rename the client",
	} {
		write(t, cfg, "listen: 127.0.0.1:0\ndatabase: x.db\nclients:\n  - { name: \""+name+"\", role: agent, token: \"file:a.token\" }\n")
		for _, command := range []string{"validate", "serve"} {
			if code, _, errs := run(t, command, "--config", cfg); code != 1 || !strings.Contains(errs, want) {
				t.Errorf("%s, %s: %d %s", name, command, code, errs)
			}
		}
		// Opening the database would upgrade it.
		if _, err := os.Stat(filepath.Join(dir, "x.db")); !os.IsNotExist(err) {
			t.Errorf("%s: serve opened the database: %v", name, err)
		}
	}
}

// live starts a server on a free port and returns the config path and a stop.
func live(t *testing.T, catalog string) (cfg string, logs *buffer, stop func() int) {
	t.Helper()
	return liveWith(t, catalog, "")
}

// liveWith adds lines to the configuration.
func liveWith(t *testing.T, catalog, extra string) (cfg string, logs *buffer, stop func() int) {
	t.Helper()
	dir := t.TempDir()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	cfg = filepath.Join(dir, "makegood.yaml")
	database := "x.db"
	if testpg.On() {
		write(t, filepath.Join(dir, "db.url"), testpg.URL(t))
		database = "file:db.url"
	}
	write(t, cfg, "listen: "+addr+"\ndatabase: "+database+"\ncatalog: catalog.yaml\nclients:\n  - { name: bot, role: agent, token: \"file:a.token\" }\n  - { name: ops, role: operator, token: \"file:o.token\" }\n"+extra)
	write(t, filepath.Join(dir, "catalog.yaml"), catalog)
	write(t, filepath.Join(dir, "a.token"), "agent-agent-agent-agent\n")
	write(t, filepath.Join(dir, "o.token"), "operator-operator-operator\n")
	ctx, cancel := context.WithCancel(context.Background())
	logs = &buffer{}
	done := make(chan int, 1)
	go func() { done <- Run(ctx, []string{"serve", "--config", cfg}, io.Discard, logs) }()
	for range 200 {
		if c, err := net.Dial("tcp", addr); err == nil {
			c.Close()
			var once sync.Once
			code := 0
			stop = func() int { once.Do(func() { cancel(); code = <-done }); return code }
			t.Cleanup(func() { stop() })
			return cfg, logs, stop
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	t.Fatalf("the server did not start: %s", logs)
	return
}

func post(t *testing.T, cfg, path, body string) map[string]any {
	t.Helper()
	raw, _ := os.ReadFile(cfg)
	_, rest, _ := strings.Cut(string(raw), "listen: ")
	addr, _, _ := strings.Cut(rest, "\n")
	req, _ := http.NewRequest("POST", "http://"+addr+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer agent-agent-agent-agent")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var v map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestInspectAndDecideWhileServing(t *testing.T) {
	status := http.StatusOK
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		fmt.Fprint(w, `{"id":"R1"}`)
	}))
	defer api.Close()
	t.Setenv("MG_TEST_SECRET", "top-secret-value")
	cfg, logs, stop := live(t, `
operations:
  pay:
    effect: irreversible
    input: { required: [amount], properties: { amount: { type: number } } }
    request: { method: POST, url: "`+api.URL+`/pay", bearer: env:MG_TEST_SECRET }
    output: { id: "${response.id}" }
    approval_above: { input.amount: 10 }
`)
	id := post(t, cfg, "/v1/transactions", `{"metadata":{"note":"evil\u001b[2J"},"operations":[{"id":"p","operation":"pay","input":{"amount":50}}]}`)["id"].(string)

	code, out, errs := run(t, "list", "--config", cfg)
	if code != 0 || !strings.Contains(out, id) || !strings.Contains(out, "WAITING") {
		t.Fatalf("%s%s", out, errs)
	}
	if code, out, _ = run(t, "list", "--state", "completed", "--config", cfg); code != 0 || strings.Contains(out, id) {
		t.Fatal(out)
	}
	if code, out, errs = run(t, "show", id, "--config", cfg); code != 0 || !strings.Contains(out, "AWAITING_APPROVAL") || !strings.Contains(out, "bot") {
		t.Fatalf("%s%s", out, errs)
	}
	if strings.Contains(out, "\x1b") {
		t.Fatal("control characters reach the terminal")
	}
	// A wrong decision is refused with the server's reason.
	if code, _, errs = run(t, "resolve", id, "p", "applied", "--config", cfg); code != 1 || !strings.Contains(errs, "cannot be resolved") {
		t.Fatalf("%d %s", code, errs)
	}
	if code, out, errs = run(t, "approve", id, "p", "--config", cfg); code != 0 {
		t.Fatalf("%s%s", out, errs)
	}
	for range 200 {
		if _, out, _ = run(t, "show", id, "--config", cfg); strings.Contains(out, "COMPLETED") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(out, "R1") || !strings.Contains(out, "applied") {
		t.Fatal(out)
	}
	if code, out, _ = run(t, "events", id, "--config", cfg); code != 0 || !strings.Contains(out, "operation.approved") || !strings.Contains(out, "by=ops") || !strings.Contains(out, "intact") {
		t.Fatal(out)
	}
	if code, out, _ = run(t, "show", id, "--json", "--config", cfg); code != 0 || !json.Valid([]byte(out)) {
		t.Fatal(out)
	}
	if code, _, errs = run(t, "serve", "--config", cfg); code != 1 || !strings.Contains(errs, "in use") {
		t.Fatalf("second server: %d %s", code, errs)
	}
	if code := stop(); code != 0 {
		t.Fatalf("serve ended with %d", code)
	}
	if code, _, errs = run(t, "list", "--config", cfg); code != 1 || !strings.Contains(errs, "makegood serve") {
		t.Fatalf("%d %s", code, errs)
	}
	for line := range strings.Lines(logs.String()) {
		if !json.Valid([]byte(line)) {
			t.Errorf("log line is not JSON: %s", line)
		}
	}
	if strings.Contains(logs.String(), "top-secret-value") || !strings.Contains(logs.String(), `"transaction_id":"`+id) {
		t.Fatal(logs)
	}
}

// The demo starts makegood as a child process. Under test that is this binary.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		os.Exit(Run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

func TestDemo(t *testing.T) {
	began := time.Now()
	code, out, errs := run(t, "demo")
	if code != 0 {
		t.Fatalf("%s%s", out, errs)
	}
	for _, want := range []string{"killed", "COMPLETED", "Refunds made with makegood: 1", "Refunds made with a plain retry: 2"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if d := time.Since(began); d > 30*time.Second {
		t.Errorf("took %v", d)
	}
}

// The example made by init works against the practice API as it is.
func TestExampleCatalogWorksWithThePracticeAPI(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var out buffer
	done := make(chan int, 1)
	go func() { done <- Run(ctx, []string{"demo", "--api"}, &out, &out) }()
	defer func() { cancel(); <-done }()
	for range 200 {
		if strings.Contains(out.String(), "7980") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if strings.Contains(out.String(), "in use") {
		t.Skip("port 7980 is taken on this machine")
	}
	body, _ := example.ReadFile("example/catalog.yaml")
	cfg, _, _ := live(t, string(body))
	id := post(t, cfg, "/v1/transactions", `{"operations":[
		{"id":"t","operation":"ticket.create","input":{"title":"late parcel"}},
		{"id":"r","operation":"payment.refund","input":{"payment":"pay_1","amount":20},"depends_on":["t"]}]}`)["id"].(string)
	var show string
	for range 300 {
		if _, show, _ = run(t, "show", id, "--config", cfg); strings.Contains(show, "COMPLETED") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal(show)
}

func TestEachPersonActsAsThemselves(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "makegood.yaml")
	write(t, filepath.Join(dir, "bob.token"), "bob-bob-bob-bob-bob\n")
	write(t, filepath.Join(dir, "eve.token"), "eve-eve-eve-eve-eve\n")
	write(t, cfg, "clients:\n  - { name: bot, role: agent, token: \"file:bob.token\" }\n  - { name: alice, role: operator, token: \"env:MG_ALICE_NOT_SET\" }\n  - { name: bob, role: operator, token: \"file:bob.token\" }\n  - { name: eve, role: operator, token: \"file:eve.token\" }\n")
	c, err := loadConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for ask, want := range map[string]string{"": "bob", "eve": "eve", "alice": "", "bot": "", "nobody": ""} {
		_, who, _, err := c.operator(ask)
		if who != want || (err == nil) != (want != "") {
			t.Errorf("--client %q acts as %q, %v", ask, who, err)
		}
	}
}

// Unfinished work keeps its old definition, so it still needs the old variable.
func TestServeNeedsTheCredentialsOfUnfinishedWork(t *testing.T) {
	def := func(env string) string {
		return `
operations:
  pay:
    input: { required: [amount], properties: { amount: { type: number } } }
    request: { method: POST, url: "http://127.0.0.1:1/pay", bearer: env:` + env + ` }
    approval_above: { input.amount: 10 }
`
	}
	t.Setenv("MG_OLD_NAME", "old-secret-value")
	t.Setenv("MG_NEW_NAME", "new-secret-value")
	cfg, _, stop := live(t, def("MG_OLD_NAME"))
	id := post(t, cfg, "/v1/transactions", `{"operations":[{"id":"p","operation":"pay","input":{"amount":50}}]}`)["id"].(string)
	stop()
	write(t, filepath.Join(filepath.Dir(cfg), "catalog.yaml"), def("MG_NEW_NAME"))

	serve := func() (int, string) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		logs := &buffer{}
		return Run(ctx, []string{"serve", "--config", cfg}, io.Discard, logs), logs.String()
	}
	t.Setenv("MG_OLD_NAME", "")
	if code, errs := serve(); code != 1 || !strings.Contains(errs, "MG_OLD_NAME") || !strings.Contains(errs, id) || strings.Contains(errs, "secret-value") {
		t.Fatalf("%d %s", code, errs)
	}
	t.Setenv("MG_OLD_NAME", "new-secret-value")
	if code, errs := serve(); code != 0 {
		t.Fatalf("%d %s", code, errs)
	}
}

func TestAPersonCanCommit(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bad" {
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer api.Close()
	cfg, _, _ := live(t, `
operations:
  good: { request: { method: POST, url: "`+api.URL+`/good" } }
  bad: { request: { method: POST, url: "`+api.URL+`/bad" } }
`)
	id := post(t, cfg, "/v1/transactions", `{}`)["id"].(string)
	post(t, cfg, "/v1/transactions/"+id+"/operations", `{"id":"g","operation":"good"}`)
	post(t, cfg, "/v1/transactions/"+id+"/operations", `{"id":"b1","operation":"bad"}`)
	if code, _, errs := run(t, "commit", id, "--config", cfg); code != 1 || !strings.Contains(errs, "b1") {
		t.Fatalf("%d %s", code, errs)
	}
	if code, out, errs := run(t, "commit", id, "--accept-failed", "b1", "--config", cfg); code != 0 || !strings.Contains(out, "COMPLETED") || !strings.Contains(errs, "acting as ops") {
		t.Fatalf("%d %s%s", code, out, errs)
	}
}

func TestCleanShowsHiddenCharacters(t *testing.T) {
	for in, want := range map[string]string{"pay \u202e005": "pay ?005", "a\u200bb": "a?b", "a\x1b[2J": "a?[2J", "çığ 東京": "çığ 東京"} {
		if got := service.Clean(in); got != want {
			t.Errorf("%q became %q, want %q", in, got, want)
		}
	}
}

func TestStopCommand(t *testing.T) {
	t.Setenv("MG_TEST_TOKEN", "other-other-other-other")
	cfg, _, _ := liveWith(t, "operations:\n  a: { request: { method: POST, url: \"http://127.0.0.1:1/a\" } }\n",
		"  - { name: \"team/bot 1?\", role: agent, token: \"env:MG_TEST_TOKEN\" }\n")
	id := post(t, cfg, "/v1/transactions", `{}`)["id"].(string)

	ok := func(want string, args ...string) {
		t.Helper()
		code, out, errs := run(t, append(args, "--config", cfg)...)
		if code != 0 || out != want+"\n" || !strings.Contains(errs, "acting as ops") {
			t.Fatalf("%v: %d %q %s", args, code, out, errs)
		}
	}
	ok("Stopped bot. Calls still in progress: 0.", "stop", "bot", "--reason", "odd refunds")
	var out string
	for range 200 {
		if _, out, _ = run(t, "list", "--config", cfg); strings.Contains(out, "stopped by ops") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(out, id) || !strings.Contains(out, "stopped by ops") {
		t.Fatal(out)
	}
	ok("Started bot.", "start", "bot")
	ok("Stopped team/bot 1?. Calls still in progress: 0.", "stop", "team/bot 1?")
	ok("Started team/bot 1?.", "start", "team/bot 1?")
	ok("Stopped all clients. Calls still in progress: 0.", "stop", "--all")
	ok("Lifted the stop of all clients. Clients stopped by name stay stopped.", "start", "--all")

	if code, _, errs := run(t, "start", "bot", "--config", cfg); code != 1 || !strings.Contains(errs, "not stopped") {
		t.Fatalf("%d %s", code, errs)
	}
	for _, args := range [][]string{{"stop"}, {"start"}, {"stop", "bot", "--all"}, {"start", "bot", "--all"}, {"stop", "a", "b"}, {"start", "bot", "--reason", "x"}} {
		if code, _, errs := run(t, append(args, "--config", cfg)...); code != 2 {
			t.Errorf("%v: %d %s", args, code, errs)
		}
	}
}

const limitsCatalog = `
operations:
  payment.refund:
    input: { properties: { amount: { type: number } } }
    request: { method: POST, url: https://x.test }
    check: { operation: payment.find, found: output.id, settle: 5s }
  payment.find:
    effect: none
    request: { method: GET, url: https://x.test }
    output: { id: "${response.id}" }
  ticket.create:
    request: { method: POST, url: https://x.test }
  order.make:
    input:
      properties:
        amount: { type: number }
        note: { type: string }
        meta: { type: object, properties: { n: { type: integer } } }
        lines: { type: array, items: { type: object, properties: { price: { type: number } } } }
        counts: { type: array, items: { type: array, items: { type: integer } } }
        extra: { type: object }
        tip: { type: [number, "null"] }
        label: { type: [string, "null"] }
    request: { method: POST, url: https://x.test }
`

func TestBadLimits(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "makegood.yaml")
	write(t, filepath.Join(dir, "catalog.yaml"), limitsCatalog)
	write(t, filepath.Join(dir, "a.token"), "aaaaaaaaaaaaaaaaaaaa\n")
	agent := func(role, limits string) string {
		return "clients:\n  - name: spender\n    role: " + role + "\n    token: file:a.token\n    daily_limits:" + limits + "\n"
	}
	item := func(s string) string { return agent("agent", " [{ "+s+" }]") }
	const ops = "operations: [payment.refund], "
	for name, tc := range map[string]struct{ yaml, want string }{
		"operator":         {agent("operator", " [{ "+ops+"runs: 1 }]"), "only for role agent"},
		"no operations":    {item("runs: 1"), "operations"},
		"empty operations": {item("operations: [], runs: 1"), "operations"},
		"no match":         {item("operations: [\"nope.*\"], runs: 1"), "no operation in the catalog matches"},
		"empty pattern":    {item("operations: [\"\"], runs: 1"), "no operation in the catalog matches"},
		"neither":          {item("operations: [payment.refund]"), "runs or sum"},
		"runs 0":           {item(ops + "runs: 0"), "at least 1"},
		"runs -1":          {item(ops + "runs: -1"), "at least 1"},
		"sum 0":            {item(ops + "sum: { input.amount: 0 }"), "more than 0"},
		"sum -5":           {item(ops + "sum: { input.amount: -5 }"), "more than 0"},
		"sum inf":          {item(ops + "sum: { input.amount: .inf }"), "more than 0"},
		"sum nan":          {item(ops + "sum: { input.amount: .nan }"), "more than 0"},
		"empty sum":        {item(ops + "runs: 1, sum: {}"), "sum is empty"},
		"no input prefix":  {item(ops + "sum: { amount: 5 }"), "must start with input."},
		"undeclared field": {item("operations: [\"*\"], sum: { input.amount: 5 }"), "ticket.create needs a number at input.amount"},
		"past a number":    {item("operations: [order.make], sum: { input.amount.value: 5 }"), "order.make needs a number at input.amount.value"},
		"empty part":       {item("operations: [order.make], sum: { input.amount.: 5 }"), "order.make needs a number at input.amount."},
		"string field":     {item("operations: [order.make], sum: { input.note: 5 }"), "order.make needs a number at input.note"},
		"object field":     {item("operations: [order.make], sum: { input.meta: 5 }"), "order.make needs a number at input.meta"},
		"string list type": {item("operations: [order.make], sum: { input.label: 5 }"), "order.make needs a number at input.label"},
		"null key":         {item(ops + "runs: 1, ~: 2, sum: "), "without a value"},
		"empty list":       {agent("agent", " []"), "daily_limits is empty"},
		"null limits":      {agent("agent", ""), "without a value"},
		"null item":        {agent("agent", "\n      - # nothing\n      - { "+ops+"runs: 1 }"), "without a value"},
		"null operations":  {item("operations: , runs: 1"), "without a value"},
		"null pattern":     {item("operations: [payment.refund, ~], runs: 1"), "without a value"},
		"null runs":        {item(ops + "runs: , sum: { input.amount: 5 }"), "without a value"},
		"null sum":         {item(ops + "runs: 1, sum: "), "without a value"},
		"null sum value":   {item(ops + "runs: 1, sum: { input.amount: }"), "without a value"},
		"unknown key":      {item(ops + "runs: 1, rnus: 2"), "rnus"},
	} {
		write(t, cfg, tc.yaml)
		code, _, errs := run(t, "validate", "--config", cfg)
		named := strings.Contains(errs, "spender") || name == "unknown key"
		if code != 1 || !named || !strings.Contains(errs, tc.want) {
			t.Errorf("%s: %d %s", name, code, errs)
		}
	}

	// The hidden payment.find has no amount and does not stand in the way.
	write(t, cfg, item("operations: [\"payment.*\"], runs: 3, sum: { input.amount: 500 }")+
		"  - { name: free, role: operator, token: \"file:o.token\" }\n")
	write(t, filepath.Join(dir, "o.token"), "operator-operator-operator\n")
	if code, _, errs := run(t, "validate", "--config", cfg); code != 0 {
		t.Fatal(errs)
	}
	for _, field := range []string{"input.lines.price", "input.counts", "input.meta.n", "input.extra.any.thing", "input.tip"} {
		write(t, cfg, item("operations: [order.make], sum: { "+field+": 5 }"))
		if code, _, errs := run(t, "validate", "--config", cfg); code != 0 {
			t.Errorf("%s: %s", field, errs)
		}
	}
	write(t, cfg, item("operations: [\"payment.*\"], runs: 3, sum: { input.amount: 500 }"))
	c, err := loadConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]engine.Limit{"spender": {{Operations: []string{"payment.*"}, Runs: 3, Sum: map[string]float64{"input.amount": 500}}}}
	if got := c.limits(); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
}
