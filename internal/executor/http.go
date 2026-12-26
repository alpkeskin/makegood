// Package executor makes one external call and says what it proves.
package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/alpkeskin/makegood/internal/catalog"
	"github.com/alpkeskin/makegood/internal/engine"
)

const maxResponse = 1 << 20

type Executor interface {
	Do(ctx context.Context, c catalog.Call) engine.Result
}

// Func is an Executor for tests.
type Func func(context.Context, catalog.Call) engine.Result

func (f Func) Do(ctx context.Context, c catalog.Call) engine.Result { return f(ctx, c) }

type HTTP struct{ client *http.Client }

func NewHTTP() *HTTP {
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	return &HTTP{&http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			// Go silently resends some requests when a reused connection or an
			// HTTP/2 stream fails. One connection per call rules that out.
			DisableKeepAlives: true,
			Protocols:         &protocols,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (h *HTTP) Do(ctx context.Context, c catalog.Call) engine.Result {
	timeout := time.Duration(c.Def.Timeout)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if c.Def.Tool != nil {
		return h.callTool(ctx, c)
	}

	// From the moment there is a connection, the request may have arrived.
	var connected atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }})

	req, err := build(ctx, c, fromEnv)
	if err != nil {
		return engine.Result{Outcome: engine.Rejected, Error: "request not sent: " + err.Error()}
	}
	resp, err := h.client.Do(req)
	if err != nil {
		// The wrapping error repeats the URL, which can hold input values.
		var wrapped *url.Error
		if errors.As(err, &wrapped) {
			err = wrapped.Err
		}
		msg := err.Error()
		if errors.Is(err, context.DeadlineExceeded) {
			msg = "no reply within " + timeout.String()
		}
		if connected.Load() {
			return engine.Result{Outcome: engine.Unknown, Error: "connection lost after sending: " + msg}
		}
		return engine.Result{Outcome: engine.NotApplied, Error: "could not connect: " + msg}
	}
	defer resp.Body.Close()
	return interpret(c, resp)
}

func interpret(c catalog.Call, resp *http.Response) engine.Result {
	r := engine.Result{Status: resp.StatusCode, Outcome: classify(resp.StatusCode)}
	if o, ok := c.Def.Status[resp.StatusCode]; ok {
		r.Outcome = o
	}
	if r.Outcome != engine.Applied {
		r.Error = strings.TrimSpace(fmt.Sprintf("HTTP %d %s", resp.StatusCode, http.StatusText(resp.StatusCode)))
		return r
	}
	// The status proves the effect, unless the body looks like another program's
	// page. Other trouble with the body only costs outputs.
	var body any
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	readable, page := err == nil && len(raw) <= maxResponse, false
	if readable {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if readable = d.Decode(&body) == nil; readable {
			_, err = d.Token() // "503 Service Unavailable" starts with a JSON number
			readable = err == io.EOF
		}
		page = !readable && len(bytes.TrimSpace(raw)) > 0
	}
	_, expected := c.Def.Status[resp.StatusCode]
	r = read(c, r, body, readable || expected)
	if page && !expected && r.Outcome == engine.Applied && r.OutputMissing && c.Def.Effect != engine.None {
		return engine.Result{Status: r.Status, Outcome: engine.Unknown, Error: fmt.Sprintf("HTTP %d, but the reply is not JSON", r.Status)}
	}
	return r
}

// read takes the outputs from the body of a reply that proves the effect, or
// answers a check.
func read(c catalog.Call, r engine.Result, body any, readable bool) engine.Result {
	r.Output, r.OutputMissing = c.Def.ReadOutput(body)
	if n, rule, ok := replyRule(c.Def, body); ok {
		// The names only: the values may be sensitive.
		r.Outcome, r.Error = rule.Outcome, fmt.Sprintf("reply rule %d matched: %s", n, strings.Join(rule.Fields(), ", "))
		return r
	}
	if c.Found != "" {
		if !readable {
			r.Outcome, r.Error = engine.Unknown, "the check returned something that is not JSON"
			return r
		}
		if c.List != nil {
			item, ok, why := c.Pick(r.Output, body, saysNo)
			if !ok {
				r.Outcome, r.Error, r.Output = engine.Unknown, why, nil
				return r
			}
			r.Output, _ = json.Marshal(item)
		}
		var out map[string]any
		_ = json.Unmarshal(r.Output, &out)
		r.Found = !saysNo(out[strings.TrimPrefix(c.Found, "output.")])
		// The operation gets the outputs it declares, not all that the check has.
		if c.Outputs != nil {
			kept := map[string]any{}
			exact := map[string]json.RawMessage{}
			_ = json.Unmarshal(r.Output, &exact)
			r.OutputMissing = false
			for _, name := range c.Outputs {
				kept[name] = exact[name]
				r.OutputMissing = r.OutputMissing || out[name] == nil
			}
			r.Output, _ = json.Marshal(kept)
		}
	}
	return r
}

// replyRule is the first rule of the catalog that matches the body, numbered
// from 1.
func replyRule(d *catalog.Definition, body any) (int, catalog.ReplyRule, bool) {
	there := func(f string) bool {
		v, err := catalog.Render(f, map[string]any{"response": body})
		return err == nil && !saysNo(v)
	}
	// Only a JSON object or list can say that a field is missing: an error page
	// or a sentence says nothing about it.
	_, object := body.(map[string]any)
	_, list := body.([]any)
	for i, rule := range d.Reply {
		if len(rule.Absent) > 0 && !object && !list {
			continue
		}
		if !slices.ContainsFunc(rule.Present, func(f string) bool { return !there(f) }) && !slices.ContainsFunc(rule.Absent, there) && equal(rule.Equals, body) {
			return i + 1, rule, true
		}
	}
	return 0, catalog.ReplyRule{}, false
}

// equal reports whether every field has its value. Numbers compare by value,
// not by how they are written; text compares exactly.
func equal(want map[string]any, body any) bool {
	for f, w := range want {
		v, err := catalog.Render(f, map[string]any{"response": body})
		if err != nil {
			return false
		}
		a, errA := json.Marshal(v)
		b, errB := json.Marshal(w)
		if errA != nil || errB != nil || !engine.SameJSON(a, b) {
			return false
		}
	}
	return true
}

// saysNo recognises the ways a service says that something is not there.
func saysNo(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case bool:
		return !v
	case float64:
		return v == 0
	case json.Number:
		f, err := v.Float64()
		return err == nil && f == 0
	case string:
		return v == ""
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	}
	return false
}

func classify(code int) engine.Outcome {
	switch {
	case code >= 200 && code < 300:
		return engine.Applied
	case code == http.StatusTooManyRequests:
		return engine.NotApplied
	case code == http.StatusRequestTimeout, code == http.StatusConflict:
		return engine.Unknown
	case code >= 400 && code < 500:
		return engine.Rejected
	}
	return engine.Unknown
}

func build(ctx context.Context, c catalog.Call, env func(string) (string, error)) (*http.Request, error) {
	var input any
	d := json.NewDecoder(bytes.NewReader(c.Input))
	d.UseNumber()
	if err := d.Decode(&input); err != nil {
		return nil, err
	}
	scope := map[string]any{"input": input}
	spec := c.Def.Request

	target, err := catalog.RenderURL(spec.URL, scope)
	if err != nil {
		return nil, err
	}
	var body io.Reader
	contentType := ""
	switch {
	case spec.JSON != nil:
		v, err := catalog.Render(spec.JSON, scope)
		if err != nil {
			return nil, err
		}
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		body, contentType = bytes.NewReader(b), "application/json"
	case spec.Form != nil:
		form, err := encodeForm(spec.Form, scope)
		if err != nil {
			return nil, err
		}
		body, contentType = strings.NewReader(form), "application/x-www-form-urlencoded"
	}
	req, err := http.NewRequestWithContext(ctx, spec.Method, target, body)
	if err != nil {
		return nil, errors.New("the URL is not valid")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "makegood")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range spec.Headers {
		value, err := headerValue(v, scope, env)
		if err != nil {
			return nil, fmt.Errorf("header %s: %w", k, err)
		}
		req.Header.Set(k, value)
	}
	if spec.Bearer != "" {
		token, err := headerValue(spec.Bearer, scope, env)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if c.Def.Idempotency != nil && c.Key != "" {
		req.Header.Set(c.Def.Idempotency.Header, c.Key)
	}
	return req, nil
}

func fromEnv(name string) (string, error) {
	value := os.Getenv(name)
	if value == "" {
		return "", fmt.Errorf("environment variable %s is not set", name)
	}
	return value, nil
}

func headerValue(v string, scope map[string]any, env func(string) (string, error)) (string, error) {
	if name, ok := strings.CutPrefix(v, "env:"); ok {
		return env(name)
	}
	r, err := catalog.Render(v, scope)
	if err != nil {
		return "", err
	}
	s := fmt.Sprint(r)
	if strings.ContainsAny(s, "\r\n\x00") {
		return "", errors.New("the value has characters that are not allowed")
	}
	return s, nil
}

func encodeForm(fields map[string]any, scope map[string]any) (string, error) {
	form := url.Values{}
	for k, t := range fields {
		v, err := catalog.Render(t, scope)
		if err != nil {
			return "", err
		}
		values, isList := v.([]any)
		if !isList {
			values = []any{v}
		}
		for _, v := range values {
			switch v.(type) {
			case nil, map[string]any, []any:
				return "", fmt.Errorf("form field %s must be text, a number or true/false", k)
			}
			form.Add(k, fmt.Sprint(v))
		}
	}
	return form.Encode(), nil
}
