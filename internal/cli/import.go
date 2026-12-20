package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.yaml.in/yaml/v3"

	"github.com/alpkeskin/makegood/internal/catalog"
	"github.com/alpkeskin/makegood/internal/executor"
)

const draftHeader = `# A draft from the tools of one MCP server. Nothing in it can run until
# makegood.yaml names this file under catalog.
#
# 1. Delete the operations your agents do not need.
# 2. The server cannot say what makegood must know. For everything that changes
#    something, add how to find out whether it happened (check, or
#    safe_to_repeat) and how to undo it (effect and compensate). Until then a
#    lost reply waits for a person, and a rollback leaves the effect in place.
# 3. Limit what needs a person: approval_above.
#
# output keeps the whole reply in the database. Keep only the fields you need,
# such as { id: "${response.id}" }.
`

// draft is an operation in the order people read it.
type draft struct {
	Description string `yaml:"description,omitempty"`
	Effect      string `yaml:"effect,omitempty"`
	Tool        struct {
		Server string `yaml:"server"`
		Name   string `yaml:"name"`
	} `yaml:"tool"`
	Input  any               `yaml:"input"`
	Output map[string]string `yaml:"output"`
}

// importTools writes a catalog for the tools of an MCP server to out.
func importTools(ctx context.Context, name, url, bearer, env string, command []string, out, errOut io.Writer) error {
	if !regexp.MustCompile(`^[A-Za-z0-9_-]+$`).MatchString(name) {
		return wrongUse{errors.New("NAME is letters, digits, '_' or '-'; it starts the name of every operation")}
	}
	if (url == "") == (len(command) == 0) {
		return wrongUse{errors.New("usage: makegood import NAME --url URL, or makegood import NAME -- PROGRAM [ARGUMENT...]")}
	}
	server := &catalog.Server{URL: url, Bearer: bearer, Command: command}
	settings := map[string]any{}
	if url != "" {
		settings["url"] = url
	} else {
		settings["command"] = command
	}
	if bearer != "" {
		settings["bearer"] = bearer
	}
	if env != "" {
		server.Env = map[string]string{}
		for pair := range strings.SplitSeq(env, ",") {
			k, v, ok := strings.Cut(pair, "=")
			if !ok || k == "" {
				return wrongUse{errors.New("--env is NAME=env:VARIABLE, several with commas")}
			}
			server.Env[k] = v
		}
		settings["env"] = server.Env
	}
	head, err := toYAML(map[string]any{"servers": map[string]any{name: settings}})
	if err != nil {
		return err
	}
	head += "\noperations:"
	// A wrong address or a written-out credential is found before it is used.
	if err := loads(head + "\n  x: { tool: { server: " + name + ", name: x } }\n"); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	tools, err := executor.NewHTTP().Tools(ctx, server)
	if err != nil {
		return fmt.Errorf("cannot read the tools of the MCP server: %w", err)
	}
	var b strings.Builder
	b.WriteString(draftHeader + head + "\n")
	used, written := map[string]bool{}, 0
	for _, t := range tools {
		op, text, err := draftOf(name, t)
		if err == nil && used[catalog.ToolName(op)] {
			err = errors.New("another tool has nearly the same name")
		}
		if err == nil {
			err = loads(head + "\n" + text)
		}
		if err != nil {
			fmt.Fprintf(errOut, "left out %q: %v\n", t.Name, err)
			continue
		}
		used[catalog.ToolName(op)] = true
		written++
		b.WriteString(text + "\n")
	}
	if written == 0 {
		return errors.New("the MCP server has no tools that can be operations")
	}
	if _, err := io.WriteString(out, strings.TrimSuffix(b.String(), "\n")); err != nil {
		return err
	}
	fmt.Fprintf(errOut, "wrote %d operations; read the comments at the top before you use them\n", written)
	return nil
}

func draftOf(server string, t *sdk.Tool) (name, text string, err error) {
	name = server + "." + regexp.MustCompile(`[^A-Za-z0-9_-]+`).ReplaceAllString(t.Name, "_")
	d := draft{Description: t.Description, Output: map[string]string{"result": "${response}"}}
	d.Tool.Server, d.Tool.Name = server, t.Name
	raw, err := json.Marshal(t.InputSchema)
	if err != nil {
		return "", "", err
	}
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		return "", "", err
	}
	delete(schema, "$schema") // makegood reads every schema as draft 2020-12
	d.Input = schema
	note := "# Changes something. Add how to check it and how to undo it."
	// These are claims of the server, so a person has to agree.
	if a := t.Annotations; a != nil && a.ReadOnlyHint {
		d.Effect = "none"
		note = "# The server says that this only reads. If that is wrong, remove effect: none,\n# because makegood repeats it without asking."
	} else if a != nil && a.IdempotentHint {
		note += "\n# The server says that doing it twice is the same as once. If you agree, add\n# safe_to_repeat: true"
	}
	body, err := toYAML(map[string]draft{name: d})
	if err != nil {
		return "", "", err
	}
	var b strings.Builder
	for line := range strings.Lines(note + "\n" + body) {
		if line != "\n" {
			b.WriteString("  ")
		}
		b.WriteString(line)
	}
	return name, b.String(), nil
}

func toYAML(v any) (string, error) {
	var b bytes.Buffer
	e := yaml.NewEncoder(&b)
	e.SetIndent(2)
	err := e.Encode(v)
	return b.String(), err
}

// loads checks a catalog the way makegood serve would read it.
func loads(text string) error {
	dir, err := os.MkdirTemp("", "makegood")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "draft")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		return err
	}
	_, err = catalog.Load(path)
	if err != nil {
		return errors.New(strings.ReplaceAll(err.Error(), path+":", ""))
	}
	return nil
}
