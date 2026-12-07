package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

type stubCompleter struct {
	name  string
	fn    func(ctx context.Context, req Request) (json.RawMessage, error)
	usage Usage
	mu    sync.Mutex
	calls int
}

func (s *stubCompleter) Name() string { return s.name }

func (s *stubCompleter) Complete(ctx context.Context, req Request) (Completion, error) {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	out, err := s.fn(ctx, req)
	if err != nil {
		return Completion{}, err
	}
	return Completion{Output: out, Usage: s.usage}, nil
}

func (s *stubCompleter) Calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func okStub(name, out string) *stubCompleter {
	return &stubCompleter{name: name, fn: func(context.Context, Request) (json.RawMessage, error) {
		return json.RawMessage(out), nil
	}}
}

type memRecorder struct {
	mu   sync.Mutex
	runs []Run
	err  error
}

func (m *memRecorder) RecordRun(_ context.Context, r Run) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.runs = append(m.runs, r)
	return m.err
}

func (m *memRecorder) Runs() []Run {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Run(nil), m.runs...)
}

func newChain(rec Recorder, ps ...Completer) *Chain {
	return &Chain{
		Providers:      ps,
		AttemptTimeout: time.Second,
		Deadline:       5 * time.Second,
		Recorder:       rec,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func needsOK(raw json.RawMessage) error {
	var v struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(raw, &v); err != nil || !v.OK {
		return errors.New("missing ok")
	}
	return nil
}

func TestChainFirstOK(t *testing.T) {
	rec := &memRecorder{}
	a := okStub("a", `{"ok":true}`)
	b := okStub("b", `{"ok":true}`)
	res, err := newChain(rec, a, b).Do(context.Background(), Request{Feature: "goal"}, needsOK)
	if err != nil {
		t.Fatal(err)
	}
	if res.Provider != "a" || b.Calls() != 0 {
		t.Fatalf("provider=%q b.calls=%d", res.Provider, b.Calls())
	}
	runs := rec.Runs()
	if len(runs) != 1 || runs[0].Outcome != OK || runs[0].Feature != "goal" || runs[0].Provider != "a" || runs[0].At.IsZero() {
		t.Fatalf("runs = %+v", runs)
	}
}

func TestChainFallsBackOnInvalid(t *testing.T) {
	rec := &memRecorder{}
	a := okStub("a", `{"x":1}`)
	b := okStub("b", `{"ok":true}`)
	res, err := newChain(rec, a, b).Do(context.Background(), Request{Feature: "f"}, needsOK)
	if err != nil {
		t.Fatal(err)
	}
	if res.Provider != "b" || a.Calls() != 1 {
		t.Fatalf("provider=%q a.calls=%d (invalid must not retry)", res.Provider, a.Calls())
	}
	runs := rec.Runs()
	if len(runs) != 2 || runs[0].Outcome != Invalid || runs[0].ErrorClass != "invalid_output" || runs[1].Outcome != OK {
		t.Fatalf("runs = %+v", runs)
	}
}

func TestChainInvalidJSONSyntax(t *testing.T) {
	rec := &memRecorder{}
	a := okStub("a", `{"oops":`)
	_, err := newChain(rec, a).Do(context.Background(), Request{}, nil)
	if !errors.Is(err, ErrInvalidOutput) {
		t.Fatalf("err = %v", err)
	}
	if !strings.HasPrefix(err.Error(), "agent: all providers failed: ") {
		t.Fatalf("message = %q", err)
	}
}

func TestChainRetryThenOK(t *testing.T) {
	rec := &memRecorder{}
	n := 0
	a := &stubCompleter{name: "a", fn: func(context.Context, Request) (json.RawMessage, error) {
		n++
		if n == 1 {
			return nil, errors.New("boom")
		}
		return json.RawMessage(`{"ok":true}`), nil
	}}
	b := okStub("b", `{"ok":true}`)
	res, err := newChain(rec, a, b).Do(context.Background(), Request{}, needsOK)
	if err != nil {
		t.Fatal(err)
	}
	runs := rec.Runs()
	if res.Provider != "a" || len(runs) != 2 || runs[0].Outcome != Failed || runs[0].ErrorClass != "error" || runs[1].Outcome != OK {
		t.Fatalf("res=%+v runs=%+v", res, runs)
	}
}

func TestChainRetriesOnlyOncePerProvider(t *testing.T) {
	a := &stubCompleter{name: "a", fn: func(context.Context, Request) (json.RawMessage, error) {
		return nil, ErrUnavailable
	}}
	rec := &memRecorder{}
	_, err := newChain(rec, a).Do(context.Background(), Request{}, nil)
	if !errors.Is(err, ErrUnavailable) || a.Calls() != 2 {
		t.Fatalf("err=%v calls=%d", err, a.Calls())
	}
	if rs := rec.Runs(); rs[0].ErrorClass != "unavailable" {
		t.Fatalf("runs = %+v", rs)
	}
}

func blocking(name string) *stubCompleter {
	return &stubCompleter{name: name, fn: func(ctx context.Context, _ Request) (json.RawMessage, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
}

func TestChainTimeout(t *testing.T) {
	rec := &memRecorder{}
	c := newChain(rec, blocking("a"))
	c.AttemptTimeout = 50 * time.Millisecond
	_, err := c.Do(context.Background(), Request{}, nil)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
	runs := rec.Runs()
	if len(runs) != 1 || runs[0].Outcome != TimedOut || runs[0].ErrorClass != "timeout" || runs[0].Latency <= 0 {
		t.Fatalf("runs = %+v", runs)
	}
}

func TestChainOverallDeadlineStopsRetries(t *testing.T) {
	a := blocking("a")
	c := newChain(nil, a, okStub("b", `{}`))
	c.AttemptTimeout = time.Second
	c.Deadline = 50 * time.Millisecond
	_, err := c.Do(context.Background(), Request{}, nil)
	if !errors.Is(err, ErrTimeout) || a.Calls() != 1 {
		t.Fatalf("err=%v calls=%d", err, a.Calls())
	}
}

func TestChainNoProvider(t *testing.T) {
	_, err := newChain(nil).Do(context.Background(), Request{}, nil)
	if !errors.Is(err, ErrNoProvider) {
		t.Fatalf("err = %v", err)
	}
}

func TestChainFaults(t *testing.T) {
	tests := []struct {
		name         string
		mode         FaultMode
		validate     func(json.RawMessage) error
		wantErr      error
		wantOutcome  Outcome
		wantProvider string
		wantRuns     int
	}{
		{"garbage", FaultGarbage, needsOK, ErrInvalidOutput, Invalid, "a+fault:garbage", 1},
		{"error", FaultError, nil, ErrUnavailable, Failed, "a+fault:error", 2},
		{"timeout", FaultTimeout, nil, ErrTimeout, TimedOut, "a+fault:timeout", 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := &memRecorder{}
			a := okStub("a", `{"ok":true}`)
			c := newChain(rec, a)
			c.AttemptTimeout = 40 * time.Millisecond
			c.Faults = &FaultSwitch{}
			c.Faults.Set(tc.mode)
			_, err := c.Do(context.Background(), Request{}, tc.validate)
			if !errors.Is(err, tc.wantErr) || a.Calls() != 0 {
				t.Fatalf("err=%v calls=%d, want %v and no provider call", err, a.Calls(), tc.wantErr)
			}
			runs := rec.Runs()
			if len(runs) != tc.wantRuns || runs[0].Outcome != tc.wantOutcome || runs[0].Provider != tc.wantProvider {
				t.Fatalf("runs = %+v", runs)
			}
		})
	}
}

func TestClassify(t *testing.T) {
	tests := []struct {
		name      string
		err       error
		wantOut   Outcome
		wantClass string
	}{
		{"nil", nil, OK, ""},
		{"invalid", fmt.Errorf("x: %w", ErrInvalidOutput), Invalid, "invalid_output"},
		{"timeout", fmt.Errorf("x: %w", ErrTimeout), TimedOut, "timeout"},
		{"unavailable", fmt.Errorf("x: %w", ErrUnavailable), Failed, "unavailable"},
		{"other", errors.New("boom"), Failed, "error"},
		{"invalid wins over timeout", errors.Join(ErrInvalidOutput, ErrTimeout), Invalid, "invalid_output"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, class := classify(tc.err)
			if out != tc.wantOut || class != tc.wantClass {
				t.Errorf("classify = %v, %q; want %v, %q", out, class, tc.wantOut, tc.wantClass)
			}
		})
	}
}

func TestTruncate(t *testing.T) {
	tests := []struct {
		name string
		in   string
		n    int
		want string
	}{
		{"shorter", "abc", 5, "abc"},
		{"exact", "abc", 3, "abc"},
		{"cut", "abcdef", 3, "abc"},
		{"runes not bytes", "ééé", 2, "éé"},
		{"empty", "", 3, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := truncate(tc.in, tc.n); got != tc.want {
				t.Errorf("truncate(%q, %d) = %q, want %q", tc.in, tc.n, got, tc.want)
			}
		})
	}
}

func TestChainHonoursParentCancel(t *testing.T) {
	rec := &memRecorder{}
	a := blocking("a")
	b := okStub("b", `{"ok":true}`)
	c := newChain(rec, a, b)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, err := c.Do(ctx, Request{}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if b.Calls() != 0 || a.Calls() != 1 || time.Since(start) > time.Second {
		t.Fatalf("a=%d b=%d elapsed=%v", a.Calls(), b.Calls(), time.Since(start))
	}
}

func TestChainRecorderErrorDoesNotFailCall(t *testing.T) {
	rec := &memRecorder{err: errors.New("db down")}
	res, err := newChain(rec, okStub("a", `{"ok":true}`)).Do(context.Background(), Request{}, needsOK)
	if err != nil || res.Provider != "a" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestDetailTruncatedRuneSafe(t *testing.T) {
	rec := &memRecorder{}
	a := &stubCompleter{name: "a", fn: func(context.Context, Request) (json.RawMessage, error) {
		return nil, errors.New(strings.Repeat("é", 500))
	}}
	_, _ = newChain(rec, a).Do(context.Background(), Request{}, nil)
	d := rec.Runs()[0].Detail
	if n := len([]rune(d)); n != 200 {
		t.Fatalf("detail runes = %d", n)
	}
}

func TestFaultSwitchNilSafeAndConcurrent(t *testing.T) {
	var nilSwitch *FaultSwitch
	if nilSwitch.Mode() != NoFault {
		t.Fatal("nil Mode must be NoFault")
	}
	nilSwitch.Set(FaultError) // must not panic
	f := &FaultSwitch{}
	if f.Mode() != NoFault {
		t.Fatal("zero value must be NoFault")
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				f.Set(FaultGarbage)
				_ = f.Mode()
				f.Set(NoFault)
			}
		}()
	}
	wg.Wait()
	f.Set(FaultTimeout)
	if f.Mode() != FaultTimeout {
		t.Fatal("Set/Mode mismatch")
	}
}

func TestChainKilledCLITimeoutIsTimeout(t *testing.T) {
	rec := &memRecorder{}
	a := &stubCompleter{name: "a", fn: func(ctx context.Context, _ Request) (json.RawMessage, error) {
		<-ctx.Done()
		return nil, errors.New("signal: killed")
	}}
	c := newChain(rec, a)
	c.AttemptTimeout = 30 * time.Millisecond
	_, err := c.Do(context.Background(), Request{}, nil)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
	if rs := rec.Runs(); len(rs) != 1 || rs[0].Outcome != TimedOut {
		t.Fatalf("runs = %+v", rs)
	}
}

func TestChainTimeoutFallsToNextProvider(t *testing.T) {
	rec := &memRecorder{}
	a := blocking("a")
	b := okStub("b", `{"ok":true}`)
	c := newChain(rec, a, b)
	c.AttemptTimeout = 30 * time.Millisecond
	res, err := c.Do(context.Background(), Request{}, needsOK)
	if err != nil || res.Provider != "b" || a.Calls() != 1 {
		t.Fatalf("res=%+v err=%v a.calls=%d", res, err, a.Calls())
	}
}

func TestChainParentCancelClass(t *testing.T) {
	rec := &memRecorder{}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	_, _ = newChain(rec, blocking("a")).Do(ctx, Request{}, nil)
	if rs := rec.Runs(); len(rs) != 1 || rs[0].ErrorClass != "canceled" {
		t.Fatalf("runs = %+v", rs)
	}
}

func TestChainParentDeadlineWrapsTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := newChain(nil, blocking("a")).Do(ctx, Request{}, nil)
	if !errors.Is(err, ErrTimeout) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}

func TestChainPermanentErrorSkipsRetry(t *testing.T) {
	a := &stubCompleter{name: "a", fn: func(context.Context, Request) (json.RawMessage, error) {
		return nil, fmt.Errorf("a: not logged in: %w: %w", ErrUnavailable, ErrPermanent)
	}}
	b := okStub("b", `{}`)
	c := &Chain{Providers: []Completer{a, b}}
	res, err := c.Do(context.Background(), Request{Feature: "t"}, nil)
	if err != nil || res.Provider != "b" || a.Calls() != 1 {
		t.Fatalf("res=%+v err=%v a.calls=%d (permanent must not retry but must fall through)", res, err, a.Calls())
	}
}

func TestChainMaxConcurrent(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 2)
	blocker := &stubCompleter{name: "p", fn: func(ctx context.Context, _ Request) (json.RawMessage, error) {
		started <- struct{}{}
		select {
		case <-release:
			return json.RawMessage(`{}`), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}}
	rec := &memRecorder{}
	c := &Chain{Providers: []Completer{blocker}, MaxConcurrent: 1, Recorder: rec}

	first := make(chan error, 1)
	go func() { _, err := c.Do(context.Background(), Request{Feature: "f"}, nil); first <- err }()
	<-started

	ctx, cancel := context.WithCancel(context.Background())
	second := make(chan error, 1)
	go func() { _, err := c.Do(ctx, Request{Feature: "f"}, nil); second <- err }()
	time.Sleep(50 * time.Millisecond)
	if n := blocker.Calls(); n != 1 {
		t.Fatalf("second call started while the slot was taken: calls = %d", n)
	}
	cancel()
	if err := <-second; !errors.Is(err, context.Canceled) {
		t.Fatalf("second err = %v, want context.Canceled", err)
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatalf("first err = %v", err)
	}
	if n := len(rec.Runs()); n != 1 {
		t.Errorf("recorded %d runs, want 1", n)
	}
	// The slot is free again.
	if _, err := c.Do(context.Background(), Request{Feature: "f"}, nil); err != nil {
		t.Fatalf("third call: %v", err)
	}
}

func TestChainRecordsUsage(t *testing.T) {
	s := okStub("p", `{"a":1}`)
	s.usage = Usage{InputTokens: 10, OutputTokens: 20}
	rec := &memRecorder{}
	c := &Chain{Providers: []Completer{s}, Recorder: rec}
	res, err := c.Do(context.Background(), Request{Feature: "f"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := Usage{InputTokens: 10, OutputTokens: 20}
	if res.Usage != want {
		t.Errorf("Result.Usage = %+v", res.Usage)
	}
	if runs := rec.Runs(); len(runs) != 1 || runs[0].Usage != want {
		t.Errorf("runs = %+v", runs)
	}
}

func TestChainQueuedCallHonoursDeadline(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	hung := &stubCompleter{name: "p", fn: func(_ context.Context, _ Request) (json.RawMessage, error) {
		started <- struct{}{}
		<-release // ignores ctx on purpose
		return json.RawMessage(`{}`), nil
	}}
	c := &Chain{Providers: []Completer{hung}, MaxConcurrent: 1, Deadline: 150 * time.Millisecond}
	go func() { _, _ = c.Do(context.Background(), Request{Feature: "f"}, nil) }()
	defer close(release)
	<-started

	done := make(chan error, 1)
	go func() { _, err := c.Do(context.Background(), Request{Feature: "f"}, nil); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, ErrTimeout) {
			t.Errorf("err = %v, want ErrTimeout", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("queued call waited past the chain deadline")
	}
}

func TestChainRecordsCappedSingleLineDetail(t *testing.T) {
	long := &stubCompleter{name: "p", fn: func(context.Context, Request) (json.RawMessage, error) {
		return nil, fmt.Errorf("boom\n%s: %w", strings.Repeat("x", 1000), ErrPermanent)
	}}
	rec := &memRecorder{}
	c := &Chain{Providers: []Completer{long}, Recorder: rec}
	_, _ = c.Do(context.Background(), Request{Feature: "f"}, nil)
	runs := rec.Runs()
	if len(runs) != 1 || len([]rune(runs[0].Detail)) > 200 || strings.ContainsAny(runs[0].Detail, "\n\r") {
		t.Errorf("detail = %q", runs[0].Detail)
	}
}
