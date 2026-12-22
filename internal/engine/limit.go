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
	Limits  []Limit
	AskOnly bool // compare only, do not reserve
}

// LimitReached says that an operation does not fit its client's limits. It is
// not an Error: the runner would take that as final and drop the result of a call.
type LimitReached struct{ OperationID, Message string }

func (e *LimitReached) Error() string { return e.Message }

// FreesLimit reports whether the operation certainly had no effect, so that it
// no longer counts.
func (o *Operation) FreesLimit() bool { return o.State == OpFailed }

// maxAmounts bounds how many numbers of one field are added up: it happens while
// every other transaction waits.
const maxAmounts = 1000

// Reserve reads from the operation what it takes from the limits that match it.
// It returns nil when none does.
func Reserve(limits []Limit, client string, op *Operation, now time.Time) (*Reservation, error) {
	r := &Reservation{OperationID: op.ID, Client: client, Day: now.UTC().Format(time.DateOnly),
		Usage: Usage{Operation: op.Name, Amounts: map[string]string{}}}
	var fields []string
	for _, l := range limits {
		if Matches(l.Operations, op.Name) {
			r.Limits = append(r.Limits, l)
			fields = slices.AppendSeq(fields, maps.Keys(l.Sum))
		}
	}
	if r.Limits == nil {
		return nil, nil
	}
	var input any
	d := json.NewDecoder(bytes.NewReader(op.Input))
	d.UseNumber()
	decoded := d.Decode(&input) == nil
	slices.Sort(fields)
	for _, field := range slices.Compact(fields) {
		left := maxAmounts
		sum, ok := amount(input, strings.Split(field, ".")[1:], &left)
		if left < 0 {
			return nil, &LimitReached{op.ID, fmt.Sprintf("the daily limit for %s cannot add up more than %d amounts in that field", field, maxAmounts)}
		}
		if !decoded || !ok {
			return nil, &LimitReached{op.ID, "the daily limit for " + field + " needs a number of 0 or more in that field"}
		}
		r.Amounts[field] = decimal(sum)
	}
	return r, nil
}

// amount adds up the numbers at a path, over all items of any list on the way.
// It gives up when left, the numbers it may still read, falls below 0.
func amount(v any, path []string, left *int) (*big.Rat, bool) {
	if list, ok := v.([]any); ok {
		sum := new(big.Rat)
		for _, item := range list {
			n, ok := amount(item, path, left)
			if !ok {
				return nil, false
			}
			sum.Add(sum, n)
		}
		return sum, len(list) > 0
	}
	if len(path) > 0 {
		m, _ := v.(map[string]any)
		child, ok := m[path[0]]
		if !ok {
			return nil, false
		}
		return amount(child, path[1:], left)
	}
	if *left--; *left < 0 {
		return nil, false
	}
	n, ok := v.(json.Number)
	f, err := n.Float64()
	if !ok || err != nil || f < 0 {
		return nil, false
	}
	return rat(f), true
}

// rat takes the shortest decimal form of the value, never the text of the input:
// an exponent such as 1e-999999999 would make big.Rat use huge memory.
func rat(f float64) *big.Rat {
	r, _ := new(big.Rat).SetString(strconv.FormatFloat(f, 'f', -1, 64))
	return r
}

// decimal writes a sum of decimals exactly.
func decimal(r *big.Rat) string {
	digits, _ := r.FloatPrec()
	return r.FloatString(digits)
}

// Used says what of the usage counts towards the limit, to show it.
func (l Limit) Used(u []Usage) (runs int, sums map[string]float64) {
	runs, exact := l.used(u)
	sums = map[string]float64{}
	for field, sum := range exact {
		sums[field], _ = sum.Float64()
	}
	return runs, sums
}

func (l Limit) used(used []Usage) (runs int, sums map[string]*big.Rat) {
	sums = map[string]*big.Rat{}
	for field := range l.Sum {
		sums[field] = new(big.Rat)
	}
	for _, u := range used {
		if !Matches(l.Operations, u.Operation) {
			continue
		}
		runs++
		for field, sum := range sums {
			if n, ok := new(big.Rat).SetString(u.Amounts[field]); ok {
				sum.Add(sum, n)
			}
		}
	}
	return runs, sums
}

// Fits compares the reservation with what already counts on its day.
func (r *Reservation) Fits(used []Usage) error {
	for _, l := range r.Limits {
		runs, sums := l.used(used)
		if l.Runs > 0 && runs >= l.Runs {
			return r.over(fmt.Sprintf("the daily limit of %d runs is reached", l.Runs))
		}
		for _, field := range slices.Sorted(maps.Keys(l.Sum)) {
			asked, ok := new(big.Rat).SetString(r.Amounts[field])
			limit := rat(l.Sum[field])
			if !ok || new(big.Rat).Add(sums[field], asked).Cmp(limit) > 0 {
				return r.over(fmt.Sprintf("the daily limit of %s for %s is reached: %s used, %s asked for",
					decimal(limit), field, decimal(sums[field]), r.Amounts[field]))
			}
		}
	}
	return nil
}

func (r *Reservation) over(what string) error {
	return &LimitReached{r.OperationID, what + "; it starts again at 00:00 UTC"}
}
