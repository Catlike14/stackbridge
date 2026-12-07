package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
)

const (
	defaultAttemptTimeout = 25 * time.Second
	defaultDeadline       = 45 * time.Second
	faultTimeoutAttempt   = 3 * time.Second
	maxDetailRunes        = 200
	recordTimeout         = 2 * time.Second
)

// Chain tries providers in order until one returns valid output.
type Chain struct {
	Providers []Completer
	// AttemptTimeout bounds one provider call (default 25 s).
	AttemptTimeout time.Duration
	// Deadline bounds the whole Do call (default 45 s).
	Deadline time.Duration
	// Recorder receives one Run per attempt; nil disables recording.
	Recorder Recorder
	// Faults injects failures in place of provider calls; nil means none.
	Faults *FaultSwitch
	// Logger reports recording failures; nil means slog.Default().
	Logger *slog.Logger
	// Now supplies Run.At; nil means time.Now.
	Now func() time.Time
	// MaxConcurrent bounds the Do calls in flight; calls beyond it wait
	// (0 means 2). It is read on first use.
	MaxConcurrent int

	once sync.Once
	sem  chan struct{}
}

// Result is a successful chain outcome.
type Result struct {
	Provider string
	Output   json.RawMessage
	Usage    Usage
}

// Do sends req to each provider in turn. Output must be valid JSON and pass
// validate (which may be nil). An error that is not a timeout, invalid
// output or permanent (ErrPermanent) is retried once per provider while the overall deadline allows;
// timeouts, invalid output and permanent errors move on to the next provider. Every attempt is
// recorded. If the parent context is cancelled, Do stops at once and returns
// an error wrapping ctx.Err().
func (c *Chain) Do(ctx context.Context, req Request, validate func(json.RawMessage) error) (Result, error) {
	if len(c.Providers) == 0 {
		return Result{}, ErrNoProvider
	}
	deadline := orDefault(c.Deadline, defaultDeadline)
	octx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	// The wait for a slot counts against the overall deadline.
	if err := c.acquire(octx); err != nil {
		if ctx.Err() != nil {
			return Result{}, parentErr(ctx)
		}
		return Result{}, err
	}
	defer c.release()

	var last error
	for _, p := range c.Providers {
		for range 2 {
			if ctx.Err() != nil {
				return Result{}, parentErr(ctx)
			}
			if octx.Err() != nil {
				return Result{}, allFailed(last)
			}
			comp, label, err := c.attempt(octx, ctx, p, req, validate)
			if err == nil {
				return Result{Provider: label, Output: comp.Output, Usage: comp.Usage}, nil
			}
			last = err
			if ctx.Err() != nil {
				return Result{}, parentErr(ctx)
			}
			// Invalid output, timeouts and permanent errors move on to the next
			// provider so a hung or misconfigured provider leaves budget for
			// the fallback.
			if errors.Is(err, ErrInvalidOutput) || errors.Is(err, ErrTimeout) || errors.Is(err, ErrPermanent) {
				break
			}
		}
	}
	return Result{}, allFailed(last)
}

const defaultMaxConcurrent = 2

// acquire takes a concurrency slot, waiting until one is free or ctx is done.
func (c *Chain) acquire(ctx context.Context) error {
	c.once.Do(func() {
		n := c.MaxConcurrent
		if n <= 0 {
			n = defaultMaxConcurrent
		}
		c.sem = make(chan struct{}, n)
	})
	select {
	case c.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return parentErr(ctx)
	}
}

func (c *Chain) release() { <-c.sem }

// parentErr describes a finished caller context.
func parentErr(ctx context.Context) error {
	err := ctx.Err()
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("agent: %w: %w", ErrTimeout, err)
	}
	return fmt.Errorf("agent: %w", err)
}

func allFailed(last error) error {
	if last == nil {
		last = ErrTimeout
	}
	return fmt.Errorf("agent: all providers failed: %w", last)
}

func label(p Completer, mode FaultMode) string {
	if mode != NoFault {
		return fmt.Sprintf("%s+fault:%s", p.Name(), mode)
	}
	return p.Name()
}

// attempt runs one provider call, validates and records it. parent is the
// caller's context, used to keep recording alive after cancellation.
func (c *Chain) attempt(octx, parent context.Context, p Completer, req Request, validate func(json.RawMessage) error) (Completion, string, error) {
	mode := c.Faults.Mode()
	timeout := orDefault(c.AttemptTimeout, defaultAttemptTimeout)
	if mode == FaultTimeout && faultTimeoutAttempt < timeout {
		timeout = faultTimeoutAttempt
	}
	actx, cancel := context.WithTimeout(octx, timeout)
	defer cancel()

	start := time.Now()
	var comp Completion
	var err error
	switch mode {
	case FaultError:
		err = ErrUnavailable
	case FaultTimeout:
		<-actx.Done()
		err = ErrTimeout
	case FaultGarbage:
		comp.Output = json.RawMessage(`{"oops":`)
	default:
		comp, err = p.Complete(actx, req)
	}
	latency := time.Since(start)

	// A CLI killed at the deadline reports e.g. "signal: killed", which does
	// not wrap the context error, so also look at the attempt context.
	if err != nil && !errors.Is(err, ErrTimeout) && parent.Err() == nil &&
		(errors.Is(err, context.DeadlineExceeded) || errors.Is(actx.Err(), context.DeadlineExceeded)) {
		err = fmt.Errorf("%w: %v", ErrTimeout, err)
	}
	if err == nil {
		if !json.Valid(comp.Output) {
			err = fmt.Errorf("%w: output is not valid JSON", ErrInvalidOutput)
		} else if validate != nil {
			if verr := validate(comp.Output); verr != nil {
				err = fmt.Errorf("%w: %v", ErrInvalidOutput, verr)
			}
		}
	}
	lbl := label(p, mode)
	c.record(parent, req.Feature, lbl, latency, comp.Usage, err)
	if err != nil {
		return Completion{}, lbl, err
	}
	return comp, lbl, nil
}

func (c *Chain) record(ctx context.Context, feature, provider string, latency time.Duration, usage Usage, err error) {
	if c.Recorder == nil {
		return
	}
	now := c.Now
	if now == nil {
		now = time.Now
	}
	r := Run{Feature: feature, Provider: provider, Latency: latency, Usage: usage, At: now()}
	r.Outcome, r.ErrorClass = classify(err)
	if err != nil && errors.Is(ctx.Err(), context.Canceled) {
		r.Outcome, r.ErrorClass = Failed, "canceled"
	}
	if err != nil {
		r.Detail = truncate(strings.Join(strings.Fields(err.Error()), " "), maxDetailRunes)
	}
	// Keep recording even if the caller was cancelled, but bound the write.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	if rerr := c.Recorder.RecordRun(rctx, r); rerr != nil {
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
