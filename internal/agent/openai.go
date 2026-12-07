package agent

import (
	"bytes"
	"context"
	"encoding/json"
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
		return Completion{}, fmt.Errorf("openai: encoding request: %w", ErrInvalidOutput)
	}

	url := strings.TrimRight(o.BaseURL, "/") + "/chat/completions"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return Completion{}, fmt.Errorf("openai: AI provider request is invalid: %w: %w", ErrUnavailable, ErrPermanent)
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
			return Completion{}, fmt.Errorf("openai: %w", ErrTimeout)
		}
		// The transport error can echo the URL but never the key or body.
		return Completion{}, fmt.Errorf("openai: AI provider unreachable: %w", ErrUnavailable)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return Completion{}, openAIStatusError(resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxOpenAIBody+1))
	if err != nil {
		if ctx.Err() != nil {
			return Completion{}, fmt.Errorf("openai: %w", ErrTimeout)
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
	if err := json.Unmarshal(c.Message.Content, &content); err != nil || !json.Valid([]byte(content)) {
		return Completion{}, fmt.Errorf("openai: content is not JSON: %w", ErrInvalidOutput)
	}
	return Completion{
		Output: json.RawMessage(content),
		Usage:  Usage{InputTokens: out.Usage.PromptTokens, OutputTokens: out.Usage.CompletionTokens},
	}, nil
}

// openAIStatusError maps an HTTP status to a user-facing error.
func openAIStatusError(status int) error {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return fmt.Errorf("openai: AI provider rejected the credentials (HTTP %d): %w: %w", status, ErrUnavailable, ErrPermanent)
	case status == http.StatusBadRequest || status == http.StatusNotFound:
		return fmt.Errorf("openai: AI provider rejected the request (HTTP %d): %w: %w", status, ErrUnavailable, ErrPermanent)
	case status == http.StatusTooManyRequests:
		return fmt.Errorf("openai: AI provider is busy (HTTP %d): %w", status, ErrUnavailable)
	case status >= 500:
		return fmt.Errorf("openai: AI provider failed (HTTP %d): %w", status, ErrUnavailable)
	}
	return fmt.Errorf("openai: AI provider failed (HTTP %d): %w", status, ErrUnavailable)
}
