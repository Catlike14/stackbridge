// Command stackbridge serves the StackBridge learning-path service.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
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

func run(ctx context.Context, args []string, getenv getenvFunc, stdout io.Writer) error {
	fs := flag.NewFlagSet("stackbridge", flag.ContinueOnError)
	addr := fs.String("addr", envOr(getenv, "STACKBRIDGE_ADDR", ":8080"), "listen address")
	dbPath := fs.String("db", envOr(getenv, "STACKBRIDGE_DB", "stackbridge.db"), "SQLite database file")
	seed := fs.Bool("seed", false, "create the demo profile if missing")
	seedOnly := fs.Bool("seed-only", false, "seed the demo profile and exit")
	// Parse errors are returned and printed once by main; usage only for -h.
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(stdout)
			fmt.Fprintln(stdout, "Usage: stackbridge [flags]")
			fs.PrintDefaults()
			return nil
		}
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
	st, err := store.Open(ctx, *dbPath)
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

	if *seed || *seedOnly {
		id, err := svc.Seed(ctx)
		if err != nil {
			return fmt.Errorf("seeding: %w", err)
		}
		log.Info("demo profile ready", "id", id)
		if *seedOnly {
			return nil
		}
	}

	srv := &http.Server{
		Addr:              *addr,
		Handler:           web.NewServer(svc, faults, demo, log),
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      writeTimeout,
	}
	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", *addr)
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
