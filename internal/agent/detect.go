package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"time"
)

const (
	maxStderrRunes = 200
	waitDelay      = 2 * time.Second
	// maxStdoutBytes and maxStderrBytes cap what a CLI may print; more than
	// that is treated as invalid output rather than buffered without bound.
	maxStdoutBytes = 1 << 20
	maxStderrBytes = 64 << 10
)

// commandFunc builds an exec.Cmd; tests replace it with a helper process.
type commandFunc func(ctx context.Context, name string, args ...string) *exec.Cmd

// Detect returns the CLI providers named in spec (STACKBRIDGE_PROVIDERS), in
// order, skipping unknown names and binaries not found on PATH. An empty spec
// means "claude,codex"; "none" disables all providers.
func Detect(spec string) []Completer {
	spec = strings.ToLower(strings.TrimSpace(spec))
	if spec == "" {
		spec = "claude,codex"
	}
	var out []Completer
	seen := map[string]bool{}
	for _, name := range strings.Split(spec, ",") {
		name = strings.TrimSpace(name)
		if seen[name] {
			continue
		}
		switch name {
		case "claude", "codex":
		default:
			continue
		}
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		seen[name] = true
		if name == "claude" {
			out = append(out, &ClaudeCLI{Path: path})
		} else {
			out = append(out, &CodexCLI{Path: path})
		}
	}
	return out
}

// runCLI runs the command with stdin and returns stdout, mapping failures to
// the agent sentinels. Messages never include paths or environment. When the
// command exits non-zero, the stdout collected so far is returned with the
// error so callers can read a structured error from it.
func runCLI(ctx context.Context, command commandFunc, provider, path string, args []string, stdin, dir string) ([]byte, error) {
	if command == nil {
		command = exec.CommandContext
	}
	cmd := command(ctx, path, args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(stdin)
	cmd.WaitDelay = waitDelay
	stdout := &limitedBuffer{max: maxStdoutBytes}
	stderr := &limitedBuffer{max: maxStderrBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	err := cmd.Run()
	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("%s: %w", provider, ErrTimeout)
		}
		return nil, fmt.Errorf("%s: %w", provider, ctx.Err())
	}
	if stdout.overflow || stderr.overflow {
		return nil, fmt.Errorf("%s: output exceeds the size limit: %w", provider, ErrInvalidOutput)
	}
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%s: binary not found: %w", provider, ErrUnavailable)
		}
		failure := fmt.Errorf("%s: run failed (%s): %w", provider, excerpt(stderr.String(), exitText(err)), ErrUnavailable)
		if permanentExit(err) {
			failure = fmt.Errorf("%w: %w", failure, ErrPermanent)
		}
		return stdout.Bytes(), failure
	}
	return stdout.Bytes(), nil
}

// permanentExit reports whether the exit status means the CLI rejected its
// invocation (usage error 2, not executable 126, not found 127), which a
// retry cannot fix.
func permanentExit(err error) bool {
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return false
	}
	switch ee.ExitCode() {
	case 2, 126, 127:
		return true
	}
	return false
}

// limitedBuffer keeps at most max bytes and records that more was written.
// Write always reports success so the child is never blocked on a full pipe.
type limitedBuffer struct {
	buf      bytes.Buffer
	max      int
	overflow bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if room := b.max - b.buf.Len(); n > room {
		b.overflow = true
		p = p[:room]
	}
	b.buf.Write(p)
	return n, nil
}

// Bytes returns the kept output.
func (b *limitedBuffer) Bytes() []byte { return b.buf.Bytes() }

// String returns the kept output as a string.
func (b *limitedBuffer) String() string { return b.buf.String() }

func exitText(err error) string {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return fmt.Sprintf("exit status %d", ee.ExitCode())
	}
	return "start failed"
}

// excerpt flattens s to one line of at most maxStderrRunes runes; if s is
// empty it returns fallback.
func excerpt(s, fallback string) string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return fallback
	}
	if r := []rune(s); len(r) > maxStderrRunes {
		s = string(r[:maxStderrRunes])
	}
	return s
}

func tempDir() string { return os.TempDir() }
