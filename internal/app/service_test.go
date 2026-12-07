package app

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Catlike14/stackbridge/internal/advisor"
	"github.com/Catlike14/stackbridge/internal/agent"
	"github.com/Catlike14/stackbridge/internal/catalog"
	"github.com/Catlike14/stackbridge/internal/gap"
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
type fakeAI struct {
	calls   atomic.Int32
	answers map[string]string
	// onTransfer, when set, runs during every transfer call.
	onTransfer func()
	// onGoal, when set, runs during every goal call.
	onGoal func()
	// onTopics, when set, runs during every topics call.
	onTopics func()
}

func (f *fakeAI) Name() string { return "fake" }

func (f *fakeAI) Complete(ctx context.Context, req agent.Request) (agent.Completion, error) {
	out, err := f.complete(ctx, req)
	return agent.Completion{Output: out}, err
}

func (f *fakeAI) complete(_ context.Context, req agent.Request) (json.RawMessage, error) {
	f.calls.Add(1)
	if req.Feature == "transfer" {
		if f.onTransfer != nil {
			f.onTransfer()
		}
		m := keyRE.FindStringSubmatch(req.Prompt)
		if m == nil {
			return json.RawMessage(`{"adjustments":[]}`), nil
		}
		return json.RawMessage(`{"adjustments":[{"key":"` + m[1] +
			`","mode":"shorten","minutes":5,"reason":"You know this from PHP","evidence_skill_id":1}]}`), nil
	}
	if req.Feature == "topics" && f.onTopics != nil {
		f.onTopics()
	}
	if req.Feature == "goal" && f.onGoal != nil {
		f.onGoal()
	}
	a, ok := f.answers[req.Feature]
	if !ok {
		return nil, agent.ErrUnavailable
	}
	return json.RawMessage(a), nil
}

func newService(t *testing.T) (*Service, *fakeAI) {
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
	ai := &fakeAI{answers: map[string]string{"goal": `{"requirements":[]}`}}
	chain := &agent.Chain{
		Providers:      []agent.Completer{ai},
		AttemptTimeout: time.Second,
		Deadline:       2 * time.Second,
		Recorder:       st,
	}
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	return &Service{
		Store: st, Graph: g, Catalog: cat,
		Advisor: &advisor.Advisor{Chain: chain, Graph: g, Catalog: cat, Recorder: st},
		Now:     func() time.Time { return now },
	}, ai
}

func phpDev() profile.Profile {
	return profile.Profile{
		Name: "Dev", YearsExperience: 8, HomeSkillID: skPHP, DailyMinutes: 60,
		Skills: []profile.SkillLevel{{SkillID: skPHP, Level: profile.Expert}},
	}
}

func mustCreate(t *testing.T, s *Service, p profile.Profile) int64 {
	t.Helper()
	id, err := s.CreateProfile(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func mustReqs(t *testing.T, s *Service, id int64) []catalog.Requirement {
	t.Helper()
	r, err := s.Store.Requirements(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func mustOv(t *testing.T, s *Service, id int64) gap.Overrides {
	t.Helper()
	o, err := s.Store.Overrides(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func TestEndToEndPHPToGo(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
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
	if d, err = s.Dashboard(ctx, id); err != nil || !d.HasNext || d.Next.Key != second {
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
	if d, err = s.Dashboard(ctx, id); err != nil || d.Diff == nil || len(d.Diff.Removed) != len(r2.Diff.Removed) {
		t.Errorf("dashboard v2 diff = %+v", d.Diff)
	}
}

func TestRegenerateStale(t *testing.T) {
	ctx := context.Background()
	s, ai := newService(t)
	id := mustCreate(t, s, phpDev())
	if _, err := s.SetGoal(ctx, id, profile.Goal{Kind: profile.GoalStack, Text: "Go backend"}, "go-backend"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Regenerate(ctx, id, 0, false); err != nil {
		t.Fatal(err)
	}
	before := ai.calls.Load()
	if _, err := s.Regenerate(ctx, id, 0, true); !errors.Is(err, store.ErrStale) {
		t.Fatalf("err = %v, want ErrStale", err)
	}
	if _, err := s.AcceptOrder(ctx, id, 0, nil); !errors.Is(err, store.ErrStale) {
		t.Fatalf("AcceptOrder err = %v, want ErrStale", err)
	}
	if n := ai.calls.Load(); n != before {
		t.Errorf("AI called %d times for stale requests", n-before)
	}
}

func TestZeroGaps(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	p := phpDev()
	p.Skills = append(p.Skills, profile.SkillLevel{SkillID: skGo, Level: profile.Expert})
	id := mustCreate(t, s, p)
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
	s, _ := newService(t)
	id := mustCreate(t, s, phpDev())
	_, err := s.SetGoal(ctx, id, profile.Goal{Kind: profile.GoalStack, Text: "x"}, "missing")
	if !errors.Is(err, profile.ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
}

func TestSetGoalUnmappable(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	id := mustCreate(t, s, phpDev())
	if _, err := s.SetGoal(ctx, id, profile.Goal{Kind: profile.GoalStack, Text: "Go backend"}, "go-backend"); err != nil {
		t.Fatal(err)
	}
	before := mustReqs(t, s, id)
	// The fake AI returns no requirements and the text matches no template.
	_, err := s.SetGoal(ctx, id, profile.Goal{Kind: profile.GoalRole, Text: "Become a Rust embedded engineer"}, "")
	if !errors.Is(err, profile.ErrInvalid) || !strings.Contains(err.Error(), "Couldn't map the goal") {
		t.Fatalf("err = %v, want ErrInvalid with the map message", err)
	}
	if after := mustReqs(t, s, id); !slices.Equal(before, after) {
		t.Errorf("requirements changed: %v -> %v", before, after)
	}
	p, err := s.Profile(ctx, id)
	if err != nil || p.Goal.Text != "Go backend" {
		t.Errorf("goal = %q, %v; want the previous goal kept", p.Goal.Text, err)
	}
}

func TestRegenerateStaleAfterGapEdit(t *testing.T) {
	ctx := context.Background()
	s, ai := newService(t)
	id := mustCreate(t, s, phpDev())
	if _, err := s.SetGoal(ctx, id, profile.Goal{Kind: profile.GoalStack, Text: "Go backend"}, "go-backend"); err != nil {
		t.Fatal(err)
	}
	ai.onTransfer = func() {
		if err := s.AddGap(ctx, id, skDocker, profile.Expert); err != nil {
			t.Error(err)
		}
	}
	if _, err := s.Regenerate(ctx, id, 0, true); !errors.Is(err, store.ErrStale) {
		t.Fatalf("err = %v, want ErrStale", err)
	}
	if _, err := s.Store.LatestPath(ctx, id); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a stale regeneration saved a path: %v", err)
	}
}

func TestClockOffsetOnlyInDemo(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	if err := s.AdvanceDay(ctx, 3); err != nil {
		t.Fatal(err)
	}
	base := s.Now()
	if got := s.now(ctx); !got.Equal(base) {
		t.Errorf("now without Demo = %v, want %v", got, base)
	}
	s.Demo = true
	if got, want := s.now(ctx), base.AddDate(0, 0, 3); !got.Equal(want) {
		t.Errorf("now with Demo = %v, want %v", got, want)
	}
}

func TestGaps(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	id := mustCreate(t, s, phpDev())
	if _, err := s.SetGoal(ctx, id, profile.Goal{Kind: profile.GoalStack, Text: "Go backend"}, "go-backend"); err != nil {
		t.Fatal(err)
	}
	gaps, err := s.Gaps(ctx, id)
	if err != nil || len(gaps) == 0 {
		t.Fatalf("Gaps = %v, %v", gaps, err)
	}
	if _, err := s.Gaps(ctx, 999); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown profile err = %v", err)
	}
}

func TestAddRemoveGap(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	id := mustCreate(t, s, phpDev())
	if err := s.RemoveGap(ctx, id, skDocker); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveGap(ctx, id, skDocker); err != nil {
		t.Fatal(err)
	}
	ov := mustOv(t, s, id)
	if len(ov.Remove) != 1 {
		t.Fatalf("remove = %v", ov.Remove)
	}
	if err := s.AddGap(ctx, id, skDocker, profile.Intermediate); err != nil {
		t.Fatal(err)
	}
	if err := s.AddGap(ctx, id, skDocker, profile.Advanced); err != nil {
		t.Fatal(err)
	}
	ov = mustOv(t, s, id)
	if len(ov.Remove) != 0 || len(ov.Add) != 1 || ov.Add[0].Level != profile.Advanced {
		t.Fatalf("overrides = %+v", ov)
	}
	if err := s.RemoveGap(ctx, id, skDocker); err != nil {
		t.Fatal(err)
	}
	if ov = mustOv(t, s, id); len(ov.Add) != 0 || len(ov.Remove) != 1 {
		t.Fatalf("overrides = %+v", ov)
	}
}

func TestAcceptOrderAndCoach(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	id := mustCreate(t, s, phpDev())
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
	if c, err := s.Coach(ctx, id, order[0]); err != nil || c.Card.Value.Exercise == "" {
		t.Errorf("coach = %+v, %v", c, err)
	}
	if _, err := s.Runs(ctx, 10); err != nil {
		t.Error(err)
	}
}

func TestSetGoalInvalidSkipsAI(t *testing.T) {
	ctx := context.Background()
	s, ai := newService(t)
	id := mustCreate(t, s, phpDev())
	_, err := s.SetGoal(ctx, id, profile.Goal{Kind: "bogus", Text: "x"}, "")
	if !errors.Is(err, profile.ErrInvalid) || ai.calls.Load() != 0 {
		t.Fatalf("err = %v, AI calls = %d", err, ai.calls.Load())
	}
}

func TestAddGapInvalid(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	id := mustCreate(t, s, phpDev())
	if err := s.AddGap(ctx, id, 999999, profile.Advanced); !errors.Is(err, profile.ErrInvalid) {
		t.Errorf("unknown skill err = %v", err)
	}
	if err := s.AddGap(ctx, id, skDocker, 9); !errors.Is(err, profile.ErrInvalid) {
		t.Errorf("bad level err = %v", err)
	}
}

func TestSetStepStatus(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	id := mustCreate(t, s, phpDev())
	if _, err := s.SetGoal(ctx, id, profile.Goal{Kind: profile.GoalStack, Text: "Go backend"}, "go-backend"); err != nil {
		t.Fatal(err)
	}
	r, err := s.Regenerate(ctx, id, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	key := r.Path.Steps[0].Key
	status := func() path.Status {
		t.Helper()
		l, err := s.Store.LatestPath(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return l.Steps[0].Status
	}
	if err := s.SetStepStatus(ctx, id, key, path.Skipped); err != nil || status() != path.Skipped {
		t.Fatalf("skipped: %v, status %q", err, status())
	}
	if err := s.SetStepStatus(ctx, id, key, path.Done); err != nil || status() != path.Done {
		t.Fatalf("done: %v, status %q", err, status())
	}
	if err := s.SetStepStatus(ctx, id, key, path.Todo); err != nil || status() != path.Todo {
		t.Fatalf("todo: %v, status %q", err, status())
	}
	cs, err := s.Store.Completions(ctx, id)
	if err != nil || len(cs) != 0 {
		t.Errorf("completions = %v, %v", cs, err)
	}
}

func TestReadMethods(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	id := mustCreate(t, s, phpDev())
	ps, err := s.Profiles(ctx)
	if err != nil || len(ps) != 1 || ps[0].ID != id {
		t.Fatalf("Profiles = %v, %v", ps, err)
	}
	p, err := s.Profile(ctx, id)
	if err != nil || p.Name != "Dev" {
		t.Fatalf("Profile = %+v, %v", p, err)
	}
	if _, err := s.Profile(ctx, id+99); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown profile err = %v", err)
	}
	if _, err := s.Step(ctx, id, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Step without path err = %v", err)
	}
}

func TestAdvanceDayMissedDays(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	s.Demo = true
	id := mustCreate(t, s, phpDev())
	if _, err := s.SetGoal(ctx, id, profile.Goal{Kind: profile.GoalStack, Text: "Go backend"}, "go-backend"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Regenerate(ctx, id, 0, false); err != nil {
		t.Fatal(err)
	}
	d, err := s.Dashboard(ctx, id)
	if err != nil || d.Path.PlannedFinish.IsZero() || len(d.Plan.Today.Items) == 0 {
		t.Fatalf("dashboard = %+v, %v", d.Plan, err)
	}
	for _, days := range []int{0, 8, -1} {
		if err := s.AdvanceDay(ctx, days); !errors.Is(err, profile.ErrInvalid) {
			t.Errorf("AdvanceDay(%d) = %v, want ErrInvalid", days, err)
		}
	}
	if err := s.AdvanceDay(ctx, 2); err != nil {
		t.Fatal(err)
	}
	d, err = s.Dashboard(ctx, id)
	if err != nil || d.Plan.MissedDays != 1 || d.ClockOffset != 2 {
		t.Fatalf("after +2: missed %d offset %d, %v", d.Plan.MissedDays, d.ClockOffset, err)
	}
	if err := s.ResetClock(ctx); err != nil {
		t.Fatal(err)
	}
	if d, _ = s.Dashboard(ctx, id); d.Plan.MissedDays != 0 || d.ClockOffset != 0 {
		t.Errorf("after reset: missed %d offset %d", d.Plan.MissedDays, d.ClockOffset)
	}
}

func TestRegenerateAfterAdvanceHasNoMissedDays(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	s.Demo = true
	id := mustCreate(t, s, phpDev())
	if _, err := s.SetGoal(ctx, id, profile.Goal{Kind: profile.GoalStack, Text: "Go backend"}, "go-backend"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Regenerate(ctx, id, 0, false); err != nil {
		t.Fatal(err)
	}
	if err := s.AdvanceDay(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Regenerate(ctx, id, 1, false); err != nil {
		t.Fatal(err)
	}
	d, err := s.Dashboard(ctx, id)
	if err != nil || d.Plan.MissedDays != 0 {
		t.Fatalf("MissedDays = %d, %v", d.Plan.MissedDays, err)
	}
}

func TestSetGoalKeepsConcurrentSkillEdits(t *testing.T) {
	ctx := context.Background()
	s, ai := newService(t)
	id := mustCreate(t, s, phpDev())
	ai.answers["goal"] = `{"requirements":[{"skill_id":52,"level":3}]}`
	edited := phpDev()
	edited.ID = id
	edited.Skills = []profile.SkillLevel{{SkillID: skPHP, Level: profile.Expert}, {SkillID: skDocker, Level: profile.Advanced}}
	ai.onGoal = func() {
		if err := s.UpdateProfile(ctx, edited); err != nil {
			t.Error(err)
		}
	}
	goal := profile.Goal{Kind: profile.GoalRole, Text: "Go backend engineer"}
	res, err := s.SetGoal(ctx, id, goal, "")
	if err != nil || !res.AI {
		t.Fatalf("SetGoal = %+v, %v", res, err)
	}
	got, err := s.Store.Profile(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Skills) != 2 {
		t.Errorf("skills edited during the AI call were lost: %+v", got.Skills)
	}
	if got.Goal != goal {
		t.Errorf("goal = %+v", got.Goal)
	}
	if r := mustReqs(t, s, id); len(r) != 1 || r[0].SkillID != 52 {
		t.Errorf("requirements = %+v", r)
	}
}

func TestUpdateProfileDoesNotChangeGoal(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	id := mustCreate(t, s, phpDev())
	goal := profile.Goal{Kind: profile.GoalStack, Text: "Go backend"}
	if _, err := s.SetGoal(ctx, id, goal, "go-backend"); err != nil {
		t.Fatal(err)
	}
	p := phpDev()
	p.ID = id
	p.Name = "Renamed"
	p.Goal = profile.Goal{Kind: profile.GoalRole, Text: "stale goal from an old form"}
	if err := s.UpdateProfile(ctx, p); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Store.Profile(ctx, id)
	if got.Name != "Renamed" || got.Goal != goal {
		t.Errorf("profile = %+v, want the stored goal %+v kept", got, goal)
	}
}

func TestRegenerateStaleAfterSkillEdit(t *testing.T) {
	ctx := context.Background()
	s, ai := newService(t)
	id := mustCreate(t, s, phpDev())
	if _, err := s.SetGoal(ctx, id, profile.Goal{Kind: profile.GoalStack, Text: "Go backend"}, "go-backend"); err != nil {
		t.Fatal(err)
	}
	ai.onTransfer = func() {
		p := phpDev()
		p.ID = id
		p.Skills = append(p.Skills, profile.SkillLevel{SkillID: skGo, Level: profile.Advanced})
		if err := s.UpdateProfile(ctx, p); err != nil {
			t.Error(err)
		}
	}
	if _, err := s.Regenerate(ctx, id, 0, true); !errors.Is(err, store.ErrStale) {
		t.Fatalf("err = %v, want ErrStale", err)
	}
	if _, err := s.Store.LatestPath(ctx, id); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a stale regeneration saved a path: %v", err)
	}
}

func TestConcurrentGapEditsAreKept(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	id := mustCreate(t, s, phpDev())
	var wg sync.WaitGroup
	for _, sk := range []int{13, 7, 26, 33, 9, 14} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.AddGap(ctx, id, sk, profile.Advanced); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if ov := mustOv(t, s, id); len(ov.Add) != 6 {
		t.Fatalf("lost gap edits: %+v", ov)
	}
}

func TestAcceptOrderRejectsBrokenPrerequisites(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	id := mustCreate(t, s, phpDev())
	if _, err := s.SetGoal(ctx, id, profile.Goal{Kind: profile.GoalStack, Text: "Go backend"}, "go-backend"); err != nil {
		t.Fatal(err)
	}
	r, err := s.Regenerate(ctx, id, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, st := range r.Path.Steps {
		if st.Status == path.Todo {
			order = append(order, st.Key)
		}
	}
	slices.Reverse(order)
	if _, err := s.AcceptOrder(ctx, id, r.Path.Version, order); !errors.Is(err, path.ErrBadOrder) {
		t.Fatalf("err = %v, want ErrBadOrder", err)
	}
}

const skRedis = 19

const redisTopics = `{"topics":[
 {"title":"Redis data types","level":1,"minutes":30,"resource":"https://redis.io/docs/data-types/","requires":[]},
 {"title":"Key expiry and eviction","level":1,"minutes":20,"resource":"","requires":[0]},
 {"title":"Replication and persistence","level":3,"minutes":60,"resource":"","requires":[1]}]}`

func genKeys(steps []path.Step) (gen, generic []string) {
	for _, st := range steps {
		if st.SkillID != skRedis {
			continue
		}
		if strings.HasPrefix(st.Key, "gen-") {
			gen = append(gen, st.Key)
		} else {
			generic = append(generic, st.Key)
		}
	}
	return gen, generic
}

func TestRegenerateUsesGeneratedTopics(t *testing.T) {
	ctx := context.Background()

	t.Run("failing AI gives generic steps only", func(t *testing.T) {
		s, _ := newService(t) // the fake has no "topics" answer
		id := mustCreate(t, s, phpDev())
		if err := s.AddGap(ctx, id, skRedis, profile.Advanced); err != nil {
			t.Fatal(err)
		}
		r, err := s.Regenerate(ctx, id, 0, true)
		if err != nil {
			t.Fatal(err)
		}
		gen, generic := genKeys(r.Path.Steps)
		if len(gen) != 0 || len(generic) != 4 {
			t.Fatalf("gen = %v, generic = %v", gen, generic)
		}
	})

	t.Run("generated then reused", func(t *testing.T) {
		s, ai := newService(t)
		ai.answers["topics"] = redisTopics
		id := mustCreate(t, s, phpDev())
		if err := s.AddGap(ctx, id, skRedis, profile.Advanced); err != nil {
			t.Fatal(err)
		}
		r1, err := s.Regenerate(ctx, id, 0, true)
		if err != nil {
			t.Fatal(err)
		}
		gen, generic := genKeys(r1.Path.Steps)
		want := []string{
			advisor.TopicKey(skRedis, "Redis data types"),
			advisor.TopicKey(skRedis, "Key expiry and eviction"),
			advisor.TopicKey(skRedis, "Replication and persistence"),
		}
		if !slices.Equal(gen, want) {
			t.Fatalf("gen = %v, want %v", gen, want)
		}
		// Levels 2 and 4 are not reached by a generated topic.
		if !slices.Equal(generic, []string{"skill-19-l2", "skill-19-l4"}) {
			t.Fatalf("generic = %v", generic)
		}
		stored, err := s.Store.GeneratedTopics(ctx, skRedis)
		if err != nil || len(stored) != 3 {
			t.Fatalf("stored = %v, %v", stored, err)
		}
		// The rules-based Regenerate reuses the stored topics and asks no one.
		before := ai.calls.Load()
		r2, err := s.Regenerate(ctx, id, 1, false)
		if err != nil {
			t.Fatal(err)
		}
		if n := ai.calls.Load(); n != before {
			t.Errorf("AI calls = %d, want %d", n, before)
		}
		if gen, _ = genKeys(r2.Path.Steps); !slices.Equal(gen, want) {
			t.Errorf("reused gen = %v", gen)
		}
		// A later AI Regenerate does not ask again for the topics.
		var topicCalls int
		ai.onTopics = func() { topicCalls++ }
		if _, err := s.Regenerate(ctx, id, 2, true); err != nil {
			t.Fatal(err)
		}
		if topicCalls != 0 {
			t.Errorf("topics regenerated %d times", topicCalls)
		}
	})

	t.Run("rules regenerate does not generate", func(t *testing.T) {
		s, ai := newService(t)
		ai.answers["topics"] = redisTopics
		id := mustCreate(t, s, phpDev())
		if err := s.AddGap(ctx, id, skRedis, profile.Advanced); err != nil {
			t.Fatal(err)
		}
		r, err := s.Regenerate(ctx, id, 0, false)
		if err != nil {
			t.Fatal(err)
		}
		if gen, _ := genKeys(r.Path.Steps); len(gen) != 0 || ai.calls.Load() != 0 {
			t.Errorf("gen = %v, calls = %d", gen, ai.calls.Load())
		}
	})

	t.Run("at most three skills", func(t *testing.T) {
		s, ai := newService(t)
		ai.answers["topics"] = redisTopics
		var n atomic.Int32
		ai.onTopics = func() { n.Add(1) }
		id := mustCreate(t, s, phpDev())
		for _, sk := range []int{19, 7, 75, 26, 33} { // none has curriculum topics
			if err := s.AddGap(ctx, id, sk, profile.Intermediate); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.Regenerate(ctx, id, 0, true); err != nil {
			t.Fatal(err)
		}
		if n.Load() != 3 {
			t.Errorf("topic calls = %d, want 3", n.Load())
		}
	})
}

func TestDeleteGeneratedTopics(t *testing.T) {
	ctx := context.Background()
	s, ai := newService(t)
	ai.answers["topics"] = redisTopics
	id := mustCreate(t, s, phpDev())
	if err := s.AddGap(ctx, id, skRedis, profile.Advanced); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Regenerate(ctx, id, 0, true); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteGeneratedTopics(ctx, skRedis); err != nil {
		t.Fatal(err)
	}
	if st, _ := s.Store.GeneratedTopics(ctx, skRedis); len(st) != 0 {
		t.Errorf("stored = %v", st)
	}
}

// blockingAI blocks every topics call until its context is done.
type blockingAI struct{}

func (blockingAI) Name() string { return "blocking" }

func (blockingAI) Complete(ctx context.Context, req agent.Request) (agent.Completion, error) {
	if req.Feature == "topics" {
		<-ctx.Done()
	}
	return agent.Completion{}, agent.ErrUnavailable
}

func TestRegenerateBoundsTopicGeneration(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	s.Advisor.Chain.Providers = []agent.Completer{blockingAI{}}
	s.Advisor.Chain.AttemptTimeout = 30 * time.Second
	s.Advisor.Chain.Deadline = 30 * time.Second
	s.topicsTimeout = 100 * time.Millisecond
	id := mustCreate(t, s, phpDev())
	if err := s.AddGap(ctx, id, skRedis, profile.Advanced); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	r, err := s.Regenerate(ctx, id, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("Regenerate took %v", time.Since(start))
	}
	gen, generic := genKeys(r.Path.Steps)
	if len(gen) != 0 || len(generic) != 4 {
		t.Fatalf("gen = %v, generic = %v", gen, generic)
	}
}

func TestRegenerateHonoursTopicsBudget(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	s.Advisor.Chain.Providers = []agent.Completer{blockingAI{}}
	s.Advisor.Chain.AttemptTimeout = 30 * time.Second
	s.Advisor.Chain.Deadline = 30 * time.Second
	s.TopicsBudget = 100 * time.Millisecond
	id := mustCreate(t, s, phpDev())
	if err := s.AddGap(ctx, id, skRedis, profile.Advanced); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := s.Regenerate(ctx, id, 0, true); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("Regenerate took %v", time.Since(start))
	}
}

// seedPathStep returns a profile with a path and the key of a todo step that
// has been given the minutes (the step is rewritten in the store).
func seedPathStep(t *testing.T, s *Service) (int64, path.Step) {
	t.Helper()
	return seedPathStepFor(t, s, phpDev())
}

// seedPathStepFor creates p with a Go backend path and returns a step of at
// least 40 minutes.
func seedPathStepFor(t *testing.T, s *Service, p profile.Profile) (int64, path.Step) {
	t.Helper()
	ctx := context.Background()
	id := mustCreate(t, s, p)
	if _, err := s.SetGoal(ctx, id, profile.Goal{Kind: profile.GoalStack, Text: "Go backend"}, "go-backend"); err != nil {
		t.Fatal(err)
	}
	r, err := s.Regenerate(ctx, id, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range r.Path.Steps {
		if st.Mode != path.Skip && st.Minutes >= 40 {
			return id, st
		}
	}
	t.Fatal("no step with at least 40 minutes")
	return 0, path.Step{}
}

func kinds(t *testing.T, s *Service, id int64) []path.StudyKind {
	t.Helper()
	log, err := s.Store.StudyLog(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	var out []path.StudyKind
	for _, e := range log {
		out = append(out, e.Kind)
	}
	return out
}

func TestCompletePart(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	id, st := seedPathStep(t, s)
	first := 20
	got, err := s.CompletePart(ctx, id, st.Key, first)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != path.Todo || got.DoneMinutes != first || got.PartsDone != 1 {
		t.Fatalf("after part 1: status %q done %d parts %d", got.Status, got.DoneMinutes, got.PartsDone)
	}
	got, err = s.CompletePart(ctx, id, st.Key, st.Minutes-first)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != path.Done || got.DoneMinutes != st.Minutes || got.PartsDone != 2 {
		t.Fatalf("after part 2: status %q done %d parts %d", got.Status, got.DoneMinutes, got.PartsDone)
	}
	if want := []path.StudyKind{path.StudyPart, path.StudyPart, path.StudyDone}; !slices.Equal(kinds(t, s, id), want) {
		t.Errorf("log kinds = %v, want %v", kinds(t, s, id), want)
	}
	log, _ := s.Store.StudyLog(ctx, id)
	if log[2].Minutes != 0 || log[0].Minutes != first {
		t.Errorf("log minutes = %d, %d, %d", log[0].Minutes, log[1].Minutes, log[2].Minutes)
	}
}

func TestCompletePartRejects(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	id, st := seedPathStep(t, s)
	tests := []struct {
		name    string
		key     string
		minutes int
		want    error
	}{
		{"zero minutes", st.Key, 0, profile.ErrInvalid},
		{"negative minutes", st.Key, -5, profile.ErrInvalid},
		{"over the remaining minutes", st.Key, st.Minutes + 1, profile.ErrInvalid},
		{"unknown key", "nope", 5, store.ErrNotFound},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := s.CompletePart(ctx, id, tc.key, tc.minutes); !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
		})
	}
	if len(kinds(t, s, id)) != 0 {
		t.Errorf("rejected calls were logged: %v", kinds(t, s, id))
	}
	if _, err := s.CompletePart(ctx, id, st.Key, st.Minutes); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CompletePart(ctx, id, st.Key, 1); !errors.Is(err, profile.ErrInvalid) {
		t.Errorf("done step err = %v, want ErrInvalid", err)
	}
}

func TestSetStepStatusLogsStudy(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	id, st := seedPathStep(t, s)
	if _, err := s.CompletePart(ctx, id, st.Key, 15); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStepStatus(ctx, id, st.Key, path.Done); err != nil {
		t.Fatal(err)
	}
	log, _ := s.Store.StudyLog(ctx, id)
	if n := len(log); n != 2 || log[1].Kind != path.StudyDone || log[1].Minutes != st.Minutes-15 {
		t.Fatalf("log = %+v, want done with %d minutes", log, st.Minutes-15)
	}
	if err := s.SetStepStatus(ctx, id, st.Key, path.Skipped); err != nil {
		t.Fatal(err)
	}
	log, _ = s.Store.StudyLog(ctx, id)
	if last := log[len(log)-1]; last.Kind != path.StudySkip || last.Minutes != 0 {
		t.Errorf("last entry = %+v, want skip 0", last)
	}
}

func TestUndoClearsProgress(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	id, st := seedPathStep(t, s)
	if _, err := s.CompletePart(ctx, id, st.Key, 15); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStepStatus(ctx, id, st.Key, path.Done); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStepStatus(ctx, id, st.Key, path.Todo); err != nil {
		t.Fatal(err)
	}
	got, err := s.step(ctx, id, st.Key)
	if err != nil {
		t.Fatal(err)
	}
	if got.DoneMinutes != 0 || got.PartsDone != 0 || got.Status != path.Todo {
		t.Errorf("step after undo = %+v", got)
	}
	if want := []path.StudyKind{path.StudyPart}; !slices.Equal(kinds(t, s, id), want) {
		t.Errorf("log kinds = %v, want %v (part entries stay)", kinds(t, s, id), want)
	}
}

func TestStatusChangesKeepStudyLogConsistent(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	id, st := seedPathStep(t, s)
	if _, err := s.CompletePart(ctx, id, st.Key, 10); err != nil {
		t.Fatal(err)
	}
	// Todo on a step that is already to do keeps its progress.
	if err := s.SetStepStatus(ctx, id, st.Key, path.Todo); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.step(ctx, id, st.Key); got.DoneMinutes != 10 {
		t.Fatalf("progress after todo→todo = %d, want 10", got.DoneMinutes)
	}
	for _, to := range []path.Status{path.Done, path.Skipped, path.Done, path.Done} {
		if err := s.SetStepStatus(ctx, id, st.Key, to); err != nil {
			t.Fatal(err)
		}
	}
	// done → skipped removes the done entry; done again logs exactly one; a
	// repeated done logs nothing.
	want := []path.StudyKind{path.StudyPart, path.StudySkip, path.StudyDone}
	if got := kinds(t, s, id); !slices.Equal(got, want) {
		t.Errorf("log kinds = %v, want %v", got, want)
	}
}

func TestDashboardPlanUsesProgress(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	id, st := seedPathStep(t, s)
	before, err := s.Dashboard(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CompletePart(ctx, id, st.Key, 10); err != nil {
		t.Fatal(err)
	}
	after, err := s.Dashboard(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	total := func(d Dashboard) int {
		n := d.Plan.Today.Minutes
		for _, u := range d.Plan.Upcoming {
			n += u.Minutes
		}
		return n
	}
	if total(after) != total(before)-10 {
		t.Errorf("planned minutes %d -> %d, want 10 less", total(before), total(after))
	}
}

func TestCompletePartConcurrent(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	id, st := seedPathStep(t, s)
	each := st.Minutes/2 + 1 // two calls together exceed the step
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = s.CompletePart(ctx, id, st.Key, each)
		}()
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, profile.ErrInvalid):
			t.Errorf("unexpected error: %v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d calls succeeded, want 1 (%v)", ok, errs)
	}
	if got, _ := s.step(ctx, id, st.Key); got.DoneMinutes != each || got.Status != path.Todo {
		t.Errorf("step = %+v, want %d minutes done and still to do", got, each)
	}
	if want := []path.StudyKind{path.StudyPart}; !slices.Equal(kinds(t, s, id), want) {
		t.Errorf("log kinds = %v, want %v", kinds(t, s, id), want)
	}
}

// shortenStep saves a new path version where key has the given minutes.
func shortenStep(t *testing.T, s *Service, id int64, key string, minutes int) {
	t.Helper()
	ctx := context.Background()
	latest, err := s.Store.LatestPath(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	steps := slices.Clone(latest.Steps)
	for i := range steps {
		if steps[i].Key == key {
			steps[i].Minutes, steps[i].Mode = minutes, path.Shorten
		}
	}
	np := path.Path{ProfileID: id, Source: "rules", Provider: "rules", Steps: steps}
	if err := s.Store.SavePath(ctx, &np, latest.Version); err != nil {
		t.Fatal(err)
	}
}

func TestStepShortenedBelowProgress(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	id, st := seedPathStep(t, s)
	if _, err := s.CompletePart(ctx, id, st.Key, 30); err != nil {
		t.Fatal(err)
	}
	shortenStep(t, s, id, st.Key, 20)
	d, err := s.Dashboard(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if d.HasNext && d.Next.Key == st.Key {
		t.Errorf("Next = %q, want the shortened step skipped", d.Next.Key)
	}
	for _, it := range d.Plan.Today.Items {
		if it.Key == st.Key {
			t.Errorf("shortened step still planned today: %+v", it)
		}
	}
	got, err := s.CompletePart(ctx, id, st.Key, 5)
	if err != nil {
		t.Fatalf("CompletePart on a step with nothing left: %v", err)
	}
	if got.Status != path.Done || got.DoneMinutes != 30 {
		t.Errorf("step = %+v, want done with 30 minutes", got)
	}
	log, _ := s.Store.StudyLog(ctx, id)
	if len(log) != 2 || log[1].Kind != path.StudyDone || log[1].Minutes != 0 {
		t.Errorf("log = %+v, want part then done with 0 minutes", log)
	}
}

func TestFutureActivityDoesNotHideMissedDays(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	s.Demo = true
	id, st := seedPathStep(t, s)
	future := s.Clock().AddDate(5, 0, 0)
	if err := s.Store.LogStudy(ctx, id, path.StudyEntry{Key: st.Key, Kind: path.StudyPart, Minutes: 5, At: future}); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.SetCompletion(ctx, id, path.Completion{Key: "other", Status: path.Skipped, At: future}); err != nil {
		t.Fatal(err)
	}
	if err := s.AdvanceDay(ctx, 2); err != nil {
		t.Fatal(err)
	}
	d, err := s.Dashboard(ctx, id)
	if err != nil || d.Plan.MissedDays != 1 {
		t.Errorf("MissedDays = %d, %v, want 1 (future activity ignored)", d.Plan.MissedDays, err)
	}
}

func TestMissedDaysCountStudyLog(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	s.Demo = true
	id, st := seedPathStep(t, s)
	if _, err := s.CompletePart(ctx, id, st.Key, 10); err != nil {
		t.Fatal(err)
	}
	if err := s.AdvanceDay(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CompletePart(ctx, id, st.Key, 10); err != nil {
		t.Fatal(err)
	}
	if err := s.AdvanceDay(ctx, 1); err != nil {
		t.Fatal(err)
	}
	d, err := s.Dashboard(ctx, id)
	if err != nil || d.Plan.MissedDays != 0 {
		t.Errorf("MissedDays = %d, %v, want 0 after studying yesterday", d.Plan.MissedDays, err)
	}
}

func TestTodayBudgetCountsStudiedMinutes(t *testing.T) {
	tests := []struct {
		name      string
		studied   int
		wantToday int
	}{
		{"budget used up", 20, 0},
		{"half the budget", 10, 10},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			s, _ := newService(t)
			p := phpDev()
			p.DailyMinutes = 20
			id, st := seedPathStepFor(t, s, p)
			if _, err := s.CompletePart(ctx, id, st.Key, tc.studied); err != nil {
				t.Fatal(err)
			}
			d, err := s.Dashboard(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if d.Plan.Today.Minutes != tc.wantToday {
				t.Errorf("today = %d minutes, want %d", d.Plan.Today.Minutes, tc.wantToday)
			}
			tomorrow := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
			if len(d.Plan.Upcoming) == 0 || !d.Plan.Upcoming[0].Date.Equal(tomorrow) {
				t.Errorf("upcoming = %+v, want the next session tomorrow", d.Plan.Upcoming)
			}
			_, cal, err := s.CalendarPlan(ctx, id)
			if err != nil || cal.Today.Minutes != tc.wantToday || !cal.Finish.Equal(d.Plan.Finish) {
				t.Errorf("calendar plan today %d finish %v, want %d and %v (%v)",
					cal.Today.Minutes, cal.Finish, tc.wantToday, d.Plan.Finish, err)
			}
		})
	}
}

func TestRegeneratePlannedFinishUsesProgress(t *testing.T) {
	ctx := context.Background()
	s, _ := newService(t)
	s.Demo = true
	p := phpDev()
	p.DailyMinutes = 20
	id, st := seedPathStepFor(t, s, p)
	if _, err := s.CompletePart(ctx, id, st.Key, 20); err != nil {
		t.Fatal(err)
	}
	if err := s.AdvanceDay(ctx, 1); err != nil {
		t.Fatal(err)
	}
	r, err := s.Regenerate(ctx, id, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	d, err := s.Dashboard(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	const day = "2006-01-02"
	if got, want := r.Path.PlannedFinish.Format(day), d.Plan.Finish.Format(day); got != want {
		t.Errorf("PlannedFinish = %s, want the scheduled finish %s", got, want)
	}
}
