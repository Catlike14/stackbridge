package app

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/Catlike14/stackbridge/internal/advisor"
	"github.com/Catlike14/stackbridge/internal/agent"
	"github.com/Catlike14/stackbridge/internal/catalog"
	"github.com/Catlike14/stackbridge/internal/path"
	"github.com/Catlike14/stackbridge/internal/profile"
	"github.com/Catlike14/stackbridge/internal/skillgraph"
	"github.com/Catlike14/stackbridge/internal/store"
)

const (
	skPHP    = 1
	skDocker = 13
	skGo     = 52
)

// keyRE finds step keys in an advisor prompt.
var keyRE = regexp.MustCompile(`"key":"([^"]+)"`)

// fakeAI answers each feature with a canned JSON document. For "transfer" it
// shortens the first open step of the prompt to the minimum.
type fakeAI struct{ answers map[string]string }

func (f fakeAI) Name() string { return "fake" }

func (f fakeAI) Complete(_ context.Context, req agent.Request) (json.RawMessage, error) {
	if req.Feature == "transfer" {
		m := keyRE.FindStringSubmatch(req.Prompt)
		if m == nil {
			return json.RawMessage(`{"adjustments":[]}`), nil
		}
		return json.RawMessage(`{"adjustments":[{"key":"` + m[1] +
			`","mode":"shorten","minutes":5,"reason":"You know this from PHP","evidence_skill_id":1}]}`), nil
	}
	a, ok := f.answers[req.Feature]
	if !ok {
		return nil, agent.ErrUnavailable
	}
	return json.RawMessage(a), nil
}

func newService(t *testing.T) *Service {
	t.Helper()
	ctx := context.Background()
	g, err := skillgraph.Default()
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Load(g)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "sb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	chain := &agent.Chain{
		Providers:      []agent.Completer{fakeAI{}},
		AttemptTimeout: time.Second,
		Deadline:       2 * time.Second,
		Recorder:       st,
	}
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	return &Service{
		Store: st, Graph: g, Catalog: cat,
		Advisor: &advisor.Advisor{Chain: chain, Graph: g, Catalog: cat, Recorder: st},
		Now:     func() time.Time { return now },
	}
}

func phpDev() profile.Profile {
	return profile.Profile{
		Name: "Dev", YearsExperience: 8, HomeSkillID: skPHP, DailyMinutes: 60,
		Skills: []profile.SkillLevel{{SkillID: skPHP, Level: profile.Expert}},
	}
}

func TestEndToEndPHPToGo(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	id, err := s.CreateProfile(ctx, phpDev())
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.SetGoal(ctx, id, profile.Goal{Kind: profile.GoalStack, Text: "Go backend"}, "go-backend")
	if err != nil || res.AI || res.Provider != "template" || len(res.Value) == 0 {
		t.Fatalf("SetGoal = %+v, %v", res, err)
	}
	r1, err := s.Regenerate(ctx, id, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if r1.Path.Version != 1 || !r1.AI || r1.Path.Source != "ai" || r1.Path.Provider != "fake" || len(r1.Path.Steps) < 3 {
		t.Fatalf("v1 = %+v", r1)
	}
	d, err := s.Dashboard(ctx, id)
	if err != nil || !d.HasPath || d.Diff != nil || d.Saved <= 0 || len(d.Gaps) == 0 {
		t.Fatalf("dashboard v1 = %+v, %v", d, err)
	}
	first, second := r1.Path.Steps[0].Key, r1.Path.Steps[1].Key
	if d.Next.Key != first {
		t.Fatalf("next = %q, want %q", d.Next.Key, first)
	}
	if err := s.SetStepStatus(ctx, id, first, path.Done); err != nil {
		t.Fatal(err)
	}
	if d, _ = s.Dashboard(ctx, id); !d.HasNext || d.Next.Key != second {
		t.Fatalf("next after done = %+v", d.Next)
	}
	if err := s.SetStepStatus(ctx, id, "nope", path.Done); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown key err = %v", err)
	}

	if err := s.RemoveGap(ctx, id, skDocker); err != nil {
		t.Fatal(err)
	}
	r2, err := s.Regenerate(ctx, id, 1, true)
	if err != nil {
		t.Fatal(err)
	}
	if r2.Path.Version != 2 || len(r2.Diff.Removed) == 0 {
		t.Fatalf("v2 diff = %+v", r2.Diff)
	}
	for _, k := range r2.Diff.Removed {
		if !slices.ContainsFunc(r1.Path.Steps, func(st path.Step) bool { return st.Key == k && st.SkillID == skDocker }) {
			t.Errorf("removed %q is not a Docker step", k)
		}
	}
	if r2.Path.Steps[0].Key != first || r2.Path.Steps[0].Status != path.Done {
		t.Errorf("first step = %+v, want %q done", r2.Path.Steps[0], first)
	}
	if d, _ = s.Dashboard(ctx, id); d.Diff == nil || len(d.Diff.Removed) != len(r2.Diff.Removed) {
		t.Errorf("dashboard v2 diff = %+v", d.Diff)
	}
}

func TestRegenerateStale(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	id, _ := s.CreateProfile(ctx, phpDev())
	if _, err := s.SetGoal(ctx, id, profile.Goal{Kind: profile.GoalStack, Text: "Go backend"}, "go-backend"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Regenerate(ctx, id, 0, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Regenerate(ctx, id, 0, false); !errors.Is(err, store.ErrStale) {
		t.Fatalf("err = %v, want ErrStale", err)
	}
}

func TestZeroGaps(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	p := phpDev()
	p.Skills = append(p.Skills, profile.SkillLevel{SkillID: skGo, Level: profile.Expert})
	id, _ := s.CreateProfile(ctx, p)
	// No requirements and a goal text that matches nothing: empty set.
	r, err := s.Regenerate(ctx, id, 0, false)
	if err != nil || len(r.Path.Steps) != 0 || r.Path.Version != 1 {
		t.Fatalf("regenerate = %+v, %v", r, err)
	}
	d, err := s.Dashboard(ctx, id)
	if err != nil || d.HasNext || !d.HasPath || len(d.Gaps) != 0 {
		t.Fatalf("dashboard = %+v, %v", d, err)
	}
}

func TestSetGoalUnknownTemplate(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	id, _ := s.CreateProfile(ctx, phpDev())
	_, err := s.SetGoal(ctx, id, profile.Goal{Kind: profile.GoalStack, Text: "x"}, "missing")
	if !errors.Is(err, profile.ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
}

func TestSetGoalEmptyRequirementsKeepsPrevious(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	id, _ := s.CreateProfile(ctx, phpDev())
	if _, err := s.SetGoal(ctx, id, profile.Goal{Kind: profile.GoalStack, Text: "Go backend"}, "go-backend"); err != nil {
		t.Fatal(err)
	}
	before, _ := s.Store.Requirements(ctx, id)
	res, err := s.SetGoal(ctx, id, profile.Goal{Kind: profile.GoalRole, Text: "something odd"}, "")
	if err != nil || res.AI {
		t.Fatalf("res = %+v, %v", res, err) // fake has no goal answer: rules fallback
	}
	after, _ := s.Store.Requirements(ctx, id)
	if len(res.Value) == 0 && !slices.Equal(before, after) {
		t.Errorf("requirements changed: %v -> %v", before, after)
	}
}

func TestAddRemoveGap(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	id, _ := s.CreateProfile(ctx, phpDev())
	if err := s.RemoveGap(ctx, id, skDocker); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveGap(ctx, id, skDocker); err != nil {
		t.Fatal(err)
	}
	ov, _ := s.Store.Overrides(ctx, id)
	if len(ov.Remove) != 1 {
		t.Fatalf("remove = %v", ov.Remove)
	}
	if err := s.AddGap(ctx, id, skDocker, profile.Intermediate); err != nil {
		t.Fatal(err)
	}
	if err := s.AddGap(ctx, id, skDocker, profile.Advanced); err != nil {
		t.Fatal(err)
	}
	ov, _ = s.Store.Overrides(ctx, id)
	if len(ov.Remove) != 0 || len(ov.Add) != 1 || ov.Add[0].Level != profile.Advanced {
		t.Fatalf("overrides = %+v", ov)
	}
	if err := s.RemoveGap(ctx, id, skDocker); err != nil {
		t.Fatal(err)
	}
	if ov, _ = s.Store.Overrides(ctx, id); len(ov.Add) != 0 || len(ov.Remove) != 1 {
		t.Fatalf("overrides = %+v", ov)
	}
}

func TestAcceptOrderAndCoach(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	id, _ := s.CreateProfile(ctx, phpDev())
	if _, err := s.SetGoal(ctx, id, profile.Goal{Kind: profile.GoalStack, Text: "Go backend"}, "go-backend"); err != nil {
		t.Fatal(err)
	}
	r1, err := s.Regenerate(ctx, id, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	order := make([]string, 0, len(r1.Path.Steps))
	for _, st := range r1.Path.Steps {
		order = append(order, st.Key)
	}
	if _, err := s.AcceptOrder(ctx, id, 1, order[:1]); !errors.Is(err, path.ErrBadOrder) {
		t.Errorf("bad order err = %v", err)
	}
	r2, err := s.AcceptOrder(ctx, id, 1, order)
	if err != nil || r2.Path.Version != 2 || r2.Path.Source != "ai" || r2.Diff.Kept != len(order) {
		t.Fatalf("accept = %+v, %v", r2, err)
	}
	if _, err := s.Coach(ctx, id, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("coach unknown err = %v", err)
	}
	if c, err := s.Coach(ctx, id, order[0]); err != nil || c.Value.Exercise == "" {
		t.Errorf("coach = %+v, %v", c, err)
	}
	if _, err := s.Runs(ctx, 10); err != nil {
		t.Error(err)
	}
}
