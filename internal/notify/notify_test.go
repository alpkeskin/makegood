package notify

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/store"
)

type world struct {
	t     *testing.T
	st    *store.Store
	now   time.Time
	code  int
	got   []Message
	heads []http.Header
	raw   []string
	url   string
}

func newWorld(t *testing.T) *world {
	st, err := store.Open(filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w := &world{t: t, st: st, now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), code: 200}
	s := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if w.code == 200 {
			var m Message
			_ = json.Unmarshal(b, &m)
			w.got, w.raw, w.heads = append(w.got, m), append(w.raw, string(b)), append(w.heads, r.Header)
		}
		rw.WriteHeader(w.code)
	}))
	t.Cleanup(s.Close)
	w.url = s.URL + "/secret-path"
	return w
}

func (w *world) start(c Channel) *Notifier {
	w.t.Helper()
	c.Name, c.URL = "ops", w.url
	n, err := New(w.st, "https://mg.test", []Channel{c}, func() time.Time { return w.now }, slog.New(slog.DiscardHandler))
	if err != nil {
		w.t.Fatal(err)
	}
	return n
}

func (w *world) pass(n *Notifier) {
	w.t.Helper()
	if err := n.pass(context.Background(), n.channels[0]); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) save(tx *engine.Transaction, save func(*engine.Transaction, []engine.Event, time.Time) error) {
	w.t.Helper()
	plan := engine.Decide(tx, w.now, func(_ *engine.Transaction, op *engine.Operation) error { op.NeedsApproval = true; return nil })
	if err := save(tx, tx.TakeEvents(), plan.WakeAt); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) ask(id, operation string) *engine.Transaction {
	w.t.Helper()
	tx, err := engine.New(id, engine.Options{Key: "task-" + id, Owner: "bot"}, []engine.Operation{
		{ID: "r", Name: operation, Input: json.RawMessage(`{"card":"4242"}`), Policy: engine.Policy{Effect: engine.Irreversible}}}, w.now)
	if err != nil {
		w.t.Fatal(err)
	}
	w.save(tx, w.st.Create)
	return tx
}

func TestQuestionsArriveOnce(t *testing.T) {
	w := newWorld(t)
	w.ask("old", "payment.refund") // before the channel existed
	n := w.start(Channel{Type: "webhook", Secret: "s3cret", Operations: []string{"payment.*"}})
	w.pass(n)
	w.ask("a", "payment.refund")
	w.ask("b", "payment.refund")
	w.ask("c", "mail.send") // for someone else
	w.pass(n)
	w.pass(n)
	w.pass(w.start(Channel{Type: "webhook"})) // after a restart
	if len(w.got) != 1 || len(w.got[0].Questions) != 2 {
		t.Fatalf("%+v", w.got)
	}
	q := w.got[0].Questions[0]
	if q.Kind != "approval" || q.Operation != "payment.refund" || q.Client != "bot" || q.Link != "https://mg.test/transactions/"+q.TransactionID {
		t.Errorf("%+v", q)
	}
	if strings.Contains(w.raw[0], "4242") {
		t.Error("the input left the machine")
	}
	at, sum, _ := strings.Cut(strings.TrimPrefix(w.heads[0].Get("Makegood-Signature"), "t="), ",v1=")
	mac := hmac.New(sha256.New, []byte("s3cret"))
	mac.Write([]byte(at + "." + w.raw[0]))
	if sum != hex.EncodeToString(mac.Sum(nil)) {
		t.Errorf("signature %v", w.heads[0])
	}
}

func TestFailuresAreTriedAgain(t *testing.T) {
	w := newWorld(t)
	n := w.start(Channel{Type: "webhook"})
	w.code = 500
	a := w.ask("a", "payment.refund")
	w.ask("b", "payment.refund")
	w.pass(n)
	s := n.Status()[0]
	if s.Failures != 1 || !strings.Contains(s.Error, "500") || strings.Contains(s.Error, "secret-path") {
		t.Errorf("%+v", s)
	}
	w.code = 200
	w.pass(n)
	if len(w.got) != 0 {
		t.Fatal("it did not wait")
	}
	// Someone answers in the meantime; makegood restarts.
	if err := engine.Reject(a, "r", "", "alice", w.now); err != nil {
		t.Fatal(err)
	}
	w.save(a, w.st.Save)
	w.now = w.now.Add(time.Minute)
	n = w.start(Channel{Type: "webhook"})
	w.pass(n)
	if len(w.got) != 1 || len(w.got[0].Questions) != 1 || w.got[0].Questions[0].TransactionID != "b" {
		t.Fatalf("%+v", w.got)
	}
	if s := n.Status()[0]; s.Failures != 0 || s.Error != "" || s.DeliveredAt.IsZero() {
		t.Errorf("%+v", s)
	}
}

func TestUnreachableDoesNotShowTheAddress(t *testing.T) {
	w := newWorld(t)
	w.url = "http://127.0.0.1:1/secret-path"
	n := w.start(Channel{Type: "slack"})
	if err := n.Test(context.Background(), "ops"); err == nil || strings.Contains(err.Error(), "secret-path") {
		t.Error(err)
	}
}

func TestReminders(t *testing.T) {
	w := newWorld(t)
	n := w.start(Channel{Type: "webhook", RemindAfter: time.Hour})
	w.ask("a", "payment.refund")
	start := w.now
	count := func(after time.Duration) int {
		t.Helper()
		w.now = start.Add(after)
		w.pass(n)
		return len(w.got)
	}
	for _, step := range []struct {
		after time.Duration
		want  int
	}{{0, 1}, {59 * time.Minute, 1}, {61 * time.Minute, 2}, {90 * time.Minute, 2}, {119 * time.Minute, 2}, {121 * time.Minute, 3}, {5 * time.Hour, 4}} {
		if got := count(step.after); got != step.want {
			t.Fatalf("after %v there are %d messages, want %d", step.after, got, step.want)
		}
	}
	if w.got[1].Type != "reminder" {
		t.Errorf("%+v", w.got[1])
	}
}

func TestSlackText(t *testing.T) {
	w := newWorld(t)
	n := w.start(Channel{Type: "slack"})
	tx, err := engine.New("a", engine.Options{Key: "<!channel> & \u202ex", Owner: "bot"}, []engine.Operation{{ID: "r", Name: "payment.refund"}}, w.now)
	if err != nil {
		t.Fatal(err)
	}
	w.save(tx, w.st.Create)
	w.pass(n)
	var body struct{ Text string }
	_ = json.Unmarshal([]byte(w.raw[0]), &body)
	if want := "*1 question waits for a person*\n<https://mg.test/transactions/a|Approve payment.refund>: &lt;!channel&gt; &amp; ?x, started by bot"; body.Text != want {
		t.Errorf("%q", body.Text)
	}
}

func TestMail(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	seen := make(chan string, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		in := bufio.NewReader(conn)
		var all strings.Builder
		fmt.Fprint(conn, "220 test\r\n")
		for data := false; ; {
			line, err := in.ReadString('\n')
			if err != nil {
				break
			}
			all.WriteString(line)
			switch {
			case data && line == ".\r\n":
				data = false
				fmt.Fprint(conn, "250 ok\r\n")
			case data:
			case line == "DATA\r\n":
				data = true
				fmt.Fprint(conn, "354 go\r\n")
			case line == "QUIT\r\n":
				fmt.Fprint(conn, "221 bye\r\n")
				seen <- all.String()
				return
			default:
				fmt.Fprint(conn, "250 ok\r\n")
			}
		}
	}()
	c := &channel{Channel: Channel{Type: "email", SMTP: l.Addr().String(), From: "mg@example.com", To: []string{"a@example.com", "b@example.com"}}}
	m := Message{Type: "questions", Questions: []Question{{Kind: "approval", Operation: "payment.refund", Task: "görev", Client: "bot", Link: "https://mg.test/transactions/a"}}}
	if err := c.send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	mail := <-seen
	for _, want := range []string{"RCPT TO:<a@example.com>", "RCPT TO:<b@example.com>", "Subject: makegood: 1 question waits for a person\r\n"} {
		if !strings.Contains(mail, want) {
			t.Errorf("%q is missing in %s", want, mail)
		}
	}
	_, rest, _ := strings.Cut(mail, "\r\n\r\n")
	body, _, _ := strings.Cut(rest, "\r\n.\r\n")
	text, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(body, "\r\n", ""))
	if err != nil || !strings.Contains(string(text), "Approve payment.refund: görev, started by bot\r\nhttps://mg.test/transactions/a") {
		t.Errorf("%q %v", text, err)
	}
}
