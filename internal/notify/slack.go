package notify

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/alpkeskin/makegood/internal/service"
	"github.com/alpkeskin/makegood/internal/store"
)

// SlackChange says what to set. What is nil stays as it is.
type SlackChange struct {
	URL         *string   `json:"url"`
	Link        *string   `json:"link"`
	Operations  *[]string `json:"operations"`
	RemindAfter *string   `json:"remind_after"` // empty for never
}

var validName = regexp.MustCompile(`^[\pL\pN#_-][\pL\pN #._-]{0,63}$`)

func refuse(code, message string) error { return &service.Error{Code: code, Message: message} }

// ParseRemind reads how often to remind; empty means never.
func ParseRemind(s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < time.Minute {
		return 0, refuse("invalid_request", "remind_after must be a duration of at least 1m, such as 4h")
	}
	return d, nil
}

// ParseLink checks the address where people open makegood.
func ParseLink(s string) (string, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(s), "/"))
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", refuse("invalid_request", "the address of makegood must look like https://makegood.example.com")
	}
	return u.String(), nil
}

// slackURL accepts only Slack itself. Anything else would let an admin of the
// web page send requests into the network of the server.
func slackURL(s string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Scheme != "https" || u.Host != "hooks.slack.com" && u.Host != "hooks.slack-gov.com" ||
		!strings.HasPrefix(u.Path, "/services/") || len(u.Path) < 20 || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", refuse("invalid_request", "this is not a Slack webhook; it starts with https://hooks.slack.com/services/")
	}
	return u.String(), nil
}

func (ch SlackChange) apply(c *store.Channel, catalog []string) (err error) {
	if ch.URL != nil {
		if c.URL, err = slackURL(*ch.URL); err != nil {
			return err
		}
	}
	if ch.Link != nil {
		if c.Link, err = ParseLink(*ch.Link); err != nil {
			return err
		}
	}
	if ch.Operations != nil {
		if err := service.CheckOperations(*ch.Operations, catalog); err != nil {
			return err
		}
		c.Operations = *ch.Operations
	}
	if ch.RemindAfter != nil {
		if c.RemindAfter, err = ParseRemind(*ch.RemindAfter); err != nil {
			return err
		}
	}
	return nil
}

func slack(c store.Channel) Channel {
	return Channel{Name: c.Name, Type: "slack", URL: c.URL, Link: c.Link, Operations: c.Operations, RemindAfter: c.RemindAfter}
}

func (n *Notifier) find(name string) int {
	for i, c := range n.channels {
		if c.Name == name {
			return i
		}
	}
	return -1
}

func record(by, typ string, c store.Channel, newAddress bool) store.AuditEntry {
	data := map[string]any{"channel": c.Name}
	if len(c.Operations) > 0 {
		data["operations"] = c.Operations
	}
	if newAddress {
		data["new_address"] = true
	}
	return store.AuditEntry{Time: time.Now(), By: by, Type: typ, Data: data}
}

// AddSlack starts to write to a Slack channel, from now on.
func (n *Notifier) AddSlack(who service.Identity, name string, ch SlackChange, catalog []string) (Status, error) {
	if err := service.OnlyAdmins(who); err != nil {
		return Status{}, err
	}
	saved := store.Channel{Name: strings.TrimSpace(name)}
	if !validName.MatchString(saved.Name) {
		return Status{}, refuse("invalid_request", "a name has 1 to 64 letters, digits, spaces or # . _ -, such as #approvals")
	}
	empty := ""
	if ch.URL == nil {
		ch.URL = &empty
	}
	if ch.Link == nil {
		ch.Link = &empty
	}
	if err := ch.apply(&saved, catalog); err != nil {
		return Status{}, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.find(saved.Name) >= 0 {
		return Status{}, refuse("name_taken", "there is already a channel called "+saved.Name)
	}
	if err := n.store.SaveChannel(saved, record(who.Name, "channel.added", saved, false)); err != nil {
		return Status{}, err
	}
	c, err := n.load(slack(saved))
	if err != nil {
		return Status{}, err
	}
	n.channels = append(n.channels, c)
	n.launch(c)
	return c.status(), nil
}

// own finds a channel that can be changed here.
func (n *Notifier) own(name string) (int, error) {
	i := n.find(name)
	if i < 0 {
		return i, refuse("channel_not_found", "there is no channel called "+name)
	}
	if n.channels[i].Type != "slack" {
		return i, refuse("invalid_request", "this channel is set in makegood.yaml")
	}
	return i, nil
}

// ChangeSlack takes effect at once. What could not be sent yet is tried again
// right away, because the change may be the cure.
func (n *Notifier) ChangeSlack(who service.Identity, name string, ch SlackChange, catalog []string) (Status, error) {
	if err := service.OnlyAdmins(who); err != nil {
		return Status{}, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	i, err := n.own(name)
	if err != nil {
		return Status{}, err
	}
	old := n.channels[i]
	saved := store.Channel{Name: old.Name, URL: old.URL, Link: old.Link, Operations: old.Operations, RemindAfter: old.RemindAfter}
	if err := ch.apply(&saved, catalog); err != nil {
		return Status{}, err
	}
	if saved.URL != old.URL || saved.Link != old.Link || saved.RemindAfter != old.RemindAfter || !slices.Equal(saved.Operations, old.Operations) {
		if err := n.store.SaveChannel(saved, record(who.Name, "channel.changed", saved, saved.URL != old.URL)); err != nil {
			return Status{}, err
		}
	}
	old.halt()
	c := &channel{Channel: slack(saved), cursor: old.cursor, pos: old.cursor.Seq}
	c.cursor.Attempts, c.cursor.NextAt, c.cursor.Error = 0, time.Time{}, ""
	n.channels[i] = c
	n.launch(c)
	return c.status(), nil
}

func (n *Notifier) RemoveSlack(who service.Identity, name string) error {
	if err := service.OnlyAdmins(who); err != nil {
		return err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	i, err := n.own(name)
	if err != nil {
		return err
	}
	c := n.channels[i]
	c.halt() // first, or it could save its position again
	if err := n.store.RemoveChannel(name, record(who.Name, "channel.removed", store.Channel{Name: name}, false)); err != nil {
		n.launch(c)
		return err
	}
	n.channels = append(n.channels[:i], n.channels[i+1:]...)
	return nil
}
