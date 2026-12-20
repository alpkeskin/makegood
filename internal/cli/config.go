package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/alpkeskin/makegood/internal/notify"
	"github.com/alpkeskin/makegood/internal/service"
)

type client struct {
	Name  string `yaml:"name"`
	Role  string `yaml:"role"`
	Token string `yaml:"token"`
}

type channel struct {
	Name        string   `yaml:"name"`
	Type        string   `yaml:"type"`
	URL         string   `yaml:"url"`
	Secret      string   `yaml:"secret"`
	SMTP        string   `yaml:"smtp"`
	User        string   `yaml:"user"`
	Password    string   `yaml:"password"`
	From        string   `yaml:"from"`
	To          []string `yaml:"to"`
	Operations  []string `yaml:"operations"`
	RemindAfter string   `yaml:"remind_after"`
}

type config struct {
	Listen   string   `yaml:"listen"`
	Database string   `yaml:"database"`
	Catalog  string   `yaml:"catalog"`
	Clients  []client `yaml:"clients"`

	PublicURL     string    `yaml:"public_url"`
	Notify        []channel `yaml:"notify"`
	RetentionDays int       `yaml:"retention_days"`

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
	if c.RetentionDays < 0 {
		return nil, fmt.Errorf("%s: retention_days must be 0 to keep everything, or a number of days", path)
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

// secret reads a value that the configuration only points to.
func (c *config) secret(field, ref string) (string, error) {
	var value string
	if name, ok := strings.CutPrefix(ref, "env:"); ok {
		value = strings.TrimSpace(os.Getenv(name))
	} else if name, ok := strings.CutPrefix(ref, "file:"); ok {
		b, err := os.ReadFile(c.path(name))
		if err != nil {
			return "", err
		}
		value = strings.TrimSpace(string(b))
	} else {
		return "", fmt.Errorf("%s must start with file: or env:, so it is not kept in this file", field)
	}
	return value, nil
}

func (c *config) token(cl client) (string, error) {
	token, err := c.secret("token", cl.Token)
	if err != nil {
		return "", fmt.Errorf("client %s: %w", cl.Name, err)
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
		if !slices.Contains([]string{"agent", "operator", "viewer"}, cl.Role) {
			return nil, fmt.Errorf("client %s: role must be agent, operator or viewer", cl.Name)
		}
		token, err := c.token(cl)
		if err != nil {
			return nil, err
		}
		if other, taken := out[token]; taken {
			return nil, fmt.Errorf("clients %s and %s have the same token", other.Name, cl.Name)
		}
		out[token] = service.Identity{Name: cl.Name, Role: service.Role(cl.Role)}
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

// channels checks where notifications go and reads their secrets.
func (c *config) channels(catalog []string) ([]notify.Channel, error) {
	if len(c.Notify) == 0 {
		return nil, nil
	}
	if u, err := url.Parse(c.PublicURL); err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return nil, errors.New("notify needs public_url, the address where people open makegood, such as https://makegood.example.com")
	}
	var out []notify.Channel
	for _, ch := range c.Notify {
		fail := func(err error) ([]notify.Channel, error) {
			return nil, fmt.Errorf("notify %s: %w", ch.Name, err)
		}
		if ch.Name == "" || slices.ContainsFunc(out, func(o notify.Channel) bool { return o.Name == ch.Name }) {
			return nil, fmt.Errorf("notify: the name %q is empty or used twice", ch.Name)
		}
		o := notify.Channel{Name: ch.Name, Type: ch.Type, To: ch.To, From: ch.From, SMTP: ch.SMTP, User: ch.User, Operations: ch.Operations}
		read := func(field, ref string, into *string) (err error) {
			if *into, err = c.secret(field, ref); err == nil && *into == "" {
				err = fmt.Errorf("%s is empty", ref)
			}
			return err
		}
		switch ch.Type {
		case "slack", "webhook":
			if ch.SMTP+ch.User+ch.Password+ch.From != "" || len(ch.To) > 0 || ch.Type == "slack" && ch.Secret != "" {
				return fail(fmt.Errorf("%s takes only url%s", ch.Type, map[string]string{"webhook": " and secret"}[ch.Type]))
			}
			if err := read("url", ch.URL, &o.URL); err != nil {
				return fail(err)
			}
			if u, err := url.Parse(o.URL); err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
				return fail(fmt.Errorf("%s does not hold an http or https address", ch.URL))
			}
			if ch.Secret != "" {
				if err := read("secret", ch.Secret, &o.Secret); err != nil {
					return fail(err)
				}
			}
		case "email":
			if ch.URL+ch.Secret != "" {
				return fail(errors.New("email takes no url or secret"))
			}
			if _, _, err := net.SplitHostPort(ch.SMTP); err != nil {
				return fail(errors.New("smtp must be a server and a port, such as smtp.example.com:587"))
			}
			if len(ch.To) == 0 {
				return fail(errors.New("to is empty"))
			}
			for _, address := range append([]string{ch.From}, ch.To...) {
				if a, err := mail.ParseAddress(address); err != nil || a.Address != address {
					return fail(fmt.Errorf("%q is not a plain mail address", address))
				}
			}
			if (ch.User == "") != (ch.Password == "") {
				return fail(errors.New("user and password belong together"))
			}
			if ch.Password != "" {
				if err := read("password", ch.Password, &o.Password); err != nil {
					return fail(err)
				}
			}
		default:
			return fail(errors.New("type must be slack, webhook or email"))
		}
		for _, p := range ch.Operations {
			if !slices.ContainsFunc(catalog, func(name string) bool { return service.Matches([]string{p}, name) }) {
				return fail(fmt.Errorf("no operation in the catalog matches %q", p))
			}
		}
		if ch.RemindAfter != "" {
			d, err := time.ParseDuration(ch.RemindAfter)
			if err != nil || d < time.Minute {
				return fail(errors.New("remind_after must be a duration of at least 1m, such as 4h"))
			}
			o.RemindAfter = d
		}
		out = append(out, o)
	}
	return out, nil
}
