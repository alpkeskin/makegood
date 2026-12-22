package engine

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestReserve(t *testing.T) {
	limits := []Limit{
		{Operations: []string{"pay.*"}, Sum: map[string]float64{"input.amount": 500}},
		{Operations: []string{"other.*"}, Runs: 1},
	}
	now := time.Date(2026, 12, 22, 23, 59, 59, 0, time.UTC)
	reserve := func(input string) (*Reservation, error) {
		return Reserve(limits, "bot", &Operation{ID: "a", Name: "pay.out", Input: json.RawMessage(input)}, now)
	}
	for input, want := range map[string]string{
		`{"amount":10.50}`:     "10.5",
		`{"amount":1e2}`:       "100",
		`{"amount":0}`:         "0",
		`{"amount":[0.1,0.2]}`: "0.3",
		`{"amount":[[1,2],3]}`: "6",
		// big.Rat would need gigabytes for this exponent as it is written.
		`{"amount":1e-999999999}`: "0",
	} {
		r, err := reserve(input)
		if err != nil {
			t.Errorf("%s: %v", input, err)
			continue
		}
		if r.OperationID != "a" || r.Client != "bot" || r.Operation != "pay.out" || r.Day != "2026-12-22" || r.AskOnly ||
			len(r.Limits) != 2 || !maps.Equal(r.Amounts, map[string]string{"input.amount": want}) {
			t.Errorf("%s: %+v, want amount %s", input, r, want)
		}
	}
	for _, input := range []string{`{}`, `null`, `{"amount":null}`, `{"amount":"100"}`, `{"amount":-1}`,
		`{"amount":[]}`, `{"amount":[1,"2"]}`, `{"amount":1e999}`, `{"amount":{}}`, `{`} {
		r, err := reserve(input)
		var over *LimitReached
		var final *Error
		if r != nil || !errors.As(err, &over) || over.OperationID != "a" || errors.As(err, &final) {
			t.Errorf("%s: reservation %v, error %#v", input, r, err)
			continue
		}
		if want := "the daily limit for input.amount needs a number of 0 or more in that field"; over.Message != want {
			t.Errorf("%s: %q", input, over.Message)
		}
	}

	list := func(n int) string { return `{"amount":[[1],[` + strings.Repeat("1,", n-2) + `1]]}` }
	if r, err := reserve(list(1000)); err != nil || r.Amounts["input.amount"] != "1000" {
		t.Errorf("1000 amounts: %+v, %v", r, err)
	}
	var many *LimitReached
	if r, err := reserve(list(1001)); r != nil || !errors.As(err, &many) || many.OperationID != "a" ||
		many.Message != "the daily limit for input.amount cannot add up more than 1000 amounts in that field" {
		t.Errorf("1001 amounts: %+v, %v", r, err)
	}
	// It stops at the cap: what comes after it is not even looked at.
	if _, err := reserve(strings.Replace(list(1001), "1]]", `1,"x"]]`, 1)); !errors.As(err, &many) || !strings.Contains(many.Message, "more than 1000") {
		t.Errorf("text after 1001 amounts: %v", err)
	}

	// Long numbers are slow to add up. What counts is the shortest form, not the text.
	fifty := "1" + strings.Repeat("0", 49)
	for _, input := range []string{`{"amount":1e49}`, `{"amount":` + fifty + `.` + strings.Repeat("0", 99) + `}`} {
		if r, err := reserve(input); err != nil || r.Amounts["input.amount"] != fifty {
			t.Errorf("%s: %+v, %v", input, r, err)
		}
	}
	for _, input := range []string{`{"amount":1e50}`, `{"amount":[1,2e-49]}`, `{"amount":1.7e308}`} {
		var long *LimitReached
		if r, err := reserve(input); r != nil || !errors.As(err, &long) || long.OperationID != "a" ||
			long.Message != "the daily limit for input.amount cannot add up a number with more than 50 characters in that field" {
			t.Errorf("%s: %+v, %v", input, r, err)
		}
	}

	// A list in the middle of the path.
	nested := []Limit{{Operations: []string{"pay.out"}, Sum: map[string]float64{"input.items.price": 9}}}
	r, err := Reserve(nested, "bot", &Operation{Name: "pay.out", Input: json.RawMessage(`{"items":[{"price":2},{"price":3}]}`)}, now)
	if err != nil || r.Amounts["input.items.price"] != "5" {
		t.Fatalf("%+v, %v", r, err)
	}
	// The day is the one in UTC.
	r, err = Reserve(limits, "bot", &Operation{Name: "pay.out", Input: json.RawMessage(`{"amount":1}`)},
		now.In(time.FixedZone("", 3*60*60)))
	if err != nil || r.Day != "2026-12-22" {
		t.Fatalf("%+v, %v", r, err)
	}
	if r, err := Reserve(limits, "bot", &Operation{Name: "mail.send"}, now); r != nil || err != nil {
		t.Fatalf("no limit matches: %+v, %v", r, err)
	}
}

func TestFits(t *testing.T) {
	sum := func(max float64) Limit {
		return Limit{Operations: []string{"pay.*"}, Sum: map[string]float64{"input.amount": max}}
	}
	runs := func(n int) Limit { return Limit{Operations: []string{"pay.*"}, Runs: n} }
	used := func(name string, amounts ...string) (out []Usage) {
		for _, a := range amounts {
			out = append(out, Usage{Operation: name, Amounts: map[string]string{"input.amount": a}})
		}
		return
	}
	many := func(n int) []Usage { return used("pay.out", slices.Repeat([]string{"1"}, n)...) }
	const sumOver = "the daily limit of 500 for input.amount is reached: 450 used, 50.01 asked for; it starts again at 00:00 UTC"
	const runsOver = "the daily limit of 50 runs is reached; it starts again at 00:00 UTC"

	for _, c := range []struct {
		name   string
		limits []Limit
		used   []Usage
		amount string
		want   string
	}{
		{"decimals", []Limit{sum(0.3)}, used("pay.out", "0.1"), "0.2", ""},
		{"exactly", []Limit{sum(500)}, used("pay.out", "450"), "50", ""},
		{"over", []Limit{sum(500)}, used("pay.out", "450"), "50.01", sumOver},
		{"50th run", []Limit{runs(50)}, many(49), "1", ""},
		{"51st run", []Limit{runs(50)}, many(50), "1", runsOver},
		{"second full", []Limit{sum(1000), runs(50)}, many(50), "1", runsOver},
		{"limit of other operations", []Limit{{Operations: []string{"mail.*"}, Runs: 1}, sum(500)}, used("mail.send", "1"), "500", ""},
		{"other operations", []Limit{sum(500), runs(1)}, used("mail.send", "500", "500"), "500", ""},
		// A row from before the limit had this field.
		{"row without the field", []Limit{sum(500)}, []Usage{{Operation: "pay.out"}}, "500", ""},
	} {
		r := &Reservation{OperationID: "a", Usage: used("pay.out", c.amount)[0], Limits: c.limits}
		err := r.Fits(AddUp(c.limits, c.used))
		if c.want == "" {
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
			continue
		}
		var over *LimitReached
		var final *Error
		if !errors.As(err, &over) || errors.As(err, &final) || over.OperationID != "a" || err.Error() != c.want {
			t.Errorf("%s: %v, want %s", c.name, err, c.want)
		}
	}
}

func TestFirstAndAsked(t *testing.T) {
	first := func(s *sim, id string, want bool) *sim {
		t.Helper()
		st, ok := s.open[id]
		if !ok || st.First != want {
			t.Fatalf("%s: %+v (running %v), want first=%v", id, st, ok, want)
		}
		return s
	}
	s := submit(t, Options{OnFailure: PauseOnFailure}, op("a", plain()))
	first(s, "a", true).reply("a", notApplied).after(time.Minute)
	first(s, "a", false).reply("a", rejected).do(RetryOperation(s.tx, "a", "op", s.now))
	first(s, "a", true)

	// Neither a check nor a compensation is a first send.
	s = submit(t, Options{}, op("a", checked()), op("b", plain(), "a")).reply("a", unknown)
	first(s.wantKind("a", false, true), "a", false).reply("a", found)
	first(s, "b", true).reply("b", rejected)
	first(s.wantKind("a", true, false), "a", false)

	// Nor is the send after a check that found nothing, or after a person said so.
	s = submit(t, Options{}, op("a", checked())).reply("a", unknown).reply("a", notFound)
	s.after(2*time.Minute).wantKind("a", false, true).reply("a", notFound).wantOp("a", OpRetryWait).after(time.Minute)
	first(s.wantKind("a", false, false), "a", false)
	s = submit(t, Options{}, op("a", plain())).reply("a", unknown).want(RequiresAttention)
	s.do(Resolve(s.tx, "a", ResolvedNotApplied, nil, "op", s.now)).after(time.Minute)
	first(s.wantKind("a", false, false), "a", false)

	// Nor is the send that settles an unknown outcome while undoing.
	s = submit(t, Options{}, op("a", keyed())).reply("a", unknown).hold("ann").after(time.Minute)
	s.do(Compensate(s.tx, "op", s.now))
	first(s.wantKind("a", false, false), "a", false)

	needs := func(_ *Transaction, o *Operation) error { o.NeedsApproval = o.ID == "a"; return nil }
	wantAsked := func(s *sim, ids ...string) {
		t.Helper()
		if !slices.Equal(s.asked, ids) {
			t.Fatalf("asked %v, want %v", s.asked, ids)
		}
	}
	// Held work asks nobody until the stop is lifted.
	s = submit(t, Options{}, op("b", plain()), op("a", plain(), "b"))
	s.prep = needs
	s.hold("ann").reply("b", applied)
	wantAsked(s)
	s.hold("")
	wantAsked(s, "a")
	s.after(time.Hour).do(Approve(s.tx, "a", "bob", s.now))
	wantAsked(s, "a")
	first(s, "a", true)

	// Skipped in the decision that asked: it does not wait, so it is not asked.
	s = &sim{t: t, now: t0, open: map[string]Start{}, prep: func(tx *Transaction, o *Operation) error {
		if o.ID == "b" {
			return errors.New("bad input")
		}
		return needs(tx, o)
	}}
	s.tx, _ = New("tx1", Options{}, []Operation{op("a", plain()), op("b", plain())}, t0)
	s.step().wantOp("a", OpSkipped)
	wantAsked(s)
}

func TestFreesLimit(t *testing.T) {
	for _, st := range opStates {
		if o := (Operation{State: st}); o.FreesLimit() != (st == OpFailed) {
			t.Errorf("%s: FreesLimit() = %v", st, o.FreesLimit())
		}
	}
}

func TestUsedAddsExactlyWhatMatches(t *testing.T) {
	l := Limit{Operations: []string{"pay.*"}, Sum: map[string]float64{"input.amount": 1}}
	runs, sums := l.Used([]Usage{
		{Operation: "pay.out", Amounts: map[string]string{"input.amount": "0.1"}},
		{Operation: "mail.send", Amounts: map[string]string{"input.amount": "5"}},
		{Operation: "pay.back", Amounts: map[string]string{"input.amount": "0.2"}},
	})
	if runs != 2 || !maps.Equal(sums, map[string]float64{"input.amount": 0.3}) {
		t.Fatal(runs, sums)
	}
}
