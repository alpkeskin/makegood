package runner

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/alpkeskin/makegood/internal/catalog"
	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/store"
)

var (
	seeds    = flag.Int("seeds", 500, "how many random histories to run")
	first    = flag.Int("first", 0, "the seed of the first history, so that several processes can share many")
	oneSeed  = flag.Int("seed", -1, "run only this history")
	simKinds = []string{"plain", "safe", "key", "check", "keycheck", "list"}

	approvals, away int // how often a person was asked, and found approved work left behind
	over, late      int // how often a limit refused a change, and failed an operation accepted earlier
	unsure          int // how often a write that happened looked failed
	listed, cutOff  int // how often a list check found the effect, and could not tell
)

// world is the outside: it knows what really happened.
type world struct {
	rng     *rand.Rand
	effects map[string]int
	keys    map[string]time.Time
	when    map[string]time.Time // when an effect first happened
	skew    time.Duration        // how far the clock of the service is off
	late    []landing
}

type landing struct {
	at   time.Time
	key  string
	kind string
}

func kindOf(name string) string {
	parts := strings.Split(name, ".")
	if len(parts) < 2 {
		return ""
	}
	return parts[1]
}

// effectOf drops the number that a retry adds to the key.
func effectOf(key string) string {
	if i := strings.LastIndexByte(key, '.'); key[i+1] >= '0' && key[i+1] <= '9' {
		return key[:i]
	}
	return key
}

func (w *world) land(key, kind string, at time.Time) {
	if strings.Contains(kind, "key") {
		if old, seen := w.keys[key]; seen && time.Since(old) < 24*time.Hour {
			return
		}
		w.keys[key] = time.Now()
	}
	if w.effects[effectOf(key)]++; w.effects[effectOf(key)] == 1 {
		w.when[effectOf(key)] = at.Add(w.skew)
	}
}

// list answers a check that searches: what happened in its time, oldest or
// newest first, sometimes not all of it, and sometimes nothing useful.
func (w *world) list(c catalog.Call) engine.Result {
	var in struct{ After, Before int64 }
	_ = json.Unmarshal(c.Input, &in)
	items := []map[string]any{{"id": "other"}}
	for _, key := range slices.Sorted(maps.Keys(w.when)) {
		if at := w.when[key].Unix(); at < in.After || at > in.Before {
			continue
		}
		ref, undone := strings.CutSuffix(key, ".compensate")
		what := "do "
		if undone {
			what = "undo "
		}
		items = append(items, map[string]any{"id": "1", "ref": what + ref})
	}
	reply := map[string]any{"items": items, "more": false}
	switch n := w.rng.IntN(100); {
	case n < 15:
		reply["items"], reply["more"] = items[:w.rng.IntN(len(items)+1)], true
	case n < 20:
		delete(reply, "items")
	case n < 25: // cut off without saying so
		reply["items"] = items[:w.rng.IntN(len(items)+1)]
		delete(reply, "more")
	}
	raw, _ := json.Marshal(reply)
	found, ok, why := c.Pick(raw, reply, func(v any) bool { return v == nil || v == false })
	if !ok {
		cutOff++
		return engine.Result{Outcome: engine.Unknown, Error: why}
	}
	if found != nil {
		listed++
	}
	return engine.Result{Outcome: engine.Applied, Found: found != nil, Output: json.RawMessage(`{"id":"1"}`)}
}

func (w *world) settle() {
	var rest []landing
	for _, l := range w.late {
		if time.Now().Before(l.at) {
			rest = append(rest, l)
		} else {
			w.land(l.key, l.kind, l.at)
		}
	}
	w.late = rest
}

func (w *world) Do(_ context.Context, c catalog.Call) engine.Result {
	w.settle()
	lost := engine.Result{Outcome: engine.Unknown, Error: "timeout"}
	yes := engine.Result{Outcome: engine.Applied, Output: json.RawMessage(`{"id":"1"}`)}
	var in struct{ Ref, What string }
	_ = json.Unmarshal(c.Input, &in)
	n := w.rng.IntN(100)
	switch c.Def.Name {
	case "read":
		if n < 30 {
			return lost
		}
		return yes
	case "list":
		if n < 15 {
			return lost
		}
		return w.list(c)
	case "find":
		if n < 15 {
			return lost
		}
		key := in.Ref
		if in.What == "undo" {
			key += ".compensate"
		}
		yes.Found = w.effects[key] > 0
		return yes
	}
	kind := kindOf(c.Def.Name)
	switch {
	case n < 50:
		w.land(c.Key, kind, time.Now())
		return yes
	case n < 60:
		return engine.Result{Outcome: engine.NotApplied, Error: "HTTP 429"}
	case n < 68:
		return engine.Result{Outcome: engine.Rejected, Error: "HTTP 400"}
	case n < 78:
		return lost
	case n < 90 || kind == "safe": // safe_to_repeat says nothing about late arrivals
		w.land(c.Key, kind, time.Now())
		return lost
	}
	w.late = append(w.late, landing{time.Now().Add(time.Duration(w.rng.Int64N(int64(2 * time.Minute)))), c.Key, kind})
	return lost
}

// life is the store as one process sees it. After a crash it saves nothing.
type life struct {
	*memStore
	h    *history
	dead bool
}

func (l *life) Create(tx *engine.Transaction, e []engine.Event, due time.Time) error {
	before := l.usage
	err := l.memStore.Create(tx, e, due)
	l.h.checkUsage(tx, before)
	return err
}

func (l *life) Save(tx *engine.Transaction, e []engine.Event, due time.Time) error {
	if l.dead {
		return errors.New("the process is gone")
	}
	before := l.usage
	err := l.memStore.Save(tx, e, due)
	l.h.checkUsage(tx, before)
	return err
}

type history struct {
	t     *testing.T
	seed  int
	rng   *rand.Rand
	w     *world
	mem   *memStore
	store *life
	r     *Runner
	queue []func()

	limits map[string][]engine.Limit

	recording bool // a call's result is being saved; only then may saving fail
	stopping  bool // the same for a stop, or the end of one
	lost      bool // a write happened, but the process was told that it failed
	stopped   bool // the client's work is held
	saved     bool // the stop is certain to outlive the process
}

// fail makes some writes fail, before or after they happened.
func (h *history) fail() (before, after error) {
	switch {
	case h.recording && h.rng.IntN(50) == 0, h.stopping && h.rng.IntN(5) == 0:
	default:
		return nil, nil
	}
	if h.rng.IntN(2) == 0 {
		return errors.New("disk full"), nil
	}
	h.lost = h.recording
	unsure++
	return nil, errors.New("connection lost")
}

func (h *history) fatal(format string, a ...any) {
	h.t.Helper()
	b, _ := json.MarshalIndent(h.tx(), "", " ")
	h.t.Fatalf("seed %d: %s\neffects %v\n%s", h.seed, fmt.Sprintf(format, a...), h.w.effects, b)
}

func (h *history) tx() *engine.Transaction {
	tx, err := h.mem.Load("t")
	if err != nil {
		h.t.Fatal(err)
	}
	return tx
}

func (h *history) boot() {
	h.store = &life{memStore: h.mem, h: h}
	r, err := New(h.store, h.w, time.Now, quiet)
	if err != nil {
		h.t.Fatal(err)
	}
	r.Limits = h.limits
	r.spawn = func(f func()) { h.queue = append(h.queue, f) }
	h.r = r
}

// crash kills the process. Requests on their way may or may not arrive.
func (h *history) crash() {
	h.store.dead = true
	close(h.r.closed)
	for _, f := range h.queue {
		if h.rng.IntN(2) == 0 {
			f()
		}
	}
	h.queue = nil
	h.stopped = h.stopped && h.saved
	time.Sleep(time.Duration(h.rng.Int64N(int64(5 * time.Minute))))
	h.boot()
}

func (h *history) do(change func(*engine.Transaction) error) {
	_, err := h.r.Do("t", change)
	var refused *engine.Error
	if err != nil && !errors.As(err, &refused) && !h.overLimit(err) {
		h.fatal("%v", err)
	}
}

// overLimit reports whether a limit refused a change. Only one that asks for an
// operation that is new, or had failed, may be refused.
func (h *history) overLimit(err error) bool {
	var e *engine.LimitReached
	if h.limits == nil || !errors.As(err, &e) {
		return false
	}
	over++
	tx, err := h.mem.Load("t")
	if errors.Is(err, store.ErrNotFound) {
		return true
	}
	op := tx.Op(e.OperationID)
	return op == nil || op.State == engine.OpFailed
}

func (h *history) randomName() string {
	switch n := h.rng.IntN(12); n {
	case 0:
		return "do.final"
	case 1:
		return "read"
	}
	name := "do." + simKinds[h.rng.IntN(len(simKinds))]
	if u := simKinds[h.rng.IntN(len(simKinds))]; u != "plain" {
		name += "." + u
	}
	return name
}

func (h *history) stop() {
	h.stopping = true
	_, err := h.r.Stop(store.Stop{Client: "a", By: "op", At: time.Now().UTC()})
	h.stopping = false
	if err != nil && !errors.Is(err, ErrStopNotSaved) {
		h.fatal("%v", err)
	}
	h.stopped, h.saved = true, h.saved || err == nil
}

func (h *history) start() {
	if len(h.r.Stops()) == 0 {
		return
	}
	h.stopping = true
	err := h.r.Start("a", "op")
	h.stopping = false
	h.saved = false // after an error nobody knows
	h.stopped = h.stopped && err != nil
}

// sends counts the forward requests of each operation, without the checks.
func sends(tx *engine.Transaction) map[string]int {
	n := map[string]int{}
	for i := range tx.Operations {
		for _, a := range tx.Operations[i].Forward.Attempts {
			if !a.Check {
				n[tx.Operations[i].ID]++
			}
		}
	}
	return n
}

// failed names the failed operations. A commit is refused unless it names them,
// so that nobody commits past a failure they did not see.
func failed(tx *engine.Transaction) (ids []string) {
	for i := range tx.Operations {
		if tx.Operations[i].State == engine.OpFailed {
			ids = append(ids, tx.Operations[i].ID)
		}
	}
	return ids
}

// offered takes every decision shown to people on a copy. None may be refused.
func (h *history) offered() {
	now := time.Now().UTC()
	take := func(what, id string) {
		tx := h.tx()
		var err error
		switch what {
		case "approve":
			err = engine.Approve(tx, id, "op", now)
		case "reject":
			err = engine.Reject(tx, id, "", "op", now)
		case "retry":
			err = engine.RetryOperation(tx, id, "op", now)
		case "commit":
			err = engine.Commit(tx, failed(tx), "op", now)
		case "compensate":
			err = engine.Compensate(tx, "op", now)
		case "pause":
			err = engine.Pause(tx, "op", now)
		case "resume":
			err = engine.Resume(tx, "op", now)
		default:
			err = engine.Resolve(tx, id, what, json.RawMessage(`{"id":"1"}`), "op", now)
		}
		if err != nil {
			h.fatal("%s %s was offered, but refused: %v", what, id, err)
		}
		engine.Decide(tx, now, catalog.Prepare) // panics if this leads nowhere
	}
	tx := h.tx()
	for _, d := range tx.Decisions() {
		take(d, "")
	}
	offers := len(tx.Decisions())
	for i := range tx.Operations {
		for _, d := range tx.OpDecisions(&tx.Operations[i]) {
			take(d, tx.Operations[i].ID)
			offers++
		}
	}
	if tx.State == engine.RequiresAttention && offers == 0 {
		h.fatal("a person is needed, but nothing is offered")
	}
}

// person does what a careful operator would: find out the truth, then say so.
func (h *history) person() {
	time.Sleep(3 * time.Minute)
	h.w.settle()
	if len(h.r.Stops()) > 0 {
		h.start()
		return
	}
	now := time.Now().UTC()
	tx := h.tx()
	truth := func(key string) string {
		if h.w.effects[key] > 0 {
			return engine.ResolvedApplied
		}
		return engine.ResolvedNotApplied
	}
	out := json.RawMessage(`{"id":"1"}`)
	if tx.PausedOnFailed && h.rng.IntN(2) == 0 {
		h.do(func(tx *engine.Transaction) error { return engine.Compensate(tx, "op", now) })
		return
	}
	if tx.Paused && !tx.PausedOnFailed {
		h.do(func(tx *engine.Transaction) error { return engine.Resume(tx, "op", now) })
		return
	}
	if strings.Contains(tx.Reason, "was approved, but") {
		away++
		h.do(func(tx *engine.Transaction) error {
			if h.rng.IntN(2) == 0 {
				return engine.Commit(tx, failed(tx), "op", now)
			}
			return engine.Compensate(tx, "op", now)
		})
		return
	}
	for i := range tx.Operations {
		op := tx.Operations[i]
		key := "t." + op.ID
		h.do(func(tx *engine.Transaction) error {
			switch {
			case op.State == engine.OpAwaitingApproval:
				approvals++
				if h.rng.IntN(4) == 0 {
					return engine.Reject(tx, op.ID, "no", "op", now)
				}
				return engine.Approve(tx, op.ID, "op", now)
			case op.Forward.Stuck:
				return engine.Resolve(tx, op.ID, truth(key), out, "op", now)
			case op.Undo.Stuck:
				return engine.Resolve(tx, op.ID, truth(key+".compensate"), nil, "op", now)
			case tx.PausedOnFailed && op.State == engine.OpFailed:
				return engine.RetryOperation(tx, op.ID, "op", now)
			case op.State == engine.OpCompensationFailed && h.rng.IntN(2) == 0:
				return engine.RetryOperation(tx, op.ID, "op", now)
			case op.State == engine.OpCompensationFailed, op.State == engine.OpSucceeded && op.Name == "do.final" && tx.Stop != "":
				if h.rng.IntN(2) == 0 {
					return engine.Resolve(tx, op.ID, engine.ResolvedKept, nil, "op", now)
				}
				err := engine.Resolve(tx, op.ID, engine.ResolvedCompensated, nil, "op", now)
				if err == nil {
					h.w.effects[key+".compensate"]++
				}
				return err
			}
			return nil
		})
	}
}

func (h *history) run() engine.TxState {
	interactive := h.rng.IntN(3) == 0
	opt := engine.Options{OnFailure: []string{"", engine.Keep, engine.PauseOnFailure}[h.rng.IntN(3)], IdleTimeout: 15 * time.Minute, Owner: "a"}
	if h.rng.IntN(3) == 0 {
		opt.OnCompensationFailure = engine.StopOnFailure
	}
	c := simCatalog(h.t)
	left := 1 + h.rng.IntN(5)
	next := func() engine.Operation {
		id := fmt.Sprintf("o%d", left)
		left--
		name := h.randomName()
		def, _ := c.Get(name)
		def.ApprovalAbove = nil
		if h.rng.IntN(4) == 0 {
			def.ApprovalAbove = map[string]float64{"input.ref": 0} // not a number, so a person decides
		}
		return build(h.t, c, id, name, ref("t."+id))
	}
	var ops []engine.Operation
	for !interactive && left > 0 {
		op := next()
		for _, before := range ops {
			if h.rng.IntN(3) == 0 {
				op.DependsOn = append(op.DependsOn, before.ID)
			}
		}
		ops = append(ops, op)
	}
	tx, err := engine.New("t", opt, ops, time.Now().UTC())
	if err != nil {
		h.t.Fatal(err)
	}
	h.boot()
	if err := h.r.Create(tx); err != nil {
		if !h.overLimit(err) || len(h.mem.rows)+len(h.mem.usage)+len(h.queue) > 0 {
			h.t.Fatalf("seed %d: %v, saved %v, usage %v", h.seed, err, h.mem.rows, h.mem.usage)
		}
		return "" // refused as a whole
	}
	gone := interactive && h.rng.IntN(4) == 0 // the agent will never come back

	sent, wasStopped := sends(h.tx()), false
	for range 2000 {
		tx := h.tx()
		n := sends(tx)
		for i := range tx.Operations {
			op := &tx.Operations[i]
			// One that is being undone may first have to settle what it sent.
			settles := op.Forward.Uncertain && tx.Stop != "" && tx.Stop != engine.Keep
			if wasStopped && h.stopped && n[op.ID] > sent[op.ID] && !settles {
				h.fatal("%s was sent while the client was stopped", op.ID)
			}
		}
		sent, wasStopped = n, h.stopped
		h.w.settle()
		h.offered()
		if tx.State.Final() && len(h.queue) == 0 {
			return tx.State
		}
		now := time.Now().UTC()
		switch n := h.rng.IntN(100); {
		case n < 5:
			h.crash()
		case n < 6:
			h.do(func(tx *engine.Transaction) error { return engine.Cancel(tx, "op", now) })
		case n < 8:
			h.do(func(tx *engine.Transaction) error { return engine.Pause(tx, "op", now) })
		case n < 10:
			h.stop()
		case n < 12:
			h.start()
		case interactive && !gone && n < 34 && left > 0:
			op := next()
			if err := catalog.Prepare(h.tx(), &op); err != nil {
				h.fatal("%v", err)
			}
			op.Prepared = true
			h.do(func(tx *engine.Transaction) error { _, _, err := engine.AddOperation(tx, op, now); return err })
		case interactive && !gone && n < 44 && left == 0:
			h.do(func(tx *engine.Transaction) error { return engine.Commit(tx, failed(tx), "agent", now) })
		case len(h.queue) > 0:
			i := h.rng.IntN(len(h.queue))
			f := h.queue[i]
			h.queue = append(h.queue[:i], h.queue[i+1:]...)
			h.recording = true
			f()
			h.recording = false
			if h.lost { // only a restart settles what was saved but never sent
				h.lost = false
				h.crash()
			}
		default:
			wait := h.r.runDue()
			if len(h.queue) > 0 {
				break
			}
			if s := h.tx().State; s == engine.RequiresAttention || s == engine.Waiting {
				h.person()
			} else {
				time.Sleep(wait)
			}
		}
	}
	h.fatal("did not finish")
	return ""
}

// checkUsage looks at what counts after every write. Only a failed operation
// gives its row back, so a row can never move to another day in one write.
func (h *history) checkUsage(tx *engine.Transaction, before map[string]engine.Reservation) {
	days := map[string]int{}
	for _, r := range h.mem.usage {
		if days[r.Day]++; days[r.Day] > h.limits["a"][0].Runs {
			h.fatal("more runs on %s than the limit of %d", r.Day, h.limits["a"][0].Runs)
		}
	}
	for i := range tx.Operations {
		op := &tx.Operations[i]
		old, had := before["t."+op.ID]
		now, has := h.mem.usage["t."+op.ID]
		if had && (has && now.Day != old.Day || !has && op.State != engine.OpFailed) {
			h.fatal("%s is %s and counted on %s, now on %q", op.ID, op.State, old.Day, now.Day)
		}
	}
}

func (h *history) check(final engine.TxState) {
	time.Sleep(3 * time.Minute)
	h.w.settle() // nothing may arrive after the end and spoil the result
	tx := h.tx()
	effects := 0
	for i := range tx.Operations {
		op := &tx.Operations[i]
		if op.Name == "read" {
			continue
		}
		if strings.Contains(op.Error, "daily limit") {
			late++
		}
		key := "t." + op.ID
		done, undone := h.w.effects[key], h.w.effects[key+".compensate"]
		parts := append(strings.Split(op.Name, "."), "plain")
		if done > 1 && parts[1] != "safe" {
			h.fatal("%s happened %d times", op.ID, done)
		}
		if undone > 1 && parts[2] != "safe" {
			h.fatal("%s was compensated %d times", op.ID, undone)
		}
		want := map[engine.OpState][2]bool{
			engine.OpSucceeded: {true, false}, engine.OpCompensationFailed: {true, false},
			engine.OpCompensated: {true, true}, engine.OpFailed: {false, false}, engine.OpSkipped: {false, false},
		}
		if got := [2]bool{done > 0, undone > 0}; got != want[op.State] {
			h.fatal("%s is %s, but done=%d undone=%d", op.ID, op.State, done, undone)
		}
		if _, counted := h.mem.usage[key]; h.limits != nil && counted != (done > 0) {
			h.fatal("%s happened %d times, but counted=%v", op.ID, done, counted)
		}
		if done > 0 && undone == 0 {
			effects++
		}
		if final == engine.Completed && op.State != engine.OpSucceeded && op.State != engine.OpFailed {
			h.fatal("completed with %s %s", op.ID, op.State)
		}
	}
	switch final {
	case engine.Compensated, engine.Cancelled, engine.Failed:
		if effects > 0 {
			h.fatal("%s, but %d effects remain", final, effects)
		}
	}
}

func TestRandomHistories(t *testing.T) {
	finals := map[engine.TxState]int{}
	from, to := *first, *first+*seeds
	if *oneSeed >= 0 {
		from, to = *oneSeed, *oneSeed+1
	}
	for seed := from; seed < to; seed++ {
		synctest.Test(t, func(t *testing.T) {
			rng := rand.New(rand.NewPCG(uint64(seed), 7))
			h := &history{t: t, seed: seed, rng: rng, mem: newMem(),
				w: &world{rng: rng, effects: map[string]int{}, keys: map[string]time.Time{}, when: map[string]time.Time{},
					skew: time.Duration(rng.Int64N(int64(8*time.Minute))) - 4*time.Minute}}
			h.mem.fail = h.fail
			if rng.IntN(3) == 0 {
				h.limits = map[string][]engine.Limit{"a": {{Operations: []string{"do.*"}, Runs: 1 + rng.IntN(3)}}}
				time.Sleep(24*time.Hour - time.Duration(rng.Int64N(int64(time.Hour)))) // midnight comes on the way
			}
			if final := h.run(); final != "" {
				h.check(final)
				finals[final]++
			}
		})
	}
	t.Logf("seeds %d to %d: %v approvals=%d away=%d over=%d late=%d unsure=%d listed=%d cutOff=%d", from, to-1, finals, approvals, away, over, late, unsure, listed, cutOff)
	if *oneSeed < 0 {
		if approvals == 0 {
			t.Error("no history needed an approval; the test is not covering enough")
		}
		if over == 0 || late == 0 || unsure == 0 {
			t.Error("no history reached a limit, or lost the answer to a write; the test is not covering enough")
		}
		if listed == 0 || cutOff == 0 {
			t.Error("no list check found something, or was cut off; the test is not covering enough")
		}
		for _, s := range []engine.TxState{engine.Completed, engine.Compensated, engine.Failed, engine.PartiallyFailed, engine.Cancelled} {
			if finals[s] == 0 {
				t.Errorf("no history ended %s; the test is not covering enough", s)
			}
		}
	}
}
