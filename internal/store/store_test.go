package store

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/Catlike14/stackbridge/internal/agent"
	"github.com/Catlike14/stackbridge/internal/catalog"
	"github.com/Catlike14/stackbridge/internal/gap"
	"github.com/Catlike14/stackbridge/internal/path"
	"github.com/Catlike14/stackbridge/internal/profile"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func newProfile(t *testing.T, s *Store) profile.Profile {
	t.Helper()
	p := profile.Profile{
		Name: "Ada", YearsExperience: 5, HomeSkillID: 2, DailyMinutes: 60,
		Goal:   profile.Goal{Kind: profile.GoalRole, Text: "backend engineer"},
		Skills: []profile.SkillLevel{{SkillID: 9, Level: 3}, {SkillID: 2, Level: 4}},
	}
	if err := s.CreateProfile(context.Background(), &p); err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	return p
}

func TestProfileRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	p := newProfile(t, s)
	if p.ID == 0 || p.CreatedAt.IsZero() {
		t.Fatalf("ID/CreatedAt not set: %+v", p)
	}
	got, err := s.Profile(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := p
	want.Skills = []profile.SkillLevel{{SkillID: 2, Level: 4}, {SkillID: 9, Level: 3}}
	if !got.CreatedAt.Equal(want.CreatedAt) {
		t.Errorf("CreatedAt = %v, want %v", got.CreatedAt, want.CreatedAt)
	}
	got.CreatedAt, want.CreatedAt = time.Time{}, time.Time{}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}

	p.Name = "Grace"
	p.Skills = []profile.SkillLevel{{SkillID: 5, Level: 1}}
	if err := s.UpdateProfile(ctx, p); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Profile(ctx, p.ID)
	if got.Name != "Grace" || len(got.Skills) != 1 || got.Skills[0].SkillID != 5 {
		t.Errorf("after update: %+v", got)
	}
	all, err := s.Profiles(ctx)
	if err != nil || len(all) != 1 || len(all[0].Skills) != 1 {
		t.Errorf("Profiles = %+v, %v", all, err)
	}

	reqs := []catalog.Requirement{{SkillID: 7, Level: 4}, {SkillID: 3, Level: 2}}
	if err := s.SetRequirements(ctx, p.ID, reqs); err != nil {
		t.Fatal(err)
	}
	if gr, _ := s.Requirements(ctx, p.ID); !reflect.DeepEqual(gr, reqs) {
		t.Errorf("Requirements = %v, want %v", gr, reqs)
	}
	ov := gap.Overrides{Add: []catalog.Requirement{{SkillID: 8, Level: 3}}, Remove: []int{6, 4}}
	if err := s.SetOverrides(ctx, p.ID, ov); err != nil {
		t.Fatal(err)
	}
	wantOv := gap.Overrides{Add: ov.Add, Remove: []int{4, 6}}
	if go1, _ := s.Overrides(ctx, p.ID); !reflect.DeepEqual(go1, wantOv) {
		t.Errorf("Overrides = %+v, want %+v", go1, wantOv)
	}
}

func TestProfileNotFound(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	if _, err := s.Profile(ctx, 42); !errors.Is(err, ErrNotFound) {
		t.Errorf("Profile err = %v", err)
	}
	if err := s.UpdateProfile(ctx, profile.Profile{ID: 42}); !errors.Is(err, ErrNotFound) {
		t.Errorf("UpdateProfile err = %v", err)
	}
	p := newProfile(t, s)
	if _, err := s.LatestPath(ctx, p.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("LatestPath err = %v", err)
	}
	if _, err := s.PathVersion(ctx, p.ID, 3); !errors.Is(err, ErrNotFound) {
		t.Errorf("PathVersion err = %v", err)
	}
}

func steps(keys ...string) []path.Step {
	var out []path.Step
	for i, k := range keys {
		st := path.Step{Key: k, SkillID: i + 1, Title: "T " + k, Level: 2, BaseMinutes: 60, Minutes: 30,
			Mode: path.Shorten, Reason: "r", EvidenceSkillID: 2, Resource: "https://example.com",
			StackSpecific: i%2 == 0, Status: path.Todo}
		if i > 0 {
			st.Requires = []string{keys[i-1]}
		}
		out = append(out, st)
	}
	return out
}

func TestSavePathVersions(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	p := newProfile(t, s)
	finish := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	v1 := path.Path{ProfileID: p.ID, Source: "rules", Provider: "none", Steps: steps("a", "b"), PlannedFinish: finish}
	if err := s.SavePath(ctx, &v1, 0); err != nil {
		t.Fatal(err)
	}
	if v1.Version != 1 || v1.ID == 0 || v1.CreatedAt.IsZero() {
		t.Fatalf("v1 = %+v", v1)
	}
	v2 := path.Path{ProfileID: p.ID, Source: "ai", Provider: "claude", Steps: steps("a")}
	if err := s.SavePath(ctx, &v2, 1); err != nil || v2.Version != 2 {
		t.Fatalf("v2 = %+v, %v", v2, err)
	}
	stale := path.Path{ProfileID: p.ID, Steps: steps("a")}
	if err := s.SavePath(ctx, &stale, 1); !errors.Is(err, ErrStale) {
		t.Errorf("err = %v, want ErrStale", err)
	}
	got, err := s.PathVersion(ctx, p.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got.Source != "rules" || !got.PlannedFinish.Equal(finish) || !reflect.DeepEqual(got.Steps, v1.Steps) {
		t.Errorf("PathVersion(1) = %+v\nwant steps %+v", got, v1.Steps)
	}
	latest, err := s.LatestPath(ctx, p.ID)
	if err != nil || latest.Version != 2 || !latest.PlannedFinish.IsZero() {
		t.Errorf("LatestPath = %+v, %v", latest, err)
	}
}

func TestCompletionsSurviveGapRemoval(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	p := newProfile(t, s)
	save := func(base int, keys ...string) {
		t.Helper()
		pp := path.Path{ProfileID: p.ID, Source: "rules", Provider: "none", Steps: steps(keys...)}
		if err := s.SavePath(ctx, &pp, base); err != nil {
			t.Fatal(err)
		}
	}
	save(0, "K", "L")
	at := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := s.SetCompletion(ctx, p.ID, path.Completion{Key: "K", Status: path.Done, At: at}); err != nil {
		t.Fatal(err)
	}
	save(1, "L")
	save(2, "K", "L")
	latest, err := s.LatestPath(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if latest.Steps[0].Status != path.Done || !latest.Steps[0].DoneAt.Equal(at) {
		t.Errorf("K = %+v, want done", latest.Steps[0])
	}
	if err := s.SetCompletion(ctx, p.ID, path.Completion{Key: "K", Status: path.Todo}); err != nil {
		t.Fatal(err)
	}
	if cs, _ := s.Completions(ctx, p.ID); len(cs) != 0 {
		t.Errorf("completions = %v, want none", cs)
	}
}

func TestRunsNewestFirst(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	base := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, f := range []string{"goal", "coach", "debate"} {
		err := s.RecordRun(ctx, agent.Run{Feature: f, Provider: "claude", Outcome: agent.OK,
			Latency: time.Duration(i+1) * time.Second, At: base.Add(time.Duration(i) * time.Minute)})
		if err != nil {
			t.Fatal(err)
		}
	}
	runs, err := s.Runs(ctx, 2)
	if err != nil || len(runs) != 2 {
		t.Fatalf("Runs = %v, %v", runs, err)
	}
	if runs[0].Feature != "debate" || runs[1].Feature != "coach" || runs[0].Latency != 3*time.Second || runs[0].Outcome != agent.OK {
		t.Errorf("runs = %+v", runs)
	}
}

func TestRunsTokensRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	err := s.RecordRun(ctx, agent.Run{Feature: "goal", Provider: "p", Outcome: agent.OK,
		Usage: agent.Usage{InputTokens: 10, OutputTokens: 20}, At: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	runs, err := s.Runs(ctx, 1)
	if err != nil || len(runs) != 1 {
		t.Fatalf("Runs = %v, %v", runs, err)
	}
	if runs[0].Usage != (agent.Usage{InputTokens: 10, OutputTokens: 20}) {
		t.Errorf("usage = %+v", runs[0].Usage)
	}
}

func TestSettings(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	if v, err := s.Setting(ctx, "k"); err != nil || v != "" {
		t.Errorf("absent = %q, %v", v, err)
	}
	for _, v := range []string{"one", "two"} {
		if err := s.SetSetting(ctx, "k", v); err != nil {
			t.Fatal(err)
		}
	}
	if v, _ := s.Setting(ctx, "k"); v != "two" {
		t.Errorf("Setting = %q", v)
	}
}

func TestSavePathConcurrent(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	p := newProfile(t, s)
	const n = 8
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pp := path.Path{ProfileID: p.ID, Source: "rules", Provider: "none", Steps: steps("a")}
			errs[i] = s.SavePath(ctx, &pp, 0)
		}()
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, ErrStale):
			t.Errorf("unexpected error: %v", err)
		}
	}
	if ok != 1 {
		t.Errorf("%d saves succeeded, want 1", ok)
	}
}

func TestUnknownProfileWrites(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	if err := s.SetRequirements(ctx, 99, []catalog.Requirement{{SkillID: 1, Level: 1}}); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetRequirements err = %v", err)
	}
	if err := s.SetCompletion(ctx, 99, path.Completion{Key: "k", Status: path.Done, At: time.Now()}); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetCompletion err = %v", err)
	}
	pp := path.Path{ProfileID: 99}
	if err := s.SavePath(ctx, &pp, 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("SavePath err = %v", err)
	}
}

func TestRunsOrderIgnoresTrailingZeros(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	base := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, at := range []time.Time{base.Add(500 * time.Millisecond), base.Add(time.Second)} {
		if err := s.RecordRun(ctx, agent.Run{Feature: string(rune('a' + i)), At: at}); err != nil {
			t.Fatal(err)
		}
	}
	runs, _ := s.Runs(ctx, 10)
	if len(runs) != 2 || runs[0].Feature != "b" || !runs[1].At.Equal(base.Add(500*time.Millisecond)) {
		t.Errorf("runs = %+v", runs)
	}
}

func TestSetGoalIsAtomicAndKeepsSkills(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	p := newProfile(t, s)
	reqs := []catalog.Requirement{{SkillID: 52, Level: 3}, {SkillID: 13, Level: 2}}
	goal := profile.Goal{Kind: profile.GoalStack, Text: "Go backend"}
	if err := s.SetGoal(ctx, p.ID, goal, reqs); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Profile(ctx, p.ID)
	if got.Goal != goal || got.Name != p.Name || len(got.Skills) != 2 {
		t.Errorf("profile after SetGoal = %+v", got)
	}
	if r, _ := s.Requirements(ctx, p.ID); !reflect.DeepEqual(r, reqs) {
		t.Errorf("requirements = %v", r)
	}
	if err := s.SetGoal(ctx, 4242, goal, reqs); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown profile: err = %v, want ErrNotFound", err)
	}
	if r, _ := s.Requirements(ctx, 4242); len(r) != 0 {
		t.Errorf("requirements saved for a missing profile: %v", r)
	}
}

func TestUpdateProfileKeepsStoredGoal(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	p := newProfile(t, s)
	want := p.Goal
	p.Goal = profile.Goal{Kind: profile.GoalStack, Text: "something else"}
	p.Name = "Grace"
	if err := s.UpdateProfile(ctx, p); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Profile(ctx, p.ID)
	if got.Goal != want || got.Name != "Grace" {
		t.Errorf("goal = %+v name = %q, want goal %+v kept", got.Goal, got.Name, want)
	}
}

func TestOverrideUpsertAndDelete(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	p := newProfile(t, s)
	if err := s.AddOverride(ctx, p.ID, catalog.Requirement{SkillID: 13, Level: 2}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddOverride(ctx, p.ID, catalog.Requirement{SkillID: 13, Level: 4}); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveOverride(ctx, p.ID, 7); err != nil {
		t.Fatal(err)
	}
	ov, _ := s.Overrides(ctx, p.ID)
	if !reflect.DeepEqual(ov.Add, []catalog.Requirement{{SkillID: 13, Level: 4}}) || !reflect.DeepEqual(ov.Remove, []int{7}) {
		t.Fatalf("overrides = %+v", ov)
	}
	// Add and remove of one skill stay disjoint.
	if err := s.RemoveOverride(ctx, p.ID, 13); err != nil {
		t.Fatal(err)
	}
	if err := s.AddOverride(ctx, p.ID, catalog.Requirement{SkillID: 7, Level: 1}); err != nil {
		t.Fatal(err)
	}
	ov, _ = s.Overrides(ctx, p.ID)
	if !reflect.DeepEqual(ov.Add, []catalog.Requirement{{SkillID: 7, Level: 1}}) || !reflect.DeepEqual(ov.Remove, []int{13}) {
		t.Fatalf("overrides = %+v", ov)
	}
}

func TestConcurrentOverridesDoNotLoseUpdates(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	p := newProfile(t, s)
	var wg sync.WaitGroup
	for id := 100; id < 120; id++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var err error
			if id%2 == 0 {
				err = s.AddOverride(ctx, p.ID, catalog.Requirement{SkillID: id, Level: 3})
			} else {
				err = s.RemoveOverride(ctx, p.ID, id)
			}
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	ov, err := s.Overrides(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.Add) != 10 || len(ov.Remove) != 10 {
		t.Fatalf("lost updates: add=%d remove=%d, want 10 and 10", len(ov.Add), len(ov.Remove))
	}
}

func TestInitSetting(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	for _, tc := range []struct{ try, want string }{{"first", "first"}, {"second", "first"}} {
		got, err := s.InitSetting(ctx, "init", tc.try)
		if err != nil || got != tc.want {
			t.Errorf("InitSetting(%q) = %q, %v; want %q", tc.try, got, err, tc.want)
		}
	}
	if v, _ := s.Setting(ctx, "init"); v != "first" {
		t.Errorf("Setting = %q", v)
	}
}
