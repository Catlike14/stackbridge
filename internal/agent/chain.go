package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

const (
	defaultAttemptTimeout = 25 * time.Second
	defaultDeadline       = 45 * time.Second
	faultTimeoutAttempt   = 3 * time.Second
	maxDetailRunes        = 200
)

// Chain tries providers in order until one returns valid output.
type Chain struct {
	Providers []Completer
	// AttemptTimeout bounds one provider call (default 25 s).
	AttemptTimeout time.Duration
	// Deadline bounds the whole Do call (default 45 s).
	Deadline time.Duration
	Recorder Recorder
	Faults   *FaultSwitch
	Logger   *slog.Logger
	Now      func() time.Time
}

// Result is a successful chain outcome.
type Result struct {
	Provider string
	Output   json.RawMessage
}

// Do sends req to each provider in turn. Output must be valid JSON and pass
// validate (which may be nil). A non-validation failure is retried once per
// provider while the overall deadline allows; an invalid output moves on to
// the next provider. Every attempt is recorded. If the parent context is
// cancelled, Do stops at once and returns an error wrapping ctx.Err().
func (c *Chain) Do(ctx context.Context, req Request, validate func(json.RawMessage) error) (Result, error) {
	if len(c.Providers) == 0 {
		return Result{}, ErrNoProvider
	}
	deadline := orDefault(c.Deadline, defaultDeadline)
	octx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()

	var last error
	for _, p := range c.Providers {
		for attempt := 0; attempt < 2; attempt++ {
			if err := ctx.Err(); err != nil {
				return Result{}, fmt.Errorf("agent: %w", err)
			}
			if octx.Err() != nil {
				return Result{}, allFailed(last)
			}
			out, err := c.attempt(octx, ctx, p, req, validate)
			if err == nil {
				return Result{Provider: c.label(p), Output: out}, nil
			}
			last = err
			if cerr := ctx.Err(); cerr != nil {
				return Result{}, fmt.Errorf("agent: %w", cerr)
			}
			if errors.Is(err, ErrInvalidOutput) {
				break
			}
		}
	}
	return Result{}, allFailed(last)
}

func allFailed(last error) error {
	if last == nil {
		last = ErrTimeout
	}
	return fmt.Errorf("agent: all providers failed: %w", last)
}

func (c *Chain) label(p Completer) string {
	if m := c.Faults.Mode(); m != NoFault {
		return fmt.Sprintf("%s+fault:%s", p.Name(), m)
	}
	return p.Name()
}

// attempt runs one provider call, validates and records it. parent is the
// caller's context, used to keep recording alive after cancellation.
func (c *Chain) attempt(octx, parent context.Context, p Completer, req Request, validate func(json.RawMessage) error) (json.RawMessage, error) {
	mode := c.Faults.Mode()
	timeout := orDefault(c.AttemptTimeout, defaultAttemptTimeout)
	if mode == FaultTimeout && faultTimeoutAttempt < timeout {
		timeout = faultTimeoutAttempt
	}
	actx, cancel := context.WithTimeout(octx, timeout)
	defer cancel()

	start := time.Now()
	var out json.RawMessage
	var err error
	switch mode {
	case FaultError:
		err = ErrUnavailable
	case FaultTimeout:
		<-actx.Done()
		err = ErrTimeout
	case FaultGarbage:
		out = json.RawMessage(`{"oops":`)
	default:
		out, err = p.Complete(actx, req)
	}
	latency := time.Since(start)

	if err != nil && errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, ErrTimeout) {
		err = fmt.Errorf("%w: %v", ErrTimeout, err)
	}
	if err == nil {
		if !json.Valid(out) {
			err = fmt.Errorf("%w: output is not valid JSON", ErrInvalidOutput)
		} else if validate != nil {
			if verr := validate(out); verr != nil {
				err = fmt.Errorf("%w: %v", ErrInvalidOutput, verr)
			}
		}
	}
	c.record(parent, req.Feature, c.label(p), latency, err)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Chain) record(ctx context.Context, feature, provider string, latency time.Duration, err error) {
	if c.Recorder == nil {
		return
	}
	now := c.Now
	if now == nil {
		now = time.Now
	}
	r := Run{Feature: feature, Provider: provider, Latency: latency, At: now()}
	r.Outcome, r.ErrorClass = classify(err)
	if err != nil {
		r.Detail = truncate(err.Error(), maxDetailRunes)
	}
	// Keep recording even if the caller was cancelled.
	if rerr := c.Recorder.RecordRun(context.WithoutCancel(ctx), r); rerr != nil {
		logger := c.Logger
		if logger == nil {
			logger = slog.Default()
		}
		logger.Warn("agent: recording run failed", "feature", feature, "provider", provider, "error", rerr)
	}
}

func classify(err error) (Outcome, string) {
	switch {
	case err == nil:
		return OK, ""
	case errors.Is(err, ErrInvalidOutput):
		return Invalid, "invalid_output"
	case errors.Is(err, ErrTimeout):
		return TimedOut, "timeout"
	case errors.Is(err, ErrUnavailable):
		return Failed, "unavailable"
	default:
		return Failed, "error"
	}
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func orDefault(d, def time.Duration) time.Duration {
	if d <= 0 {
		return def
	}
	return d
}
