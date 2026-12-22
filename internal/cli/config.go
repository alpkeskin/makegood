package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/alpkeskin/makegood/internal/catalog"
	"github.com/alpkeskin/makegood/internal/engine"
	"github.com/alpkeskin/makegood/internal/notify"
	"github.com/alpkeskin/makegood/internal/service"
	"github.com/alpkeskin/makegood/internal/store"
)

type client struct {
	Name  string `yaml:"name"`
	Role  string `yaml:"role"`
	Token string `yaml:"token"`
	// Operations limits what an agent runs; nil means all.
	Operations  []string     `yaml:"operations"`
	DailyLimits []dailyLimit `yaml:"daily_limits"`
}

// dailyLimit is what an agent may do in one day with some operations.
type dailyLimit struct {
	Operations []string           `yaml:"operations"`
	Runs       *int               `yaml:"runs"` // nil means no limit on runs, 0 is refused
	Sum        map[string]float64 `yaml:"sum"`
}

// webhook is a program that gets notifications. Slack is set in the web UI.
type webhook struct {
	Name        string   `yaml:"name"`
	URL         string   `yaml:"url"`
	Secret      string   `yaml:"secret"`
	Operations  []string `yaml:"operations"`
	RemindAfter string   `yaml:"remind_after"`
}

// sweepConfig turns sweep on.
type sweepConfig struct {
	Every time.Duration `yaml:"every"`
	Limit int           `yaml:"limit"` // resources re-checked per operation and pass
}

// paths is one path or a list of them.
type paths []string

func (p *paths) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*p = paths{n.Value}
		return nil
	}
	return n.Decode((*[]string)(p))
}

type config struct {
	Listen   string   `yaml:"listen"`
	Database string   `yaml:"database"`
	Catalog  paths    `yaml:"catalog"`
	Clients  []client `yaml:"clients"`

	PublicURL     string       `yaml:"public_url"`
	Notify        []webhook    `yaml:"notify"`
	RetentionDays int          `yaml:"retention_days"`
	TrustedProxy  bool         `yaml:"trusted_proxy"`
	Sweep         *sweepConfig `yaml:"sweep"`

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
	c := &config{Listen: "127.0.0.1:7979", Database: "makegood.db", Catalog: paths{"catalog.yaml"}, dir: filepath.Dir(path)}
	d := yaml.NewDecoder(bytes.NewReader(raw))
	d.KnownFields(true)
	if err := d.Decode(c); err != nil && err != io.EOF {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := c.keepEmpty(raw); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if _, _, err := net.SplitHostPort(c.Listen); err != nil {
		return nil, fmt.Errorf("%s: listen must be an address and a port, such as 127.0.0.1:7979", path)
	}
	if c.RetentionDays < 0 {
		return nil, fmt.Errorf("%s: retention_days must be 0 to keep everything, or a number of days", path)
	}
	if s := c.Sweep; s != nil && (s.Every < time.Minute || s.Limit < 0) {
		if s.Every == 0 {
			return nil, fmt.Errorf("%s: sweep: every is needed, such as 1h", path)
		}
		if s.Limit < 0 {
			return nil, fmt.Errorf("%s: sweep: limit must be 0 for the default of 500, or more", path)
		}
		return nil, fmt.Errorf("%s: sweep: every must be at least 1m, since each pass asks the services", path)
	}
	if len(c.Catalog) == 0 || slices.Contains(c.Catalog, "") {
		return nil, fmt.Errorf("%s: catalog must name at least one file", path)
	}
	if c.Database, err = c.database(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for i, p := range c.Catalog {
		c.Catalog[i] = c.path(p)
	}
	return c, nil
}

// keepEmpty makes "operations:" without a value an empty list. YAML reads it
// like a missing field, which would allow every operation. In daily_limits it
// refuses every setting without a value, which YAML would drop without a word.
func (c *config) keepEmpty(raw []byte) error {
	var written struct {
		Clients []struct {
			Fields map[string]any `yaml:",inline"`
		} `yaml:"clients"`
	}
	if err := yaml.Unmarshal(raw, &written); err != nil {
		return err
	}
	for i, cl := range written.Clients {
		if v, there := cl.Fields["operations"]; there && v == nil {
			c.Clients[i].Operations = []string{}
		}
		if v, there := cl.Fields["daily_limits"]; there && hasNull(v) {
			return fmt.Errorf("client %s: daily_limits has a setting without a value; fill it in or remove it", c.Clients[i].Name)
		}
	}
	return nil
}

// hasNull reports whether something in a YAML value was left without a value.
func hasNull(v any) bool {
	switch v := v.(type) {
	case map[string]any:
		return slices.ContainsFunc(slices.Collect(maps.Values(v)), hasNull)
	case []any:
		return slices.ContainsFunc(v, hasNull)
	case map[any]any: // a key that is not text, such as ~
		return true
	}
	return v == nil
}

// database is a SQLite file next to the configuration, or a Postgres URL. A
// password may not be written in this file.
func (c *config) database() (string, error) {
	if strings.HasPrefix(c.Database, "env:") || strings.HasPrefix(c.Database, "file:") {
		return c.secret("database", c.Database)
	}
	if !isPostgres(c.Database) {
		return c.path(c.Database), nil
	}
	u, err := url.Parse(c.Database)
	if err != nil {
		return "", errors.New("database is not a URL that can be read")
	}
	if _, has := u.User.Password(); has || u.Query().Has("password") {
		return "", errors.New("database has a password in it; use env: or file:, or PGPASSWORD, so it is not kept in this file")
	}
	return c.Database, nil
}

func isPostgres(database string) bool {
	return strings.HasPrefix(database, "postgres://") || strings.HasPrefix(database, "postgresql://")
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
		if strings.EqualFold(cl.Name, store.SweepOwner) {
			return nil, fmt.Errorf("%s is a name makegood uses itself, for what sweep undoes; rename the client", store.SweepOwner)
		}
		if cl.Name == store.Everyone {
			return nil, fmt.Errorf("%s stands for all clients in a stop; rename the client", store.Everyone)
		}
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
		out[token] = service.Identity{Name: cl.Name, Role: service.Role(cl.Role), Operations: cl.Operations}
	}
	return out, nil
}

// checkClients checks the settings of clients that depend on the catalog.
func (c *config) checkClients(cat *catalog.Catalog) error {
	for _, cl := range c.Clients {
		if cl.Operations != nil {
			if cl.Role != "agent" {
				return fmt.Errorf("client %s: operations is only for role agent", cl.Name)
			}
			if len(cl.Operations) == 0 {
				return fmt.Errorf("client %s: operations is empty; leave it out to allow all", cl.Name)
			}
			if err := service.CheckOperations(cl.Operations, cat.Names()); err != nil {
				return fmt.Errorf("client %s: %w", cl.Name, err)
			}
		}
		if cl.DailyLimits == nil {
			continue
		}
		if cl.Role != "agent" {
			return fmt.Errorf("client %s: daily_limits is only for role agent", cl.Name)
		}
		if len(cl.DailyLimits) == 0 {
			return fmt.Errorf("client %s: daily_limits is empty; leave it out to set no limit", cl.Name)
		}
		for _, l := range cl.DailyLimits {
			if err := l.check(cat); err != nil {
				return fmt.Errorf("client %s: daily_limits: %w", cl.Name, err)
			}
		}
	}
	return nil
}

func (l dailyLimit) check(cat *catalog.Catalog) error {
	if len(l.Operations) == 0 {
		return errors.New("each limit needs operations, the ones it counts")
	}
	if err := service.CheckOperations(l.Operations, cat.Names()); err != nil {
		return err
	}
	if l.Sum != nil && len(l.Sum) == 0 {
		return errors.New("sum is empty; name an input field or leave it out")
	}
	if l.Runs == nil && l.Sum == nil {
		return errors.New("each limit needs runs or sum, or both")
	}
	if l.Runs != nil && *l.Runs < 1 {
		return errors.New("runs must be at least 1")
	}
	for _, field := range slices.Sorted(maps.Keys(l.Sum)) {
		// Written this way round so that .nan is refused too.
		if most := l.Sum[field]; !(most > 0) || math.IsInf(most, 1) {
			return fmt.Errorf("sum: %s must be a number that is more than 0", field)
		}
		if !strings.HasPrefix(field, "input.") {
			return fmt.Errorf("sum: %s must start with input.", field)
		}
		for _, name := range cat.Names() {
			// A hidden operation, such as a lookup, need not have the field. If
			// an agent runs it anyway, the missing number refuses it.
			if !cat.Hidden(name) && engine.Matches(l.Operations, name) && !cat.DeclaresInput(name, field) {
				return fmt.Errorf("sum: %s needs a number at %s, but its input does not declare one", name, field)
			}
		}
	}
	return nil
}

// limits returns the daily limits of each client that has any.
func (c *config) limits() map[string][]engine.Limit {
	out := map[string][]engine.Limit{}
	for _, cl := range c.Clients {
		for _, l := range cl.DailyLimits {
			limit := engine.Limit{Operations: l.Operations, Sum: l.Sum}
			if l.Runs != nil {
				limit.Runs = *l.Runs
			}
			out[cl.Name] = append(out[cl.Name], limit)
		}
	}
	return out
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
	link, err := notify.ParseLink(c.PublicURL)
	if err != nil {
		return nil, errors.New("notify needs public_url, the address where people open makegood, such as https://makegood.example.com")
	}
	var out []notify.Channel
	for _, ch := range c.Notify {
		if ch.Name == "" || slices.ContainsFunc(out, func(o notify.Channel) bool { return o.Name == ch.Name }) {
			return nil, fmt.Errorf("notify: the name %q is empty or used twice", ch.Name)
		}
		o, err := c.webhook(ch, catalog)
		if err != nil {
			return nil, fmt.Errorf("notify %s: %w", ch.Name, err)
		}
		o.Link = link
		out = append(out, o)
	}
	return out, nil
}

func (c *config) webhook(ch webhook, catalog []string) (o notify.Channel, err error) {
	o = notify.Channel{Name: ch.Name, Type: "webhook", Operations: ch.Operations}
	if o.URL, err = c.secret("url", ch.URL); err != nil {
		return o, err
	}
	if u, err := url.Parse(o.URL); err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return o, fmt.Errorf("%s does not hold an http or https address", ch.URL)
	}
	if ch.Secret != "" {
		if o.Secret, err = c.secret("secret", ch.Secret); err != nil {
			return o, err
		}
		if o.Secret == "" {
			return o, fmt.Errorf("%s is empty", ch.Secret)
		}
	}
	if err := service.CheckOperations(ch.Operations, catalog); err != nil {
		return o, err
	}
	o.RemindAfter, err = notify.ParseRemind(ch.RemindAfter)
	return o, err
}
