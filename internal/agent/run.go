package agent

import (
	"context"
	"time"
)

// Outcome is the result class of one agent attempt.
type Outcome string

// Attempt outcomes.
const (
	OK       Outcome = "ok"
	Failed   Outcome = "error"
	TimedOut Outcome = "timeout"
	Invalid  Outcome = "invalid"
	// Fallback marks a feature answered by a rule-based fallback.
	Fallback Outcome = "fallback"
)

// Run is one entry of the agent run log.
type Run struct {
	ID         int64
	Feature    string
	Provider   string
	Outcome    Outcome
	ErrorClass string
	// Detail is a short error description, at most 200 characters.
	Detail string
	// Usage is the token usage reported by the provider (zero when unknown).
	Usage   Usage
	Latency time.Duration
	At      time.Time
}

// Recorder persists run log entries.
type Recorder interface {
	RecordRun(ctx context.Context, r Run) error
}
