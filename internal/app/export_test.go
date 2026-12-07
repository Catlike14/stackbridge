package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Catlike14/stackbridge/internal/path"
	"github.com/Catlike14/stackbridge/internal/profile"
	"github.com/Catlike14/stackbridge/internal/store"
)

// seededProfile creates a profile with a goal, an override, a path and two completions.
func seededProfile(t *testing.T, s *Service) int64 {
	t.Helper()
	ctx := context.Background()
	id := mustCreate(t, s, phpDev())
	if _, err := s.SetGoal(ctx, id, profile.Goal{Kind: profile.GoalStack, Text: "Go backend"}, "go-backend"); err != nil {
		t.Fatal(err)
	}
	if err := s.AddGap(ctx, id, skDocker, profile.Intermediate); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Regenerate(ctx, id, 0, false); err != nil {
		t.Fatal(err)
	}
	d, err := s.Dashboard(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetStepStatus(ctx, id, d.Path.Steps[0].Key, path.Done); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStepStatus(ctx, id, d.Path.Steps[1].Key, path.Skipped); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestExportImportRoundTrip(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	id := seededProfile(t, s)
	e, err := s.Export(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	// The export must survive a JSON round trip, as it does over the API.
	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	var back Export
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	newID, err := s.Import(ctx, back)
	if err != nil {
		t.Fatal(err)
	}
	if newID == id {
		t.Fatal("import reused the id")
	}
	a, err := s.Dashboard(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Dashboard(ctx, newID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(a.Gaps, b.Gaps) {
		t.Errorf("gaps differ:\n%v\n%v", a.Gaps, b.Gaps)
	}
	if !reflect.DeepEqual(a.Requirements, b.Requirements) {
		t.Errorf("requirements differ")
	}
	if b.Path.Version != 1 || len(a.Path.Steps) == 0 || !reflect.DeepEqual(a.Path.Steps, b.Path.Steps) {
		t.Errorf("steps differ (version %d):\n%v\n%v", b.Path.Version, a.Path.Steps, b.Path.Steps)
	}
	if a.Profile.Name != b.Profile.Name || a.Profile.Goal != b.Profile.Goal ||
		!reflect.DeepEqual(a.Profile.Skills, b.Profile.Skills) {
		t.Errorf("profile differs: %+v vs %+v", a.Profile, b.Profile)
	}
	if !reflect.DeepEqual(mustOv(t, s, id), mustOv(t, s, newID)) {
		t.Errorf("overrides differ")
	}
	done := func(d Dashboard) (n int) {
		for _, st := range d.Path.Steps {
			if st.Status != path.Todo {
				n++
			}
		}
		return n
	}
	if done(a) != 2 || done(b) != 2 {
		t.Errorf("done steps %d and %d, want 2", done(a), done(b))
	}
}

func TestExportWithoutPath(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	id := mustCreate(t, s, phpDev())
	e, err := s.Export(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if e.Path != nil {
		t.Fatal("path exported for a profile without one")
	}
	newID, err := s.Import(ctx, e)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.LatestPath(ctx, newID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("LatestPath = %v, want ErrNotFound", err)
	}
	if _, err := s.Export(ctx, 999); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Export of unknown = %v", err)
	}
}

func TestImportRejects(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	id := seededProfile(t, s)
	base, err := s.Export(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	clone := func(mut func(*Export)) Export {
		raw, _ := json.Marshal(base)
		var e Export
		_ = json.Unmarshal(raw, &e)
		mut(&e)
		return e
	}
	tests := []struct {
		name string
		mut  func(*Export)
	}{
		{"wrong version", func(e *Export) { e.FormatVersion = 2 }},
		{"unknown skill", func(e *Export) { e.Profile.Skills[0].SkillID = 99999 }},
		{"invalid level", func(e *Export) { e.Profile.Skills[0].Level = 9 }},
		{"unknown requirement skill", func(e *Export) { e.Requirements[0].SkillID = 99999 }},
		{"bad requirement level", func(e *Export) { e.Requirements[0].Level = 0 }},
		{"unknown override skill", func(e *Export) { e.Overrides.Remove = append(e.Overrides.Remove, 99999) }},
		{"unknown requires key", func(e *Export) { e.Path.Steps[1].Requires = []string{"nope"} }},
		{"duplicate step key", func(e *Export) { e.Path.Steps[1].Key = e.Path.Steps[0].Key }},
		{"empty step key", func(e *Export) { e.Path.Steps[0].Key = "" }},
		{"bad step mode", func(e *Export) { e.Path.Steps[0].Mode = "weird" }},
		{"bad step skill", func(e *Export) { e.Path.Steps[0].SkillID = 99999 }},
		{"bad completion status", func(e *Export) { e.Completions[0].Status = "todo" }},
		{"invalid profile", func(e *Export) { e.Profile.Name = " " }},
		{"negative minutes", func(e *Export) { e.Path.Steps[0].Minutes = -1 }},
		{"negative base minutes", func(e *Export) { e.Path.Steps[0].BaseMinutes = -5 }},
		{"huge minutes", func(e *Export) { e.Path.Steps[0].Minutes = 2000000000 }},
		{"huge base minutes", func(e *Export) { e.Path.Steps[0].BaseMinutes = maxStepMinutes + 1 }},
		{"daily minutes too high", func(e *Export) { e.Profile.DailyMinutes = 241 }},
		{"daily minutes too low", func(e *Export) { e.Profile.DailyMinutes = 4 }},
		{"long name", func(e *Export) { e.Profile.Name = strings.Repeat("n", maxNameLen+1) }},
		{"long goal text", func(e *Export) { e.Profile.Goal.Text = strings.Repeat("g", maxTextLen+1) }},
		{"long step title", func(e *Export) { e.Path.Steps[0].Title = strings.Repeat("t", maxNameLen+1) }},
		{"long step key", func(e *Export) { e.Path.Steps[0].Key = strings.Repeat("k", maxNameLen+1) }},
		{"long step reason", func(e *Export) { e.Path.Steps[0].Reason = strings.Repeat("r", maxTextLen+1) }},
		{"long resource", func(e *Export) { e.Path.Steps[0].Resource = "https://x.io/" + strings.Repeat("r", maxTextLen) }},
		{"long source", func(e *Export) { e.Path.Source = strings.Repeat("s", maxNameLen+1) }},
		{"long provider", func(e *Export) { e.Path.Provider = strings.Repeat("p", maxNameLen+1) }},
		{"long completion key", func(e *Export) { e.Completions[0].Key = strings.Repeat("k", maxNameLen+1) }},
		{"too many requires", func(e *Export) {
			for i := 0; i <= maxRequires; i++ {
				e.Path.Steps[0].Requires = append(e.Path.Steps[0].Requires, fmt.Sprintf("gen-5-%d", i+1))
			}
		}},
		{"self require", func(e *Export) { e.Path.Steps[0].Requires = []string{e.Path.Steps[0].Key} }},
		{"loose gen key", func(e *Export) { e.Path.Steps[0].Requires = []string{"gen-<script>"} }},
		{"loose skill key", func(e *Export) { e.Path.Steps[0].Requires = []string{"skill-x y"} }},
		{"gen key trailing junk", func(e *Export) { e.Path.Steps[0].Requires = []string{"gen-5-1-2"} }},
		{"2-cycle", func(e *Export) {
			a, b := &e.Path.Steps[0], &e.Path.Steps[1]
			a.Requires, b.Requires = []string{b.Key}, []string{a.Key}
		}},
		{"3-cycle", func(e *Export) {
			a, b, c := &e.Path.Steps[0], &e.Path.Steps[1], &e.Path.Steps[2]
			a.Requires, b.Requires, c.Requires = []string{b.Key}, []string{c.Key}, []string{a.Key}
		}},
		{"junk completion key", func(e *Export) { e.Completions[0].Key = "not-a-known-key" }},
		{"bad gen hex", func(e *Export) { e.Path.Steps[0].Requires = []string{"gen-5-ABCDEF12"} }},
		{"short gen hex", func(e *Export) { e.Path.Steps[0].Requires = []string{"gen-5-abcdef1"} }},
		{"too many skills", func(e *Export) {
			e.Profile.Skills = nil
			for i := 0; i <= maxListLen; i++ {
				e.Profile.Skills = append(e.Profile.Skills, ExportSkillLevel{SkillID: i + 1, Level: 1})
			}
		}},
		{"too many requirements", func(e *Export) {
			e.Requirements = nil
			for i := 0; i <= maxListLen; i++ {
				e.Requirements = append(e.Requirements, ExportSkillLevel{SkillID: skDocker, Level: 1})
			}
		}},
		{"too many override adds", func(e *Export) {
			e.Overrides.Add = nil
			for i := 0; i <= maxListLen; i++ {
				e.Overrides.Add = append(e.Overrides.Add, ExportSkillLevel{SkillID: skDocker, Level: 1})
			}
		}},
		{"too many override removes", func(e *Export) {
			e.Overrides.Remove = make([]int, maxListLen+1)
			for i := range e.Overrides.Remove {
				e.Overrides.Remove[i] = skDocker
			}
		}},
		{"too many progress", func(e *Export) {
			e.Progress = nil
			for i := 0; i <= maxProgress; i++ {
				e.Progress = append(e.Progress, ExportProgress{Key: fmt.Sprintf("k%d", i), Minutes: 5, Parts: 1})
			}
		}},
		{"too many study log", func(e *Export) {
			e.StudyLog = make([]ExportStudyEntry, maxStudyLog+1)
			for i := range e.StudyLog {
				e.StudyLog[i] = ExportStudyEntry{Key: "k", Kind: path.StudyPart, Minutes: 5}
			}
		}},
		{"unknown study kind", func(e *Export) {
			e.StudyLog = []ExportStudyEntry{{Key: "k", Kind: "nap", Minutes: 5}}
		}},
		{"negative study minutes", func(e *Export) {
			e.StudyLog = []ExportStudyEntry{{Key: "k", Kind: path.StudyPart, Minutes: -5}}
		}},
		{"study entry without time", func(e *Export) {
			e.StudyLog = []ExportStudyEntry{{Key: "k", Kind: path.StudyPart, Minutes: 5}}
		}},
		{"study entry in the future", func(e *Export) {
			e.StudyLog = []ExportStudyEntry{{Key: "k", Kind: path.StudyPart, Minutes: 5, At: time.Now().AddDate(1, 0, 0)}}
		}},
		{"negative progress minutes", func(e *Export) {
			e.Progress = []ExportProgress{{Key: "k", Minutes: -5, Parts: 1}}
		}},
		{"duplicate progress key", func(e *Export) {
			e.Progress = []ExportProgress{{Key: "k", Minutes: 5, Parts: 1}, {Key: "k", Minutes: 5, Parts: 1}}
		}},
		{"bad study time", func(e *Export) { e.Profile.StudyTime = "25:00" }},
		{"too many completions", func(e *Export) {
			e.Completions = nil
			for i := 0; i <= maxListLen; i++ {
				e.Completions = append(e.Completions, ExportCompletion{Key: fmt.Sprintf("k%d", i), Status: path.Done})
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := s.Import(ctx, clone(tt.mut))
			if !errors.Is(err, profile.ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
			ps, err := s.Profiles(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(ps) != 1 {
				t.Errorf("%d profiles after a rejected import, want 1", len(ps))
			}
		})
	}
}

func TestDeleteProfile(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	id := seededProfile(t, s)
	other := mustCreate(t, s, phpDev())
	if err := s.DeleteProfile(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteProfile(ctx, id); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("second delete = %v, want ErrNotFound", err)
	}
	if _, err := s.Dashboard(ctx, id); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Dashboard after delete = %v", err)
	}
	if r, _ := s.Store.Requirements(ctx, id); len(r) != 0 {
		t.Errorf("requirements kept: %v", r)
	}
	if ov, _ := s.Store.Overrides(ctx, id); len(ov.Add)+len(ov.Remove) != 0 {
		t.Errorf("overrides kept: %v", ov)
	}
	if cs, _ := s.Store.Completions(ctx, id); len(cs) != 0 {
		t.Errorf("completions kept: %v", cs)
	}
	if _, err := s.Store.LatestPath(ctx, id); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("path kept: %v", err)
	}
	if _, err := s.Profile(ctx, other); err != nil {
		t.Errorf("other profile gone: %v", err)
	}
}

// A built path keeps prerequisites that are not part of it; they must import.
func TestImportKeepsOutOfPathPrerequisites(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	id := seededProfile(t, s)
	e, err := s.Export(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	e.Path.Steps[0].Requires = []string{"go-toolchain-modules-not-here"}
	if _, err := s.Import(ctx, e); !errors.Is(err, profile.ErrInvalid) {
		t.Fatalf("junk key: %v", err)
	}
	top, ok := s.Catalog.Topic(e.Path.Steps[0].Key)
	if !ok {
		t.Skip("first step is not a curriculum topic")
	}
	e.Path.Steps[0].Requires = append([]string(nil), top.Requires...)
	e.Path.Steps[0].Requires = append(e.Path.Steps[0].Requires, "skill-5-l2", "gen-5-1")
	if _, err := s.Import(ctx, e); err != nil {
		t.Fatalf("catalog and generated keys: %v", err)
	}
}

// A late failure (valid skills, bad step) must leave no profile rows behind.
func TestImportLateFailureWritesNothing(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	id := seededProfile(t, s)
	e, err := s.Export(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	e.Path.Steps[len(e.Path.Steps)-1].Mode = "weird"
	before, _ := s.Profiles(ctx)
	if _, err := s.Import(ctx, e); !errors.Is(err, profile.ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
	after, _ := s.Profiles(ctx)
	if len(before) != len(after) {
		t.Errorf("profiles %d -> %d", len(before), len(after))
	}
}

func TestImportSanitizesResources(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	id := seededProfile(t, s)
	e, err := s.Export(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	var topicIdx = -1
	for i, st := range e.Path.Steps {
		if _, ok := s.Catalog.Topic(st.Key); ok {
			topicIdx = i
			break
		}
	}
	if topicIdx < 0 {
		t.Skip("no curriculum step")
	}
	top, _ := s.Catalog.Topic(e.Path.Steps[topicIdx].Key)
	e.Path.Steps[topicIdx].Resource = "https://evil.example/x"
	e.Path.Steps = append(e.Path.Steps,
		ExportStep{Key: "gen-5-1", SkillID: skDocker, Title: "ok", Level: 1, Mode: path.Full, Resource: "https://good.example/x"},
		ExportStep{Key: "gen-5-2", SkillID: skDocker, Title: "http", Level: 1, Mode: path.Full, Resource: "http://x.example/"},
		ExportStep{Key: "gen-5-3", SkillID: skDocker, Title: "js", Level: 1, Mode: path.Full, Resource: "javascript:alert(1)"},
		ExportStep{Key: "gen-5-4", SkillID: skDocker, Title: "user", Level: 1, Mode: path.Full, Resource: "https://u:p@x.example/"},
		ExportStep{Key: "gen-5-5", SkillID: skDocker, Title: "space", Level: 1, Mode: path.Full, Resource: "https://x.example/a b"},
	)
	newID, err := s.Import(ctx, e)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Store.LatestPath(ctx, newID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, st := range p.Steps {
		got[st.Key] = st.Resource
	}
	if got[top.Key] != top.Resource {
		t.Errorf("catalog resource = %q, want %q", got[top.Key], top.Resource)
	}
	want := map[string]string{"gen-5-1": "https://good.example/x", "gen-5-2": "", "gen-5-3": "", "gen-5-4": "", "gen-5-5": ""}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s resource = %q, want %q", k, got[k], w)
		}
	}
}

// Both generated key formats are accepted as prerequisites and completion keys.
func TestImportAcceptsGeneratedKeyFormats(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	id := seededProfile(t, s)
	e, err := s.Export(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	e.Path.Steps[0].Requires = []string{"gen-5-12", "gen-5-0a1b2c3d"}
	e.Completions = append(e.Completions,
		ExportCompletion{Key: "gen-5-12", Status: path.Done, At: e.ExportedAt},
		ExportCompletion{Key: "gen-5-0a1b2c3d", Status: path.Skipped, At: e.ExportedAt})
	if _, err := s.Import(ctx, e); err != nil {
		t.Fatalf("Import: %v", err)
	}
}

func TestExportImportProgressAndLog(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	id := seededProfile(t, s)
	if err := s.Store.SetCompletion(ctx, id, path.Completion{Key: "k-prog", Status: path.Todo}); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 3, 4, 7, 30, 0, 0, time.UTC)
	if _, err := s.Store.AddProgress(ctx, id, "k-prog", 20, at); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.AddProgress(ctx, id, "k-prog", 25, at); err != nil {
		t.Fatal(err)
	}
	for _, e := range []path.StudyEntry{
		{Key: "k-prog", Kind: path.StudyPart, Minutes: 20, At: at},
		{Key: "k-prog", Kind: path.StudySkip, Minutes: 0, At: at.Add(time.Hour)},
	} {
		if err := s.Store.LogStudy(ctx, id, e); err != nil {
			t.Fatal(err)
		}
	}
	p, err := s.Store.Profile(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	p.StudyTime = "06:15"
	if err := s.UpdateProfile(ctx, p); err != nil {
		t.Fatal(err)
	}
	e, err := s.Export(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "calendar") {
		t.Errorf("export mentions the calendar token: %s", raw)
	}
	var back Export
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	newID, err := s.Import(ctx, back)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Export(ctx, newID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Profile.StudyTime != "06:15" {
		t.Errorf("study time = %q, want 06:15", got.Profile.StudyTime)
	}
	if !reflect.DeepEqual(got.Progress, e.Progress) || len(got.Progress) != 1 || got.Progress[0].Minutes != 45 || got.Progress[0].Parts != 2 {
		t.Errorf("progress = %+v, want %+v", got.Progress, e.Progress)
	}
	if !reflect.DeepEqual(got.StudyLog, e.StudyLog) || len(got.StudyLog) != 4 { // 2 logged by the done and skip actions of the seed
		t.Errorf("study log = %+v, want %+v", got.StudyLog, e.StudyLog)
	}
}

func TestImportWithoutJourneyFields(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	id := seededProfile(t, s)
	e, err := s.Export(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	e.Progress, e.StudyLog, e.Profile.StudyTime = nil, nil, ""
	newID, err := s.Import(ctx, e)
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	p, err := s.Store.Profile(ctx, newID)
	if err != nil || p.StudyTime != profile.DefaultStudyTime {
		t.Errorf("study time = %q, %v, want %q", p.StudyTime, err, profile.DefaultStudyTime)
	}
}

func TestImportRejectsOutOfRangeTimes(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	id := seededProfile(t, s)
	base, err := s.Export(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	base.StudyLog = []ExportStudyEntry{{Key: "k", Kind: path.StudyPart, Minutes: 5, At: s.Clock().Add(-time.Hour)}}
	clone := func(mut func(*Export)) Export {
		raw, _ := json.Marshal(base)
		var e Export
		_ = json.Unmarshal(raw, &e)
		mut(&e)
		return e
	}
	// Year 0 at +02:00 is year -1 in UTC.
	bad := time.Date(0, 1, 1, 1, 0, 0, 0, time.FixedZone("x", 2*3600))
	old := time.Date(1969, 12, 31, 23, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		name string
		mut  func(*Export)
	}{
		{"study log year zero offset", func(e *Export) { e.StudyLog[0].At = bad }},
		{"study log before 1970", func(e *Export) { e.StudyLog[0].At = old }},
		{"completion year zero offset", func(e *Export) { e.Completions[0].At = bad }},
		{"completion before 1970", func(e *Export) { e.Completions[0].At = old }},
		{"path created year zero offset", func(e *Export) { e.Path.CreatedAt = bad }},
		{"planned finish before 1970", func(e *Export) { e.Path.PlannedFinish = &old }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := s.Import(ctx, clone(tt.mut))
			if !errors.Is(err, profile.ErrInvalid) {
				t.Fatalf("Import error = %v, want ErrInvalid", err)
			}
		})
	}
	// A valid time with an offset is stored in UTC.
	e := clone(func(e *Export) {
		e.StudyLog[0].At = s.Clock().Add(-time.Hour).In(time.FixedZone("x", 5*3600))
	})
	newID, err := s.Import(ctx, e)
	if err != nil {
		t.Fatal(err)
	}
	logs, err := s.Store.StudyLog(ctx, newID)
	if err != nil || len(logs) != 1 || logs[0].At.Location() != time.UTC {
		t.Errorf("study log = %+v, %v, want one UTC entry", logs, err)
	}
}

func TestImportFutureCheckUsesWallClock(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	id := seededProfile(t, s)
	if err := s.Store.SetSetting(ctx, "clock_offset_days", "5"); err != nil {
		t.Fatal(err)
	}
	s.Demo = true
	if s.ClockOffset(ctx) != 5 {
		t.Fatalf("clock offset = %d, want 5", s.ClockOffset(ctx))
	}
	future := s.now(ctx).Add(-time.Hour) // five days ahead of the wall clock
	if err := s.Store.LogStudy(ctx, id, path.StudyEntry{Key: "k", Kind: path.StudyPart, Minutes: 5, At: future}); err != nil {
		t.Fatal(err)
	}
	e, err := s.Export(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Import(ctx, e); !errors.Is(err, profile.ErrInvalid) {
		t.Fatalf("Import of a demo-future entry = %v, want ErrInvalid", err)
	}
}

func TestExportStaysWithinImportLimits(t *testing.T) {
	s, _ := newService(t)
	ctx := context.Background()
	id := seededProfile(t, s)
	at := s.Clock().Add(time.Hour) // after the seeded entries
	n := maxStudyLog + 50
	for i := range n {
		err := s.Store.LogStudy(ctx, id, path.StudyEntry{Key: "k", Kind: path.StudyPart, Minutes: i%90 + 1, At: at.Add(time.Duration(i) * time.Second)})
		if err != nil {
			t.Fatal(err)
		}
	}
	for i := range maxProgress + 20 {
		if _, err := s.Store.AddProgress(ctx, id, fmt.Sprintf("p%04d", i), 5, at); err != nil {
			t.Fatal(err)
		}
	}
	e, err := s.Export(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.StudyLog) != maxStudyLog || len(e.Progress) != maxProgress {
		t.Fatalf("export has %d log entries and %d progress records, want %d and %d",
			len(e.StudyLog), len(e.Progress), maxStudyLog, maxProgress)
	}
	last := e.StudyLog[len(e.StudyLog)-1]
	if want := at.Add(time.Duration(n-1) * time.Second); !last.At.Equal(want) {
		t.Errorf("last entry at %v, want the newest %v", last.At, want)
	}
	for i := 1; i < len(e.StudyLog); i++ {
		if e.StudyLog[i].At.Before(e.StudyLog[i-1].At) {
			t.Fatal("study log is not chronological")
		}
	}
	if _, err := s.Import(ctx, e); err != nil {
		t.Fatalf("Import of a capped export: %v", err)
	}
}
