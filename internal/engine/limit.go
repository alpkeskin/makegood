package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Matches reports whether a name fits one of the patterns, such as payment.*.
func Matches(patterns []string, name string) bool {
	return slices.ContainsFunc(patterns, func(p string) bool { ok, _ := path.Match(p, name); return ok })
}

// Limit is what a client may do in one day.
type Limit struct {
	Operations []string
	Runs       int                // 0 means no limit on runs
	Sum        map[string]float64 // input field, such as input.amount, to the most it may add up to
}

// Usage is one operation that counts.
type Usage struct {
	Operation string
	Amounts   map[string]string // input field to a decimal number
}

// Reservation is what one operation takes from the limits of its client.
type Reservation struct {
	OperationID, Client, Day string
	Usage
	Limits  []Limit // all of the client, also those that do not match
	AskOnly bool    // compare only, do not reserve
}

// LimitReached says that an operation does not fit its client's limits. It is
// not an Error: the runner would take that as final and drop the result of a call.
type LimitReached struct{ OperationID, Message string }

func (e *LimitReached) Error() string { return e.Message }

// FreesLimit reports whether the operation certainly had no effect, so that it
// no longer counts.
func (o *Operation) FreesLimit() bool { return o.State == OpFailed }

// These bound how many numbers of one field are added up, and how long each may
// be: it happens while every other transaction waits.
const (
	maxAmounts = 1000
	maxLength  = 50
)

// Reserve reads from the operation what it takes from the limits that match it.
// It returns nil when none does.
func Reserve(limits []Limit, client string, op *Operation, now time.Time) (*Reservation, error) {
	r := &Reservation{OperationID: op.ID, Client: client, Day: now.UTC().Format(time.DateOnly),
		Usage: Usage{Operation: op.Name, Amounts: map[string]string{}}, Limits: limits}
	var fields []string
	matches := false
	for _, l := range limits {
		if Matches(l.Operations, op.Name) {
			matches = true
			fields = slices.AppendSeq(fields, maps.Keys(l.Sum))
		}
	}
	if !matches {
		return nil, nil
	}
	var input any
	d := json.NewDecoder(bytes.NewReader(op.Input))
	d.UseNumber()
	decoded := d.Decode(&input) == nil
	slices.Sort(fields)
	for _, field := range slices.Compact(fields) {
		left := maxAmounts
		sum, problem := amount(input, strings.Split(field, ".")[1:], &left)
		if !decoded {
			problem = noAmount
		}
		if problem != "" {
			return nil, &LimitReached{op.ID, "the daily limit for " + field + " " + problem + " in that field"}
		}
		r.Amounts[field] = decimal(sum)
	}
	return r, nil
}

const noAmount = "needs a number of 0 or more"

// amount adds up the numbers at a path, over all items of any list on the way,
// or says what is wrong with them. left is how many numbers it may still read.
func amount(v any, path []string, left *int) (sum *big.Rat, problem string) {
	if list, ok := v.([]any); ok {
		if len(list) == 0 {
			return nil, noAmount
		}
		sum := new(big.Rat)
		for _, item := range list {
			n, problem := amount(item, path, left)
			if problem != "" {
				return nil, problem
			}
			sum.Add(sum, n)
		}
		return sum, ""
	}
	if len(path) > 0 {
		m, _ := v.(map[string]any)
		child, ok := m[path[0]]
		if !ok {
			return nil, noAmount
		}
		return amount(child, path[1:], left)
	}
	if *left--; *left < 0 {
		return nil, fmt.Sprintf("cannot add up more than %d amounts", maxAmounts)
	}
	n, ok := v.(json.Number)
	f, err := n.Float64()
	if !ok || err != nil || f < 0 {
		return nil, noAmount
	}
	if len(shortest(f)) > maxLength {
		return nil, fmt.Sprintf("cannot add up a number with more than %d characters", maxLength)
	}
	return rat(f), ""
}

// shortest is the shortest decimal form of a number. Use it and never the text of
// the input: an exponent such as 1e-999999999 would make big.Rat use huge memory.
func shortest(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

func rat(f float64) *big.Rat {
	r, _ := new(big.Rat).SetString(shortest(f))
	return r
}

// decimal writes a sum of decimals exactly.
func decimal(r *big.Rat) string {
	digits, _ := r.FloatPrec()
	return r.FloatString(digits)
}

// Totals is what counts towards each limit of a client on one day. Adding to it
// is cheap, so that a day is read and added up only once for many starts.
type Totals []total

type total struct {
	Limit
	runs int
	sums map[string]*big.Rat
}

// AddUp starts the totals of some limits with what was used so far.
func AddUp(limits []Limit, used []Usage) Totals {
	t := make(Totals, len(limits))
	for i, l := range limits {
		t[i] = total{Limit: l, sums: map[string]*big.Rat{}}
		for field := range l.Sum {
			t[i].sums[field] = new(big.Rat)
		}
	}
	for _, u := range used {
		t.Add(u)
	}
	return t
}

// Add counts one more operation towards the limits that match it.
func (t Totals) Add(u Usage) {
	for i := range t {
		if !Matches(t[i].Operations, u.Operation) {
			continue
		}
		t[i].runs++
		for field, sum := range t[i].sums {
			if n, ok := new(big.Rat).SetString(u.Amounts[field]); ok {
				sum.Add(sum, n)
			}
		}
	}
}

// Used says what of the usage counts towards the limit, to show it.
func (l Limit) Used(u []Usage) (runs int, sums map[string]float64) {
	t := AddUp([]Limit{l}, u)[0]
	sums = map[string]float64{}
	for field, sum := range t.sums {
		sums[field], _ = sum.Float64()
	}
	return t.runs, sums
}

// Fits compares the reservation with the totals of its limits on its day.
func (r *Reservation) Fits(totals Totals) error {
	for _, t := range totals {
		if !Matches(t.Operations, r.Operation) {
			continue
		}
		if t.Runs > 0 && t.runs >= t.Runs {
			return r.over(fmt.Sprintf("the daily limit of %d runs is reached", t.Runs))
		}
		for _, field := range slices.Sorted(maps.Keys(t.Sum)) {
			asked, ok := new(big.Rat).SetString(r.Amounts[field])
			limit := rat(t.Sum[field])
			if !ok || new(big.Rat).Add(t.sums[field], asked).Cmp(limit) > 0 {
				return r.over(fmt.Sprintf("the daily limit of %s for %s is reached: %s used, %s asked for",
					decimal(limit), field, decimal(t.sums[field]), r.Amounts[field]))
			}
		}
	}
	return nil
}

func (r *Reservation) over(what string) error {
	return &LimitReached{r.OperationID, what + "; it starts again at 00:00 UTC"}
}
