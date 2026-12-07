package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
)

const (
	defaultOpenAIBaseURL = "https://api.openai.com/v1"
	defaultOpenAIModel   = "gpt-5.4-mini"
	maxOpenAIBody        = 1 << 20
	// maxUpstreamErrorRunes caps the upstream error text shown to the user.
	maxUpstreamErrorRunes = 200
)

var openAINameRe = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// OpenAIAPI answers requests through an OpenAI-compatible Chat Completions
// endpoint (OpenAI, Ollama, LM Studio, OpenRouter).
type OpenAIAPI struct {
	// BaseURL is the API root, such as https://api.openai.com/v1.
	BaseURL string
	// Model is the model name sent with each request.
	Model string
	// APIKey is sent as a bearer token when non-empty. It is never logged.
	APIKey string
	// HTTP is the client used for requests; nil means http.DefaultClient.
	HTTP *http.Client
}

// NewOpenAIAPI returns a provider; empty baseURL and model use the OpenAI defaults.
func NewOpenAIAPI(baseURL, model, apiKey string) *OpenAIAPI {
	if baseURL == "" {
		baseURL = defaultOpenAIBaseURL
	}
	if model == "" {
		model = defaultOpenAIModel
	}
	return &OpenAIAPI{BaseURL: baseURL, Model: model, APIKey: apiKey}
}

// Name implements Completer.
func (o *OpenAIAPI) Name() string { return "openai" }

type openAIMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type openAIJSONSchema struct {
	Name   string          `json:"name"`
	Strict bool            `json:"strict"`
	Schema json.RawMessage `json:"schema"`
}

type openAIRequest struct {
	Model          string          `json:"model"`
	Messages       []openAIMessage `json:"messages"`
	ResponseFormat struct {
		Type       string           `json:"type"`
		JSONSchema openAIJSONSchema `json:"json_schema"`
	} `json:"response_format"`
}

type openAIResponse struct {
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Content json.RawMessage `json:"content"`
			Refusal string          `json:"refusal"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

// Complete implements Completer.
func (o *OpenAIAPI) Complete(ctx context.Context, req Request) (Completion, error) {
	if !json.Valid(req.Schema) {
		return Completion{}, fmt.Errorf("openai: invalid request schema: %w: %w", ErrUnavailable, ErrPermanent)
	}
	name := openAINameRe.ReplaceAllString(req.Feature, "_")
	if len(name) > 64 {
		name = name[:64]
	}
	if name == "" {
		name = "output"
	}
	body := openAIRequest{Model: o.Model}
	body.Messages = []openAIMessage{{Role: "system", Content: req.System}, {Role: "user", Content: req.Prompt}}
	body.ResponseFormat.Type = "json_schema"
	body.ResponseFormat.JSONSchema = openAIJSONSchema{Name: name, Strict: true, Schema: req.Schema}
	payload, err := json.Marshal(body)
	if err != nil {
		return Completion{}, fmt.Errorf("openai: invalid request schema: %w: %w", ErrUnavailable, ErrPermanent)
	}

	url := strings.TrimRight(o.BaseURL, "/") + "/chat/completions"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return Completion{}, fmt.Errorf("openai: invalid base URL: %w: %w", ErrUnavailable, ErrPermanent)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if o.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+o.APIKey)
	}
	client := o.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return Completion{}, openAICtxError(ctx)
		}
		// The transport error can echo the URL but never the key or body.
		return Completion{}, fmt.Errorf("openai: AI provider unreachable: %w", ErrUnavailable)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		msg := openAIErrorMessage(resp.Body, o.APIKey)
		return Completion{}, openAIStatusError(resp.StatusCode, msg)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxOpenAIBody+1))
	if err != nil {
		if ctx.Err() != nil {
			return Completion{}, openAICtxError(ctx)
		}
		return Completion{}, fmt.Errorf("openai: AI provider unreachable: %w", ErrUnavailable)
	}
	if len(raw) > maxOpenAIBody {
		return Completion{}, fmt.Errorf("openai: response too large: %w", ErrInvalidOutput)
	}
	var out openAIResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return Completion{}, fmt.Errorf("openai: unreadable response: %w", ErrInvalidOutput)
	}
	if len(out.Choices) == 0 {
		return Completion{}, fmt.Errorf("openai: no choices in response: %w", ErrInvalidOutput)
	}
	c := out.Choices[0]
	if c.Message.Refusal != "" {
		return Completion{}, fmt.Errorf("openai: AI provider refused the request: %w", ErrInvalidOutput)
	}
	if c.FinishReason == "length" || c.FinishReason == "content_filter" {
		return Completion{}, fmt.Errorf("openai: finish reason %q: %w", c.FinishReason, ErrInvalidOutput)
	}
	var content string
	if err := json.Unmarshal(c.Message.Content, &content); err != nil {
		return Completion{}, fmt.Errorf("openai: content is not a string: %w", ErrInvalidOutput)
	}
	content = openAIStripFence(content)
	if !json.Valid([]byte(content)) {
		return Completion{}, fmt.Errorf("openai: content is not JSON: %w", ErrInvalidOutput)
	}
	return Completion{
		Output: json.RawMessage(content),
		Usage:  Usage{InputTokens: out.Usage.PromptTokens, OutputTokens: out.Usage.CompletionTokens},
	}, nil
}

// openAICtxError maps a finished context to an error: only a deadline is a
// timeout; a cancellation stays visible as context.Canceled.
func openAICtxError(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("openai: %w", ErrTimeout)
	}
	return fmt.Errorf("openai: %w", ctx.Err())
}

// openAIStripFence trims whitespace and a surrounding markdown code fence,
// which some local models add despite the JSON schema.
func openAIStripFence(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "```") {
		s = strings.TrimPrefix(s, "```")
		s = strings.TrimPrefix(s, "json")
		s = strings.TrimSuffix(strings.TrimSpace(s), "```")
		s = strings.TrimSpace(s)
	}
	return s
}

var openAIBearerRe = regexp.MustCompile(`(?i)bearer\s+\S+`)

// openAIErrorMessage reads up to 4 KiB of an error body and returns a short
// one-line message with the key and bearer tokens removed.
func openAIErrorMessage(body io.Reader, key string) string {
	raw, _ := io.ReadAll(io.LimitReader(body, 4<<10))
	msg := strings.TrimSpace(string(raw))
	var env struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(raw, &env) == nil && len(env.Error) > 0 {
		var obj struct {
			Message string `json:"message"`
		}
		var str string
		if json.Unmarshal(env.Error, &obj) == nil && obj.Message != "" {
			msg = obj.Message
		} else if json.Unmarshal(env.Error, &str) == nil && str != "" {
			msg = str
		}
	}
	if key != "" {
		msg = strings.ReplaceAll(msg, key, "[redacted]")
	}
	// Text that still echoes part of the key, or its encoded form, is dropped.
	if leaksKey(msg, key) {
		return ""
	}
	msg = openAIBearerRe.ReplaceAllString(msg, "[redacted]")
	msg = strings.Join(strings.Fields(msg), " ")
	if r := []rune(msg); len(r) > maxUpstreamErrorRunes {
		msg = string(r[:maxUpstreamErrorRunes]) + "..."
	}
	return msg
}

// openAIStatusError maps an HTTP status to a user-facing error.
func openAIStatusError(status int, detail string) error {
	suffix := ""
	if detail != "" {
		suffix = ": " + detail
	}
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return fmt.Errorf("openai: AI provider rejected the credentials%s (HTTP %d): %w: %w: %w", suffix, status, ErrCredentials, ErrUnavailable, ErrPermanent)
	case status == http.StatusTooManyRequests:
		return fmt.Errorf("openai: AI provider is busy%s (HTTP %d): %w", suffix, status, ErrUnavailable)
	case status >= 400 && status < 500 && status != http.StatusRequestTimeout && status != http.StatusConflict:
		return fmt.Errorf("openai: AI provider rejected the request%s (HTTP %d): %w: %w", suffix, status, ErrUnavailable, ErrPermanent)
	}
	return fmt.Errorf("openai: AI provider failed%s (HTTP %d): %w", suffix, status, ErrUnavailable)
}
