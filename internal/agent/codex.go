package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// CodexCLI answers requests by running the logged-in codex CLI headless.
type CodexCLI struct {
	// Path is the codex binary; empty means "codex" on PATH.
	Path string
	// Model is passed with -m when set; empty uses the codex default.
	Model   string
	command commandFunc
}

// Name implements Completer.
func (c *CodexCLI) Name() string { return "codex-cli" }

// Complete implements Completer.
func (c *CodexCLI) Complete(ctx context.Context, req Request) (Completion, error) {
	path := c.Path
	if path == "" {
		path = "codex"
	}
	dir, err := os.MkdirTemp("", "stackbridge-codex-")
	if err != nil {
		return Completion{}, fmt.Errorf("codex: temp dir: %w", ErrUnavailable)
	}
	defer os.RemoveAll(dir)
	schemaFile := filepath.Join(dir, "schema.json")
	outFile := filepath.Join(dir, "out.json")
	if err := os.WriteFile(schemaFile, req.Schema, 0o600); err != nil {
		return Completion{}, fmt.Errorf("codex: writing schema: %w", ErrUnavailable)
	}
	args := []string{
		"exec", "--skip-git-repo-check", "--ephemeral", "-s", "read-only",
		// Tool-free like the claude provider: do not load the operator's
		// config.toml (MCP servers, plugins) or exec-policy rules. Auth still
		// comes from CODEX_HOME.
		"--ignore-user-config", "--ignore-rules",
		"--output-schema", schemaFile, "-o", outFile,
	}
	if c.Model != "" {
		args = append(args, "-m", c.Model)
	}
	args = append(args, "-")
	if _, err := runCLI(ctx, c.command, "codex", path, args, req.System+"\n\n"+req.Prompt, dir); err != nil {
		return Completion{}, err
	}
	f, err := os.Open(outFile)
	if err != nil {
		return Completion{}, fmt.Errorf("codex: no output file: %w", ErrInvalidOutput)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxStdoutBytes+1))
	if err != nil {
		return Completion{}, fmt.Errorf("codex: reading output file: %w", ErrInvalidOutput)
	}
	if len(b) > maxStdoutBytes {
		return Completion{}, fmt.Errorf("codex: output file exceeds %d bytes: %w", maxStdoutBytes, ErrInvalidOutput)
	}
	if !json.Valid(b) {
		return Completion{}, fmt.Errorf("codex: output is not JSON: %w", ErrInvalidOutput)
	}
	return Completion{Output: json.RawMessage(b)}, nil
}
