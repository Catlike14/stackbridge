package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ProviderConfig says which providers to build and how.
type ProviderConfig struct {
	// Spec is STACKBRIDGE_PROVIDERS: "auto" (or empty), "none" or a comma list.
	Spec            string
	AnthropicModel  string
	AnthropicEffort string
	// OpenAIBaseURL is empty when STACKBRIDGE_OPENAI_BASE_URL is unset.
	OpenAIBaseURL string
	OpenAIModel   string
	// OpenAIKey is the OPENAI_API_KEY value; it is never logged or rendered.
	OpenAIKey      string
	ClaudeCLIModel string
	CodexCLIModel  string
	// Getenv reads ANTHROPIC_API_KEY and ANTHROPIC_AUTH_TOKEN.
	Getenv func(string) string
	// LookPath finds the claude and codex binaries.
	LookPath func(string) (string, error)
}

// providerOrder is the chain order used by "auto".
var providerOrder = []string{"anthropic", "openai", "claude-cli", "codex-cli"}

var providerAliases = map[string]string{"claude": "claude-cli", "codex": "codex-cli"}

// Providers builds the providers named by cfg.Spec in chain order. A name
// that is listed explicitly but not configured is skipped with a warning.
// Warnings never contain secrets.
func Providers(cfg ProviderConfig) (ps []Completer, warnings []string) {
	spec := strings.ToLower(strings.TrimSpace(cfg.Spec))
	var names []string
	explicit := true
	switch spec {
	case "none":
		return nil, nil
	case "", "auto":
		names, explicit = providerOrder, false
	default:
		names = strings.Split(spec, ",")
	}
	seen := map[string]bool{}
	for _, name := range names {
		name = strings.TrimSpace(name)
		if a, ok := providerAliases[name]; ok {
			name = a
		}
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		p, ok := buildProvider(cfg, name)
		if ok {
			ps = append(ps, p)
		} else if explicit {
			warnings = append(warnings, fmt.Sprintf("provider %q is not configured or not installed; skipped", name))
		}
	}
	return ps, warnings
}

func buildProvider(cfg ProviderConfig, name string) (Completer, bool) {
	getenv := cfg.Getenv
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	switch name {
	case "anthropic":
		if getenv("ANTHROPIC_API_KEY") == "" && getenv("ANTHROPIC_AUTH_TOKEN") == "" {
			return nil, false
		}
		return NewAnthropicAPI(cfg.AnthropicModel, cfg.AnthropicEffort), true
	case "openai":
		if cfg.OpenAIKey == "" && cfg.OpenAIBaseURL == "" {
			return nil, false
		}
		base := cfg.OpenAIBaseURL
		if base == "" {
			base = defaultOpenAIBaseURL
		}
		model := cfg.OpenAIModel
		if model == "" {
			model = defaultOpenAIModel
		}
		return NewOpenAIAPI(base, model, cfg.OpenAIKey), true
	case "claude-cli", "codex-cli":
		bin := strings.TrimSuffix(name, "-cli")
		if cfg.LookPath == nil {
			return nil, false
		}
		path, err := cfg.LookPath(bin)
		if err != nil {
			return nil, false
		}
		if bin == "claude" {
			return &ClaudeCLI{Path: path, Model: cfg.ClaudeCLIModel}, true
		}
		return &CodexCLI{Path: path, Model: cfg.CodexCLIModel}, true
	}
	return nil, false
}

// ProviderInfo describes a provider for display; it holds no secrets.
type ProviderInfo struct {
	Name string `json:"name"`
	// Kind is "api" or "cli".
	Kind  string `json:"kind"`
	Model string `json:"model"`
}

// Describe returns the display information of p. An empty CLI model shows as
// "default".
func Describe(p Completer) ProviderInfo {
	info := ProviderInfo{Name: p.Name(), Kind: "api"}
	switch c := p.(type) {
	case *AnthropicAPI:
		info.Model = c.Model
	case *OpenAIAPI:
		info.Model = c.Model
	case *ClaudeCLI:
		info.Kind, info.Model = "cli", c.Model
	case *CodexCLI:
		info.Kind, info.Model = "cli", c.Model
	}
	if info.Model == "" {
		info.Model = "default"
	}
	return info
}

var pingSchema = json.RawMessage(`{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"],"additionalProperties":false}`)

// Ping sends one small request to the named provider only and returns how long
// it took. It respects the fault switch and records a Run with Feature "ping".
// An unknown name returns ErrNoProvider.
func (c *Chain) Ping(ctx context.Context, provider string) (time.Duration, error) {
	var target Completer
	for _, p := range c.Providers {
		if p.Name() == provider {
			target = p
			break
		}
	}
	if target == nil {
		return 0, fmt.Errorf("provider %q: %w", provider, ErrNoProvider)
	}
	if err := c.acquire(ctx); err != nil {
		return 0, err
	}
	defer c.release()
	octx, cancel := context.WithTimeout(ctx, orDefault(c.Deadline, defaultDeadline))
	defer cancel()
	req := Request{
		Feature: "ping",
		System:  "You are a health check. Answer with JSON only.",
		Prompt:  `Reply with {"ok": true}.`,
		Schema:  pingSchema,
	}
	start := time.Now()
	_, _, err := c.attempt(octx, ctx, target, req, func(raw json.RawMessage) error {
		var v struct {
			OK *bool `json:"ok"`
		}
		if err := json.Unmarshal(raw, &v); err != nil || v.OK == nil {
			return fmt.Errorf("missing ok field")
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("ping %s: %w", provider, err)
	}
	return time.Since(start), nil
}
