package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestOpenAIAPI(t *testing.T) {
	const key = "sk-secret-key"
	okBody := `{"choices":[{"finish_reason":"stop","message":{"content":"{\"a\":1}"}}],"usage":{"prompt_tokens":11,"completion_tokens":7}}`
	req := Request{Feature: "ping", System: "sys", Prompt: "hi", Schema: json.RawMessage(`{"type":"object"}`)}

	tests := []struct {
		name      string
		apiKey    string
		feature   string
		handler   func(t *testing.T, w http.ResponseWriter, r *http.Request)
		wantErr   []error
		permanent bool
		wantOut   string
		noKeyLeak bool
		wantMsg   string
	}{
		{
			name: "ok", apiKey: key, wantOut: `{"a":1}`,
			handler: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/chat/completions" {
					t.Errorf("path = %s", r.URL.Path)
				}
				if got := r.Header.Get("Authorization"); got != "Bearer "+key {
					t.Errorf("auth = %q", got)
				}
				var body struct {
					Model    string `json:"model"`
					Messages []struct{ Role, Content string }
					RF       struct {
						Type       string `json:"type"`
						JSONSchema struct {
							Name   string          `json:"name"`
							Strict bool            `json:"strict"`
							Schema json.RawMessage `json:"schema"`
						} `json:"json_schema"`
					} `json:"response_format"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Fatal(err)
				}
				if body.Model != "m1" || len(body.Messages) != 2 || body.Messages[0].Role != "system" ||
					body.Messages[1].Role != "user" || body.Messages[1].Content != "hi" ||
					body.RF.Type != "json_schema" || body.RF.JSONSchema.Name != "ping" ||
					!body.RF.JSONSchema.Strict || string(body.RF.JSONSchema.Schema) != `{"type":"object"}` {
					t.Errorf("unexpected body %+v", body)
				}
				_, _ = w.Write([]byte(okBody))
			},
		},
		{
			name: "no key sends no Authorization", wantOut: `{"a":1}`,
			handler: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				if _, ok := r.Header["Authorization"]; ok {
					t.Error("Authorization header sent without a key")
				}
				_, _ = w.Write([]byte(okBody))
			},
		},
		{
			name: "feature is sanitized", feature: "my feature/v2", wantOut: `{"a":1}`,
			handler: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				if !strings.Contains(string(mustReadAll(t, r)), `"name":"my_feature_v2"`) {
					t.Error("name not sanitized")
				}
				_, _ = w.Write([]byte(okBody))
			},
		},
		{
			name: "refusal", wantErr: []error{ErrInvalidOutput},
			handler: func(_ *testing.T, w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":null,"refusal":"no"}}]}`))
			},
		},
		{
			name: "length", wantErr: []error{ErrInvalidOutput},
			handler: func(_ *testing.T, w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"length","message":{"content":"{\"a\""}}]}`))
			},
		},
		{
			name: "content is not JSON", wantErr: []error{ErrInvalidOutput},
			handler: func(_ *testing.T, w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"hello"}}]}`))
			},
		},
		{
			name: "no choices", wantErr: []error{ErrInvalidOutput},
			handler: func(_ *testing.T, w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"choices":[]}`))
			},
		},
		{
			name: "401 is permanent", apiKey: key, wantErr: []error{ErrUnavailable, ErrPermanent}, noKeyLeak: true,
			handler: func(_ *testing.T, w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":{"message":"bad key ` + key + `"}}`))
			},
		},
		{
			name: "400 is permanent", wantErr: []error{ErrUnavailable, ErrPermanent},
			handler: func(_ *testing.T, w http.ResponseWriter, _ *http.Request) { w.WriteHeader(400) },
		},
		{
			name: "429 is retryable", wantErr: []error{ErrUnavailable},
			handler: func(_ *testing.T, w http.ResponseWriter, _ *http.Request) { w.WriteHeader(429) },
		},
		{
			name: "503 is retryable", wantErr: []error{ErrUnavailable},
			handler: func(_ *testing.T, w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) },
		},
		{
			name: "fenced json", wantOut: `{"a":1}`,
			handler: func(_ *testing.T, w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte("{\"choices\":[{\"finish_reason\":\"stop\",\"message\":{\"content\":\"```json\\n{\\\"a\\\":1}\\n```\\n\"}}]}"))
			},
		},
		{
			name: "bare fence and spaces", wantOut: `{"a":1}`,
			handler: func(_ *testing.T, w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte("{\"choices\":[{\"finish_reason\":\"stop\",\"message\":{\"content\":\"  ```\\n{\\\"a\\\":1}```  \"}}]}"))
			},
		},
		{
			name: "null content", wantErr: []error{ErrInvalidOutput},
			handler: func(_ *testing.T, w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":null}}]}`))
			},
		},
		{
			name: "non-string content", wantErr: []error{ErrInvalidOutput},
			handler: func(_ *testing.T, w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":[{"type":"text"}]}}]}`))
			},
		},
		{
			name: "422 is permanent", wantErr: []error{ErrUnavailable, ErrPermanent},
			handler: func(_ *testing.T, w http.ResponseWriter, _ *http.Request) { w.WriteHeader(422) },
		},
		{
			name: "408 is retryable", wantErr: []error{ErrUnavailable},
			handler: func(_ *testing.T, w http.ResponseWriter, _ *http.Request) { w.WriteHeader(408) },
		},
		{
			name: "409 is retryable", wantErr: []error{ErrUnavailable},
			handler: func(_ *testing.T, w http.ResponseWriter, _ *http.Request) { w.WriteHeader(409) },
		},
		{
			name: "error message shown and key redacted", apiKey: key, wantErr: []error{ErrUnavailable, ErrPermanent}, noKeyLeak: true,
			wantMsg: `rejected the request: model "x" not found`,
			handler: func(_ *testing.T, w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(404)
				_, _ = w.Write([]byte(`{"error":{"message":"model \"x\" not found"}}`))
			},
		},
		{
			name: "raw text message with key and bearer", apiKey: key, wantErr: []error{ErrUnavailable, ErrPermanent}, noKeyLeak: true,
			wantMsg: "[redacted]",
			handler: func(_ *testing.T, w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(400)
				_, _ = w.Write([]byte("bad\nkey " + key + " Bearer abc123 " + strings.Repeat("z", 300)))
			},
		},
		{
			name: "2 MiB body", wantErr: []error{ErrInvalidOutput},
			handler: func(_ *testing.T, w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"` + strings.Repeat("x", 2<<20) + `"}}]}`))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				tt.handler(t, w, r)
			}))
			defer srv.Close()
			p := NewOpenAIAPI(srv.URL+"/v1/", "m1", tt.apiKey)
			r := req
			if tt.feature != "" {
				r.Feature = tt.feature
			}
			got, err := p.Complete(context.Background(), r)
			if len(tt.wantErr) == 0 {
				if err != nil {
					t.Fatal(err)
				}
				if string(got.Output) != tt.wantOut {
					t.Errorf("output = %s", got.Output)
				}
				if tt.name == "ok" && got.Usage != (Usage{InputTokens: 11, OutputTokens: 7}) {
					t.Errorf("usage = %+v", got.Usage)
				}
				return
			}
			for _, w := range tt.wantErr {
				if !errors.Is(err, w) {
					t.Errorf("err = %v, want %v", err, w)
				}
			}
			if !contains(tt.wantErr, ErrPermanent) && errors.Is(err, ErrPermanent) {
				t.Errorf("err = %v, must not be permanent", err)
			}
			if tt.wantMsg != "" && !strings.Contains(err.Error(), tt.wantMsg) {
				t.Errorf("err = %v, want message %q", err, tt.wantMsg)
			}
			if len(err.Error()) > 400 || strings.Contains(err.Error(), "abc123") || strings.Contains(err.Error(), "\n") {
				t.Errorf("error not short, one line and clean: %q", err)
			}
			if tt.noKeyLeak && strings.Contains(err.Error(), key) {
				t.Errorf("error leaks the key: %v", err)
			}
		})
	}
}

func TestOpenAIAPIUnreachableAndTimeout(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	_, err := NewOpenAIAPI(url, "m", "").Complete(context.Background(), Request{Feature: "f", Schema: json.RawMessage(`{}`)})
	if !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrPermanent) || !strings.Contains(err.Error(), "AI provider unreachable") {
		t.Errorf("unreachable err = %v", err)
	}

	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // lets the server notice the client hanging up
		<-r.Context().Done()
	}))
	defer slow.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err = NewOpenAIAPI(slow.URL, "m", "").Complete(ctx, Request{Feature: "f", Schema: json.RawMessage(`{}`)})
	if !errors.Is(err, ErrTimeout) {
		t.Errorf("timeout err = %v", err)
	}
}

func TestOpenAIAPICancelAndBadRequest(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}))
	defer slow.Close()
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(30*time.Millisecond, cancel)
	_, err := NewOpenAIAPI(slow.URL, "m", "").Complete(ctx, Request{Feature: "f", Schema: json.RawMessage(`{}`)})
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrTimeout) {
		t.Errorf("cancel err = %v", err)
	}

	for name, schema := range map[string]json.RawMessage{"nil": nil, "invalid": json.RawMessage(`{`)} {
		_, err := NewOpenAIAPI("http://127.0.0.1:1", "m", "").Complete(context.Background(), Request{Feature: "f", Schema: schema})
		if !errors.Is(err, ErrUnavailable) || !errors.Is(err, ErrPermanent) || !strings.Contains(err.Error(), "invalid request schema") {
			t.Errorf("%s schema err = %v", name, err)
		}
	}
	_, err = NewOpenAIAPI("http://bad host/", "m", "").Complete(context.Background(), Request{Feature: "f", Schema: json.RawMessage(`{}`)})
	if !errors.Is(err, ErrPermanent) || !strings.Contains(err.Error(), "invalid base URL") {
		t.Errorf("base URL err = %v", err)
	}
}

func TestOpenAIAPIDefaults(t *testing.T) {
	p := NewOpenAIAPI("", "", "")
	if p.BaseURL != "https://api.openai.com/v1" || p.Model != "gpt-5.4-mini" || p.Name() != "openai" {
		t.Errorf("defaults = %+v", p)
	}
}

func mustReadAll(t *testing.T, r *http.Request) []byte {
	t.Helper()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func contains(errs []error, target error) bool {
	for _, e := range errs {
		if errors.Is(e, target) {
			return true
		}
	}
	return false
}

func TestOpenAIErrorDropsEncodedKey(t *testing.T) {
	const apiKey = "sk-test/0123456789+abcdefghijklmnopqrstuv"
	for name, enc := range map[string]func(string) string{
		"base64":    func(s string) string { return base64.StdEncoding.EncodeToString([]byte("x" + s)) },
		"base64url": func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte("xx" + s)) },
		"urlquery":  url.QueryEscape,
	} {
		t.Run(name, func(t *testing.T) {
			leak := enc(apiKey)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(400)
				_, _ = io.WriteString(w, `{"error":{"message":"echo `+leak+` end"}}`)
			}))
			defer srv.Close()
			p := NewOpenAIAPI(srv.URL, "m", apiKey)
			_, err := p.Complete(context.Background(), Request{Feature: "f", Prompt: "p", Schema: json.RawMessage(`{"type":"object"}`)})
			if err == nil {
				t.Fatal("want error")
			}
			if strings.Contains(err.Error(), leak[:20]) || strings.Contains(err.Error(), "echo") {
				t.Errorf("error leaks encoded key: %v", err)
			}
		})
	}
}

func TestOpenAICredentialsError(t *testing.T) {
	for _, status := range []int{401, 403} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) }))
		p := NewOpenAIAPI(srv.URL, "m", "k")
		_, err := p.Complete(context.Background(), Request{Feature: "f", Prompt: "p", Schema: json.RawMessage(`{"type":"object"}`)})
		srv.Close()
		if !errors.Is(err, ErrCredentials) || !errors.Is(err, ErrPermanent) || !errors.Is(err, ErrUnavailable) {
			t.Errorf("status %d: err = %v", status, err)
		}
	}
}
