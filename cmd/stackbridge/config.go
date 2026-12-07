package main

import (
	"flag"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"

	"github.com/Catlike14/stackbridge/internal/agent"
)

// config is the complete serve configuration, read from flags and the
// environment. API keys are held only to pass them to providers; they are
// never logged or rendered.
type config struct {
	Addr, DBPath        string
	Seed, SeedOnly      bool
	Providers           string
	AnthropicModel      string
	AnthropicEffort     string
	OpenAIBaseURL       string
	OpenAIModel         string
	OpenAIKey           string
	ClaudeModel         string
	CodexModel          string
	AttemptTimeout      time.Duration
	Deadline            time.Duration
	MaxConcurrent       int
	Password            string
	AllowNoAuth         bool
	CookieSecure        bool
	Demo                bool
	FaultInjection      bool
	LLMFault            agent.FaultMode
	LogFormat, LogLevel string
}

// loadConfig reads the serve configuration: defaults, then the environment,
// then flags. It returns flag.ErrHelp (wrapped) for -h.
func loadConfig(args []string, getenv getenvFunc) (config, error) {
	var c config
	var err error
	if c.AttemptTimeout, err = envDuration(getenv, "STACKBRIDGE_AI_ATTEMPT_TIMEOUT", 30*time.Second); err != nil {
		return config{}, err
	}
	if c.Deadline, err = envDuration(getenv, "STACKBRIDGE_AI_DEADLINE", 60*time.Second); err != nil {
		return config{}, err
	}
	if c.MaxConcurrent, err = envPositiveInt(getenv, "STACKBRIDGE_AI_MAX_CONCURRENT", 2); err != nil {
		return config{}, err
	}
	c.Providers = envOr(getenv, "STACKBRIDGE_PROVIDERS", "auto")
	c.AnthropicModel = envOr(getenv, "STACKBRIDGE_ANTHROPIC_MODEL", "claude-opus-5-5")
	c.AnthropicEffort = envOr(getenv, "STACKBRIDGE_ANTHROPIC_EFFORT", "low")
	c.OpenAIBaseURL = getenv("STACKBRIDGE_OPENAI_BASE_URL")
	c.OpenAIModel = envOr(getenv, "STACKBRIDGE_OPENAI_MODEL", "gpt-5.4-mini")
	c.OpenAIKey = getenv("OPENAI_API_KEY")
	c.ClaudeModel = envOr(getenv, "STACKBRIDGE_MODEL_CLAUDE", "haiku")
	c.CodexModel = getenv("STACKBRIDGE_MODEL_CODEX")
	c.Password = getenv("STACKBRIDGE_PASSWORD")
	c.AllowNoAuth = getenv("STACKBRIDGE_ALLOW_NO_AUTH") == "1"
	c.CookieSecure = getenv("STACKBRIDGE_COOKIE_SECURE") == "1"
	c.Demo = getenv("STACKBRIDGE_DEMO") == "1"
	c.FaultInjection = getenv("STACKBRIDGE_FAULT_INJECTION") == "1"
	if c.LLMFault, err = parseFault(getenv("STACKBRIDGE_LLM_FAULT")); err != nil {
		return config{}, err
	}
	c.LogFormat = envOr(getenv, "STACKBRIDGE_LOG_FORMAT", "text")
	if c.LogFormat != "text" && c.LogFormat != "json" {
		return config{}, fmt.Errorf("invalid STACKBRIDGE_LOG_FORMAT %q (want text or json)", c.LogFormat)
	}
	c.LogLevel = envOr(getenv, "STACKBRIDGE_LOG_LEVEL", "info")
	if c.LogLevel != "info" && c.LogLevel != "debug" {
		return config{}, fmt.Errorf("invalid STACKBRIDGE_LOG_LEVEL %q (want info or debug)", c.LogLevel)
	}

	fs := newServeFlags(&c, getenv)
	if err := fs.Parse(args); err != nil {
		return config{}, err
	}
	if fs.NArg() > 0 {
		return config{}, fmt.Errorf("unknown command or argument %q", fs.Arg(0))
	}
	return c, nil
}

// newServeFlags defines the serve flags on a FlagSet; it is the single place
// that does so. Defaults come from the environment.
func newServeFlags(c *config, getenv getenvFunc) *flag.FlagSet {
	fs := newFlagSet("stackbridge serve")
	fs.StringVar(&c.Addr, "addr", envOr(getenv, "STACKBRIDGE_ADDR", "127.0.0.1:8080"), "listen address")
	fs.StringVar(&c.DBPath, "db", envOr(getenv, "STACKBRIDGE_DB", "stackbridge.db"), "SQLite database file")
	fs.BoolVar(&c.Seed, "seed", false, "create the demo profile if missing")
	fs.BoolVar(&c.SeedOnly, "seed-only", false, "seed the demo profile and exit")
	return fs
}

// printServeUsage writes the serve usage to w.
func printServeUsage(w io.Writer, getenv getenvFunc) {
	fs := newServeFlags(&config{}, getenv)
	fs.SetOutput(w)
	fmt.Fprintln(w, "Usage: stackbridge [serve] [flags]")
	fs.PrintDefaults()
}

func envDuration(getenv getenvFunc, key string, def time.Duration) (time.Duration, error) {
	v := getenv(key)
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid %s %q (want a positive duration such as 30s)", key, v)
	}
	return d, nil
}

func envPositiveInt(getenv getenvFunc, key string, def int) (int, error) {
	v := getenv(key)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("invalid %s %q (want a positive integer)", key, v)
	}
	return n, nil
}

// checkListen refuses a non-loopback listen address when no password is set,
// unless allowNoAuth is true.
func checkListen(addr, password string, allowNoAuth bool) error {
	if password != "" || allowNoAuth {
		return nil
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid listen address %q: %w", addr, err)
	}
	if host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("refusing to listen on %s without STACKBRIDGE_PASSWORD; set a password or STACKBRIDGE_ALLOW_NO_AUTH=1", addr)
}
