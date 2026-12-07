//go:build integration

package agent

import (
	"context"
	"encoding/json"
	"os/exec"
	"testing"
	"time"
)

// TestClaudeLive makes one real call to the logged-in claude CLI.
func TestClaudeLive(t *testing.T) {
	path, err := exec.LookPath("claude")
	if err != nil {
		t.Skip("claude CLI not found")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	c := &ClaudeCLI{Path: path}
	out, err := c.Complete(ctx, Request{
		Feature: "live",
		System:  "Answer with JSON only.",
		Prompt:  "Return the word pong in the field answer.",
		Schema:  json.RawMessage(`{"type":"object","properties":{"answer":{"type":"string"}},"required":["answer"],"additionalProperties":false}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	var got struct{ Answer string }
	if err := json.Unmarshal(out.Output, &got); err != nil || got.Answer == "" {
		t.Fatalf("out=%s err=%v", out.Output, err)
	}
	t.Logf("claude answered: %s", out.Output)
}
