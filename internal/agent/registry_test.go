package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"slices"
	"testing"
	"time"
)

func TestProviders(t *testing.T) {
	both := func(name string) (string, error) { return "/bin/" + name, nil }
	none := func(string) (string, error) { return "", exec.ErrNotFound }
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

	tests := []struct {
		name     string
		cfg      ProviderConfig
		want     []string
		warnings int
	}{
		{"auto anthropic key only", ProviderConfig{Spec: "auto", Getenv: env(map[string]string{"ANTHROPIC_API_KEY": "k"}), LookPath: none}, []string{"anthropic"}, 0},
		{"auto empty spec auth token", ProviderConfig{Getenv: env(map[string]string{"ANTHROPIC_AUTH_TOKEN": "t"}), LookPath: none}, []string{"anthropic"}, 0},
		{"auto openai base url only", ProviderConfig{Spec: "auto", OpenAIBaseURL: "http://localhost:11434/v1", Getenv: env(nil), LookPath: none}, []string{"openai"}, 0},
		{"auto openai key", ProviderConfig{Spec: "auto", OpenAIKey: "sk", Getenv: env(nil), LookPath: none}, []string{"openai"}, 0},
		{"auto nothing on PATH", ProviderConfig{Spec: "auto", Getenv: env(nil), LookPath: none}, nil, 0},
		{"auto order", ProviderConfig{Spec: "auto", OpenAIKey: "sk", Getenv: env(map[string]string{"ANTHROPIC_API_KEY": "k"}), LookPath: both},
			[]string{"anthropic", "openai", "claude-cli", "codex-cli"}, 0},
		{"aliases", ProviderConfig{Spec: "claude,codex", Getenv: env(nil), LookPath: both}, []string{"claude-cli", "codex-cli"}, 0},
		{"explicit order kept", ProviderConfig{Spec: " Codex-CLI , claude", Getenv: env(nil), LookPath: both}, []string{"codex-cli", "claude-cli"}, 0},
		{"duplicates ignored", ProviderConfig{Spec: "claude,claude-cli,claude", Getenv: env(nil), LookPath: both}, []string{"claude-cli"}, 0},
		{"explicit openai unconfigured", ProviderConfig{Spec: "openai", Getenv: env(nil), LookPath: both}, nil, 1},
		{"explicit anthropic unconfigured", ProviderConfig{Spec: "anthropic,claude", Getenv: env(nil), LookPath: both}, []string{"claude-cli"}, 1},
		{"explicit cli missing", ProviderConfig{Spec: "codex", Getenv: env(nil), LookPath: none}, nil, 1},
		{"unknown name", ProviderConfig{Spec: "bogus", Getenv: env(nil), LookPath: both}, nil, 1},
		{"none", ProviderConfig{Spec: "none", OpenAIKey: "sk", Getenv: env(map[string]string{"ANTHROPIC_API_KEY": "k"}), LookPath: both}, nil, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ps, warns := Providers(tt.cfg)
			var got []string
			for _, p := range ps {
				got = append(got, p.Name())
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("providers = %v, want %v", got, tt.want)
			}
			if len(warns) != tt.warnings {
				t.Errorf("warnings = %v, want %d", warns, tt.warnings)
			}
		})
	}
}

func TestDescribe(t *testing.T) {
	ps, _ := Providers(ProviderConfig{
		Spec: "auto", AnthropicModel: "m1", OpenAIModel: "m2", OpenAIKey: "sk", ClaudeCLIModel: "haiku",
		Getenv:   func(k string) string { return map[string]string{"ANTHROPIC_API_KEY": "k"}[k] },
		LookPath: func(n string) (string, error) { return n, nil },
	})
	want := []ProviderInfo{
		{"anthropic", "api", "m1"}, {"openai", "api", "m2"}, {"claude-cli", "cli", "haiku"}, {"codex-cli", "cli", "default"},
	}
	for i, p := range ps {
		if got := Describe(p); got != want[i] {
			t.Errorf("Describe(%s) = %+v, want %+v", p.Name(), got, want[i])
		}
	}
	if got := Describe(&fakeProvider{}); got.Kind != "api" || got.Name != "fake" {
		t.Errorf("unknown provider = %+v", got)
	}
}

type fakeProvider struct{ err error }

func (f *fakeProvider) Name() string { return "fake" }
func (f *fakeProvider) Complete(context.Context, Request) (Completion, error) {
	if f.err != nil {
		return Completion{}, f.err
	}
	return Completion{Output: json.RawMessage(`{"ok":true}`)}, nil
}

type pingRecorder struct{ runs []Run }

func (m *pingRecorder) RecordRun(_ context.Context, r Run) error {
	m.runs = append(m.runs, r)
	return nil
}

func TestChainPing(t *testing.T) {
	rec := &pingRecorder{}
	faults := &FaultSwitch{}
	c := &Chain{Providers: []Completer{&fakeProvider{}}, Recorder: rec, Faults: faults, AttemptTimeout: time.Second}

	d, err := c.Ping(context.Background(), "fake")
	if err != nil || d < 0 {
		t.Fatalf("ping = %v, %v", d, err)
	}
	if len(rec.runs) != 1 || rec.runs[0].Feature != "ping" || rec.runs[0].Outcome != OK {
		t.Fatalf("runs = %+v", rec.runs)
	}

	if _, err := c.Ping(context.Background(), "nope"); !errors.Is(err, ErrNoProvider) {
		t.Errorf("unknown provider err = %v", err)
	}

	faults.Set(FaultError)
	if _, err := c.Ping(context.Background(), "fake"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("fault err = %v", err)
	}
	if got := rec.runs[len(rec.runs)-1]; got.Provider != "fake+fault:error" {
		t.Errorf("fault run = %+v", got)
	}

	faults.Set(NoFault)
	c.Providers = []Completer{&fakeProvider{err: ErrUnavailable}}
	if _, err := c.Ping(context.Background(), "fake"); err == nil {
		t.Error("provider failure should be an error")
	}
}
