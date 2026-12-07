package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// helperCommand returns a command factory that re-executes the test binary as
// the fake CLI, with mode selecting its behaviour.
func helperCommand(mode, payload string) func(context.Context, string, ...string) *exec.Cmd {
	return func(ctx context.Context, name string, args ...string) *exec.Cmd {
		cargs := append([]string{"-test.run=TestHelperProcess", "--", name}, args...)
		cmd := exec.CommandContext(ctx, os.Args[0], cargs...)
		cmd.Env = append(os.Environ(), "GO_WANT_HELPER_PROCESS=1", "HELPER_MODE="+mode, "HELPER_PAYLOAD="+payload)
		return cmd
	}
}

// TestHelperProcess is not a test: it is the fake claude/codex executable.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	args := os.Args
	for i, a := range args {
		if a == "--" {
			args = args[i+1:]
			break
		}
	}
	payload := os.Getenv("HELPER_PAYLOAD")
	switch os.Getenv("HELPER_MODE") {
	case "stdout":
		fmt.Print(payload)
	case "claude-args":
		// Echo the received arguments and stdin back as the result.
		in, _ := os.ReadFile("/dev/stdin")
		b, _ := json.Marshal(map[string]any{"args": args, "stdin": string(in)})
		fmt.Printf(`{"is_error":false,"result":"","structured_output":%s}`, b)
	case "fail-envelope":
		fmt.Print(payload)
		os.Exit(1)
	case "fail":
		fmt.Fprint(os.Stderr, strings.Repeat("boom\n", 100))
		os.Exit(3)
	case "flood-stdout":
		os.Stdout.Write(make([]byte, 2<<20))
	case "flood-stderr":
		fmt.Fprint(os.Stderr, strings.Repeat("x", 200<<10))
		os.Exit(1)
	case "exit2":
		fmt.Fprint(os.Stderr, "usage: bad flag")
		os.Exit(2)
	case "codex-flood":
		for i, a := range args {
			if a == "-o" {
				os.WriteFile(args[i+1], append([]byte(`{"pad":"`), append(make([]byte, 2<<20), '"', '}')...), 0o600)
			}
		}
	case "sleep":
		time.Sleep(30 * time.Second)
	case "codex":
		for i, a := range args {
			if a == "-o" {
				if err := os.WriteFile(args[i+1], []byte(payload), 0o600); err != nil {
					os.Exit(4)
				}
			}
		}
		in, _ := os.ReadFile("/dev/stdin")
		if !strings.Contains(string(in), "SYS") {
			os.Exit(5)
		}
	}
	os.Exit(0)
}

var testReq = Request{Feature: "t", System: "SYS", Prompt: "hello", Schema: json.RawMessage(`{"type":"object"}`)}

func TestClaudeParsesStructuredOutput(t *testing.T) {
	c := &ClaudeCLI{Path: "claude", command: helperCommand("claude-args", "")}
	comp, err := c.Complete(context.Background(), testReq)
	out := comp.Output
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Args  []string `json:"args"`
		Stdin string   `json:"stdin"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if got.Stdin != "hello" {
		t.Errorf("stdin = %q", got.Stdin)
	}
	for _, want := range []string{"-p", "--no-session-persistence", "--strict-mcp-config", "--disable-slash-commands", "--setting-sources", "--json-schema", "--system-prompt"} {
		if !slices.Contains(got.Args, want) {
			t.Errorf("missing arg %s in %v", want, got.Args)
		}
	}
	if i := slices.Index(got.Args, "--model"); i < 0 || got.Args[i+1] != "haiku" {
		t.Errorf("model arg wrong: %v", got.Args)
	}
	if i := slices.Index(got.Args, "--setting-sources"); i < 0 || got.Args[i+1] != "" {
		t.Errorf("setting-sources must be a separate empty arg: %v", got.Args)
	}
}

func TestClaudeIsError(t *testing.T) {
	c := &ClaudeCLI{command: helperCommand("stdout", `{"is_error":true,"result":"Not logged in"}`)}
	_, err := c.Complete(context.Background(), testReq)
	if !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "Not logged in") {
		t.Fatalf("err = %v", err)
	}
}

func TestClaudeResultFallback(t *testing.T) {
	c := &ClaudeCLI{command: helperCommand("stdout", `{"is_error":false,"result":"{\"a\":1}"}`)}
	comp, err := c.Complete(context.Background(), testReq)
	out := comp.Output
	if err != nil || string(out) != `{"a":1}` {
		t.Fatalf("out=%s err=%v", out, err)
	}
	c = &ClaudeCLI{command: helperCommand("stdout", `{"is_error":false,"result":"not json"}`)}
	if _, err := c.Complete(context.Background(), testReq); !errors.Is(err, ErrInvalidOutput) {
		t.Fatalf("err = %v", err)
	}
	c = &ClaudeCLI{command: helperCommand("stdout", `garbage`)}
	if _, err := c.Complete(context.Background(), testReq); !errors.Is(err, ErrInvalidOutput) {
		t.Fatalf("garbage err = %v", err)
	}
}

func TestClaudeTimeout(t *testing.T) {
	c := &ClaudeCLI{command: helperCommand("sleep", "")}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := c.Complete(ctx, testReq)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
}

func TestCLINonZeroExitTruncatesStderr(t *testing.T) {
	c := &ClaudeCLI{command: helperCommand("fail", "")}
	_, err := c.Complete(context.Background(), testReq)
	if err == nil || strings.Contains(err.Error(), "\n") || len(err.Error()) > 300 {
		t.Fatalf("err = %q", err)
	}
	if !strings.Contains(err.Error(), "boom") {
		t.Fatalf("stderr missing: %v", err)
	}
}

func TestCLINotFound(t *testing.T) {
	c := &ClaudeCLI{Path: "definitely-not-a-real-binary-xyz"}
	if _, err := c.Complete(context.Background(), testReq); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("claude err = %v", err)
	}
	x := &CodexCLI{Path: "definitely-not-a-real-binary-xyz"}
	if _, err := x.Complete(context.Background(), testReq); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("codex err = %v", err)
	}
}

func TestCodexReadsOutputFile(t *testing.T) {
	x := &CodexCLI{command: helperCommand("codex", `{"ok":true}`)}
	comp, err := x.Complete(context.Background(), testReq)
	out := comp.Output
	if err != nil || string(out) != `{"ok":true}` {
		t.Fatalf("out=%s err=%v", out, err)
	}
	x = &CodexCLI{command: helperCommand("codex", `nope`)}
	if _, err := x.Complete(context.Background(), testReq); !errors.Is(err, ErrInvalidOutput) {
		t.Fatalf("err = %v", err)
	}
}

func TestNames(t *testing.T) {
	if (&ClaudeCLI{}).Name() != "claude" || (&CodexCLI{}).Name() != "codex" {
		t.Fatal("names")
	}
}

func TestDetectNone(t *testing.T) {
	if got := Detect("none"); got != nil {
		t.Fatalf("got %v", got)
	}
	if got := Detect("bogus, ,"); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestDetectFindsBinaries(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"claude", "codex"} {
		if err := os.WriteFile(dir+"/"+n, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	got := Detect(" Codex , claude,unknown")
	if len(got) != 2 || got[0].Name() != "codex" || got[1].Name() != "claude" {
		t.Fatalf("got %v", got)
	}
	if got := Detect(""); len(got) != 2 || got[0].Name() != "claude" {
		t.Fatalf("default got %v", got)
	}
	t.Setenv("PATH", t.TempDir())
	if got := Detect(""); len(got) != 0 {
		t.Fatalf("missing got %v", got)
	}
}

func TestClaudeExitErrorUsesEnvelopeResult(t *testing.T) {
	tests := []struct {
		name, stdout, wantIn string
	}{
		{"envelope", `{"is_error":true,"result":"Not logged in\n  Please run /login"}`, "Not logged in Please run /login"},
		{"no envelope", `oops`, "exit status 1"},
		{"envelope without error flag", `{"is_error":false,"result":"fine"}`, "exit status 1"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := &ClaudeCLI{command: helperCommand("fail-envelope", tc.stdout)}
			_, err := c.Complete(context.Background(), testReq)
			if !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), tc.wantIn) {
				t.Errorf("err = %v, want ErrUnavailable containing %q", err, tc.wantIn)
			}
		})
	}
}

func TestCodexArgsAreToolFree(t *testing.T) {
	var got []string
	x := &CodexCLI{command: func(ctx context.Context, name string, args ...string) *exec.Cmd {
		got = args
		return helperCommand("codex", `{"ok":true}`)(ctx, name, args...)
	}}
	if _, err := x.Complete(context.Background(), testReq); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--ignore-user-config", "--ignore-rules", "--ephemeral", "-s"} {
		if !slices.Contains(got, want) {
			t.Errorf("missing %s in %v", want, got)
		}
	}
	if i := slices.Index(got, "-s"); i < 0 || got[i+1] != "read-only" {
		t.Errorf("sandbox must be read-only: %v", got)
	}
}

func TestCLIOutputIsCapped(t *testing.T) {
	tests := []struct {
		name string
		run  func() error
	}{
		{"claude stdout", func() error {
			_, err := (&ClaudeCLI{command: helperCommand("flood-stdout", "")}).Complete(context.Background(), testReq)
			return err
		}},
		{"codex stdout", func() error {
			_, err := (&CodexCLI{command: helperCommand("flood-stdout", "")}).Complete(context.Background(), testReq)
			return err
		}},
		{"codex output file", func() error {
			_, err := (&CodexCLI{command: helperCommand("codex-flood", "")}).Complete(context.Background(), testReq)
			return err
		}},
		{"claude stderr", func() error {
			_, err := (&ClaudeCLI{command: helperCommand("flood-stderr", "")}).Complete(context.Background(), testReq)
			return err
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.run()
			if !errors.Is(err, ErrInvalidOutput) {
				t.Fatalf("err = %v, want ErrInvalidOutput", err)
			}
		})
	}
}

func TestLimitedBuffer(t *testing.T) {
	b := &limitedBuffer{max: 4}
	n, err := b.Write([]byte("abcdef"))
	if n != 6 || err != nil {
		t.Fatalf("n=%d err=%v (must swallow overflow so the child is not blocked)", n, err)
	}
	if string(b.Bytes()) != "abcd" || !b.overflow {
		t.Fatalf("got %q overflow=%v", b.Bytes(), b.overflow)
	}
}

func TestPermanentErrors(t *testing.T) {
	tests := []struct {
		name string
		c    Completer
	}{
		{"claude envelope", &ClaudeCLI{command: helperCommand("stdout", `{"is_error":true,"result":"Not logged in"}`)}},
		{"claude failed envelope", &ClaudeCLI{command: helperCommand("fail-envelope", `{"is_error":true,"result":"Not logged in"}`)}},
		{"usage exit", &ClaudeCLI{command: helperCommand("exit2", "")}},
		{"codex usage exit", &CodexCLI{command: helperCommand("exit2", "")}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.c.Complete(context.Background(), testReq)
			if !errors.Is(err, ErrPermanent) || !errors.Is(err, ErrUnavailable) {
				t.Fatalf("err = %v, want ErrPermanent and ErrUnavailable", err)
			}
		})
	}
	// An ordinary failure stays retryable.
	_, err := (&ClaudeCLI{command: helperCommand("fail", "")}).Complete(context.Background(), testReq)
	if errors.Is(err, ErrPermanent) {
		t.Fatalf("exit 3 must not be permanent: %v", err)
	}
}

func TestClaudeCLIUsage(t *testing.T) {
	c := &ClaudeCLI{command: helperCommand("stdout",
		`{"is_error":false,"result":"","structured_output":{"a":1},"usage":{"input_tokens":12,"output_tokens":34}}`)}
	comp, err := c.Complete(context.Background(), testReq)
	if err != nil {
		t.Fatal(err)
	}
	if comp.Usage != (Usage{InputTokens: 12, OutputTokens: 34}) {
		t.Errorf("usage = %+v", comp.Usage)
	}
	c = &ClaudeCLI{command: helperCommand("stdout", `{"is_error":false,"result":"{}"}`)}
	if comp, err = c.Complete(context.Background(), testReq); err != nil || comp.Usage != (Usage{}) {
		t.Errorf("no usage: %+v, %v", comp.Usage, err)
	}
}
