package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const sendTimeout = 20 * time.Second

var client = &http.Client{
	// A moved address has to be changed by a person, not followed.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (c *Channel) send(ctx context.Context, m Message) error {
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	var out any = m
	if c.Type == "slack" {
		out = map[string]string{"text": slackText(m)}
	}
	body, err := json.Marshal(out)
	if err != nil {
		return err
	}
	return c.post(ctx, body)
}

// Slack names the cause in the body, such as no_service or channel_is_archived.
var slackCause = regexp.MustCompile(`^[a-z_]{1,60}$`)

func (c *Channel) post(ctx context.Context, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(body))
	if err != nil {
		return errors.New("the url is not valid")
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Secret != "" {
		at := fmt.Sprint(time.Now().Unix())
		mac := hmac.New(sha256.New, []byte(c.Secret))
		mac.Write([]byte(at + "."))
		mac.Write(body)
		req.Header.Set("Makegood-Signature", "t="+at+",v1="+hex.EncodeToString(mac.Sum(nil)))
	}
	resp, err := client.Do(req)
	if err != nil {
		// The address of a webhook is a secret; keep it out of logs and pages.
		if inner := (*url.Error)(nil); errors.As(err, &inner) {
			err = inner.Err
		}
		return err
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		if c.Type == "slack" && slackCause.Match(answer) {
			return fmt.Errorf("Slack answered %s: %s", resp.Status, answer)
		}
		return fmt.Errorf("the other side answered %s", resp.Status)
	}
	return nil
}

func title(m Message) string {
	n := len(m.Questions)
	switch {
	case m.Type == "test":
		return "Test message from makegood"
	case m.Type == "findings" && len(m.Findings) == 1:
		return "sweep found 1 difference"
	case m.Type == "findings":
		return fmt.Sprintf("sweep found %d differences", len(m.Findings))
	case m.Type == "reminder" && n == 1:
		return "1 question still waits for a person"
	case m.Type == "reminder":
		return fmt.Sprintf("%d questions still wait for a person", n)
	case n == 1:
		return "1 question waits for a person"
	}
	return fmt.Sprintf("%d questions wait for a person", n)
}

const testBody = "Questions that need a person will arrive here."

func (q Question) title() string {
	if q.Kind == "approval" {
		return "Approve " + q.Operation
	}
	return "Decide"
}

func (q Question) detail() string {
	name := q.Task
	if name == "" {
		name = q.TransactionID
	}
	s := name + ", started by " + q.Client
	if q.Approvals > 1 {
		s += fmt.Sprintf(", needs %d people", q.Approvals)
	}
	if q.Reason != "" {
		s += ": " + short(q.Reason)
	}
	return s
}

// short keeps an error of another system from filling the message.
func short(s string) string {
	if r := []rune(s); len(r) > 300 {
		return string(r[:300]) + "..."
	}
	return s
}

const listed = 10 // the rest is behind the link

func slackText(m Message) string {
	safe := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace
	var b strings.Builder
	b.WriteString("*" + title(m) + "*")
	if m.Type == "test" {
		b.WriteString("\n" + testBody)
	}
	for i, f := range m.Findings {
		if i == listed {
			fmt.Fprintf(&b, "\nand %d more", len(m.Findings)-listed)
			break
		}
		fmt.Fprintf(&b, "\n<%s|%s>: %s", f.Link, safe(f.Operation+" "+f.ResourceID), safe(f.words()))
	}
	for i, q := range m.Questions {
		if i == listed {
			fmt.Fprintf(&b, "\nand %d more", len(m.Questions)-listed)
			break
		}
		fmt.Fprintf(&b, "\n<%s|%s>: %s", q.Link, safe(q.title()), safe(q.detail()))
	}
	return b.String()
}

func (f Finding) words() string {
	switch f.Kind {
	case "still_there":
		return "still there after it was undone"
	case "missing":
		return "makegood's records say it exists, the service does not have it"
	case "duplicate":
		return "duplicate of " + f.OtherID
	}
	return "not in makegood's records"
}
