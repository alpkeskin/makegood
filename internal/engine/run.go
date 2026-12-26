package engine

import (
	"fmt"
	"time"
)

type stepKind int

const (
	stepWait stepKind = iota
	stepSend
	stepCheck
	stepFail
	stepStuck
)

func (r *Run) open() *Attempt {
	if n := len(r.Attempts); n > 0 && r.Attempts[n-1].EndedAt.IsZero() {
		return &r.Attempts[n-1]
	}
	return nil
}

func (r *Run) start(check bool, prefix string, now time.Time) Attempt {
	a := Attempt{ID: fmt.Sprintf("%s%d", prefix, len(r.Attempts)+1), Check: check, StartedAt: now}
	r.Attempts = append(r.Attempts, a)
	return a
}

// sends counts the requests made. first is the first one with the current key.
func (r *Run) sends() (n int, first, last *Attempt) {
	for i := range r.Attempts {
		if a := &r.Attempts[i]; !a.Check {
			if n++; first == nil && i >= r.KeyFrom {
				first = a
			}
			last = a
		}
	}
	return
}

// next says what to do about a run that has no attempt in progress. stopping
// means that no new forward work is wanted: the transaction stopped after a
// failure, is being undone, or its client is stopped.
func (r *Run) next(p Policy, stopping bool, now time.Time) (stepKind, time.Time) {
	n, first, last := r.sends()
	if n == 0 {
		return stepSend, time.Time{}
	}
	if !r.Uncertain {
		if stopping || n >= r.Allowed {
			return stepFail, time.Time{}
		}
		if now.Before(r.NextAt) {
			return stepWait, r.NextAt
		}
		if p.Idempotent && first != nil && !now.Before(first.StartedAt.Add(p.KeyTTL)) {
			r.KeyFrom = len(r.Attempts) // nothing is in doubt, and the old key has expired
		}
		return stepSend, time.Time{}
	}

	resend := n < r.Allowed && (p.SafeToRepeat || p.Idempotent && now.Before(first.StartedAt.Add(p.KeyTTL)))
	// While stopping, looking is better than sending: a resend could cause the very
	// effect we are about to undo, and has to wait while the client is stopped.
	if resend && !(stopping && p.HasCheck && r.checksLeft(p)) {
		if !now.Before(r.NextAt) {
			return stepSend, time.Time{}
		}
		return stepWait, r.NextAt
	}
	if p.HasCheck && r.checksLeft(p) {
		at := r.CheckAt
		if c := r.Attempts[len(r.Attempts)-1]; c.Check && c.Outcome == Applied {
			// An answer of "not found" is only proof once the request has settled.
			at = last.EndedAt.Add(p.Settle)
		}
		if now.Before(at) {
			return stepWait, at
		}
		return stepCheck, time.Time{}
	}
	return stepStuck, time.Time{}
}

// LostReply lists, in order, what is tried when a request got no usable reply.
// It follows next: key and repeat send again, check looks, and person waits.
func (p Policy) LostReply() (out []string) {
	if p.Retry.MaxAttempts > 1 {
		if p.Idempotent {
			out = append(out, "key")
		} else if p.SafeToRepeat {
			out = append(out, "repeat")
		}
	}
	if p.Effect == None {
		return out // nothing is in doubt, so it fails in the end
	}
	if p.HasCheck {
		out = append(out, "check")
	}
	return append(out, "person")
}

// checksLeft counts failed checks in a row. Checks that answered do not count.
func (r *Run) checksLeft(p Policy) bool { return r.failedChecks() < p.CheckRetry.MaxAttempts }

func (r *Run) failedChecks() int {
	n := 0
	for i := len(r.Attempts) - 1; i >= 0 && r.Attempts[i].Check && r.Attempts[i].Outcome != Applied; i-- {
		n++
	}
	return n
}

// retry allows a new round of requests after a failure that is certain. The key
// changes, because a service may answer the old one with its stored failure.
func (r *Run) retry(p Policy, now time.Time) {
	n, _, _ := r.sends()
	r.Allowed, r.NextAt, r.KeyFrom = n+p.Retry.MaxAttempts, now, len(r.Attempts)
}

// record closes an attempt. It returns the outcome of the whole run when that
// is now certain, and "" while it is still open.
func (r *Run) record(a *Attempt, p Policy, res Result, now time.Time) Outcome {
	a.EndedAt, a.Outcome, a.Found, a.Status, a.Error = now, res.Outcome, res.Found, res.Status, res.Error
	if a.Check {
		_, _, last := r.sends()
		switch {
		case res.Outcome != Applied:
			r.CheckAt = now.Add(p.CheckRetry.backoff(r.failedChecks()))
			return ""
		case res.Found:
			r.Uncertain = false
			return Applied
		case a.StartedAt.Before(last.EndedAt.Add(p.Settle)):
			return ""
		}
		return r.notApplied(p, now)
	}
	switch {
	case res.Outcome == Applied:
		r.Uncertain = false
		return Applied
	case r.Uncertain || res.Outcome == Unknown && p.Effect != None:
		// Once one request is in doubt, only an applied reply or a check settles it.
		n, _, _ := r.sends()
		r.Uncertain = true
		r.NextAt, r.CheckAt = now.Add(p.Retry.backoff(n)), now
		return ""
	case res.Outcome == Rejected:
		return Rejected
	}
	return r.notApplied(p, now)
}

func (r *Run) notApplied(p Policy, now time.Time) Outcome {
	n, _, _ := r.sends()
	r.Uncertain, r.Stuck = false, false
	r.NextAt = now.Add(p.Retry.backoff(n))
	if n >= r.Allowed {
		return Rejected
	}
	return NotApplied
}
