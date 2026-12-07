package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

const anthropicSchema = `{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"],"additionalProperties":false}`

// anthropicSchemaCompact is the schema as re-marshalled from a map (sorted keys).
const anthropicSchemaCompact = `{"additionalProperties":false,"properties":{"ok":{"type":"boolean"}},"required":["ok"],"type":"object"}`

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
		{name: "403", model: "claude-haiku-5-5", status: 403, body: `{"type":"error","error":{"type":"permission_error","message":"no"}}`, wantErrs: []error{ErrUnavailable, ErrPermanent}},
		{name: "404", model: "claude-haiku-5-5", status: 404, body: `{"type":"error","error":{"type":"not_found_error","message":"no"}}`, wantErrs: []error{ErrUnavailable, ErrPermanent}},
		{name: "429", model: "claude-haiku-5-5", status: 429, body: `{"type":"error","error":{"type":"rate_limit_error","message":"slow"}}`, wantErrs: []error{ErrUnavailable}, notErrs: []error{ErrPermanent}},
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
			if gotBody["model"] != tt.model {
				t.Errorf("body = %v", gotBody)
			}
			sys, _ := gotBody["system"].([]any)
			if len(sys) != 1 || sys[0].(map[string]any)["text"] != "sys" {
				t.Errorf("system = %v", gotBody["system"])
			}
			if gotPath != "/v1/messages" {
				t.Errorf("path = %s, want /v1/messages", gotPath)
			}
			oc, _ := gotBody["output_config"].(map[string]any)
			f, _ := oc["format"].(map[string]any)
			gotSchema, _ := json.Marshal(f["schema"])
			if oc["effort"] != "low" || f["type"] != "json_schema" || string(gotSchema) != anthropicSchemaCompact {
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
		_, _ = io.Copy(io.Discard, r.Body)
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

func TestAnthropicAPIBadSchema(t *testing.T) {
	p := NewAnthropicAPI("", "", option.WithBaseURL("http://127.0.0.1:1"), option.WithAPIKey("test-key"))
	for _, schema := range []string{"", "null", "[1]", "{"} {
		_, err := p.Complete(context.Background(), Request{Prompt: "hi", Schema: json.RawMessage(schema)})
		if !errors.Is(err, ErrUnavailable) || !errors.Is(err, ErrPermanent) || !strings.Contains(err.Error(), "invalid request schema") {
			t.Errorf("schema %q: err = %v", schema, err)
		}
	}
}

func TestAnthropicAPINoRetries(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("request-id", "req_abc")
		w.WriteHeader(529)
		_, _ = io.WriteString(w, `{"type":"error","error":{"type":"overloaded_error","message":"busy"}}`)
	}))
	defer srv.Close()
	p := NewAnthropicAPI("claude-haiku-5-5", "", option.WithBaseURL(srv.URL), option.WithAPIKey("test-key"), option.WithMaxRetries(5))
	_, err := p.Complete(context.Background(), Request{Prompt: "hi", Schema: json.RawMessage(anthropicSchema)})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if n := hits.Load(); n != 1 {
		t.Errorf("server hit %d times, want 1", n)
	}
	if !strings.Contains(err.Error(), "request_id req_abc") {
		t.Errorf("no request id in %v", err)
	}
}

func TestAnthropicAPITransport(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	p := NewAnthropicAPI("claude-haiku-5-5", "", option.WithBaseURL(url), option.WithAPIKey("test-key"))
	_, err := p.Complete(context.Background(), Request{Prompt: "hi", Schema: json.RawMessage(anthropicSchema)})
	if !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrPermanent) {
		t.Errorf("unreachable: err = %v", err)
	}
	if err != nil && (strings.Contains(err.Error(), "test-key") || strings.Contains(err.Error(), url)) {
		t.Errorf("error leaks details: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = p.Complete(ctx, Request{Prompt: "hi", Schema: json.RawMessage(anthropicSchema)})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: err = %v", err)
	}
}

func TestAnthropicAPIRequestIDSanitized(t *testing.T) {
	const key = "sk-ant-api03-SECRETSECRETSECRETSECRET1234567890"
	tests := []struct {
		name, id string
		wantID   bool
	}{
		{"reflects key", key, false},
		{"reflects key with prefix", "req_" + key, false},
		{"bad characters", "req_1 <b>x</b>", false},
		{"too long", "req_" + strings.Repeat("a", 100), false},
		{"plain", "req_ok-1", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("request-id", tt.id)
				w.WriteHeader(500)
				_, _ = io.WriteString(w, `{"type":"error","error":{"type":"api_error","message":"upstream says `+key+`"}}`)
			}))
			defer srv.Close()
			p := NewAnthropicAPI("claude-haiku-5-5", "", option.WithBaseURL(srv.URL), option.WithAPIKey(key))
			_, err := p.Complete(context.Background(), Request{Prompt: "hi", Schema: json.RawMessage(anthropicSchema)})
			if !errors.Is(err, ErrUnavailable) {
				t.Fatalf("err = %v", err)
			}
			msg := err.Error()
			if strings.Contains(msg, "SECRETSECRET") || strings.Contains(msg, "upstream says") {
				t.Errorf("error leaks upstream text: %v", msg)
			}
			if has := strings.Contains(msg, "request_id"); has != tt.wantID {
				t.Errorf("request id present = %v, want %v: %v", has, tt.wantID, msg)
			}
			if i := strings.Index(msg, "request_id "); i >= 0 {
				id := strings.TrimSuffix(msg[i+len("request_id "):strings.Index(msg[i:], ")")+i], ")")
				if len(id) > 64 {
					t.Errorf("request id has %d chars", len(id))
				}
			}
		})
	}
}

func TestAnthropicAPIRejectsRedirects(t *testing.T) {
	var leaked atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked.Add(1)
	}))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/v1/messages", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	p := NewAnthropicAPI("claude-haiku-5-5", "", option.WithBaseURL(srv.URL), option.WithAPIKey("test-key"))
	_, err := p.Complete(context.Background(), Request{Prompt: "hi", Schema: json.RawMessage(anthropicSchema)})
	if !errors.Is(err, ErrUnavailable) || !errors.Is(err, ErrPermanent) {
		t.Errorf("err = %v, want permanent unavailable", err)
	}
	if leaked.Load() != 0 {
		t.Error("redirect was followed")
	}
}

func TestAnthropicAPIBodyCap(t *testing.T) {
	for _, status := range []int{200, 500} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"pad":"`)
			chunk := strings.Repeat("a", 64<<10)
			for range 32 {
				_, _ = io.WriteString(w, chunk)
			}
		}))
		p := NewAnthropicAPI("claude-haiku-5-5", "", option.WithBaseURL(srv.URL), option.WithAPIKey("test-key"))
		_, err := p.Complete(context.Background(), Request{Prompt: "hi", Schema: json.RawMessage(anthropicSchema)})
		srv.Close()
		if status == 200 && (!errors.Is(err, ErrInvalidOutput) || errors.Is(err, ErrPermanent)) {
			t.Errorf("status %d: err = %v, want invalid output", status, err)
		}
		if status == 500 && err == nil {
			t.Errorf("status %d: want error", status)
		}
	}
}

func TestAnthropicAPICredentialsError(t *testing.T) {
	for _, status := range []int{401, 403} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"type":"error","error":{"type":"authentication_error","message":"bad"}}`)
		}))
		p := NewAnthropicAPI("claude-haiku-5-5", "", option.WithBaseURL(srv.URL), option.WithAPIKey("test-key"))
		_, err := p.Complete(context.Background(), Request{Prompt: "hi", Schema: json.RawMessage(anthropicSchema)})
		srv.Close()
		if !errors.Is(err, ErrCredentials) || !errors.Is(err, ErrPermanent) || !errors.Is(err, ErrUnavailable) {
			t.Errorf("status %d: err = %v", status, err)
		}
	}
}
