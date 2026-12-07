package journey

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Catlike14/stackbridge/internal/path"
	"github.com/Catlike14/stackbridge/internal/profile"
)

var loc = time.FixedZone("test", 2*3600)

func at(day, hour, min int) time.Time {
	return time.Date(2026, 12, day, hour, min, 0, 0, loc)
}

func entry(kind path.StudyKind, mins int, t time.Time) path.StudyEntry {
	return path.StudyEntry{Key: "k", Kind: kind, Minutes: mins, At: t}
}

func step(key string, skill int, lvl profile.Level, mins int, st path.Status) path.Step {
	s := path.Step{Key: key, SkillID: skill, Level: lvl, BaseMinutes: mins, Minutes: mins, Mode: path.Full, Status: st}
	if st == path.Done {
		s.DoneAt = at(3, 10, 0)
	}
	return s
}

func TestStages(t *testing.T) {
	skip := step("c2", 3, 2, 0, path.Todo)
	skip.Mode = path.Skip
	p := path.Path{Steps: []path.Step{
		step("a1", 1, 1, 30, path.Done),
		step("b1", 2, 2, 30, path.Todo),
		step("a2", 1, 3, 30, path.Done),
		skip,
	}}
	later := step("b2", 2, 3, 30, path.Todo)
	p.Steps = append(p.Steps, later)
	p.Steps[1].DoneMinutes = 10

	tests := []struct {
		name  string
		steps []path.Step
		want  []Stage
	}{
		{"order and states", p.Steps, []Stage{
			{SkillID: 1, Target: 3, State: Cleared, Steps: 2, Finished: 2, Minutes: 60, MinutesDone: 60, ClearedAt: at(3, 10, 0)},
			{SkillID: 2, Target: 3, State: Current, Steps: 2, Finished: 0, Minutes: 60, MinutesDone: 10},
			{SkillID: 3, Target: 2, State: Cleared, Steps: 1, Finished: 1, Minutes: 0},
		}},
		{"all cleared has no current", []path.Step{step("a", 1, 2, 10, path.Done)}, []Stage{
			{SkillID: 1, Target: 2, State: Cleared, Steps: 1, Finished: 1, Minutes: 10, MinutesDone: 10, ClearedAt: at(3, 10, 0)},
		}},
		{"empty", nil, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			j := Build(path.Path{Steps: tc.steps}, nil, nil, at(5, 12, 0))
			if len(j.Stages) != len(tc.want) {
				t.Fatalf("stages = %+v, want %+v", j.Stages, tc.want)
			}
			for i, w := range tc.want {
				if j.Stages[i] != w {
					t.Errorf("stage %d = %+v, want %+v", i, j.Stages[i], w)
				}
			}
		})
	}
}

func TestStreak(t *testing.T) {
	now := at(10, 12, 0)
	tests := []struct {
		name   string
		log    []path.StudyEntry
		streak int
		best   int
	}{
		{"no log", nil, 0, 0},
		{"today and yesterday", []path.StudyEntry{entry(path.StudyPart, 5, at(10, 8, 0)), entry(path.StudyDone, 5, at(9, 8, 0))}, 2, 2},
		{"alive from yesterday", []path.StudyEntry{entry(path.StudyPart, 5, at(9, 8, 0)), entry(path.StudyDone, 5, at(8, 8, 0))}, 2, 2},
		{"two days ago only", []path.StudyEntry{entry(path.StudyPart, 5, at(8, 8, 0))}, 0, 1},
		{"23:59 and 00:01 are two days", []path.StudyEntry{entry(path.StudyPart, 5, at(9, 23, 59)), entry(path.StudyPart, 5, at(10, 0, 1))}, 2, 2},
		{"same day twice is one", []path.StudyEntry{entry(path.StudyPart, 5, at(10, 8, 0)), entry(path.StudyPart, 5, at(10, 9, 0))}, 1, 1},
		{"gap resets, best keeps max", []path.StudyEntry{
			entry(path.StudyPart, 5, at(1, 8, 0)), entry(path.StudyPart, 5, at(2, 8, 0)), entry(path.StudyPart, 5, at(3, 8, 0)),
			entry(path.StudyPart, 5, at(9, 8, 0)),
		}, 1, 3},
		{"skip does not count", []path.StudyEntry{entry(path.StudySkip, 0, at(10, 8, 0))}, 0, 0},
		{"zone matters", []path.StudyEntry{entry(path.StudyPart, 5, time.Date(2026, 12, 9, 23, 30, 0, 0, time.UTC))}, 1, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			j := Build(path.Path{}, nil, tc.log, now)
			if j.Streak != tc.streak || j.BestStreak != tc.best {
				t.Errorf("streak/best = %d/%d, want %d/%d", j.Streak, j.BestStreak, tc.streak, tc.best)
			}
		})
	}
}

func TestMinutesStudied(t *testing.T) {
	log := []path.StudyEntry{entry(path.StudyPart, 10, at(1, 8, 0)), entry(path.StudyDone, 20, at(2, 8, 0)), entry(path.StudySkip, 0, at(3, 8, 0))}
	if j := Build(path.Path{}, nil, log, at(5, 8, 0)); j.MinutesStudied != 30 {
		t.Errorf("MinutesStudied = %d, want 30", j.MinutesStudied)
	}
}

func milestoneMap(j Journey) map[string]Milestone {
	m := map[string]Milestone{}
	for _, x := range j.Milestones {
		m[x.ID] = x
	}
	return m
}

func TestMilestones(t *testing.T) {
	now := at(10, 12, 0)
	three := []path.StudyEntry{
		entry(path.StudyPart, 5, at(8, 9, 0)), entry(path.StudyPart, 5, at(8, 7, 0)),
		entry(path.StudyPart, 5, at(9, 9, 0)), entry(path.StudyDone, 5, at(10, 9, 0)),
	}
	p := path.Path{Steps: []path.Step{step("a", 1, 2, 100, path.Done), step("b", 2, 2, 100, path.Todo)}}
	tests := []struct {
		name string
		p    path.Path
		log  []path.StudyEntry
		want map[string]time.Time // achieved id -> At
	}{
		{"nothing", path.Path{Steps: []path.Step{step("b", 2, 2, 100, path.Todo)}}, nil, map[string]time.Time{}},
		{"first step", path.Path{}, three[:1], map[string]time.Time{"first-step": at(8, 9, 0)}},
		{"streak 3", path.Path{}, three, map[string]time.Time{"first-step": at(8, 7, 0), "streak-3": at(10, 9, 0)}},
		{"first stage and halfway", p, []path.StudyEntry{entry(path.StudyDone, 100, at(3, 10, 0))},
			map[string]time.Time{"first-step": at(3, 10, 0), "first-stage": at(3, 10, 0), "halfway": at(3, 10, 0)}},
		{"finish", path.Path{Steps: []path.Step{step("a", 1, 2, 100, path.Done)}}, []path.StudyEntry{entry(path.StudyDone, 100, at(3, 10, 0))},
			map[string]time.Time{"first-step": at(3, 10, 0), "first-stage": at(3, 10, 0), "halfway": at(3, 10, 0), "finish": at(3, 10, 0)}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			j := Build(tc.p, nil, tc.log, now)
			var ids []string
			for _, m := range j.Milestones {
				ids = append(ids, m.ID)
			}
			if got := strings.Join(ids, ","); got != "first-step,streak-3,streak-7,first-stage,halfway,finish" {
				t.Fatalf("ids = %s", got)
			}
			for _, m := range j.Milestones {
				w, ok := tc.want[m.ID]
				if m.Achieved != ok || (ok && !m.At.Equal(w)) {
					t.Errorf("%s = achieved %v at %v, want %v at %v", m.ID, m.Achieved, m.At, ok, w)
				}
				if m.Title == "" {
					t.Errorf("%s has no title", m.ID)
				}
			}
		})
	}
}

func TestHalfwayCountsOnlyNonSkipMinutes(t *testing.T) {
	skip := step("s", 3, 2, 500, path.Todo)
	skip.Mode = path.Skip
	skip.Status = path.Skipped
	p := path.Path{Steps: []path.Step{step("a", 1, 2, 60, path.Done), step("b", 2, 2, 60, path.Todo), skip}}
	log := []path.StudyEntry{entry(path.StudyDone, 60, at(3, 10, 0))}
	if m := milestoneMap(Build(p, nil, log, at(5, 8, 0)))["halfway"]; !m.Achieved {
		t.Errorf("halfway not achieved: %+v", m)
	}
	p.Steps[0].Status = path.Todo
	if m := milestoneMap(Build(p, nil, nil, at(5, 8, 0)))["halfway"]; m.Achieved {
		t.Errorf("halfway achieved with nothing done")
	}
}

func TestHistory(t *testing.T) {
	v1 := path.Path{Version: 1, Source: "rules", CreatedAt: at(1, 9, 0), Steps: []path.Step{step("a", 1, 2, 30, path.Todo), step("b", 1, 3, 30, path.Todo)}}
	v2steps := []path.Step{step("b", 1, 3, 30, path.Todo), step("c", 2, 2, 30, path.Todo), step("d", 2, 3, 30, path.Todo)}
	v2steps[1].BaseMinutes = 75
	v2steps[1].Minutes = 30
	v2 := path.Path{Version: 2, Source: "ai", Provider: "claude-cli", CreatedAt: at(2, 9, 0), Steps: v2steps}
	log := []path.StudyEntry{
		{Key: "b", Kind: path.StudyDone, Minutes: 30, At: at(3, 9, 0)},
		{Key: "b", Kind: path.StudyPart, Minutes: 10, At: at(2, 20, 0)},
	}
	latest := v2
	latest.Steps = append([]path.Step(nil), v2.Steps...)
	latest.Steps[0].Status = path.Done
	latest.Steps[0].DoneAt = at(3, 9, 0)
	j := Build(latest, []path.Path{v2, v1}, log, at(4, 9, 0))

	for i := 1; i < len(j.History); i++ {
		if j.History[i].At.After(j.History[i-1].At) {
			t.Errorf("history not newest first at %d: %+v", i, j.History)
		}
	}
	var versions []Event
	var done, stage int
	for _, e := range j.History {
		switch e.Kind {
		case "version":
			versions = append(versions, e)
		case "done":
			done++
			if e.SkillID != 1 {
				t.Errorf("done SkillID = %d, want 1", e.SkillID)
			}
		case "stage":
			stage++
			if e.SkillID != 1 {
				t.Errorf("stage SkillID = %d", e.SkillID)
			}
		}
	}
	if done != 1 || stage != 1 {
		t.Errorf("done=%d stage=%d, want 1/1", done, stage)
	}
	if len(versions) != 2 {
		t.Fatalf("versions = %+v", versions)
	}
	if versions[0].Version != 2 || versions[0].Text != "+2 −1 · saved 45 min · AI (claude-cli)" {
		t.Errorf("v2 event = %+v", versions[0])
	}
	if versions[1].Version != 1 || versions[1].Text != "+2 −0 · saved 0 min · rules" {
		t.Errorf("v1 event = %+v", versions[1])
	}
}

func TestHistoryCap(t *testing.T) {
	var log []path.StudyEntry
	for i := range 80 {
		log = append(log, path.StudyEntry{Key: fmt.Sprint("k", i), Kind: path.StudyDone, Minutes: 5, At: at(1, 0, 0).Add(time.Duration(i) * time.Minute)})
	}
	j := Build(path.Path{}, nil, log, at(5, 8, 0))
	if len(j.History) != 50 {
		t.Fatalf("len = %d, want 50", len(j.History))
	}
	if !j.History[0].At.After(j.History[49].At) {
		t.Errorf("not newest first")
	}
}
