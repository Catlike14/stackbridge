package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"
)

// JobState is where a background job is in its life.
type JobState string

// Job states.
const (
	// JobRunning means the job is still working.
	JobRunning JobState = "running"
	// JobDone means the job finished and Result is valid.
	JobDone JobState = "done"
	// JobFailed means the job ended with Err.
	JobFailed JobState = "failed"
)

const (
	// jobRetention is how long a finished job stays readable.
	jobRetention = 10 * time.Minute
	// jobMargin is added to the job timeout on top of the AI budgets.
	jobMargin = 30 * time.Second
	// defaultAIDeadline is used when Service.AIDeadline is unset.
	defaultAIDeadline = 60 * time.Second
	// maxRunningJobs bounds the jobs running at once across all profiles.
	maxRunningJobs = 4
)

// ErrBusy is returned when too many AI jobs are already running.
var ErrBusy = errors.New("app: another AI job is running, try again shortly")

// ErrShuttingDown is returned when a job is started after Shutdown.
var ErrShuttingDown = errors.New("app: service is shutting down")

// Job is a snapshot of a background Regenerate with AI.
type Job struct {
	ID        string
	ProfileID int64
	State     JobState
	// Result is what Regenerate returned; it can be set together with Err
	// (for example a fallback reason).
	Result   Regenerated
	Err      error
	Started  time.Time
	Finished time.Time
}

// Elapsed is how long the job has been running at now (a Service.Clock value).
func (j Job) Elapsed(now time.Time) time.Duration {
	if !j.Finished.IsZero() {
		now = j.Finished
	}
	return max(0, now.Sub(j.Started))
}

// jobRegistry holds the jobs of one Service. The zero value is ready to use.
type jobRegistry struct {
	mu      sync.Mutex
	jobs    map[string]*Job
	running map[int64]string
	cancels map[string]context.CancelFunc
	closed  bool
	wg      sync.WaitGroup
}

// Clock returns the wall time used for job bookkeeping. Unlike now it ignores
// the demo clock offset, so a job never ages when the demo clock moves.
func (s *Service) Clock() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// StartRegenerate starts Regenerate with AI for the profile in the background
// and returns at once. When a job for the profile is already running, that job
// is returned instead. The job outlives ctx: it is only bounded by the topics
// budget plus the AI deadline plus a margin, and cancelled by Shutdown.
func (s *Service) StartRegenerate(ctx context.Context, id int64, base int) (Job, error) {
	r := &s.jobs
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return Job{}, ErrShuttingDown
	}
	r.purge(s.Clock())
	if jid, ok := r.running[id]; ok {
		return *r.jobs[jid], nil
	}
	if len(r.running) >= maxRunningJobs {
		return Job{}, ErrBusy
	}
	jid, err := newJobID()
	if err != nil {
		return Job{}, err
	}
	j := &Job{ID: jid, ProfileID: id, State: JobRunning, Started: s.Clock()}
	jctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.jobTimeout())
	if r.jobs == nil {
		r.jobs = map[string]*Job{}
		r.running = map[int64]string{}
		r.cancels = map[string]context.CancelFunc{}
	}
	r.jobs[jid], r.running[id], r.cancels[jid] = j, jid, cancel
	r.wg.Add(1)
	go s.runJob(jctx, j, base)
	return *j, nil
}

// jobTimeout bounds one job: topics budget + AI deadline + margin.
func (s *Service) jobTimeout() time.Duration {
	topics := s.topicsTimeout
	if s.TopicsBudget > 0 {
		topics = s.TopicsBudget
	}
	if topics <= 0 {
		topics = defaultTopicsTimeout
	}
	deadline := s.AIDeadline
	if deadline <= 0 {
		deadline = defaultAIDeadline
	}
	return topics + deadline + jobMargin
}

func (s *Service) runJob(ctx context.Context, j *Job, base int) {
	r := &s.jobs
	defer r.wg.Done()
	res, err := s.Regenerate(ctx, j.ProfileID, base, true)
	r.mu.Lock()
	defer r.mu.Unlock()
	j.Result, j.Err, j.Finished = res, err, s.Clock()
	j.State = JobDone
	if err != nil {
		j.State = JobFailed
	}
	if r.running[j.ProfileID] == j.ID {
		delete(r.running, j.ProfileID)
	}
	if cancel := r.cancels[j.ID]; cancel != nil {
		cancel()
		delete(r.cancels, j.ID)
	}
}

// purge drops finished jobs older than the retention. The caller holds mu.
func (r *jobRegistry) purge(now time.Time) {
	for k, j := range r.jobs {
		if j.State != JobRunning && now.Sub(j.Finished) > jobRetention {
			delete(r.jobs, k)
		}
	}
}

// RunningJob returns the running job of the profile, if there is one. The job
// leaves the running state under the same lock that marks it finished.
func (s *Service) RunningJob(id int64) (Job, bool) {
	r := &s.jobs
	r.mu.Lock()
	defer r.mu.Unlock()
	jid, ok := r.running[id]
	if !ok {
		return Job{}, false
	}
	return *r.jobs[jid], true
}

// Job returns a snapshot of the job. It reports false for an unknown job and
// for a job of another profile. Finished jobs older than ten minutes are
// purged first.
func (s *Service) Job(id int64, jobID string) (Job, bool) {
	r := &s.jobs
	r.mu.Lock()
	defer r.mu.Unlock()
	r.purge(s.Clock())
	j, ok := r.jobs[jobID]
	if !ok || j.ProfileID != id {
		return Job{}, false
	}
	return *j, true
}

// Shutdown cancels running jobs, refuses new ones, and waits until the jobs
// have finished or ctx ends.
func (s *Service) Shutdown(ctx context.Context) error {
	r := &s.jobs
	r.mu.Lock()
	r.closed = true
	for _, cancel := range r.cancels {
		cancel()
	}
	r.mu.Unlock()
	done := make(chan struct{})
	go func() {
		r.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("waiting for jobs: %w", ctx.Err())
	}
}

func newJobID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generating job id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}
