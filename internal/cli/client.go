package cli

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/alpkeskin/makegood/internal/service"
	"github.com/alpkeskin/makegood/internal/store"
	"github.com/alpkeskin/makegood/internal/sweep"
)

// remote talks to a running server, which holds the database.
type remote struct {
	url, token string
	timeout    time.Duration // a minute when 0
}

func (r remote) do(method, path string, body, into any) error {
	var b io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		b = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, r.url+path, b)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.token)
	resp, err := (&http.Client{Timeout: cmp.Or(r.timeout, time.Minute)}).Do(req)
	if err != nil {
		return fmt.Errorf("no server answers at %s; start it with: makegood serve", r.url)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		var e struct{ Error service.Error }
		if json.Unmarshal(raw, &e) == nil && e.Error.Message != "" {
			return &e.Error
		}
		return fmt.Errorf("%s answered %s", r.url, resp.Status)
	}
	return json.Unmarshal(raw, into)
}

func txPath(id string) string { return "/v1/transactions/" + url.PathEscape(id) }

func printJSON(out io.Writer, v any) error {
	e := json.NewEncoder(out)
	e.SetIndent("", "  ")
	return e.Encode(v)
}

func stamp(t time.Time) string { return t.Local().Format("2006-01-02 15:04:05") }

func (r remote) list(out io.Writer, state string, limit int, asJSON bool) error {
	var page struct {
		Transactions []service.Transaction `json:"transactions"`
	}
	q := url.Values{"limit": {fmt.Sprint(limit)}, "state": {state}}
	if err := r.do("GET", "/v1/transactions?"+q.Encode(), nil, &page); err != nil {
		return err
	}
	if asJSON {
		return printJSON(out, page.Transactions)
	}
	if len(page.Transactions) == 0 {
		fmt.Fprintln(out, "No transactions.")
		return nil
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "TRANSACTION\tSTATE\tCLIENT\tCREATED\tKEY\tREASON")
	for _, tx := range page.Transactions {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", tx.ID, tx.State, service.Clean(tx.Client), stamp(tx.CreatedAt), service.Clean(tx.Key), service.Clean(tx.Reason))
	}
	return w.Flush()
}

func (r remote) show(out io.Writer, id string, asJSON bool) error {
	var tx service.Transaction
	if err := r.do("GET", txPath(id), nil, &tx); err != nil {
		return err
	}
	if asJSON {
		return printJSON(out, tx)
	}
	printTx(out, &tx)
	return nil
}

func printTx(out io.Writer, tx *service.Transaction) {
	fmt.Fprintf(out, "%s  %s\n", tx.ID, tx.State)
	line := func(name, value string) {
		if value != "" {
			fmt.Fprintf(out, "  %-9s %s\n", name, service.Clean(value))
		}
	}
	line("reason", tx.Reason)
	line("client", tx.Client)
	line("key", tx.Key)
	line("parent", tx.ParentID)
	keys := make([]string, 0, len(tx.Metadata))
	for k := range tx.Metadata {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		line("metadata", k+"="+tx.Metadata[k])
	}
	line("created", stamp(tx.CreatedAt))
	if !tx.CompletedAt.IsZero() {
		line("finished", fmt.Sprintf("%s, after %v", stamp(tx.CompletedAt), time.Duration(tx.DurationMS)*time.Millisecond))
	}
	for _, op := range tx.Operations {
		fmt.Fprintf(out, "\n  %s  %s  %s\n", op.ID, op.Operation, op.State)
		detail := func(name, value string) {
			if value != "" {
				fmt.Fprintf(out, "    %-9s %s\n", name, service.Clean(value))
			}
		}
		detail("input", string(op.Input))
		detail("output", string(op.Output))
		detail("error", op.Error)
		if r := op.Repeats; r != nil {
			detail("repeats", strings.TrimSpace(r.TransactionID+"  "+string(r.State)+"  "+r.Key))
		}
		attempts := func(what string, list []service.Attempt) {
			for _, a := range list {
				kind, result := what, string(a.Outcome)
				if a.Check {
					kind = what + " check"
					if a.Outcome == "applied" {
						result = map[bool]string{true: "found", false: "not found"}[a.Found]
					}
				}
				if result == "" {
					result = "running"
				}
				if a.Error != "" {
					result += ": " + a.Error
				}
				fmt.Fprintf(out, "    %s  %-18s %6dms  %s\n", stamp(a.StartedAt), kind, a.DurationMS, service.Clean(result))
			}
		}
		attempts("attempt", op.Attempts)
		attempts("compensation", op.CompensationAttempts)
	}
}

func (r remote) events(out io.Writer, id string, asJSON bool) error {
	var all []store.Event
	intact := true
	for after := int64(0); ; {
		var page struct {
			Events []store.Event `json:"events"`
			Next   int64         `json:"next"`
			Intact bool          `json:"intact"`
		}
		if err := r.do("GET", fmt.Sprintf("%s/events?limit=500&after=%d", txPath(id), after), nil, &page); err != nil {
			return err
		}
		if intact = intact && page.Intact; len(page.Events) == 0 {
			break
		}
		all, after = append(all, page.Events...), page.Next
	}
	if asJSON {
		if err := printJSON(out, all); err != nil {
			return err
		}
	} else {
		for _, e := range all {
			fmt.Fprintf(out, "%6d  %s  %-30s %s", e.Seq, stamp(e.Time), e.Type, e.OperationID)
			keys := make([]string, 0, len(e.Data))
			for k := range e.Data {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				fmt.Fprintf(out, "  %s=%s", k, service.Clean(fmt.Sprint(e.Data[k])))
			}
			fmt.Fprintln(out)
		}
		if intact {
			fmt.Fprintln(out, "The history is intact.")
		}
	}
	if !intact {
		return errors.New("the history does not match its hashes; someone or something changed it")
	}
	return nil
}

// preview fails when the operation would be refused, so that a script notices.
func (r remote) preview(out io.Writer, operation, input, client string, asJSON bool) error {
	body := map[string]any{"client": client, "operations": []service.OperationRequest{{Operation: operation, Input: json.RawMessage(input)}}}
	var p service.Preview
	if err := r.do("POST", "/v1/preview", body, &p); err != nil {
		return err
	}
	if asJSON {
		if err := printJSON(out, p); err != nil {
			return err
		}
	} else {
		printPreview(out, &p)
	}
	if !p.OK {
		return errors.New("this would be refused")
	}
	return nil
}

func printPreview(out io.Writer, p *service.Preview) {
	line := func(name, value string) {
		if value != "" {
			fmt.Fprintf(out, "  %-11s %s\n", name, service.Clean(value))
		}
	}
	for _, op := range p.Operations {
		fmt.Fprintf(out, "%s  %s\n", op.Operation, op.Effect)
		line("input", string(op.Input))
		if r := op.Request; r != nil {
			line("request", strings.TrimSpace(r.Method+" "+r.URL))
			for _, k := range slices.Sorted(maps.Keys(r.Headers)) {
				line("", k+": "+r.Headers[k])
			}
			if r.Tool != "" {
				line("tool", r.Tool+" on "+r.Server)
			}
			for _, v := range []any{r.Body, r.Arguments} {
				if s, ok := v.(string); ok {
					line("body", s)
				} else if v != nil {
					b, _ := json.Marshal(v)
					line("body", string(b))
				}
			}
		}
		if op.Approvals != nil {
			line("approval", map[int]string{0: "not needed", 1: "one person"}[*op.Approvals])
			if *op.Approvals > 1 {
				line("approval", fmt.Sprintf("%d people", *op.Approvals))
			}
		}
		words := map[string]string{"key": "send again with the same key", "repeat": "send again", "check": "look for it at the service", "person": "ask a person"}
		var steps []string
		for _, s := range op.LostReply {
			steps = append(steps, words[s])
		}
		line("lost reply", strings.Join(steps, ", then "))
		line("undo", cmp.Or(op.Undo, "not possible"))
	}
	for _, e := range p.Problems {
		line("problem", e.Code+": "+e.Message)
	}
	if p.OK {
		fmt.Fprintln(out, "Nothing stands in the way now. Nothing was sent.")
	}
}

// act sends a decision and shows where the transaction stands.
func (r remote) act(out io.Writer, path string, body any, asJSON bool) error {
	var tx service.Transaction
	if err := r.do("POST", path, body, &tx); err != nil {
		return err
	}
	if asJSON {
		return printJSON(out, tx)
	}
	printTx(out, &tx)
	return nil
}

func (r remote) sweep(out io.Writer, asJSON bool) error {
	r.timeout = time.Hour // it asks every service
	var report sweep.Report
	if err := r.do("POST", "/v1/sweep/run", nil, &report); err != nil {
		return err
	}
	var page service.SweepPage
	if err := r.do("GET", "/v1/sweep?state=open&limit=500", nil, &page); err != nil {
		return err
	}
	if asJSON {
		return printJSON(out, page)
	}
	fmt.Fprintf(out, "Checked %d, listed %d, %d new.\n", report.Checked, report.Listed, report.Opened)
	for _, e := range report.Errors {
		fmt.Fprintln(out, "Error: "+service.Clean(e))
	}
	if page.Total == 0 {
		fmt.Fprintln(out, "No differences.")
		return nil
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "\nFINDING\tKIND\tOPERATION\tRESOURCE\tTRANSACTION\tFIRST SEEN")
	for _, f := range page.Findings {
		resource := service.Clean(f.ResourceID)
		if f.OtherID != "" {
			resource += " (recorded " + service.Clean(f.OtherID) + map[string]string{"check": ", found by the check", "inventory": ", same values in the list"}[f.MatchedBy] + ")"
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\n", f.Seq, f.Kind, f.Operation, resource, f.TransactionID, stamp(f.FirstSeen))
	}
	return w.Flush()
}
