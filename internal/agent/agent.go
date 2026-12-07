// Package agent runs LLM calls through an ordered chain of providers with
// timeouts, output validation, one retry, fault injection and a run log.
package agent

import (
	"context"
	"encoding/json"
	"errors"
)

// Request is one structured-output completion request.
type Request struct {
	Feature string
	System  string
	Prompt  string
	// Schema is the JSON schema the output must follow.
	Schema json.RawMessage
}

// Usage counts the tokens one completion used; zero means unknown.
type Usage struct {
	InputTokens, OutputTokens int
}

// Completion is the result of one successful Complete call.
type Completion struct {
	Output json.RawMessage
	Usage  Usage
}

// Completer is an LLM backend that returns JSON for a Request. Complete must
// return promptly once ctx is done (for example by killing a child process).
type Completer interface {
	Name() string
	Complete(ctx context.Context, req Request) (Completion, error)
}

var (
	// ErrTimeout means an attempt or the whole call ran out of time.
	ErrTimeout = errors.New("agent: timeout")
	// ErrUnavailable means the provider could not be reached or failed to run.
	ErrUnavailable = errors.New("agent: provider unavailable")
	// ErrInvalidOutput means the provider answered with unusable output.
	ErrInvalidOutput = errors.New("agent: invalid output")
	// ErrPermanent marks a provider failure that retrying cannot fix, such as
	// a missing login or a rejected flag. The chain skips the retry and moves
	// on to the next provider. It is always wrapped together with ErrUnavailable.
	ErrPermanent = errors.New("agent: permanent provider error")
	// ErrCredentials means the provider rejected the API credentials (HTTP
	// 401 or 403). It is always wrapped together with ErrUnavailable and ErrPermanent.
	ErrCredentials = errors.New("agent: provider rejected the credentials")
	// ErrNoProvider means the chain has no providers configured.
	ErrNoProvider = errors.New("agent: no provider configured")
)
