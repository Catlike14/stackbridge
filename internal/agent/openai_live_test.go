//go:build integration

package agent

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestOpenAILive(t *testing.T) {
	key, base := os.Getenv("OPENAI_API_KEY"), os.Getenv("STACKBRIDGE_OPENAI_BASE_URL")
	if key == "" && base == "" {
		t.Skip("set OPENAI_API_KEY or STACKBRIDGE_OPENAI_BASE_URL to run")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	got, err := NewOpenAIAPI(base, os.Getenv("STACKBRIDGE_OPENAI_MODEL"), key).Complete(ctx, Request{
		Feature: "ping",
		System:  "Reply with JSON only.",
		Prompt:  `Return {"ok": true}.`,
		Schema: json.RawMessage(`{"type":"object","properties":{"ok":{"type":"boolean"}},` +
			`"required":["ok"],"additionalProperties":false}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(got.Output) {
		t.Fatalf("output is not JSON: %s", got.Output)
	}
}
