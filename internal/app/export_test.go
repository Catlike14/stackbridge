package app

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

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
	for _, k := range []string{"skill-5-l2", "gen-5-1"} {
		e.Path.Steps[0].Requires = append(e.Path.Steps[0].Requires, k)
	}
	if _, err := s.Import(ctx, e); err != nil {
		t.Fatalf("catalog and generated keys: %v", err)
	}
}
