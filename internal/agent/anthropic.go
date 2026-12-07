package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"

	anthropic "github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

const (
	defaultAnthropicModel  = "claude-opus-5-5"
	defaultAnthropicEffort = "low"
	anthropicMaxTokens     = 16000
)

// supportsFallbacks reports whether the model accepts server-side refusal fallbacks.
func supportsFallbacks(model string) bool {
	switch model {
	case "claude-opus-5-5", "claude-opus-5", "claude-sonnet-5-5", "claude-fable-5-1", "claude-fable-5-2":
		return true
	}
	return false
}

// AnthropicAPI answers requests through the Anthropic Messages API with
// structured outputs.
type AnthropicAPI struct {
	// Model defaults to claude-opus-5-5.
	Model string
	// Effort defaults to "low".
	Effort string
	client anthropic.Client
}

// NewAnthropicAPI builds a provider. Empty model and effort take the defaults.
// SDK retries are off because the Chain owns retries. Without options the
// client reads ANTHROPIC_API_KEY, ANTHROPIC_AUTH_TOKEN and ANTHROPIC_BASE_URL.
func NewAnthropicAPI(model, effort string, opts ...option.RequestOption) *AnthropicAPI {
	if model == "" {
		model = defaultAnthropicModel
	}
	if effort == "" {
		effort = defaultAnthropicEffort
	}
	// Last, so a caller option can never turn SDK retries back on.
	opts = append(slices.Clone(opts), option.WithMaxRetries(0))
	return &AnthropicAPI{Model: model, Effort: effort, client: anthropic.NewClient(opts...)}
}

// Name implements Completer.
func (a *AnthropicAPI) Name() string { return "anthropic" }

// anthropicReply is the part of a response both API variants share.
type anthropicReply struct {
	stopReason string
	text       string
	hasText    bool
	usage      Usage
}

// Complete implements Completer.
func (a *AnthropicAPI) Complete(ctx context.Context, req Request) (Completion, error) {
	var schema map[string]any
	if err := json.Unmarshal(req.Schema, &schema); err != nil || schema == nil {
		return Completion{}, fmt.Errorf("anthropic: invalid request schema: %w: %w", ErrUnavailable, ErrPermanent)
	}
	var (
		reply anthropicReply
		err   error
	)
	if supportsFallbacks(a.Model) {
		reply, err = a.completeBeta(ctx, req, schema)
	} else {
		reply, err = a.completeStable(ctx, req, schema)
	}
	if err != nil {
		return Completion{}, mapAnthropicError(ctx, err)
	}
	if reply.stopReason == "refusal" || reply.stopReason == "max_tokens" {
		return Completion{}, fmt.Errorf("anthropic: stopped with %s: %w", reply.stopReason, ErrInvalidOutput)
	}
	if !reply.hasText {
		return Completion{}, fmt.Errorf("anthropic: no text in the answer: %w", ErrInvalidOutput)
	}
	if !json.Valid([]byte(reply.text)) {
		return Completion{}, fmt.Errorf("anthropic: answer is not JSON: %w", ErrInvalidOutput)
	}
	return Completion{Output: json.RawMessage(reply.text), Usage: reply.usage}, nil
}

func (a *AnthropicAPI) completeStable(ctx context.Context, req Request, schema map[string]any) (anthropicReply, error) {
	params := anthropic.MessageNewParams{
		Model:     anthropic.Model(a.Model),
		MaxTokens: anthropicMaxTokens,
		Messages:  []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock(req.Prompt))},
		OutputConfig: anthropic.OutputConfigParam{
			Effort: anthropic.OutputConfigEffort(a.Effort),
			Format: anthropic.JSONOutputFormatParam{Schema: schema},
		},
	}
	if req.System != "" {
		params.System = []anthropic.TextBlockParam{{Text: req.System}}
	}
	resp, err := a.client.Messages.New(ctx, params)
	if err != nil {
		return anthropicReply{}, err
	}
	r := anthropicReply{
		stopReason: string(resp.StopReason),
		usage:      Usage{InputTokens: int(resp.Usage.InputTokens), OutputTokens: int(resp.Usage.OutputTokens)},
	}
	for _, b := range resp.Content {
		if b.Type == "text" {
			r.text, r.hasText = b.Text, true
			break
		}
	}
	return r, nil
}

func (a *AnthropicAPI) completeBeta(ctx context.Context, req Request, schema map[string]any) (anthropicReply, error) {
	params := anthropic.BetaMessageNewParams{
		Model:     anthropic.Model(a.Model),
		MaxTokens: anthropicMaxTokens,
		Messages:  []anthropic.BetaMessageParam{anthropic.NewBetaUserMessage(anthropic.NewBetaTextBlock(req.Prompt))},
		Betas:     []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01},
		Fallbacks: anthropic.BetaFallbacksParamOfDefault(),
		OutputConfig: anthropic.BetaOutputConfigParam{
			Effort: anthropic.BetaOutputConfigEffort(a.Effort),
			Format: anthropic.BetaJSONOutputFormatParam{Schema: schema},
		},
	}
	if req.System != "" {
		params.System = []anthropic.BetaTextBlockParam{{Text: req.System}}
	}
	resp, err := a.client.Beta.Messages.New(ctx, params)
	if err != nil {
		return anthropicReply{}, err
	}
	r := anthropicReply{
		stopReason: string(resp.StopReason),
		usage:      Usage{InputTokens: int(resp.Usage.InputTokens), OutputTokens: int(resp.Usage.OutputTokens)},
	}
	for _, b := range resp.Content {
		if b.Type == "text" {
			r.text, r.hasText = b.Text, true
			break
		}
	}
	return r, nil
}

// mapAnthropicError converts an SDK error into the agent sentinels. Messages
// never include the key or the request body.
func mapAnthropicError(ctx context.Context, err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("anthropic: call timed out: %w", ErrTimeout)
	}
	if ctx.Err() != nil {
		return fmt.Errorf("anthropic: %w", ctx.Err())
	}
	var apierr *anthropic.Error
	if errors.As(err, &apierr) {
		switch apierr.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return fmt.Errorf("anthropic: AI provider rejected the credentials: %w: %w", ErrUnavailable, ErrPermanent)
		case http.StatusBadRequest, http.StatusNotFound:
			return fmt.Errorf("anthropic: AI provider rejected the request: %w: %w", ErrUnavailable, ErrPermanent)
		case http.StatusTooManyRequests, 529:
			return fmt.Errorf("anthropic: AI provider is busy%s: %w", requestIDSuffix(apierr), ErrUnavailable)
		default:
			return fmt.Errorf("anthropic: AI provider failed (status %d)%s: %w", apierr.StatusCode, requestIDSuffix(apierr), ErrUnavailable)
		}
	}
	return fmt.Errorf("anthropic: AI provider could not be reached (%s): %w", networkCause(err), ErrUnavailable)
}

// requestIDSuffix returns " (request_id X)" when the API sent a request ID.
func requestIDSuffix(e *anthropic.Error) string {
	if e.RequestID == "" {
		return ""
	}
	return " (request_id " + e.RequestID + ")"
}

// networkCause describes a transport error without URLs, keys or bodies.
func networkCause(err error) string {
	var uerr *url.Error
	if errors.As(err, &uerr) {
		inner := uerr.Unwrap()
		var oerr *net.OpError
		if errors.As(inner, &oerr) {
			return fmt.Sprintf("%s: %s %s", uerr.Op, oerr.Op, oerr.Err)
		}
		return fmt.Sprintf("%s: %T", uerr.Op, inner)
	}
	return fmt.Sprintf("%T", err)
}
