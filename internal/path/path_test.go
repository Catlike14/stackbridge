package path_test

import (
	"testing"

	"github.com/Catlike14/stackbridge/internal/catalog"
	"github.com/Catlike14/stackbridge/internal/gap"
	"github.com/Catlike14/stackbridge/internal/path"
	"github.com/Catlike14/stackbridge/internal/profile"
	"github.com/Catlike14/stackbridge/internal/skillgraph"
)

func setup(t *testing.T) (*skillgraph.Graph, *catalog.Catalog) {
	t.Helper()
	g, err := skillgraph.Default()
	if err != nil {
		t.Fatalf("Default: %v", err)
	}
	c, err := catalog.Load(g)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return g, c
}

func TestBuildPHPToGo(t *testing.T) {
	g, c := setup(t)
	goal, ok := c.Goal("go-backend")
	if !ok {
		t.Fatal("goal go-backend not found")
	}
	p := profile.Profile{Skills: []profile.SkillLevel{
		{SkillID: 1, Level: 4}, {SkillID: 92, Level: 3}, {SkillID: 233, Level: 4},
	}}
	gaps := gap.Analyze(p, goal.Requires, gap.Overrides{}, g)
	steps := path.Build(gaps, c)
	if len(steps) == 0 {
		t.Fatal("no steps")
	}
	if steps[0].Key != "go-toolchain-modules" {
		t.Errorf("first step = %q, want go-toolchain-modules", steps[0].Key)
	}
	pos := map[string]int{}
	for i, s := range steps {
		if _, dup := pos[s.Key]; dup {
			t.Errorf("duplicate key %q", s.Key)
		}
		pos[s.Key] = i
		if s.Mode != path.Full || s.Status != path.Todo || s.Minutes != s.BaseMinutes {
			t.Errorf("step %q has bad defaults: %+v", s.Key, s)
		}
	}
	for i, s := range steps {
		for _, r := range s.Requires {
			if j, ok := pos[r]; ok && j >= i {
				t.Errorf("step %q precedes its prerequisite %q", s.Key, r)
			}
		}
	}
}

func TestBuildGenericSteps(t *testing.T) {
	_, c := setup(t)
	gaps := []gap.Gap{{SkillID: 19, Name: "Redis", Current: 0, Target: 2}}
	steps := path.Build(gaps, c)
	if len(steps) != 2 {
		t.Fatalf("got %d steps, want 2", len(steps))
	}
	if steps[0].Key != "skill-19-l1" || steps[1].Key != "skill-19-l2" {
		t.Errorf("keys = %q, %q", steps[0].Key, steps[1].Key)
	}
	if steps[0].Title != "Redis: reach Novice" || steps[1].Title != "Redis: reach Beginner" {
		t.Errorf("titles = %q, %q", steps[0].Title, steps[1].Title)
	}
	if steps[0].BaseMinutes != 45 || steps[0].SkillID != 19 {
		t.Errorf("bad generic step: %+v", steps[0])
	}
}

func TestBuildNoGaps(t *testing.T) {
	_, c := setup(t)
	steps := path.Build(nil, c)
	if len(steps) != 0 {
		t.Fatalf("got %d steps", len(steps))
	}
	if _, ok := path.Next(steps); ok {
		t.Error("Next on empty path should be false")
	}
	if r, p, s := path.Totals(steps); r != 0 || p != 0 || s != 0 {
		t.Errorf("Totals = %d %d %d", r, p, s)
	}
}

func TestBuildFillsLevelsNoTopicCovers(t *testing.T) {
	g, c := setup(t)
	const goID = 52
	gaps := []gap.Gap{{SkillID: goID, Name: "Go", Current: 0, Target: 5}}
	steps := path.Build(gaps, c)
	have := map[int]bool{}
	keys := map[string]bool{}
	for _, s := range steps {
		have[int(s.Level)] = true
		if keys[s.Key] {
			t.Errorf("duplicate key %q", s.Key)
		}
		keys[s.Key] = true
	}
	for l := 1; l <= 5; l++ {
		if !have[l] {
			t.Errorf("no step reaches level %d: %v", l, steps)
		}
	}
	if !keys[path.GenericKey(goID, 5)] {
		t.Errorf("missing %s", path.GenericKey(goID, 5))
	}
	_ = g
	// A level a topic already covers gets no generic step.
	for _, s := range steps {
		if s.Level == 1 && s.Key == path.GenericKey(goID, 1) {
			t.Errorf("generic step for a covered level: %s", s.Key)
		}
	}
	// Building twice gives the same keys (stable).
	again := path.Build(gaps, c)
	if len(again) != len(steps) {
		t.Fatal("unstable length")
	}
	for i := range steps {
		if steps[i].Key != again[i].Key {
			t.Errorf("unstable key at %d", i)
		}
	}
}

func TestBuildGenericStepPrecedesHigherTopics(t *testing.T) {
	_, c := setup(t)
	const k8sID = 88
	steps := path.Build([]gap.Gap{{SkillID: k8sID, Name: "Kubernetes", Current: 0, Target: 2}}, c)
	pos := map[string]int{}
	for i, s := range steps {
		pos[s.Key] = i
	}
	gen, ok := pos[path.GenericKey(k8sID, 1)]
	if !ok {
		t.Fatalf("no generic level-1 step: %v", steps)
	}
	for _, s := range steps {
		if s.Level > 1 && pos[s.Key] < gen {
			t.Errorf("%s (level %d) precedes %s", s.Key, s.Level, path.GenericKey(k8sID, 1))
		}
	}
	// Reorder must reject putting a level-2 topic first.
	order := make([]string, 0, len(steps))
	for _, s := range steps {
		if s.Level > 1 {
			order = append(order, s.Key)
		}
	}
	order = append(order, path.GenericKey(k8sID, 1))
	if _, err := path.Reorder(steps, order); err == nil {
		t.Error("Reorder accepted a level-2 topic before the generic level-1 step")
	}
}
