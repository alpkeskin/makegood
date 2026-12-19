package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
)

// decode parses JSON keeping numbers exactly as written.
func decode(raw json.RawMessage) (any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errors.New("unexpected data after the JSON value")
	}
	return v, nil
}

// segments splits a template into literal text (even positions) and lookups
// (odd positions).
func segments(s string) ([]string, error) {
	var out []string
	for {
		text, rest, ok := strings.Cut(s, "${")
		out = append(out, text)
		if !ok {
			return out, nil
		}
		path, after, ok := strings.Cut(rest, "}")
		if !ok || path == "" {
			return nil, fmt.Errorf("template %q has an unfinished ${", s)
		}
		out = append(out, path)
		s = after
	}
}

// Lookups lists every path a template refers to.
func Lookups(template any) ([]string, error) {
	var out []string
	err := walk(template, func(s string) error {
		seg, err := segments(s)
		for i := 1; i < len(seg); i += 2 {
			out = append(out, seg[i])
		}
		return err
	})
	return out, err
}

func walk(v any, f func(string) error) error {
	switch v := v.(type) {
	case string:
		return f(v)
	case map[string]any:
		for _, x := range v {
			if err := walk(x, f); err != nil {
				return err
			}
		}
	case []any:
		for _, x := range v {
			if err := walk(x, f); err != nil {
				return err
			}
		}
	}
	return nil
}

// Render fills in a template. A template that is the whole string keeps the
// type of its value. Looked-up values are never expanded again.
func Render(template any, scope map[string]any) (any, error) {
	switch t := template.(type) {
	case string:
		seg, err := segments(t)
		if err != nil {
			return nil, err
		}
		if len(seg) == 3 && seg[0] == "" && seg[2] == "" {
			return lookup(seg[1], scope)
		}
		return join(seg, scope, nil)
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, v := range t {
			r, err := Render(v, scope)
			if err != nil {
				return nil, err
			}
			out[k] = r
		}
		return out, nil
	case []any:
		out := make([]any, len(t))
		for i, v := range t {
			r, err := Render(v, scope)
			if err != nil {
				return nil, err
			}
			out[i] = r
		}
		return out, nil
	}
	return template, nil
}

func join(seg []string, scope map[string]any, escape func(before, value string) string) (string, error) {
	var b strings.Builder
	for i, s := range seg {
		if i%2 == 1 {
			v, err := lookup(s, scope)
			if err != nil {
				return "", err
			}
			switch v.(type) {
			case string, json.Number, bool, float64, int:
			default:
				return "", fmt.Errorf("%s cannot be used inside text", s)
			}
			s = fmt.Sprint(v)
			if escape != nil {
				s = escape(b.String(), s)
			}
		}
		b.WriteString(s)
	}
	return b.String(), nil
}

func lookup(path string, scope map[string]any) (any, error) {
	var cur any = scope
	for key := range strings.SplitSeq(path, ".") {
		var ok bool
		switch c := cur.(type) {
		case map[string]any:
			cur, ok = c[key]
		case []any:
			i, err := strconv.Atoi(key)
			if ok = err == nil && i >= 0 && i < len(c); ok {
				cur = c[i]
			}
		}
		if !ok {
			return nil, fmt.Errorf("%s has no value", path)
		}
	}
	return cur, nil
}

// RenderURL fills in a URL and escapes every value for its place, so a value
// can never add a path segment or a parameter.
func RenderURL(template string, scope map[string]any) (string, error) {
	seg, err := segments(template)
	if err != nil {
		return "", err
	}
	out, err := join(seg, scope, func(before, value string) string {
		if strings.Contains(before, "?") {
			return url.QueryEscape(value)
		}
		return url.PathEscape(value)
	})
	if err != nil {
		return "", err
	}
	path, _, _ := strings.Cut(out, "?")
	want, _, _ := strings.Cut(template, "?")
	if strings.Count(want, "/") > 2 {
		parts, tmpl := strings.Split(path, "/")[3:], strings.Split(want, "/")[3:]
		for i, p := range parts {
			if strings.Contains(tmpl[i], "${") && (p == "" || p == "." || p == "..") {
				return "", fmt.Errorf("a value in the URL path is %q, which would change the address", p)
			}
		}
	}
	return out, nil
}
