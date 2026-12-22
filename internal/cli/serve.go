package cli

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"crypto/rand"

	"github.com/alpkeskin/makegood/internal/api"
	"github.com/alpkeskin/makegood/internal/catalog"
	"github.com/alpkeskin/makegood/internal/executor"
	"github.com/alpkeskin/makegood/internal/mcp"
	"github.com/alpkeskin/makegood/internal/metrics"
	"github.com/alpkeskin/makegood/internal/notify"
	"github.com/alpkeskin/makegood/internal/runner"
	"github.com/alpkeskin/makegood/internal/service"
	"github.com/alpkeskin/makegood/internal/store"
	"github.com/alpkeskin/makegood/internal/sweep"
	"github.com/alpkeskin/makegood/internal/web"
	"github.com/alpkeskin/makegood/ui"
)

//go:embed example
var example embed.FS

func initDir(dir string, out io.Writer) error {
	files := map[string][]byte{}
	order := []string{"makegood.yaml", "catalog.yaml", "agent.token", "operator.token"}
	for _, name := range order[:2] {
		files[name], _ = example.ReadFile("example/" + name)
	}
	for _, name := range order[2:] {
		files[name] = []byte(rand.Text() + rand.Text() + "\n")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, name := range order {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			return fmt.Errorf("%s already exists; nothing was written", filepath.Join(dir, name))
		}
	}
	for _, name := range order {
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		_, err = f.Write(files[name])
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
		fmt.Fprintln(out, "created", filepath.Join(dir, name))
	}
	fmt.Fprintf(out, "\nNext: makegood serve, and then\n  makegood user add NAME --role admin\nfor the password with which you sign in to the web page.\n")
	fmt.Fprintln(out, "\nKeep the .token files and the database out of version control.")
	return nil
}

func validate(path string, out io.Writer) error {
	cfg, err := loadConfig(path)
	if err != nil {
		return err
	}
	c, err := catalog.Load(cfg.Catalog...)
	if err != nil {
		return err
	}
	for _, name := range c.Names() {
		d, _ := c.Get(name)
		note := ""
		if c.Hidden(name) {
			note = "  (hidden from agents over MCP)"
		}
		fmt.Fprintf(out, "%-32s %s%s\n", name, d.Effect, note)
	}
	if _, err := cfg.identities(); err != nil {
		return err
	}
	if err := cfg.checkClients(c); err != nil {
		return err
	}
	if _, err := cfg.channels(c.Names()); err != nil {
		return err
	}
	if err := checkEnv(c); err != nil {
		return err
	}
	fmt.Fprintln(out, "The configuration is valid.")
	return nil
}

func checkEnv(c *catalog.Catalog) error {
	if missing := notSet(c.EnvVars()); len(missing) > 0 {
		return errors.New("the catalog needs environment variables that are not set: " + strings.Join(missing, ", "))
	}
	return nil
}

func notSet(names []string) []string {
	return slices.DeleteFunc(names, func(name string) bool { return os.Getenv(name) != "" })
}

// checkUnfinished does the same for accepted work, which keeps the definition it
// was accepted with even after the catalog has changed.
func checkUnfinished(st *store.Store) error {
	ids, err := st.Active()
	if err != nil {
		return err
	}
	for _, id := range ids {
		tx, err := st.Load(id)
		if err != nil {
			return err
		}
		for i := range tx.Operations {
			names, err := catalog.EnvVars(&tx.Operations[i])
			if err != nil {
				return fmt.Errorf("transaction %s: %w", id, err)
			}
			if missing := notSet(names); len(missing) > 0 {
				return fmt.Errorf("the unfinished transaction %s was accepted with an earlier catalog and needs environment variables that are not set: %s; if a credential was renamed, set the old name as well until the transaction is finished",
					id, strings.Join(missing, ", "))
			}
		}
	}
	return nil
}

func serve(ctx context.Context, path string, errOut io.Writer) error {
	cfg, err := loadConfig(path)
	if err != nil {
		return err
	}
	c, err := catalog.Load(cfg.Catalog...)
	if err != nil {
		return err
	}
	clients, err := cfg.identities()
	if err != nil {
		return err
	}
	if err := cfg.checkClients(c); err != nil {
		return err
	}
	channels, err := cfg.channels(c.Names())
	if err != nil {
		return err
	}
	if err := checkEnv(c); err != nil {
		return err
	}
	st, err := store.Open(cfg.Database)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := checkUnfinished(st); err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(errOut, nil))
	auth := service.NewAuth(clients, st, log)
	auth.TrustProxy = cfg.TrustedProxy
	if err := auth.CheckNames(); err != nil {
		return err
	}
	// Take the port before recovery, so a wrong address changes nothing.
	l, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	defer l.Close()

	calls := metrics.Count(executor.NewHTTP())
	run, err := runner.New(st, calls, time.Now, log)
	if err != nil {
		return err
	}
	run.Limits = cfg.limits()
	people, err := notify.New(st, channels, time.Now, log)
	if err != nil {
		return err
	}
	svc := service.New(st, run, c, time.Now)
	svc.Limits = run.Limits
	for _, cl := range cfg.Clients {
		svc.Clients = append(svc.Clients, service.Client{Name: cl.Name, Role: service.Role(cl.Role), Operations: cl.Operations})
	}
	var sw *sweep.Sweeper
	if cfg.Sweep != nil {
		sw = sweep.New(st, c, calls, sweep.Config{Every: cfg.Sweep.Every, Limit: cfg.Sweep.Limit}, time.Now, log)
		svc.Sweep = sw
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", auth.Require(mcp.New(svc, version(), log)))
	mux.Handle("/v1/", auth.RequireAny(api.New(svc, auth, people, log)))
	mux.Handle("GET /metrics", auth.RequireReader(metrics.Handler(st, calls, people, version(), log)))
	mux.Handle("/", web.New(auth, ui.Files))
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		BaseContext:       func(net.Listener) context.Context { return ctx }, // ends waiting requests at shutdown
	}
	if tcp, ok := l.Addr().(*net.TCPAddr); ok && !tcp.IP.IsLoopback() {
		log.Warn("listening beyond this machine without TLS; put a TLS proxy in front", "address", l.Addr().String())
	}

	runCtx, stopRunner := context.WithCancel(context.Background())
	defer stopRunner()
	runDone, served := make(chan error, 1), make(chan error, 1)
	go func() { runDone <- run.Run(runCtx) }()
	var helpers sync.WaitGroup
	helpers.Go(func() { people.Run(runCtx) })
	helpers.Go(func() { cleanUp(runCtx, st, cfg.RetentionDays, log) })
	if sw != nil {
		helpers.Go(func() { sw.Run(runCtx) })
	}
	go func() { served <- srv.Serve(l) }()
	log.Info("makegood is ready", "address", l.Addr().String(), "version", version())

	select {
	case err = <-served:
	case <-st.Lost():
		log.Error("lost the database lock; stopping so another process can take over")
		err = errors.New("lost the database lock; stopping so another process can take over")
		limit, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(limit)
	case <-ctx.Done():
		log.Info("stopping; waiting for calls in progress")
		limit, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(limit)
	}
	stopRunner()
	err = errors.Join(err, <-runDone)
	helpers.Wait()
	return err
}

// cleanUp removes the details of old transactions, some at a time so that
// nobody has to wait for it.
func cleanUp(ctx context.Context, st *store.Store, days int, log *slog.Logger) {
	if days == 0 {
		return
	}
	const some = 100
	for {
		now, wait := time.Now(), time.Hour
		n, err := st.Erase(now.AddDate(0, 0, -days), now, some)
		if err != nil {
			log.Error("cannot remove old details", "error", err)
		} else if n > 0 {
			log.Info("removed the details of old transactions", "transactions", n)
		}
		if n == some {
			wait = 100 * time.Millisecond
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return
		}
	}
}
