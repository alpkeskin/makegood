package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/alpkeskin/makegood/internal/service"
)

type client struct {
	Name  string `yaml:"name"`
	Role  string `yaml:"role"`
	Token string `yaml:"token"`
}

type config struct {
	Listen   string   `yaml:"listen"`
	Database string   `yaml:"database"`
	Catalog  string   `yaml:"catalog"`
	Clients  []client `yaml:"clients"`

	dir string
}

func loadConfig(path string) (*config, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("there is no %s; create one with: makegood init", path)
	}
	if err != nil {
		return nil, err
	}
	c := &config{Listen: "127.0.0.1:7979", Database: "makegood.db", Catalog: "catalog.yaml", dir: filepath.Dir(path)}
	d := yaml.NewDecoder(bytes.NewReader(raw))
	d.KnownFields(true)
	if err := d.Decode(c); err != nil && err != io.EOF {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if _, _, err := net.SplitHostPort(c.Listen); err != nil {
		return nil, fmt.Errorf("%s: listen must be an address and a port, such as 127.0.0.1:7979", path)
	}
	c.Database, c.Catalog = c.path(c.Database), c.path(c.Catalog)
	return c, nil
}

func (c *config) path(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(c.dir, p)
}

func (c *config) token(cl client) (string, error) {
	var token string
	if name, ok := strings.CutPrefix(cl.Token, "env:"); ok {
		token = strings.TrimSpace(os.Getenv(name))
	} else if name, ok := strings.CutPrefix(cl.Token, "file:"); ok {
		b, err := os.ReadFile(c.path(name))
		if err != nil {
			return "", fmt.Errorf("client %s: %w", cl.Name, err)
		}
		token = strings.TrimSpace(string(b))
	} else {
		return "", fmt.Errorf("client %s: token must start with file: or env:, so it is not kept in this file", cl.Name)
	}
	if len(token) < 16 {
		return "", fmt.Errorf("client %s: the token from %s has fewer than 16 characters", cl.Name, cl.Token)
	}
	return token, nil
}

func (c *config) identities() (map[string]service.Identity, error) {
	if len(c.Clients) == 0 {
		return nil, errors.New("the configuration has no clients, so nobody could connect")
	}
	out, names := map[string]service.Identity{}, map[string]bool{}
	for _, cl := range c.Clients {
		if cl.Name == "" || names[cl.Name] {
			return nil, fmt.Errorf("client name %q is empty or used twice", cl.Name)
		}
		names[cl.Name] = true
		if cl.Role != "agent" && cl.Role != "operator" {
			return nil, fmt.Errorf("client %s: role must be agent or operator", cl.Name)
		}
		token, err := c.token(cl)
		if err != nil {
			return nil, err
		}
		if other, taken := out[token]; taken {
			return nil, fmt.Errorf("clients %s and %s have the same token", other.Name, cl.Name)
		}
		out[token] = service.Identity{Name: cl.Name, Operator: cl.Role == "operator"}
	}
	return out, nil
}

// operator returns where the server is, and the operator to act as with their
// token. Without a name it is the first one whose token can be read here.
func (c *config) operator(as string) (url, name, token string, err error) {
	host, port, _ := net.SplitHostPort(c.Listen)
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	var problems error
	for _, cl := range c.Clients {
		if cl.Role != "operator" || as != "" && as != cl.Name {
			continue
		}
		token, err := c.token(cl)
		if err == nil {
			return "http://" + net.JoinHostPort(host, port), cl.Name, token, nil
		}
		problems = errors.Join(problems, err)
	}
	if problems != nil {
		return "", "", "", problems
	}
	if as != "" {
		return "", "", "", fmt.Errorf("the configuration has no operator named %s", as)
	}
	return "", "", "", errors.New("the configuration has no client with role operator")
}
