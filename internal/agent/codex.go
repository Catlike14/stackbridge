package agent

import (
	"context"
	"encoding/json"
	"fmt"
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
func (c *CodexCLI) Name() string { return "codex" }

// Complete implements Completer.
func (c *CodexCLI) Complete(ctx context.Context, req Request) (json.RawMessage, error) {
	path := c.Path
	if path == "" {
		path = "codex"
	}
	dir, err := os.MkdirTemp("", "stackbridge-codex-")
	if err != nil {
		return nil, fmt.Errorf("codex: temp dir: %w", ErrUnavailable)
	}
	defer os.RemoveAll(dir)
	schemaFile := filepath.Join(dir, "schema.json")
	outFile := filepath.Join(dir, "out.json")
	if err := os.WriteFile(schemaFile, req.Schema, 0o600); err != nil {
		return nil, fmt.Errorf("codex: writing schema: %w", ErrUnavailable)
	}
	args := []string{
		"exec", "--skip-git-repo-check", "--ephemeral", "-s", "read-only",
		"--output-schema", schemaFile, "-o", outFile,
	}
	if c.Model != "" {
		args = append(args, "-m", c.Model)
	}
	args = append(args, "-")
	if _, err := runCLI(ctx, c.command, "codex", path, args, req.System+"\n\n"+req.Prompt, dir); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(outFile)
	if err != nil {
		return nil, fmt.Errorf("codex: no output file: %w", ErrInvalidOutput)
	}
	if !json.Valid(b) {
		return nil, fmt.Errorf("codex: output is not JSON: %w", ErrInvalidOutput)
	}
	return json.RawMessage(b), nil
}
