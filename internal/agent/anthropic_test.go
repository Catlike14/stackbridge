package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

const anthropicSchema = `{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"],"additionalProperties":false}`

func anthropicBody(stop, text string) string {
	content := `[]`
	if text != "" {
		b, _ := json.Marshal(text)
		content = `[{"type":"text","text":` + string(b) + `}]`
	}
	return `{"id":"msg_1","type":"message","role":"assistant","model":"m","content":` + content +
		`,"stop_reason":"` + stop + `","stop_sequence":null,"usage":{"input_tokens":11,"output_tokens":7}}`
}

func TestAnthropicAPI(t *testing.T) {
	tests := []struct {
		name     string
		model    string
		status   int
		body     string
		wantOut  string
		wantErrs []error
		notErrs  []error
		beta     bool
	}{
		{name: "ok", model: "claude-haiku-5-5", status: 200, body: anthropicBody("end_turn", `{"ok":true}`), wantOut: `{"ok":true}`},
		{name: "fallbacks", model: "claude-opus-5-5", status: 200, body: anthropicBody("end_turn", `{"ok":true}`), wantOut: `{"ok":true}`, beta: true},
		{name: "refusal", model: "claude-haiku-5-5", status: 200, body: anthropicBody("refusal", ""), wantErrs: []error{ErrInvalidOutput}},
		{name: "max tokens", model: "claude-haiku-5-5", status: 200, body: anthropicBody("max_tokens", `{"ok"`), wantErrs: []error{ErrInvalidOutput}},
		{name: "no text", model: "claude-haiku-5-5", status: 200, body: anthropicBody("end_turn", ""), wantErrs: []error{ErrInvalidOutput}},
		{name: "401", model: "claude-haiku-5-5", status: 401, body: `{"type":"error","error":{"type":"authentication_error","message":"bad"}}`, wantErrs: []error{ErrUnavailable, ErrPermanent}},
		{name: "400", model: "claude-haiku-5-5", status: 400, body: `{"type":"error","error":{"type":"invalid_request_error","message":"bad"}}`, wantErrs: []error{ErrUnavailable, ErrPermanent}},
		{name: "529", model: "claude-haiku-5-5", status: 529, body: `{"type":"error","error":{"type":"overloaded_error","message":"busy"}}`, wantErrs: []error{ErrUnavailable}, notErrs: []error{ErrPermanent}},
		{name: "500", model: "claude-haiku-5-5", status: 500, body: `{"type":"error","error":{"type":"api_error","message":"x"}}`, wantErrs: []error{ErrUnavailable}, notErrs: []error{ErrPermanent}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotBody map[string]any
			var gotBeta, gotPath string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(raw, &gotBody)
				gotBeta = r.Header.Get("anthropic-beta")
				gotPath = r.URL.Path
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer srv.Close()
			p := NewAnthropicAPI(tt.model, "", option.WithBaseURL(srv.URL), option.WithAPIKey("test-key"))
			got, err := p.Complete(context.Background(), Request{System: "sys", Prompt: "hi", Schema: json.RawMessage(anthropicSchema)})
			for _, e := range tt.wantErrs {
				if !errors.Is(err, e) {
					t.Errorf("err = %v, want %v", err, e)
				}
			}
			for _, e := range tt.notErrs {
				if errors.Is(err, e) {
					t.Errorf("err = %v, must not be %v", err, e)
				}
			}
			if err != nil {
				if strings.Contains(err.Error(), "test-key") {
					t.Errorf("error leaks the key: %v", err)
				}
				return
			}
			if len(tt.wantErrs) > 0 {
				t.Fatal("want error, got nil")
			}
			if string(got.Output) != tt.wantOut || got.Usage != (Usage{InputTokens: 11, OutputTokens: 7}) {
				t.Errorf("got %s %+v", got.Output, got.Usage)
			}
			if gotBody["model"] != tt.model || gotBody["system"] == nil {
				t.Errorf("body = %v", gotBody)
			}
			oc, _ := gotBody["output_config"].(map[string]any)
			f, _ := oc["format"].(map[string]any)
			if oc["effort"] != "low" || f["type"] != "json_schema" || f["schema"] == nil {
				t.Errorf("output_config = %v", oc)
			}
			if _, ok := gotBody["thinking"]; ok {
				t.Error("thinking must be unset")
			}
			hasBeta := strings.Contains(gotBeta, "server-side-fallback-2026-07-01")
			if hasBeta != tt.beta {
				t.Errorf("beta header %q (path %s), want beta=%v", gotBeta, gotPath, tt.beta)
			}
			if fb := gotBody["fallbacks"]; tt.beta != (fb == "default") {
				t.Errorf("fallbacks = %v, want default=%v", fb, tt.beta)
			}
		})
	}
}

func TestAnthropicAPITimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()
	p := NewAnthropicAPI("", "", option.WithBaseURL(srv.URL), option.WithAPIKey("test-key"))
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := p.Complete(ctx, Request{Prompt: "hi", Schema: json.RawMessage(anthropicSchema)})
	if !errors.Is(err, ErrTimeout) {
		t.Errorf("err = %v, want ErrTimeout", err)
	}
}

func TestAnthropicAPIDefaults(t *testing.T) {
	p := NewAnthropicAPI("", "")
	if p.Model != "claude-opus-5-5" || p.Effort != "low" || p.Name() != "anthropic" {
		t.Errorf("got %q %q %q", p.Model, p.Effort, p.Name())
	}
}
