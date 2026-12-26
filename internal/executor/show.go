package executor

import (
	"context"
	"encoding/json"
	"io"
	"strings"

	"github.com/alpkeskin/makegood/internal/catalog"
)

// Shown is what a call would send, for people to read.
type Shown struct {
	Method    string            `json:"method,omitempty"`
	URL       string            `json:"url,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	Body      any               `json:"body,omitempty"`
	Server    string            `json:"server,omitempty"`
	Tool      string            `json:"tool,omitempty"`
	Arguments any               `json:"arguments,omitempty"`
}

// Show builds the request of a call and sends nothing. It uses the code that
// sends, so the two cannot differ. Credentials appear by name, sensitive input
// as ***. An error means that the request could never be sent.
func Show(c catalog.Call) (*Shown, error) {
	if _, err := show(c); err != nil {
		return nil, err
	}
	return show(catalog.Shown(c))
}

func show(c catalog.Call) (*Shown, error) {
	if t := c.Def.Tool; t != nil {
		arguments, err := toolArguments(c)
		return &Shown{Server: t.ServerName, Tool: t.Name, Arguments: arguments}, err
	}
	req, err := build(context.Background(), c, func(name string) (string, error) { return "env:" + name, nil })
	if err != nil {
		return nil, err
	}
	plain := func(s string) string { return strings.ReplaceAll(s, "%2A%2A%2A", "***") }
	out := &Shown{Method: req.Method, URL: plain(req.URL.String()), Headers: map[string]string{}}
	for k := range req.Header {
		out.Headers[k] = req.Header.Get(k)
	}
	if req.Body != nil {
		b, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		if out.Body = plain(string(b)); c.Def.Request.JSON != nil {
			out.Body = json.RawMessage(b)
		}
	}
	return out, nil
}
