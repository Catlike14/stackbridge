package advisor

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/Catlike14/stackbridge/internal/agent"
	"github.com/Catlike14/stackbridge/internal/catalog"
	"github.com/Catlike14/stackbridge/internal/path"
	"github.com/Catlike14/stackbridge/internal/profile"
	"github.com/Catlike14/stackbridge/internal/skillgraph"
)

// Skill ids used by the tests (see skills.json).
const (
	skPHP = 1
	skGo  = 52
)

// fakeCompleter returns a fixed answer and remembers the last request.
type fakeCompleter struct {
	out  string
	err  error
	mu   sync.Mutex
	last agent.Request
}

func (f *fakeCompleter) Name() string { return "fake" }

func (f *fakeCompleter) Complete(_ context.Context, req agent.Request) (agent.Completion, error) {
	f.mu.Lock()
	f.last = req
	f.mu.Unlock()
	if f.err != nil {
		return agent.Completion{}, f.err
	}
	return agent.Completion{Output: json.RawMessage(f.out)}, nil
}

func (f *fakeCompleter) request() agent.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last
}

// memRecorder collects runs.
type memRecorder struct {
	mu   sync.Mutex
	runs []agent.Run
}

func (m *memRecorder) RecordRun(_ context.Context, r agent.Run) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.runs = append(m.runs, r)
	return nil
}

func (m *memRecorder) fallbacks() []agent.Run {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []agent.Run
	for _, r := range m.runs {
		if r.Outcome == agent.Fallback {
			out = append(out, r)
		}
	}
	return out
}

func newAdvisor(t *testing.T, c agent.Completer) (*Advisor, *memRecorder) {
	t.Helper()
	g, err := skillgraph.Default()
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Load(g)
	if err != nil {
		t.Fatal(err)
	}
	rec := &memRecorder{}
	a := &Advisor{Graph: g, Catalog: cat, Recorder: rec}
	if c != nil {
		a.Chain = &agent.Chain{
			Providers:      []agent.Completer{c},
			AttemptTimeout: time.Second,
			Deadline:       2 * time.Second,
			Recorder:       rec,
		}
	}
	return a, rec
}

func phpProfile() profile.Profile {
	return profile.Profile{
		Name: "Secret Person", YearsExperience: 8, HomeSkillID: skPHP,
		Skills: []profile.SkillLevel{{SkillID: skPHP, Level: 4}},
	}
}

func step(key string, base int, stackSpecific bool) path.Step {
	return path.Step{
		Key: key, SkillID: skGo, Title: "Title " + key, Level: 2,
		BaseMinutes: base, Minutes: base, Mode: path.Full, Status: path.Todo,
		StackSpecific: stackSpecific,
	}
}
