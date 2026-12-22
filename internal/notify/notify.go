// Package notify tells people that a question waits for them. It reads the saved
// events, so nothing is missed when makegood or the other side was down.
package notify

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/service"
	"github.com/alpkeskin/makegood/internal/store"
)

const (
	every     = 2 * time.Second
	lookOld   = time.Minute // how often to look for questions that wait too long
	maxWait   = 5 * time.Minute
	perPass   = 50 // questions in one message
	batchSize = 500
)

// Channel is one place to send messages to.
type Channel struct {
	Name        string
	Type        string // slack or webhook
	URL         string
	Secret      string        // signs what a webhook gets
	Link        string        // where people reach makegood
	Operations  []string      // patterns; empty means all
	RemindAfter time.Duration // zero for never
}

// Question is something only a person can answer.
type Question struct {
	Kind          string    `json:"kind"` // approval or decision
	TransactionID string    `json:"transaction_id"`
	Task          string    `json:"task,omitempty"`
	Client        string    `json:"client"`
	OperationID   string    `json:"operation_id,omitempty"`
	Operation     string    `json:"operation,omitempty"`
	Approvals     int       `json:"approvals,omitempty"` // how many people have to approve, if more than one
	Reason        string    `json:"reason,omitempty"`
	WaitingSince  time.Time `json:"waiting_since,omitzero"`
	Link          string    `json:"link"`
}

type Message struct {
	ID        string     `json:"id"`
	Type      string     `json:"type"` // questions, reminder, findings or test
	Questions []Question `json:"questions"`
	Findings  []Finding  `json:"findings,omitempty"`
}

// Finding is a difference that sweep found between makegood's records and a
// service.
type Finding struct {
	Kind          string `json:"kind"` // still_there, missing, unknown or duplicate
	Operation     string `json:"operation"`
	ResourceID    string `json:"resource_id"`
	OtherID       string `json:"other_id,omitempty"`
	TransactionID string `json:"transaction_id,omitempty"`
	Link          string `json:"link"`
}

type channel struct {
	Channel
	mu     sync.Mutex // for cursor, which Status reads
	cursor store.Cursor
	pos    int64     // read so far without finding anything to send
	looked time.Time // for old questions
	stop   func()    // ends its work and waits for that; nil when it does not run
}

type Notifier struct {
	store    *store.Store
	mu       sync.Mutex // for the two below
	channels []*channel
	ctx      context.Context // nil unless Run works
	now      func() time.Time
	log      *slog.Logger
}

// New takes the webhooks of the configuration. The Slack channels are in the
// database, because admins manage them in the web UI.
func New(st *store.Store, webhooks []Channel, now func() time.Time, log *slog.Logger) (*Notifier, error) {
	n := &Notifier{store: st, now: now, log: log}
	saved, err := st.Channels()
	if err != nil {
		return nil, err
	}
	for _, s := range saved {
		webhooks = append(webhooks, slack(s))
	}
	for _, w := range webhooks {
		if n.find(w.Name) >= 0 {
			return nil, fmt.Errorf("%s is both a Slack channel and a webhook in the configuration; rename the webhook", w.Name)
		}
		c, err := n.load(w)
		if err != nil {
			return nil, err
		}
		n.channels = append(n.channels, c)
	}
	return n, nil
}

func (n *Notifier) load(c Channel) (*channel, error) {
	cursor, err := n.store.Cursor(c.Name)
	return &channel{Channel: c, cursor: cursor, pos: cursor.Seq}, err
}

// Run works until ctx ends. One slow channel does not hold up the others.
func (n *Notifier) Run(ctx context.Context) {
	n.mu.Lock()
	n.ctx = ctx
	for _, c := range n.channels {
		n.launch(c)
	}
	n.mu.Unlock()
	<-ctx.Done()
	n.mu.Lock()
	defer n.mu.Unlock()
	n.ctx = nil
	for _, c := range n.channels {
		c.halt()
	}
}

// launch needs n.mu.
func (n *Notifier) launch(c *channel) {
	if n.ctx == nil {
		return
	}
	ctx, cancel := context.WithCancel(n.ctx)
	done := make(chan struct{})
	c.stop = func() { cancel(); <-done }
	go func() {
		defer close(done)
		tick := time.NewTicker(every)
		defer tick.Stop()
		for ctx.Err() == nil {
			if err := n.pass(ctx, c); err != nil && ctx.Err() == nil {
				n.log.Error("notifications", "channel", c.Name, "error", err)
			}
			select {
			case <-tick.C:
			case <-ctx.Done():
			}
		}
	}()
}

func (c *channel) halt() {
	if c.stop != nil {
		c.stop()
		c.stop = nil
	}
}

type key struct{ tx, op string }

// pass sends what is new and what has waited too long.
func (n *Notifier) pass(ctx context.Context, c *channel) error {
	now := n.now().UTC()
	if now.Before(c.cursor.NextAt) {
		return nil
	}
	asked, pos, err := n.read(c.pos)
	if err != nil {
		return err
	}
	questions, err := n.open(c, asked)
	if err != nil {
		return err
	}
	next := c.cursor
	next.Seq = pos
	switch {
	case len(questions) > 0:
		if !n.deliver(ctx, c, Message{Type: "questions", Questions: questions}, next) {
			return nil
		}
	case c.cursor.Attempts > 0 && len(asked) > 0: // answered before it could be sent
		next.Attempts, next.NextAt, next.Error = 0, time.Time{}, ""
		if err := n.keep(c, next); err != nil {
			return err
		}
	}
	c.pos = pos
	if !n.findings(ctx, c) {
		return nil
	}

	if c.RemindAfter <= 0 || now.Sub(c.looked) < lookOld {
		return nil
	}
	questions, err = n.old(c, now)
	if err != nil {
		return err
	}
	if len(questions) > 0 {
		next := c.cursor
		next.RemindedAt = now
		if !n.deliver(ctx, c, Message{Type: "reminder", Questions: questions}, next) {
			return nil
		}
	}
	c.looked = now
	return nil
}

// findings sends the findings of sweep that opened since the last time. It
// reports false when sending failed.
func (n *Notifier) findings(ctx context.Context, c *channel) bool {
	list, err := n.store.FindingsAfter(c.cursor.FindingSeq, perPass)
	if err != nil || len(list) == 0 {
		if err != nil {
			n.log.Error("notifications", "channel", c.Name, "error", err)
		}
		return err == nil
	}
	var out []Finding
	for _, f := range list {
		if f.State == "open" && (len(c.Operations) == 0 || service.Matches(c.Operations, f.Operation)) {
			out = append(out, Finding{Kind: f.Kind, Operation: f.Operation, ResourceID: service.Clean(f.ResourceID),
				OtherID: service.Clean(f.OtherID), TransactionID: f.TransactionID, Link: c.Link + "/sweep"})
		}
	}
	next := c.cursor
	next.FindingSeq = list[len(list)-1].OpenSeq
	if len(out) == 0 {
		if err := n.keep(c, next); err != nil {
			n.log.Error("notifications", "channel", c.Name, "error", err)
			return false
		}
		return true
	}
	return n.deliver(ctx, c, Message{Type: "findings", Findings: out}, next)
}

// read collects what was asked after an event. It stops early when that is
// enough for one message.
func (n *Notifier) read(pos int64) (asked map[key]bool, next int64, err error) {
	asked = map[key]bool{}
	for {
		events, err := n.store.Events(store.EventFilter{After: pos, Limit: batchSize})
		if err != nil {
			return nil, pos, err
		}
		for _, e := range events {
			if len(asked) >= perPass {
				return asked, pos, nil
			}
			switch e.Type {
			case "operation.approval_required":
				asked[key{e.TransactionID, e.OperationID}] = true
			case "transaction.requires_attention", "transaction.waiting":
				asked[key{e.TransactionID, ""}] = true
			}
			pos = e.Seq
		}
		if len(events) < batchSize {
			return asked, pos, nil
		}
	}
}

// open returns those that nobody has answered yet, for this channel.
func (n *Notifier) open(c *channel, asked map[key]bool) ([]Question, error) {
	var out []Question
	seen := map[string]bool{}
	for k := range asked {
		if seen[k.tx] {
			continue
		}
		seen[k.tx] = true
		tx, err := n.store.Load(k.tx)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, q := range n.questions(c, tx) {
			if asked[key{q.TransactionID, q.OperationID}] {
				out = append(out, q)
			}
		}
	}
	slices.SortFunc(out, func(a, b Question) int { return a.WaitingSince.Compare(b.WaitingSince) })
	return out, nil
}

// old returns the questions that are due for a reminder: one each time
// RemindAfter has passed since they came up.
func (n *Notifier) old(c *channel, now time.Time) ([]Question, error) {
	var out []Question
	for offset := 0; ; offset += batchSize {
		// shortcut: loads every waiting transaction once a minute, add an index on waiting_since when thousands wait.
		list, err := n.store.List(store.ListFilter{States: []engine.TxState{engine.Waiting, engine.RequiresAttention}, Sort: "created", Limit: batchSize, Offset: offset})
		if err != nil {
			return nil, err
		}
		for _, row := range list {
			periods := func(t time.Time) int64 { return int64(max(0, t.Sub(row.WaitingSince)) / c.RemindAfter) }
			if row.WaitingSince.IsZero() || periods(now) <= periods(c.cursor.RemindedAt) {
				continue
			}
			tx, err := n.store.Load(row.ID)
			if err != nil {
				return nil, err
			}
			out = append(out, n.questions(c, tx)...)
		}
		if len(list) < batchSize {
			return out, nil
		}
	}
}

// questions lists what a transaction asks people. A transaction that a person
// paused asks nothing. Inputs stay out, because messages leave this machine.
func (n *Notifier) questions(c *channel, tx *engine.Transaction) (out []Question) {
	if tx.State.Final() {
		return nil
	}
	q := Question{TransactionID: tx.ID, Task: service.Clean(tx.Key), Client: service.Clean(tx.Owner), WaitingSince: tx.WaitingSince,
		Link: c.Link + "/transactions/" + tx.ID}
	mine := func(op engine.Operation) bool {
		return len(c.Operations) == 0 || service.Matches(c.Operations, op.Name)
	}
	for _, op := range tx.Operations {
		if op.State == engine.OpAwaitingApproval && mine(op) {
			q.Kind, q.OperationID, q.Operation, q.Approvals = "approval", op.ID, op.Name, op.Approvals
			out = append(out, q)
		}
	}
	if (tx.State == engine.RequiresAttention || tx.PausedOnFailed) && (len(c.Operations) == 0 || slices.ContainsFunc(tx.Operations, mine)) {
		q.Kind, q.OperationID, q.Operation, q.Approvals, q.Reason = "decision", "", "", 0, service.Clean(tx.Reason)
		out = append(out, q)
	}
	return out
}

// deliver sends a message and moves the cursor to next. After a failure the
// cursor stays, so the same questions are tried again, if still open.
func (n *Notifier) deliver(ctx context.Context, c *channel, m Message, next store.Cursor) bool {
	m.ID = rand.Text()
	if err := c.send(ctx, m); err != nil {
		if ctx.Err() != nil {
			return false // stopping; the next process sends it
		}
		next = c.cursor
		next.Attempts++
		next.Error = err.Error()
		next.NextAt = n.now().UTC().Add(min(maxWait, 5*time.Second<<min(next.Attempts-1, 10)))
		n.log.Warn("notification failed, trying again", "channel", c.Name, "attempt", next.Attempts, "error", err)
		if err := n.keep(c, next); err != nil {
			n.log.Error("notifications", "channel", c.Name, "error", err)
		}
		return false
	}
	next.Attempts, next.NextAt, next.Error, next.DeliveredAt = 0, time.Time{}, "", n.now().UTC()
	if err := n.keep(c, next); err != nil {
		n.log.Error("notification sent, but not recorded; it may come again", "channel", c.Name, "error", err)
	}
	n.log.Info("notification sent", "channel", c.Name, "type", m.Type, "questions", len(m.Questions))
	return true
}

func (n *Notifier) keep(c *channel, next store.Cursor) error {
	c.mu.Lock()
	c.cursor = next
	c.mu.Unlock()
	return n.store.SaveCursor(next)
}

// Status is a channel as admins see it, without its secrets.
type Status struct {
	Name        string    `json:"name"`
	Type        string    `json:"type"`
	Operations  []string  `json:"operations,omitempty"`
	RemindAfter string    `json:"remind_after,omitempty"`
	Link        string    `json:"link"`
	AddressEnd  string    `json:"address_end,omitempty"` // to tell one Slack webhook from another
	DeliveredAt time.Time `json:"delivered_at,omitzero"`
	Failures    int       `json:"failures"` // in a row
	Error       string    `json:"error,omitempty"`
	NextAt      time.Time `json:"next_at,omitzero"`
}

func (c *channel) status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := Status{Name: c.Name, Type: c.Type, Operations: c.Operations, Link: c.Link, DeliveredAt: c.cursor.DeliveredAt,
		Failures: c.cursor.Attempts, Error: c.cursor.Error, NextAt: c.cursor.NextAt}
	if c.Type == "slack" {
		s.AddressEnd = c.URL[max(0, len(c.URL)-4):]
	}
	if c.RemindAfter > 0 {
		s.RemindAfter = c.RemindAfter.String() // 4h0m0s
		if strings.HasSuffix(s.RemindAfter, "m0s") {
			s.RemindAfter = strings.TrimSuffix(s.RemindAfter, "0s")
		}
		if strings.HasSuffix(s.RemindAfter, "h0m") {
			s.RemindAfter = strings.TrimSuffix(s.RemindAfter, "0m")
		}
	}
	return s
}

func (n *Notifier) Status() []Status {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := []Status{}
	for _, c := range n.channels {
		out = append(out, c.status())
	}
	slices.SortFunc(out, func(a, b Status) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// Test sends a message that says it is a test.
func (n *Notifier) Test(ctx context.Context, who service.Identity, name string) error {
	if err := service.OnlyAdmins(who); err != nil {
		return err
	}
	n.mu.Lock()
	i := n.find(name)
	var c Channel
	if i >= 0 {
		c = n.channels[i].Channel
	}
	n.mu.Unlock()
	if i < 0 {
		return refuse("channel_not_found", "there is no channel called "+name)
	}
	if err := c.send(ctx, Message{ID: rand.Text(), Type: "test", Questions: []Question{}}); err != nil {
		return refuse("delivery_failed", "the test message did not arrive: "+err.Error())
	}
	return nil
}
