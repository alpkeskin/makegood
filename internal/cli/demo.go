package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/alpkeskin/makegood/internal/fakeapi"
	"github.com/alpkeskin/makegood/internal/service"
)

const practiceAddress = "127.0.0.1:7980"

func demo(ctx context.Context, apiOnly bool, out io.Writer) error {
	if apiOnly {
		return practiceAPI(ctx, out)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	say := func(format string, a ...any) { fmt.Fprintf(out, format+"\n", a...) }

	say("An agent refunds payment pay_42. The program dies at the worst moment: the")
	say("payment service has made the refund, but nobody has seen its reply yet.\n")

	say("With makegood")
	made, err := demoMakegood(ctx, out, say)
	if err != nil {
		return err
	}
	say("  Refunds made with makegood: %d\n", made)

	say("With a plain retry")
	made, err = demoNaive(say)
	if err != nil {
		return err
	}
	say("  Refunds made with a plain retry: %d\n", made)
	say("Try it with your own API: makegood init")
	return nil
}

// listenAPI serves a fresh payment API on a local port.
func listenAPI(address string, api *fakeapi.API) (url string, stop func(), err error) {
	l, err := net.Listen("tcp", address)
	if err != nil {
		return "", nil, err
	}
	srv := &http.Server{Handler: api, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(l) }()
	return "http://" + l.Addr().String(), func() { srv.Close() }, nil
}

func practiceAPI(ctx context.Context, out io.Writer) error {
	api := fakeapi.New()
	api.Applied = func(kind, target string) { fmt.Fprintf(out, "%s %s\n", service.Clean(kind), service.Clean(target)) }
	_, stop, err := listenAPI(practiceAddress, api)
	if err != nil {
		return err
	}
	defer stop()
	fmt.Fprintf(out, "The practice API is at http://%s. It prints what really happens. Stop it with Ctrl-C.\n", practiceAddress)
	<-ctx.Done()
	return nil
}

func demoMakegood(ctx context.Context, out io.Writer, say func(string, ...any)) (int, error) {
	dir, err := os.MkdirTemp("", "makegood-demo")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(dir)
	if err := initDir(dir, io.Discard); err != nil {
		return 0, err
	}

	applied, gone := make(chan struct{}, 1), make(chan struct{})
	api := fakeapi.New()
	api.Applied = func(string, string) {
		select {
		case applied <- struct{}{}:
			<-gone // the reply is held back until makegood is dead
		default:
		}
	}
	apiURL, stopAPI, err := listenAPI("127.0.0.1:0", api)
	if err != nil {
		return 0, err
	}
	defer stopAPI()

	address, err := freeAddress()
	if err != nil {
		return 0, err
	}
	cfgPath := filepath.Join(dir, "makegood.yaml")
	for file, edits := range map[string][]string{
		cfgPath:                            {"127.0.0.1:7979", address},
		filepath.Join(dir, "catalog.yaml"): {"http://" + practiceAddress, apiURL, "settle: 5s", "settle: 1s"},
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			return 0, err
		}
		if err := os.WriteFile(file, []byte(strings.NewReplacer(edits...).Replace(string(b))), 0o600); err != nil {
			return 0, err
		}
	}
	cfg, err := loadConfig(cfgPath)
	if err != nil {
		return 0, err
	}
	var r remote
	if r.url, _, r.token, err = cfg.operator(""); err != nil {
		return 0, err
	}

	stop, err := child(ctx, cfgPath, address)
	if err != nil {
		return 0, err
	}
	defer func() { stop() }()
	var tx service.Transaction
	if err := r.do("POST", "/v1/transactions", service.BeginRequest{Key: "refund-pay_42", Operations: []service.OperationRequest{
		{ID: "refund", Operation: "payment.refund", Input: []byte(`{"payment":"pay_42","amount":120}`)},
	}}, &tx); err != nil {
		return 0, err
	}
	select {
	case <-applied:
	case <-ctx.Done():
		return 0, errors.New("the demo took too long")
	}
	say("  The refund was made. makegood was killed before it could see the reply.")
	stop()
	close(gone)

	if stop, err = child(ctx, cfgPath, address); err != nil {
		return 0, err
	}
	say("  makegood is back. It does not know what happened, so it asks instead of")
	say("  sending the refund again.\n")
	for !tx.State.Final() {
		select {
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done():
			return 0, errors.New("the demo took too long")
		}
		if err := r.do("GET", txPath(tx.ID), nil, &tx); err != nil {
			return 0, err
		}
	}
	var shown bytes.Buffer
	printTx(&shown, &tx)
	for line := range strings.Lines(shown.String()) {
		fmt.Fprint(out, "    "+line)
	}
	say("")
	return api.Count("refund", "pay_42"), nil
}

func freeAddress() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer l.Close()
	return l.Addr().String(), nil
}

// child runs a real makegood server and waits until it answers. stop kills it
// without warning.
func child(ctx context.Context, cfgPath, address string) (stop func(), err error) {
	self, err := os.Executable()
	if err != nil {
		return func() {}, err
	}
	var log bytes.Buffer
	cmd := exec.CommandContext(ctx, self, "serve", "--config", cfgPath)
	cmd.Stderr = &log
	if err := cmd.Start(); err != nil {
		return func() {}, err
	}
	ended := make(chan struct{})
	go func() { _ = cmd.Wait(); close(ended) }()
	stop = func() { _ = cmd.Process.Kill(); <-ended }
	for {
		if c, err := net.DialTimeout("tcp", address, time.Second); err == nil {
			c.Close()
			return stop, nil
		}
		select {
		case <-ended:
			return stop, fmt.Errorf("the demo server did not start: %s", log.String())
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// demoNaive is what a program without a memory does: no reply, so try again.
func demoNaive(say func(string, ...any)) (int, error) {
	api := fakeapi.New()
	var lost atomic.Bool
	api.Applied = func(string, string) {
		if !lost.Swap(true) {
			panic(http.ErrAbortHandler) // the connection dies before the reply
		}
	}
	url, stop, err := listenAPI("127.0.0.1:0", api)
	if err != nil {
		return 0, err
	}
	defer stop()
	for {
		resp, err := http.Post(url+"/refunds", "application/json", strings.NewReader(`{"payment":"pay_42","amount":120}`))
		if err != nil {
			say("  The refund was made, but the reply was lost. The agent tries again.")
			continue
		}
		resp.Body.Close()
		return api.Count("refund", "pay_42"), nil
	}
}
