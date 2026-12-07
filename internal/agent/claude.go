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
func (c *ClaudeCLI) Name() string { return "claude-cli" }

type claudeEnvelope struct {
	IsError          bool            `json:"is_error"`
	Result           string          `json:"result"`
	StructuredOutput json.RawMessage `json:"structured_output"`
	Usage            struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

// Complete implements Completer.
func (c *ClaudeCLI) Complete(ctx context.Context, req Request) (Completion, error) {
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
			return Completion{}, fmt.Errorf("claude: %s: %w: %w", excerpt(env.Result, "error"), ErrUnavailable, ErrPermanent)
		}
		return Completion{}, err
	}
	var env claudeEnvelope
	if err := json.Unmarshal(out, &env); err != nil {
		return Completion{}, fmt.Errorf("claude: unreadable envelope: %w", ErrInvalidOutput)
	}
	if env.IsError {
		// The CLI ran and reported why it failed (not logged in, bad model):
		// asking again gives the same answer.
		return Completion{}, fmt.Errorf("claude: %s: %w: %w", excerpt(env.Result, "error"), ErrUnavailable, ErrPermanent)
	}
	usage := Usage{InputTokens: env.Usage.InputTokens, OutputTokens: env.Usage.OutputTokens}
	if len(env.StructuredOutput) > 0 && string(env.StructuredOutput) != "null" {
		return Completion{Output: env.StructuredOutput, Usage: usage}, nil
	}
	if json.Valid([]byte(env.Result)) {
		return Completion{Output: json.RawMessage(env.Result), Usage: usage}, nil
	}
	return Completion{}, fmt.Errorf("claude: result is not JSON: %w", ErrInvalidOutput)
}
