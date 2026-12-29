package service

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/alpkeskin/makegood/internal/catalog"
	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/executor"
	"github.com/alpkeskin/makegood/internal/store"
)

// PreviewRequest is a request that is only looked at. Client is for operators,
// who can see it as that client.
type PreviewRequest struct {
	BeginRequest
	Client string `json:"client,omitempty"`
}

// Preview says what a request would do now. It is no promise: limits, stops and
// unique values can change, and the service can refuse.
type Preview struct {
	OK            bool               `json:"ok"`
	TransactionID string             `json:"transaction_id,omitempty"` // the key has this one already, so nothing new would start
	Guidance      string             `json:"guidance,omitempty"`
	Problems      []*Error           `json:"problems"`
	Operations    []PreviewOperation `json:"operations"`
}

// PreviewOperation leaves out what is not known before an earlier operation has
// run, or not allowed to be known.
type PreviewOperation struct {
	ID         string          `json:"id"`
	Operation  string          `json:"operation"`
	Effect     engine.Effect   `json:"effect"`
	Input      json.RawMessage `json:"input,omitempty"`
	InputKnown bool            `json:"input_known"`
	Approvals  *int            `json:"approvals,omitempty"`
	Request    *executor.Shown `json:"request,omitempty"` // only for those who see everything
	LostReply  []string        `json:"lost_reply"`
	Undo       string          `json:"undo"`
}

// previewed finds the client that a preview is for.
func (s *Service) previewed(who Identity, client string) (Identity, error) {
	if client != "" && client != who.Name {
		if who.Role != Operator {
			return who, refuse("forbidden", "only an operator can preview for another client")
		}
		i := slices.IndexFunc(s.Clients, func(c Client) bool { return c.Name == client })
		if i < 0 {
			return who, refuse("client_not_found", "there is no client called %s", client)
		}
		who = Identity{Name: client, Role: s.Clients[i].Role, Operations: s.Clients[i].Operations}
	}
	if !who.starts() {
		return who, noWork()
	}
	return who, nil
}

// Preview goes through the rules of Begin, but collects what is wrong instead
// of stopping at the first. It makes no call and saves nothing.
func (s *Service) Preview(asking Identity, r PreviewRequest) (*Preview, error) {
	who, err := s.previewed(asking, r.Client)
	if err != nil {
		return nil, err
	}
	if len(r.Operations) == 0 {
		return nil, refuse("invalid_request", "a preview needs at least one operation")
	}
	opt, err := r.options(who.Name)
	if err != nil {
		return nil, err
	}
	p := &Preview{Problems: []*Error{}, Operations: []PreviewOperation{}}
	problem := func(err error, opID string) error {
		var e *Error
		if err = s.explain(who, err, nil); !errors.As(err, &e) {
			return err
		}
		e.OperationID = cmp.Or(e.OperationID, opID)
		p.Problems = append(p.Problems, e)
		return nil
	}

	if r.Key != "" {
		id, err := s.store.FindKey(who.Name, r.Key)
		if err == nil {
			var tx *Transaction
			if tx, _, err = s.existing(who, id, opt); err == nil {
				p.OK, p.TransactionID, p.Guidance = true, tx.ID, tx.Resumed()
				return p, nil
			}
			err = problem(err, "")
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
	}
	stops := s.stops()
	if st := cmp.Or(stops[who.Name], stops[store.Everyone]); st != nil {
		p.Problems = append(p.Problems, stopped(who.Name, st.By))
	}

	now := s.now()
	limits := s.Limits[who.Name]
	var totals engine.Totals
	if limits != nil {
		used, err := s.store.Usage(who.Name, now.Format(time.DateOnly))
		if err != nil {
			return nil, err
		}
		totals = engine.AddUp(limits, used)
	}
	type target struct{ name, value string }
	held := map[target]bool{} // by an operation before it in this request
	var ops []engine.Operation
	for i, or := range r.Operations {
		or.ID = cmp.Or(or.ID, fmt.Sprintf("op%d", i+1))
		if !who.Runs(or.Operation) {
			// Without a definition, only its place among the others is looked at.
			ops = append(ops, engine.Operation{ID: or.ID, DependsOn: or.DependsOn, AllowRepeat: true})
			_ = problem(notYours(or.Operation), or.ID)
			continue
		}
		op, err := s.build(or, !catalog.HasTemplates(or.Input))
		if err != nil {
			if err := problem(err, or.ID); err != nil {
				return nil, err
			}
			if op.Definition == nil {
				ops = append(ops, engine.Operation{ID: or.ID, DependsOn: or.DependsOn, AllowRepeat: true})
				continue
			}
		}
		ops = append(ops, op)
		v := PreviewOperation{ID: op.ID, Operation: op.Name, Effect: op.Policy.Effect, InputKnown: !catalog.HasTemplates(or.Input), LostReply: op.Policy.LostReply()}
		if op.Prepared || !v.InputKnown {
			v.Input, _ = catalog.Masked(&op) // what does not fit the schema could hold a secret in the wrong place
		}
		if d, _ := s.catalog.Get(op.Name); d.Compensate != nil {
			v.Undo = d.Compensate.Operation
		}
		if op.Prepared {
			approvals := op.Approvals
			if op.NeedsApproval {
				approvals = max(1, approvals)
			}
			v.Approvals = &approvals

			call, err := catalog.CallFor("TRANSACTION", &op, engine.Start{})
			if err != nil {
				return nil, err
			}
			request, err := executor.Show(call)
			if err != nil {
				p.Problems = append(p.Problems, &Error{Code: "invalid_input", Message: "the request could not be sent: " + err.Error(), OperationID: op.ID})
			} else if asking.seesAll() {
				v.Request = request
			}

			if op.UniqueValue != "" {
				at := target{op.Name, op.UniqueValue}
				taken := &store.UniqueTaken{OperationID: op.ID, Name: op.Name}
				if taken.HolderTx, taken.HolderOp, err = s.store.UniqueHolder(at.name, at.value); err != nil {
					return nil, err
				}
				if taken.HolderTx != "" || held[at] {
					if err := problem(taken, op.ID); err != nil {
						return nil, err
					}
				}
				held[at] = true
			}

			res, err := engine.Reserve(limits, who.Name, &op, now)
			if err == nil && res != nil {
				if err = res.Fits(totals); err == nil {
					totals.Add(res.Usage)
				}
			}
			if err != nil {
				if err := problem(err, op.ID); err != nil {
					return nil, err
				}
			}
		}
		p.Operations = append(p.Operations, v)
	}
	for _, err := range catalog.References(ops) {
		if err := problem(err, ""); err != nil {
			return nil, err
		}
	}
	// shortcut: of wrong IDs, repeats and dependencies only the first is named, collect them in the engine if people make several at once
	if _, err := engine.New("TRANSACTION", opt, ops, now); err != nil {
		if err := problem(err, ""); err != nil {
			return nil, err
		}
	}
	p.OK = len(p.Problems) == 0
	return p, nil
}
