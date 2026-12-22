package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/alpkeskin/makegood/internal/catalog"
	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/store"
	"github.com/alpkeskin/makegood/internal/sweep"
)

// Sweeper compares records with the services; nil when sweep is off.
type Sweeper interface {
	Pass(context.Context) sweep.Report
	Last() sweep.Report
}

// sweepOwner owns the transactions that undo what sweep found.
const sweepOwner = "sweep"

// Finding is a finding with what a person may decide about it.
type Finding struct {
	store.Finding
	CanUndo   bool     `json:"can_undo"`
	Decisions []string `json:"decisions"`
}

type SweepPage struct {
	Last     sweep.Report `json:"last"`
	Findings []Finding    `json:"findings"`
	Total    int          `json:"total"`
}

func (s *Service) view(f store.Finding) Finding {
	v := Finding{Finding: f, CanUndo: s.catalog.CanUndo(f.Operation), Decisions: []string{}}
	if f.State == "open" {
		v.Decisions = decisions(f.Kind, v.CanUndo)
	}
	return v
}

func decisions(kind string, canUndo bool) []string {
	if kind == "missing" {
		return []string{"acknowledge"}
	}
	if canUndo {
		return []string{"undo", "ignore"}
	}
	return []string{"ignore"}
}

func (s *Service) sweepOn() error {
	if s.Sweep == nil {
		return refuse("sweep_off", "sweep is off; turn it on with sweep: in makegood.yaml")
	}
	return nil
}

// Findings shows the last pass and the findings to people who see everything.
func (s *Service) Findings(who Identity, f store.FindingFilter) (*SweepPage, error) {
	if err := s.sweepOn(); err != nil {
		return nil, err
	}
	if !who.seesAll() {
		return nil, refuse("forbidden", "your role does not let you see what sweep found")
	}
	f.Limit = min(max(f.Limit, 1), maxPage)
	list, total, err := s.store.Findings(f)
	if err != nil {
		return nil, err
	}
	page := &SweepPage{Last: s.Sweep.Last(), Findings: []Finding{}, Total: total}
	for _, f := range list {
		page.Findings = append(page.Findings, s.view(f))
	}
	return page, nil
}

// SweepNow runs one pass and waits for it.
func (s *Service) SweepNow(ctx context.Context, who Identity) (sweep.Report, error) {
	if err := s.sweepOn(); err != nil {
		return sweep.Report{}, err
	}
	if !who.manages() {
		return sweep.Report{}, refuse("forbidden", "your role does not let you run sweep")
	}
	return s.Sweep.Pass(ctx), nil
}

// DecideFinding records a decision. Undo opens a transaction that runs the
// compensation for the found ID, with every guarantee other work has; deciding
// twice returns that same transaction.
func (s *Service) DecideFinding(who Identity, seq int64, decision string) (*Finding, error) {
	if err := s.sweepOn(); err != nil {
		return nil, err
	}
	if !who.manages() {
		return nil, refuse("forbidden", "your role does not let you decide about findings")
	}
	f, err := s.store.Finding(seq)
	if errors.Is(err, store.ErrNoFinding) {
		return nil, refuse("finding_not_found", "there is no finding %d", seq)
	}
	if err != nil {
		return nil, err
	}
	canUndo := s.catalog.CanUndo(f.Operation)
	if !slices.Contains(decisions(f.Kind, canUndo), decision) {
		why := ""
		if decision == "undo" && f.Kind != "missing" {
			why = fmt.Sprintf("; %s cannot be undone knowing only the ID, so undo it at the service and choose ignore", f.Operation)
		}
		return nil, refuse("invalid_request", "a %s finding takes %v, not %q%s", f.Kind, decisions(f.Kind, canUndo), decision, why)
	}
	if decision == "undo" {
		err = s.undo(who, f)
	} else {
		err = s.store.DecideFinding(seq, decision, who.Name, "", s.now())
	}
	decided := errors.Is(err, store.ErrDecided)
	if err != nil && !decided {
		return nil, err
	}
	if f, err = s.store.Finding(seq); err != nil {
		return nil, err
	}
	switch {
	case !decided || f.State == "resolved" && decision == "undo" && f.Decision == "undo": // the same undo, asked twice
		v := s.view(*f)
		return &v, nil
	case f.State == "resolved":
		return nil, refuse("decided", "somebody already decided about finding %d", seq)
	}
	return nil, refuse("decided", "finding %d is not open", seq)
}

// undo opens the transaction that undoes a finding, together with the
// decision. It refuses what makegood has a live record of by now: a person
// would delete work that is wanted.
func (s *Service) undo(who Identity, f *store.Finding) error {
	if f.State != "open" {
		return store.ErrDecided
	}
	names, err := sweep.Makers(s.store, s.catalog, f.Operation)
	if err != nil {
		return err
	}
	// Open work first: what settles in between is then in the records.
	if id, err := s.remaking(f, names); err != nil {
		return err
	} else if id != "" {
		return refuse("unsettled", "transaction %s may just have made %s again and has no outcome yet; settle it first", id, f.ResourceID)
	}
	_, live, err := s.store.KnownID(f.ResourceID, names...)
	if err != nil {
		return err
	}
	if live {
		return refuse("recorded", "makegood has a live record of %s, so it is not left over; run sweep again", f.ResourceID)
	}
	op, err := s.catalog.UndoOperation(f.Operation, f.ResourceID)
	if err != nil {
		return refuse("invalid_request", "%s", err)
	}
	if err := catalog.Prepare(&engine.Transaction{}, &op); err != nil {
		return refuse("invalid_input", "%s", err)
	}
	op.Prepared = true
	key := fmt.Sprintf("sweep-%d", f.Seq)
	if f.UndoTransaction != "" { // an earlier undo did not help
		key += fmt.Sprintf("-%d", f.OpenSeq)
	}
	now := s.now()
	opt := engine.Options{Key: key, Owner: sweepOwner, IdleTimeout: defaultIdle,
		Metadata: map[string]string{"finding": fmt.Sprint(f.Seq), "decided_by": who.Name, "resource": f.ResourceID}}
	tx, err := engine.New(newID(now), opt, []engine.Operation{op}, now)
	if err != nil {
		return err
	}
	return s.runner.CreateWith(tx, s.store.CreateUndo(f.Seq, who.Name, now))
}

// remaking finds a transaction that is not over and asked for something with
// this ID, which happens where names are IDs.
func (s *Service) remaking(f *store.Finding, names []string) (string, error) {
	ids, err := s.store.Unsettled(names...)
	if err != nil {
		return "", err
	}
	for _, id := range ids {
		tx, err := s.store.Load(id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return "", err
		}
		for i := range tx.Operations {
			op := &tx.Operations[i]
			var input map[string]any
			if !slices.Contains(names, op.Name) || !store.MaybeMade(op) || json.Unmarshal(op.Input, &input) != nil {
				continue
			}
			for _, v := range input {
				if couldBe(catalog.ItemText(v), f.ResourceID) {
					return id, nil
				}
			}
		}
	}
	return "", nil
}

// couldBe reports whether a service could have made this ID from a name: "My
// Web" becomes "my-web", or a part of "org/my-web".
func couldBe(name, id string) bool {
	plain := func(s string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				return unicode.ToLower(r)
			}
			return -1
		}, s)
	}
	n := plain(name)
	return name != "" && name == id || len(n) >= 3 && strings.Contains(plain(id), n)
}
