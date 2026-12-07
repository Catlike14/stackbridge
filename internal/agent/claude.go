package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

const defaultClaudeModel = "haiku"

// ClaudeCLI answers requests by running the logged-in claude CLI headless.
type ClaudeCLI struct {
	// Path is the claude binary; empty means "claude" on PATH.
	Path string
	// Model defaults to "haiku".
	Model   string
	command commandFunc
}

// Name implements Completer.
func (c *ClaudeCLI) Name() string { return "claude" }

type claudeEnvelope struct {
	IsError          bool            `json:"is_error"`
	Result           string          `json:"result"`
	StructuredOutput json.RawMessage `json:"structured_output"`
}

// Complete implements Completer.
func (c *ClaudeCLI) Complete(ctx context.Context, req Request) (json.RawMessage, error) {
	path, model := c.Path, c.Model
	if path == "" {
		path = "claude"
	}
	if model == "" {
		model = defaultClaudeModel
	}
	args := []string{
		"-p", "--output-format", "json",
		"--json-schema", string(req.Schema),
		"--tools", "",
		"--no-session-persistence", "--strict-mcp-config", "--disable-slash-commands",
		"--setting-sources", "",
		"--model", model,
		"--system-prompt", req.System,
	}
	out, err := runCLI(ctx, c.command, "claude", path, args, req.Prompt, tempDir())
	if err != nil {
		// A failed run may still print a JSON envelope saying why (for example
		// "Not logged in"); prefer that over the bare exit status.
		var env claudeEnvelope
		if json.Unmarshal(out, &env) == nil && env.IsError && strings.TrimSpace(env.Result) != "" {
			return nil, fmt.Errorf("claude: %s: %w: %w", excerpt(env.Result, "error"), ErrUnavailable, ErrPermanent)
		}
		return nil, err
	}
	var env claudeEnvelope
	if err := json.Unmarshal(out, &env); err != nil {
		return nil, fmt.Errorf("claude: unreadable envelope: %w", ErrInvalidOutput)
	}
	if env.IsError {
		// The CLI ran and reported why it failed (not logged in, bad model):
		// asking again gives the same answer.
		return nil, fmt.Errorf("claude: %s: %w: %w", excerpt(env.Result, "error"), ErrUnavailable, ErrPermanent)
	}
	if len(env.StructuredOutput) > 0 && string(env.StructuredOutput) != "null" {
		return env.StructuredOutput, nil
	}
	if json.Valid([]byte(env.Result)) {
		return json.RawMessage(env.Result), nil
	}
	return nil, fmt.Errorf("claude: result is not JSON: %w", ErrInvalidOutput)
}
