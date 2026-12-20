package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"strings"
	"time"
)

const sendTimeout = 20 * time.Second

var client = &http.Client{
	// A moved address has to be changed in the configuration, not followed.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (c *channel) send(ctx context.Context, m Message) error {
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	switch c.Type {
	case "email":
		return c.mail(ctx, m)
	case "slack":
		body, err := json.Marshal(map[string]string{"text": slackText(m)})
		if err != nil {
			return err
		}
		return c.post(ctx, body)
	}
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return c.post(ctx, body)
}

func (c *channel) post(ctx context.Context, body []byte) error {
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
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("the other side answered %s", resp.Status)
	}
	return nil
}

func title(m Message) string {
	n := len(m.Questions)
	switch {
	case m.Type == "test":
		return "Test message from makegood"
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
	for i, q := range m.Questions {
		if i == listed {
			fmt.Fprintf(&b, "\nand %d more", len(m.Questions)-listed)
			break
		}
		fmt.Fprintf(&b, "\n<%s|%s>: %s", q.Link, safe(q.title()), safe(q.detail()))
	}
	return b.String()
}

func mailText(m Message) string {
	var b strings.Builder
	if m.Type == "test" {
		b.WriteString(testBody + "\r\n")
	}
	for i, q := range m.Questions {
		if i == listed {
			fmt.Fprintf(&b, "And %d more.\r\n", len(m.Questions)-listed)
			break
		}
		fmt.Fprintf(&b, "%s: %s\r\n%s\r\n\r\n", q.title(), q.detail(), q.Link)
	}
	return b.String()
}

func (c *channel) mail(ctx context.Context, m Message) (err error) {
	host, port, err := net.SplitHostPort(c.SMTP)
	if err != nil {
		return err
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", c.SMTP)
	if err != nil {
		return err
	}
	defer conn.Close()
	if end, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(end)
	}
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	secure := port == "465"
	if secure {
		conn = tls.Client(conn, &tls.Config{ServerName: host})
	}
	s, err := smtp.NewClient(conn, host)
	if err != nil {
		return err
	}
	if ok, _ := s.Extension("STARTTLS"); ok && !secure {
		if err := s.StartTLS(&tls.Config{ServerName: host}); err != nil {
			return err
		}
		secure = true
	}
	if ip := net.ParseIP(host); !secure && host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("the mail server offers no TLS, so nothing was sent")
	}
	if c.User != "" {
		if err := s.Auth(smtp.PlainAuth("", c.User, c.Password, host)); err != nil {
			return err
		}
	}
	if err := s.Mail(c.From); err != nil {
		return err
	}
	for _, to := range c.To {
		if err := s.Rcpt(to); err != nil {
			return fmt.Errorf("%s: %w", to, err)
		}
	}
	w, err := s.Data()
	if err != nil {
		return err
	}
	_, domain, _ := strings.Cut(c.From, "@")
	fmt.Fprintf(w, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@%s>\r\nAuto-Submitted: auto-generated\r\n"+
		"MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n",
		c.From, strings.Join(c.To, ", "), mime.QEncoding.Encode("utf-8", "makegood: "+title(m)),
		time.Now().Format(time.RFC1123Z), rand.Text(), domain)
	for body := base64.StdEncoding.EncodeToString([]byte(mailText(m))); body != ""; {
		n := min(76, len(body))
		fmt.Fprintf(w, "%s\r\n", body[:n])
		body = body[n:]
	}
	if err := w.Close(); err != nil {
		return err
	}
	_ = s.Quit() // the message is accepted already
	return nil
}
