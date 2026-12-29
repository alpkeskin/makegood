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
	"sync"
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
  listed:
    effect: irreversible
    input: { required: [payment], properties: { payment: { type: string } } }
    request: { method: POST, url: "API/refunds", json: { payment: "${input.payment}" } }
    output: { id: "${response.id}" }
    check:
      operation: all
      input: { after: "${sent.after}", before: "${sent.before}" }
      list: { items: output.items, more: output.more, match: { payment: "${input.payment}" }, output: { id: id } }
      found: output.id
      settle: 300ms
  all:
    effect: none
    input: { properties: { after: {}, before: {} } }
    request: { method: GET, url: "API/refunds/all" }
    output: { items: "${response.items}", more: "${response.more}" }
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

const (
	agent    = "a-token-for-the-tests"
	operator = "o-token-for-the-tests"
)

type world struct {
	t       *testing.T
	api     *fakeapi.API
	dir     string
	addr    string
	limited bool
	ended   <-chan struct{} // of the latest process
	release func()          // lets the API answer about the target "hold"
}

// newWorld takes the daily limits of the agent as they stand in the
// configuration, or "" for none.
func newWorld(t *testing.T, limits string) *world {
	t.Helper()
	released := make(chan struct{})
	w := &world{t: t, api: fakeapi.New(), dir: t.TempDir(), limited: limits != "", release: sync.OnceFunc(func() { close(released) })}
	w.api.Applied = func(_, target string) {
		if target == "hold" {
			<-released
		}
	}
	s := httptest.NewServer(w.api)
	t.Cleanup(func() {
		w.release()
		s.Close()
	})
	if limits != "" {
		limits = ", daily_limits: " + limits
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	w.addr = l.Addr().String()
	l.Close()
	files := map[string]string{
		"makegood.yaml": "listen: " + w.addr + "\nclients:\n  - { name: a, role: agent, token: \"file:t\"" + limits + " }\n  - { name: o, role: operator, token: \"file:o\" }\n",
		"t":             agent + "\n",
		"o":             operator + "\n",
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
// The test fails if it ends in any other way, such as a panic.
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
	w.ended = done
	go func() {
		_ = cmd.Wait()
		// Windows does not say how a process ended.
		if how := cmd.ProcessState.String(); how != "signal: killed" && runtime.GOOS != "windows" {
			w.t.Errorf("the program was not killed but ended by itself: %s", how)
		}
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

// wasKilled ends the test if a process that is gone was not killed.
func (w *world) wasKilled() {
	w.t.Helper()
	if w.t.Failed() {
		w.t.FailNow()
	}
}

// send returns the reply, which may be a refusal. An error means that there was
// none.
func (w *world) send(token, method, path, body string) (map[string]any, error) {
	req, _ := http.NewRequest(method, "http://"+w.addr+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := (&http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var v map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// refusal is the code of a reply that is a refusal, else "".
func refusal(v map[string]any) string {
	e, _ := v["error"].(map[string]any)
	code, _ := e["code"].(string)
	return code
}

// ask sends until there is a reply, and starts the program again if it died. The
// reply must be the refusal with the code want, or none if want is "".
func (w *world) ask(token, method, path, body, want string) map[string]any {
	w.t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		if v, err := w.send(token, method, path, body); err == nil {
			if refusal(v) != want {
				w.t.Fatalf("%s %s: %v, want refusal %q", method, path, v, want)
			}
			return v
		}
		select {
		case <-w.ended:
			w.wasKilled()
			w.start(0)
		case <-deadline:
			w.t.Fatalf("no reply to %s %s", method, path)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// until asks for a transaction until it is as it should be.
func (w *world) until(id, what string, ok func(state string, ops []string) bool) {
	w.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		tx := w.ask(agent, "GET", "/v1/transactions/"+id, "", "")
		var ops []string
		list, _ := tx["operations"].([]any)
		for _, op := range list {
			ops = append(ops, op.(map[string]any)["state"].(string))
		}
		if ok(tx["state"].(string), ops) {
			return
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("not %s: %v", what, tx)
		}
	}
}

// stopped reports whether GET /v1/clients shows a stop of the agent.
func (w *world) stopped() bool {
	w.t.Helper()
	return theAgent(w.ask(operator, "GET", "/v1/clients", "", ""))["stopped"] != nil
}

// theAgent takes the agent, who is the first client, from GET /v1/clients.
func theAgent(page map[string]any) map[string]any {
	return page["clients"].([]any)[0].(map[string]any)
}

func runsUsed(page map[string]any) int {
	return int(theAgent(page)["limits"].([]any)[0].(map[string]any)["runs_used"].(float64))
}

// drive submits the transaction, like an agent that tries again after a lost
// connection, and follows it until it rests or the program dies.
func (w *world) drive(body string, ended <-chan struct{}) (state string, crashed bool) {
	deadline := time.After(20 * time.Second)
	id := ""
	for {
		select {
		case <-ended:
			w.wasKilled()
			return "", true
		case <-deadline:
			w.t.Fatalf("still %s", state)
		case <-time.After(20 * time.Millisecond):
		}
		if w.limited {
			happened := w.api.Count("refund", "p1") + w.api.Count("ticket", "p1")
			if page, err := w.send(operator, "GET", "/v1/clients", ""); err == nil && happened > 0 && runsUsed(page) == 0 {
				w.t.Fatal("something happened that does not count towards the limit")
			}
		}
		var tx map[string]any
		var err error
		if id == "" {
			if tx, err = w.send(agent, "POST", "/v1/transactions", body); err == nil && refusal(tx) == "" {
				id = tx["id"].(string)
			}
		} else {
			tx, err = w.send(agent, "GET", "/v1/transactions/"+id, "")
		}
		if err != nil {
			continue
		}
		if refusal(tx) != "" {
			w.t.Fatal(tx)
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
		body   string
		check  func(w *world, state string) string
		limits string
	}{
		"completes": {
			`{"key":"k","operations":[{"id":"r","operation":"refund","input":{"payment":"p1"}},{"id":"t","operation":"ticket","input":{"title":"x"},"depends_on":["r"]}]}`,
			func(w *world, state string) string {
				if r, tk := w.api.Count("refund", "p1"), w.api.Count("ticket", "x"); state != "COMPLETED" || r != 1 || tk != 1 {
					return fmt.Sprintf("%s with %d refunds and %d tickets", state, r, tk)
				}
				return ""
			}, ""},
		"found in a list": {
			`{"key":"k","operations":[{"id":"r1","operation":"listed","input":{"payment":"p1"}},{"id":"r2","operation":"listed","input":{"payment":"p2"},"depends_on":["r1"]}]}`,
			func(w *world, state string) string {
				if p1, p2 := w.api.Count("refund", "p1"), w.api.Count("refund", "p2"); state != "COMPLETED" || p1 != 1 || p2 != 1 {
					return fmt.Sprintf("%s with %d and %d refunds", state, p1, p2)
				}
				return ""
			}, ""},
		"compensates": {
			`{"key":"k","operations":[{"id":"t","operation":"ticket","input":{"title":"x"}},{"id":"e","operation":"email","input":{"to":"refuse"},"depends_on":["t"]}]}`,
			func(w *world, state string) string {
				made, closed := w.api.Count("ticket", "x"), w.api.Count("closed", "ticket_1")
				// If the refusal itself was lost, nobody knows about the e-mail and a person decides.
				if made != 1 || state == "COMPENSATED" && closed == 0 || state != "COMPENSATED" && state != "REQUIRES_ATTENTION" {
					return fmt.Sprintf("%s with %d tickets, closed %d times", state, made, closed)
				}
				return ""
			}, ""},
		"cannot find out": {
			`{"key":"k","operations":[{"id":"e","operation":"email","input":{"to":"ann"}}]}`,
			func(w *world, state string) string {
				sent := w.api.Count("email", "ann")
				if sent > 1 || state == "COMPLETED" && sent != 1 || state != "COMPLETED" && state != "REQUIRES_ATTENTION" {
					return fmt.Sprintf("%s with %d e-mails", state, sent)
				}
				return ""
			}, ""},
		// The first refund cannot be undone, so a person decides about it.
		"limit reached, cannot undo": {
			`{"key":"k","operations":[{"id":"r1","operation":"refund","input":{"payment":"p1"}},{"id":"r2","operation":"refund","input":{"payment":"p2"},"depends_on":["r1"]}]}`,
			func(w *world, state string) string {
				used := runsUsed(w.ask(operator, "GET", "/v1/clients", "", ""))
				if p1, p2 := w.api.Count("refund", "p1"), w.api.Count("refund", "p2"); state != "REQUIRES_ATTENTION" || p1 != 1 || p2 != 0 || used != 1 {
					return fmt.Sprintf("%s with %d and %d refunds, %d counted", state, p1, p2, used)
				}
				return ""
			}, "[{ operations: [refund], runs: 1 }]"},
		"limit reached, compensates": {
			`{"key":"k","operations":[{"id":"t1","operation":"ticket","input":{"title":"p1"}},{"id":"t2","operation":"ticket","input":{"title":"p2"},"depends_on":["t1"]}]}`,
			func(w *world, state string) string {
				used := runsUsed(w.ask(operator, "GET", "/v1/clients", "", ""))
				p1, p2, closed := w.api.Count("ticket", "p1"), w.api.Count("ticket", "p2"), w.api.Count("closed", "ticket_1")
				// Undoing gives nothing back.
				if state != "COMPENSATED" || p1 != 1 || p2 != 0 || closed == 0 || used != 1 {
					return fmt.Sprintf("%s with %d and %d tickets, closed %d times, %d counted", state, p1, p2, closed, used)
				}
				return ""
			}, "[{ operations: [ticket], runs: 1 }]"},
	} {
		t.Run(name, func(t *testing.T) {
			states := map[string]int{}
			points := 0
			for at := 1; ; at++ {
				if at > 100 {
					t.Fatal("the program never finished without a crash")
				}
				// The program uses the real clock, and at midnight the limit starts again.
				if now := time.Now().UTC(); tc.limits != "" && now.Add(2*time.Minute).Day() != now.Day() {
					t.Skip("too close to 00:00 UTC")
				}
				w := newWorld(t, tc.limits)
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

func TestKilledWhileStopping(t *testing.T) {
	// How often a request was not answered, by whether the agent was stopped after
	// the restart, and how often the program died later, after the answer.
	type deaths struct {
		unanswered map[bool]int
		later      int
	}
	stop, start := deaths{unanswered: map[bool]int{}}, deaths{unanswered: map[bool]int{}}
	points := 0
	for crashed := true; crashed; {
		at := points + 1
		if at > 100 {
			t.Fatal("the program never finished without a crash")
		}
		if !t.Run(fmt.Sprint(at), func(t *testing.T) {
			w := newWorld(t, "")
			_, ended := w.start(at)
			died := func() bool {
				select {
				case <-ended:
					return true
				default:
					return false
				}
			}
			open := w.ask(agent, "POST", "/v1/transactions", `{"key":"open"}`, "")["id"].(string)
			submitted := w.ask(agent, "POST", "/v1/transactions", `{"key":"k","operations":[{"id":"t1","operation":"ticket","input":{"title":"hold"}},{"id":"t2","operation":"ticket","input":{"title":"next"},"depends_on":["t1"]}]}`, "")["id"].(string)
			w.until(submitted, "calling", func(string, []string) bool { return w.api.Count("ticket", "hold") == 1 })

			// change stops or starts the agent and reports whether the first process
			// answered. If it died instead, both outcomes are fine, and we ask again.
			change := func(path string, stopped bool, d *deaths) (answered bool) {
				t.Helper()
				if died() {
					w.ask(operator, "POST", path, `{}`, "")
					return false
				}
				v, err := w.send(operator, "POST", path, `{}`)
				if err != nil {
					got := w.stopped()
					if d.unanswered[got]++; got != stopped {
						w.ask(operator, "POST", path, `{}`, "")
					}
				} else if refusal(v) != "" {
					t.Fatalf("%s: %v", path, v)
				}
				return err == nil
			}
			waiting := func(state string, _ []string) bool { return state == "WAITING" }
			work := `{"id":"w","operation":"ticket","input":{"title":"work"}}`

			answered := change("/v1/clients/a/stop", true, &stop)
			w.until(open, "held", waiting)
			w.until(submitted, "held", waiting)
			w.release()
			w.until(submitted, "holding the next operation", func(state string, ops []string) bool {
				return state == "WAITING" && ops[0] != "RUNNING" && ops[1] == "PENDING"
			})
			w.ask(agent, "POST", "/v1/transactions/"+open+"/operations", work, "stopped")
			if !w.stopped() {
				t.Fatal("the stop is gone")
			}
			if n := w.api.Count("ticket", "next") + w.api.Count("ticket", "work"); n != 0 {
				t.Fatalf("%d new tickets during the stop", n)
			}
			if answered && died() {
				stop.later++
			}

			answered = change("/v1/clients/a/start", false, &start)
			w.until(submitted, "completed", func(state string, _ []string) bool { return state == "COMPLETED" })
			w.ask(agent, "POST", "/v1/transactions/"+open+"/operations", work, "")
			w.until(open, "working", func(_ string, ops []string) bool { return len(ops) == 1 && ops[0] == "SUCCEEDED" })
			for _, title := range []string{"hold", "next", "work"} {
				if n := w.api.Count("ticket", title); n != 1 {
					t.Fatalf("%d tickets %q", n, title)
				}
			}
			if w.stopped() {
				t.Fatal("stopped again after the start")
			}
			if crashed = died(); crashed {
				points++
				if answered {
					start.later++
				}
			}
		}) {
			return
		}
	}
	t.Logf("killed at %d points, around the stop %+v, around the start %+v", points, stop, start)
	for _, d := range []deaths{stop, start} {
		if d.unanswered[true] == 0 || d.unanswered[false] == 0 || d.later == 0 {
			t.Fatal("the program was not killed before and after the save of a stop and of a start, and after both answers")
		}
	}
}

func TestSecondProcessIsRefused(t *testing.T) {
	w := newWorld(t, "")
	_, ended := w.start(0)
	w.drive(`{"operations":[{"id":"e","operation":"email","input":{"to":"ann"}}]}`, ended)
	out, err := exec.Command(binary, "serve", "--config", filepath.Join(w.dir, "makegood.yaml")).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "already in use") {
		t.Fatalf("%v %s", err, out)
	}
}
