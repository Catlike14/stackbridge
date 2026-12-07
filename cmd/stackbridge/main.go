// Command stackbridge serves the StackBridge learning-path service.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/Catlike14/stackbridge/internal/advisor"
	"github.com/Catlike14/stackbridge/internal/agent"
	"github.com/Catlike14/stackbridge/internal/app"
	"github.com/Catlike14/stackbridge/internal/catalog"
	"github.com/Catlike14/stackbridge/internal/skillgraph"
	"github.com/Catlike14/stackbridge/internal/store"
	"github.com/Catlike14/stackbridge/internal/web"
)

const (
	attemptTimeout  = 25 * time.Second
	agentDeadline   = 45 * time.Second
	shutdownTimeout = 5 * time.Second
	// writeTimeout must exceed agentDeadline so slow AI calls can answer.
	writeTimeout = 90 * time.Second
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "stackbridge:", err)
		stop()
		os.Exit(1)
	}
}

// getenvFunc looks up an environment variable, like os.Getenv.
type getenvFunc func(string) string

func envOr(getenv getenvFunc, key, def string) string {
	if v := getenv(key); v != "" {
		return v
	}
	return def
}

func parseFault(s string) (agent.FaultMode, error) {
	switch m := agent.FaultMode(s); m {
	case agent.NoFault, agent.FaultError, agent.FaultTimeout, agent.FaultGarbage:
		return m, nil
	}
	return "", fmt.Errorf("unknown STACKBRIDGE_LLM_FAULT %q (want error, timeout or garbage)", s)
}

// detectProviders returns the installed CLI providers with models applied.
func detectProviders(spec, claudeModel, codexModel string) []agent.Completer {
	ps := agent.Detect(spec)
	for _, p := range ps {
		switch c := p.(type) {
		case *agent.ClaudeCLI:
			c.Model = claudeModel
		case *agent.CodexCLI:
			c.Model = codexModel
		}
	}
	return ps
}

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

// buildVersion returns the release version, falling back to the module
// version recorded by the Go toolchain for development builds.
func buildVersion() string {
	if version != "dev" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return version
}

// run dispatches to a subcommand; without one it serves.
func run(ctx context.Context, args []string, getenv getenvFunc, stdout io.Writer) error {
	if len(args) > 0 {
		switch args[0] {
		case "serve":
			return serve(ctx, args[1:], getenv, stdout)
		case "version":
			fmt.Fprintln(stdout, "stackbridge", buildVersion())
			return nil
		case "backup":
			return backup(ctx, args[1:], getenv, stdout)
		case "healthcheck":
			return healthcheck(ctx, args[1:], getenv, stdout)
		}
	}
	return serve(ctx, args, getenv, stdout)
}

// newFlagSet returns a FlagSet whose parse errors are returned (and printed
// once by main) rather than printed by the flag package.
func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

// parseFlags parses args and prints usage to stdout for -h.
func parseFlags(fs *flag.FlagSet, args []string, usage string, stdout io.Writer) (help bool, err error) {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(stdout)
			fmt.Fprintln(stdout, "Usage: "+usage)
			fs.PrintDefaults()
			return true, nil
		}
		return false, err
	}
	return false, nil
}

// serveOptions are the flags of the serve command.
type serveOptions struct {
	addr, dbPath   string
	seed, seedOnly bool
}

// parseServeFlags reads the serve flags; it is the single place that defines them.
func parseServeFlags(args []string, getenv getenvFunc, stdout io.Writer) (opts serveOptions, help bool, err error) {
	fs := newFlagSet("stackbridge serve")
	fs.StringVar(&opts.addr, "addr", envOr(getenv, "STACKBRIDGE_ADDR", ":8080"), "listen address")
	fs.StringVar(&opts.dbPath, "db", envOr(getenv, "STACKBRIDGE_DB", "stackbridge.db"), "SQLite database file")
	fs.BoolVar(&opts.seed, "seed", false, "create the demo profile if missing")
	fs.BoolVar(&opts.seedOnly, "seed-only", false, "seed the demo profile and exit")
	help, err = parseFlags(fs, args, "stackbridge [serve] [flags]", stdout)
	if err == nil && !help && fs.NArg() > 0 {
		err = fmt.Errorf("unknown command or argument %q", fs.Arg(0))
	}
	return opts, help, err
}

// backup copies the database to a new file.
func backup(ctx context.Context, args []string, getenv getenvFunc, stdout io.Writer) error {
	fs := newFlagSet("stackbridge backup")
	dbPath := fs.String("db", envOr(getenv, "STACKBRIDGE_DB", "stackbridge.db"), "SQLite database file")
	help, err := parseFlags(fs, args, "stackbridge backup [-db FILE] DEST (opens and migrates the database first)", stdout)
	if err != nil || help {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: stackbridge backup [-db FILE] DEST")
	}
	dst := fs.Arg(0)
	if _, err := os.Stat(*dbPath); err != nil {
		return fmt.Errorf("database: %w", err)
	}
	st, err := store.Open(ctx, *dbPath)
	if err != nil {
		return fmt.Errorf("opening database: %w", err)
	}
	defer st.Close()
	if err := st.Backup(ctx, dst); err != nil {
		return err
	}
	fmt.Fprintln(stdout, "backup written to", dst)
	return nil
}

// healthcheck succeeds when the server at -addr answers GET /healthz with 200.
func healthcheck(ctx context.Context, args []string, getenv getenvFunc, stdout io.Writer) error {
	fs := newFlagSet("stackbridge healthcheck")
	addr := fs.String("addr", envOr(getenv, "STACKBRIDGE_ADDR", ":8080"), "server address")
	help, err := parseFlags(fs, args, "stackbridge healthcheck [-addr ADDR]", stdout)
	if err != nil || help {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, healthTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+dialAddr(*addr)+"/healthz", nil)
	if err != nil {
		return fmt.Errorf("building request: %w", err)
	}
	client := &http.Client{
		Timeout: healthTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("healthcheck: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck: status %d", resp.StatusCode)
	}
	return nil
}

const healthTimeout = 5 * time.Second

// dialAddr turns a listen address into one a client can dial: an empty or
// wildcard host becomes the loopback address.
func dialAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	return net.JoinHostPort(host, port)
}

func serve(ctx context.Context, args []string, getenv getenvFunc, stdout io.Writer) error {
	opts, help, err := parseServeFlags(args, getenv, stdout)
	if err != nil || help {
		return err
	}
	log := slog.New(slog.NewTextHandler(stdout, nil))

	fault, err := parseFault(getenv("STACKBRIDGE_LLM_FAULT"))
	if err != nil {
		return err
	}
	graph, err := skillgraph.Default()
	if err != nil {
		return fmt.Errorf("loading skill graph: %w", err)
	}
	cat, err := catalog.Load(graph)
	if err != nil {
		return fmt.Errorf("loading catalog: %w", err)
	}
	st, err := store.Open(ctx, opts.dbPath)
	if err != nil {
		return fmt.Errorf("opening database: %w", err)
	}
	defer st.Close()

	faults := &agent.FaultSwitch{}
	faults.Set(fault)
	adv := &advisor.Advisor{Graph: graph, Catalog: cat, Recorder: st, Logger: log}
	providers := detectProviders(getenv("STACKBRIDGE_PROVIDERS"),
		envOr(getenv, "STACKBRIDGE_MODEL_CLAUDE", "haiku"), getenv("STACKBRIDGE_MODEL_CODEX"))
	if len(providers) == 0 {
		log.Warn("no LLM provider found; AI features will use rule-based fallbacks")
	} else {
		names := make([]string, len(providers))
		for i, p := range providers {
			names[i] = p.Name()
		}
		log.Info("LLM providers detected", "providers", names)
		adv.Chain = &agent.Chain{
			Providers:      providers,
			AttemptTimeout: attemptTimeout,
			Deadline:       agentDeadline,
			Recorder:       st,
			Faults:         faults,
			Logger:         log,
		}
	}
	demo := getenv("STACKBRIDGE_DEMO") == "1"
	svc := &app.Service{Store: st, Graph: graph, Catalog: cat, Advisor: adv, Demo: demo, Log: log}

	if opts.seed || opts.seedOnly {
		id, err := svc.Seed(ctx)
		if err != nil {
			return fmt.Errorf("seeding: %w", err)
		}
		log.Info("demo profile ready", "id", id)
		if opts.seedOnly {
			return nil
		}
	}

	srv := &http.Server{
		Addr:              opts.addr,
		Handler:           web.NewServer(svc, faults, demo, log),
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      writeTimeout,
	}
	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", opts.addr)
		errc <- srv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		return fmt.Errorf("serving: %w", err)
	case <-ctx.Done():
	}
	log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("shutdown: %w", err)
	}
	return nil
}
