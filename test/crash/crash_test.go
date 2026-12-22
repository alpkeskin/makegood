// Package crash kills the real program at every moment that matters and checks
// what is left behind.
package crash

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/alpkeskin/makegood/internal/fakeapi"
	"github.com/alpkeskin/makegood/internal/testpg"
)

var binary string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "makegood-crash")
	if err != nil {
		panic(err)
	}
	binary = filepath.Join(dir, "makegood")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if out, err := exec.Command("go", "build", "-tags", "crashtest", "-o", binary, "../../cmd/makegood").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build: %v\n%s", err, out)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

const catalog = `
operations:
  refund:
    effect: irreversible
    input: { required: [payment], properties: { payment: { type: string } } }
    request: { method: POST, url: "API/refunds", json: { payment: "${input.payment}" } }
    output: { id: "${response.id}" }
    check: { operation: find, input: { payment: "${input.payment}" }, found: output.id, settle: 300ms }
    unique: "${input.payment}"
  find:
    effect: none
    input: { required: [payment], properties: { payment: { type: string } } }
    request: { method: GET, url: "API/refunds?payment=${input.payment}" }
    output: { id: "${response.items.0.id}" }
  ticket:
    effect: compensatable
    input: { required: [title], properties: { title: { type: string } } }
    request: { method: POST, url: "API/tickets", json: { title: "${input.title}" } }
    output: { id: "${response.id}" }
    idempotency: { header: Idempotency-Key, ttl: 1h }
    retry: { initial: 50ms }
    compensate: { operation: close, input: { id: "${output.id}" } }
  close:
    safe_to_repeat: true
    input: { required: [id], properties: { id: { type: string } } }
    request: { method: POST, url: "API/tickets/${input.id}/close" }
    retry: { initial: 50ms }
  email:
    effect: irreversible
    input: { required: [to], properties: { to: { type: string } } }
    request: { method: POST, url: "API/emails", json: { to: "${input.to}" } }
`

type world struct {
	t    *testing.T
	api  *fakeapi.API
	dir  string
	addr string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, api: fakeapi.New(), dir: t.TempDir()}
	s := httptest.NewServer(w.api)
	t.Cleanup(s.Close)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	w.addr = l.Addr().String()
	l.Close()
	files := map[string]string{
		"makegood.yaml": "listen: " + w.addr + "\nclients:\n  - { name: a, role: agent, token: \"file:t\" }\n",
		"t":             "a-token-for-the-tests\n",
		"catalog.yaml":  strings.ReplaceAll(catalog, "API", s.URL),
	}
	if testpg.On() {
		files["db.url"] = testpg.URL(t)
		files["makegood.yaml"] += "database: file:db.url\n"
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(w.dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

// start runs the program. It kills itself at the given crash point; 0 is never.
func (w *world) start(crashAt int) (cmd *exec.Cmd, ended <-chan struct{}) {
	w.t.Helper()
	cmd = exec.Command(binary, "serve", "--config", filepath.Join(w.dir, "makegood.yaml"))
	cmd.Env = append(os.Environ(), fmt.Sprintf("MAKEGOOD_CRASH_AT=%d", crashAt))
	log := &bytes.Buffer{}
	cmd.Stderr = log
	if err := cmd.Start(); err != nil {
		w.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	w.t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-done
		if w.t.Failed() {
			w.t.Logf("server log:\n%s", log)
		}
	})
	return cmd, done
}

func (w *world) send(method, path, body string) (map[string]any, error) {
	req, _ := http.NewRequest(method, "http://"+w.addr+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer a-token-for-the-tests")
	resp, err := (&http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var v map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		w.t.Fatalf("%s %s: %v", method, path, v)
	}
	return v, nil
}

// drive submits the transaction, like an agent that tries again after a lost
// connection, and follows it until it rests or the program dies.
func (w *world) drive(body string, ended <-chan struct{}) (state string, crashed bool) {
	deadline := time.After(20 * time.Second)
	id := ""
	for {
		select {
		case <-ended:
			return "", true
		case <-deadline:
			w.t.Fatalf("still %s", state)
		case <-time.After(20 * time.Millisecond):
		}
		var tx map[string]any
		var err error
		if id == "" {
			if tx, err = w.send("POST", "/v1/transactions", body); err == nil {
				id = tx["id"].(string)
			}
		} else {
			tx, err = w.send("GET", "/v1/transactions/"+id, "")
		}
		if err != nil {
			continue
		}
		switch state = tx["state"].(string); state {
		case "CREATED", "RUNNING", "COMPENSATING":
		default:
			return state, false
		}
	}
}

func TestKilledAtEveryPoint(t *testing.T) {
	for name, tc := range map[string]struct {
		body  string
		check func(w *world, state string) string
	}{
		"completes": {
			`{"key":"k","operations":[{"id":"r","operation":"refund","input":{"payment":"p1"}},{"id":"t","operation":"ticket","input":{"title":"x"},"depends_on":["r"]}]}`,
			func(w *world, state string) string {
				if r, tk := w.api.Count("refund", "p1"), w.api.Count("ticket", "x"); state != "COMPLETED" || r != 1 || tk != 1 {
					return fmt.Sprintf("%s with %d refunds and %d tickets", state, r, tk)
				}
				return ""
			}},
		"compensates": {
			`{"key":"k","operations":[{"id":"t","operation":"ticket","input":{"title":"x"}},{"id":"e","operation":"email","input":{"to":"refuse"},"depends_on":["t"]}]}`,
			func(w *world, state string) string {
				made, closed := w.api.Count("ticket", "x"), w.api.Count("closed", "ticket_1")
				// If the refusal itself was lost, nobody knows about the e-mail and a person decides.
				if made != 1 || state == "COMPENSATED" && closed == 0 || state != "COMPENSATED" && state != "REQUIRES_ATTENTION" {
					return fmt.Sprintf("%s with %d tickets, closed %d times", state, made, closed)
				}
				return ""
			}},
		"cannot find out": {
			`{"key":"k","operations":[{"id":"e","operation":"email","input":{"to":"ann"}}]}`,
			func(w *world, state string) string {
				sent := w.api.Count("email", "ann")
				if sent > 1 || state == "COMPLETED" && sent != 1 || state != "COMPLETED" && state != "REQUIRES_ATTENTION" {
					return fmt.Sprintf("%s with %d e-mails", state, sent)
				}
				return ""
			}},
	} {
		t.Run(name, func(t *testing.T) {
			states := map[string]int{}
			points := 0
			for at := 1; ; at++ {
				if at > 100 {
					t.Fatal("the program never finished without a crash")
				}
				w := newWorld(t)
				_, ended := w.start(at)
				state, crashed := w.drive(tc.body, ended)
				if crashed {
					points++
					// The next process is killed as well, while it recovers.
					_, ended = w.start(2)
					if state, crashed = w.drive(tc.body, ended); crashed {
						_, ended = w.start(0)
						state, _ = w.drive(tc.body, ended)
					}
				}
				if problem := tc.check(w, state); problem != "" {
					t.Fatalf("killed at point %d: %s", at, problem)
				}
				states[state]++
				if !crashed && points < at {
					break
				}
			}
			t.Logf("killed at %d points, ended %v", points, states)
			if points < 4 {
				t.Fatalf("only %d crash points were reached", points)
			}
		})
	}
}

func TestSecondProcessIsRefused(t *testing.T) {
	w := newWorld(t)
	_, ended := w.start(0)
	w.drive(`{"operations":[{"id":"e","operation":"email","input":{"to":"ann"}}]}`, ended)
	out, err := exec.Command(binary, "serve", "--config", filepath.Join(w.dir, "makegood.yaml")).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "already in use") {
		t.Fatalf("%v %s", err, out)
	}
}
