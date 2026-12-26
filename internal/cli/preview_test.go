package cli

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPreviewCommand(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("preview made a call") }))
	defer api.Close()
	t.Setenv("PAY_TOKEN", "s3cret")
	cfg, _, _ := live(t, `operations:
  pay.refund:
    effect: irreversible
    input: { type: object, required: [id, amount], properties: { id: { type: string }, amount: { type: number } } }
    request: { method: POST, url: "`+api.URL+`/r/${input.id}", bearer: env:PAY_TOKEN, json: { a: "${input.amount}" } }
    idempotency: { header: Idempotency-Key, ttl: 1h }
    approval_above: { input.amount: 100 }
`)
	code, out, errs := run(t, "preview", "pay.refund", "--input", `{"id":"p1","amount":250}`, "--config", cfg)
	for _, want := range []string{"pay.refund  irreversible", `POST ` + api.URL + `/r/p1`, "Authorization: Bearer env:PAY_TOKEN", `{"a":250}`,
		"one person", "send again with the same key, then ask a person", "not possible", "Nothing was sent."} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if code != 0 || strings.Contains(out, "s3cret") {
		t.Errorf("%d %s\n%s", code, errs, out)
	}
	if code, out, errs = run(t, "preview", "pay.refund", "--config", cfg); code != 1 || !strings.Contains(out, "problem     invalid_input") || !strings.Contains(errs, "would be refused") {
		t.Errorf("%d %s\n%s", code, errs, out)
	}
	if code, _, _ = run(t, "preview", "pay.refund", "--input", "{", "--config", cfg); code != 2 {
		t.Errorf("exit %d for input that is not JSON", code)
	}
	if code, out, _ = run(t, "preview", "pay.refund", "--input", `{"id":"p1","amount":1}`, "--as", "nobody", "--config", cfg); code != 1 || out != "" {
		t.Errorf("%d %s", code, out)
	}
	if code, out, _ = run(t, "list", "--config", cfg); code != 0 || !strings.Contains(out, "No transactions.") {
		t.Errorf("%d %s", code, out)
	}
}
