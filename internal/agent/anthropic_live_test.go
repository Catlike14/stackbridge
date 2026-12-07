//go:build integration

package agent

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestAnthropicLive(t *testing.T) {
	if os.Getenv("ANTHROPIC_API_KEY") == "" {
		t.Skip("ANTHROPIC_API_KEY not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	got, err := NewAnthropicAPI("", "").Complete(ctx, Request{
		Prompt: "Reply with ok=true.",
		Schema: json.RawMessage(`{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"],"additionalProperties":false}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(got.Output) {
		t.Errorf("not JSON: %s", got.Output)
	}
}
