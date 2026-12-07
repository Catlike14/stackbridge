package app

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Catlike14/stackbridge/internal/agent"
	"github.com/Catlike14/stackbridge/internal/profile"
	"github.com/Catlike14/stackbridge/internal/store"
)

// gateAI blocks the transfer feature until release is closed or the call's
// context ends, then answers like fakeAI.
type gateAI struct {
	*fakeAI
	started chan struct{}
	release chan struct{}
	entered atomic.Int32
}

func newGate(inner *fakeAI) *gateAI {
	return &gateAI{fakeAI: inner, started: make(chan struct{}, 8), release: make(chan struct{})}
}

func (g *gateAI) Complete(ctx context.Context, req agent.Request) (agent.Completion, error) {
	if req.Feature == "transfer" {
		g.entered.Add(1)
		g.started <- struct{}{}
		select {
		case <-g.release:
		case <-ctx.Done():
			return agent.Completion{}, ctx.Err()
		}
	}
	return g.fakeAI.Complete(ctx, req)
}

// jobFixture is a service with one profile at path version 1 and a gated AI.
func jobFixture(t *testing.T) (*Service, *gateAI, int64) {
	t.Helper()
	ctx := context.Background()
	s, ai := newService(t)
	gate := newGate(ai)
	s.Advisor.Chain.Providers = []agent.Completer{gate}
	id := mustCreate(t, s, phpDev())
	if _, err := s.SetGoal(ctx, id, profile.Goal{Kind: profile.GoalStack, Text: "Go backend"}, "go-backend"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Regenerate(ctx, id, 0, false); err != nil {
		t.Fatal(err)
	}
	return s, gate, id
}

func waitStarted(t *testing.T, g *gateAI) {
	t.Helper()
	select {
	case <-g.started:
	case <-time.After(5 * time.Second):
		t.Fatal("AI call never started")
	}
}

// waitJob polls until the job leaves the running state.
func waitJob(t *testing.T, s *Service, id int64, jobID string) Job {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		j, ok := s.Job(id, jobID)
		if !ok {
			t.Fatal("job vanished")
		}
		if j.State != JobRunning {
			return j
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("job still running after 5 s")
	return Job{}
}

func TestStartRegenerateReturnsRunningJob(t *testing.T) {
	s, gate, id := jobFixture(t)
	ctx := context.Background()
	a, err := s.StartRegenerate(ctx, id, 1)
	if err != nil {
		t.Fatal(err)
	}
	waitStarted(t, gate)
	b, err := s.StartRegenerate(ctx, id, 1)
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != b.ID || len(a.ID) != 16 || a.State != JobRunning {
		t.Fatalf("jobs = %+v / %+v, want the same running job with a 16 char id", a, b)
	}
	close(gate.release)
	j := waitJob(t, s, id, a.ID)
	if j.State != JobDone || !j.Result.AI || j.Result.Path.Version != 2 {
		t.Fatalf("job = %+v, want done with AI version 2", j)
	}
	if n := gate.entered.Load(); n != 1 {
		t.Errorf("AI entered %d times, want 1", n)
	}
	c, err := s.StartRegenerate(ctx, id, 2)
	if err != nil {
		t.Fatal(err)
	}
	if c.ID == a.ID {
		t.Error("a finished job was reused")
	}
	waitStarted(t, gate)
	if err := s.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestJobCompletesAfterRequestContextCancelled(t *testing.T) {
	s, gate, id := jobFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	j, err := s.StartRegenerate(ctx, id, 1)
	if err != nil {
		t.Fatal(err)
	}
	waitStarted(t, gate)
	cancel()
	close(gate.release)
	got := waitJob(t, s, id, j.ID)
	if got.State != JobDone || got.Err != nil || got.Result.Path.Version != 2 {
		t.Fatalf("job = %+v, want done at version 2", got)
	}
}

func TestJobStaleBaseFails(t *testing.T) {
	s, gate, id := jobFixture(t)
	close(gate.release)
	j, err := s.StartRegenerate(context.Background(), id, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := waitJob(t, s, id, j.ID)
	if got.State != JobFailed || !errors.Is(got.Err, store.ErrStale) {
		t.Fatalf("job = %+v, want failed with ErrStale", got)
	}
}

func TestShutdownCancelsJobs(t *testing.T) {
	s, gate, id := jobFixture(t)
	j, err := s.StartRegenerate(context.Background(), id, 1)
	if err != nil {
		t.Fatal(err)
	}
	waitStarted(t, gate)
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Shutdown(sctx); err != nil {
		t.Fatalf("Shutdown = %v, want nil (the job must stop on cancel)", err)
	}
	got, ok := s.Job(id, j.ID)
	if !ok || got.State == JobRunning {
		t.Fatalf("job after shutdown = %+v, %v", got, ok)
	}
	if _, err := s.StartRegenerate(context.Background(), id, 1); !errors.Is(err, ErrShuttingDown) {
		t.Errorf("start after shutdown = %v, want ErrShuttingDown", err)
	}
}

func TestShutdownWaitsUntilContextEnds(t *testing.T) {
	s, gate, id := jobFixture(t)
	// A provider that ignores cancellation keeps the job alive.
	stuck := make(chan struct{})
	s.Advisor.Chain.Providers = []agent.Completer{ignoreCancelAI{gate: gate, stuck: stuck}}
	if _, err := s.StartRegenerate(context.Background(), id, 1); err != nil {
		t.Fatal(err)
	}
	waitStarted(t, gate)
	sctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := s.Shutdown(sctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Shutdown = %v, want deadline exceeded", err)
	}
	close(stuck)
	if err := s.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

type ignoreCancelAI struct {
	gate  *gateAI
	stuck chan struct{}
}

func (a ignoreCancelAI) Name() string { return "stuck" }

func (a ignoreCancelAI) Complete(ctx context.Context, req agent.Request) (agent.Completion, error) {
	if req.Feature == "transfer" {
		a.gate.started <- struct{}{}
		<-a.stuck
		return agent.Completion{}, agent.ErrUnavailable
	}
	return a.gate.fakeAI.Complete(ctx, req)
}

func TestJobOtherProfileNotFound(t *testing.T) {
	s, gate, id := jobFixture(t)
	close(gate.release)
	j, err := s.StartRegenerate(context.Background(), id, 1)
	if err != nil {
		t.Fatal(err)
	}
	waitJob(t, s, id, j.ID)
	if _, ok := s.Job(id+1, j.ID); ok {
		t.Error("another profile can read the job")
	}
	if _, ok := s.Job(id, "nope"); ok {
		t.Error("unknown job found")
	}
}

func TestFinishedJobsArePurged(t *testing.T) {
	s, gate, id := jobFixture(t)
	close(gate.release)
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	j, err := s.StartRegenerate(context.Background(), id, 1)
	if err != nil {
		t.Fatal(err)
	}
	waitJob(t, s, id, j.ID)
	now = now.Add(9 * time.Minute)
	if _, ok := s.Job(id, j.ID); !ok {
		t.Fatal("job purged after 9 minutes")
	}
	now = now.Add(2 * time.Minute)
	if _, ok := s.Job(id, j.ID); ok {
		t.Error("job kept after 11 minutes")
	}
}

func TestStartRegenerateGlobalBound(t *testing.T) {
	s, gate, id := jobFixture(t)
	ctx := context.Background()
	// Fill the registry with running jobs of other profiles.
	s.jobs.mu.Lock()
	s.jobs.jobs = map[string]*Job{}
	s.jobs.running = map[int64]string{}
	s.jobs.cancels = map[string]context.CancelFunc{}
	for i := range maxRunningJobs {
		jid := fmt.Sprintf("fake%d", i)
		s.jobs.jobs[jid] = &Job{ID: jid, ProfileID: int64(1000 + i), State: JobRunning}
		s.jobs.running[int64(1000+i)] = jid
	}
	s.jobs.mu.Unlock()
	if _, err := s.StartRegenerate(ctx, id, 1); !errors.Is(err, ErrBusy) {
		t.Fatalf("start with %d running jobs: %v, want ErrBusy", maxRunningJobs, err)
	}
	// A profile that already has a running job gets it back, even when full.
	if j, err := s.StartRegenerate(ctx, 1000, 1); err != nil || j.ID != "fake0" {
		t.Errorf("restart of a running profile = %+v, %v", j, err)
	}
	s.jobs.mu.Lock()
	delete(s.jobs.running, 1003)
	s.jobs.mu.Unlock()
	j, err := s.StartRegenerate(ctx, id, 1)
	if err != nil {
		t.Fatalf("start with a free slot: %v", err)
	}
	waitStarted(t, gate)
	close(gate.release)
	waitJob(t, s, id, j.ID)
}
