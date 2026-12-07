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
	"os/exec"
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
	// shutdownTimeout is the grace period for in-flight requests.
	shutdownTimeout = 10 * time.Second
	// minWriteTimeout is the floor of the HTTP write timeout; writeMargin is
	// added on top of the AI work a request can do (see serverWriteTimeout).
	minWriteTimeout = 120 * time.Second
	writeMargin     = 30 * time.Second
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

// backup copies the database to a new file.
func backup(ctx context.Context, args []string, getenv getenvFunc, stdout io.Writer) error {
	fs := newFlagSet("stackbridge backup")
	dbPath := fs.String("db", envOr(getenv, "STACKBRIDGE_DB", "stackbridge.db"), "SQLite database file")
	help, err := parseFlags(fs, args, "stackbridge backup [-db FILE] DEST (the source is opened read-only and never migrated)", stdout)
	if err != nil || help {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: stackbridge backup [-db FILE] DEST")
	}
	dst := fs.Arg(0)
	if err := store.BackupFile(ctx, *dbPath, dst); err != nil {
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
	cfg, err := loadConfig(args, getenv)
	if errors.Is(err, flag.ErrHelp) {
		printServeUsage(stdout, getenv)
		return nil
	}
	if err != nil {
		return err
	}
	if err := checkListen(cfg.Addr, cfg.Password, cfg.AllowNoAuth); err != nil {
		return err
	}
	log := newLogger(stdout, cfg)
	if warnPlainHTTP(cfg.Addr, cfg.Password, cfg.CookieSecure) {
		log.Warn("listening on a non-loopback address over plain HTTP; if other machines can reach this port, serve it behind an HTTPS reverse proxy and set STACKBRIDGE_COOKIE_SECURE=1 (expected inside a container published on 127.0.0.1)", "addr", cfg.Addr)
	}
	if cfg.Password == "" && cfg.AllowNoAuth {
		log.Warn("no STACKBRIDGE_PASSWORD set; anyone who can reach the server has full access", "addr", cfg.Addr)
	}

	graph, err := skillgraph.Default()
	if err != nil {
		return fmt.Errorf("loading skill graph: %w", err)
	}
	cat, err := catalog.Load(graph)
	if err != nil {
		return fmt.Errorf("loading catalog: %w", err)
	}
	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return fmt.Errorf("opening database: %w", err)
	}
	defer st.Close()

	faults := &agent.FaultSwitch{}
	faults.Set(cfg.LLMFault)
	adv := &advisor.Advisor{Graph: graph, Catalog: cat, Recorder: st, Logger: log}
	providers, warnings := agent.Providers(agent.ProviderConfig{
		Spec:            cfg.Providers,
		AnthropicModel:  cfg.AnthropicModel,
		AnthropicEffort: cfg.AnthropicEffort,
		OpenAIBaseURL:   cfg.OpenAIBaseURL,
		OpenAIModel:     cfg.OpenAIModel,
		OpenAIKey:       cfg.OpenAIKey,
		ClaudeCLIModel:  cfg.ClaudeModel,
		CodexCLIModel:   cfg.CodexModel,
		Getenv:          getenv,
		LookPath:        exec.LookPath,
	})
	for _, w := range warnings {
		log.Warn(w)
	}
	var infos []agent.ProviderInfo
	if len(providers) == 0 {
		log.Warn("no LLM provider configured; AI features will use rule-based fallbacks")
	} else {
		names := make([]string, len(providers))
		for i, p := range providers {
			names[i] = p.Name()
			infos = append(infos, agent.Describe(p))
		}
		log.Info("LLM providers configured", "providers", names)
		adv.Chain = &agent.Chain{
			Providers:      providers,
			AttemptTimeout: cfg.AttemptTimeout,
			Deadline:       cfg.Deadline,
			MaxConcurrent:  cfg.MaxConcurrent,
			Recorder:       st,
			Faults:         faults,
			Logger:         log,
		}
	}
	svc := &app.Service{Store: st, Graph: graph, Catalog: cat, Advisor: adv, Demo: cfg.Demo, Log: log,
		TopicsBudget: cfg.Deadline, AIDeadline: cfg.Deadline}

	if cfg.Seed || cfg.SeedOnly {
		id, err := svc.Seed(ctx)
		if err != nil {
			return fmt.Errorf("seeding: %w", err)
		}
		log.Info("demo profile ready", "id", id)
		if cfg.SeedOnly {
			return nil
		}
	}

	var auth *web.Auth
	if cfg.Password != "" {
		if auth, err = web.NewAuth(ctx, cfg.Password, st); err != nil {
			return fmt.Errorf("setting up login: %w", err)
		}
		auth.SecureCookies = cfg.CookieSecure
	}
	srv := &http.Server{
		Addr: cfg.Addr,
		Handler: web.NewServer(svc, web.Options{
			Faults:         faults,
			FaultInjection: cfg.FaultInjection,
			Demo:           cfg.Demo,
			Log:            log,
			Providers:      infos,
			AttemptTimeout: cfg.AttemptTimeout,
			Deadline:       cfg.Deadline,
			Auth:           auth,
		}),
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      serverWriteTimeout(cfg.Deadline, cfg.Deadline),
	}
	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.Addr)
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
	// Job cancellation starts at once, in parallel with the HTTP drain, so
	// running jobs do not wait for the server. Running jobs write to the
	// store, which closes only after this function returns, so wait for both.
	jobsDone := make(chan error, 1)
	go func() { jobsDone <- svc.Shutdown(sctx) }()
	if err := srv.Shutdown(sctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Warn("graceful shutdown incomplete; closing connections", "err", err)
		_ = srv.Close()
	}
	if err := <-jobsDone; err != nil {
		log.Warn("background jobs did not stop in time", "err", err)
	}
	return nil
}

// newLogger builds the logger chosen by cfg.
func newLogger(w io.Writer, cfg config) *slog.Logger {
	level := slog.LevelInfo
	if cfg.LogLevel == "debug" {
		level = slog.LevelDebug
	}
	opts := &slog.HandlerOptions{Level: level}
	if cfg.LogFormat == "json" {
		return slog.New(slog.NewJSONHandler(w, opts))
	}
	return slog.New(slog.NewTextHandler(w, opts))
}
