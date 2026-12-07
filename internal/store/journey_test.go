package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/Catlike14/stackbridge/internal/path"
)

func TestProgressAccumulates(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	p := newProfile(t, s)
	at := time.Date(2026, 1, 2, 8, 0, 0, 0, time.UTC)
	if _, err := s.AddProgress(ctx, p.ID, "k", 20, at); err != nil {
		t.Fatal(err)
	}
	got, err := s.AddProgress(ctx, p.ID, "k", 25, at.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if got.Key != "k" || got.Minutes != 45 || got.Parts != 2 || !got.At.Equal(at.Add(time.Hour)) {
		t.Errorf("AddProgress = %+v, want 45 minutes in 2 parts", got)
	}
	m, err := s.Progress(ctx, p.ID)
	if err != nil || m["k"].Minutes != 45 || m["k"].Parts != 2 {
		t.Errorf("Progress = %+v, %v", m, err)
	}
	if err := s.ClearProgress(ctx, p.ID, "k"); err != nil {
		t.Fatal(err)
	}
	if m, err = s.Progress(ctx, p.ID); err != nil || len(m) != 0 {
		t.Errorf("Progress after clear = %+v, %v", m, err)
	}
	if err := s.ClearProgress(ctx, p.ID, "missing"); err != nil {
		t.Errorf("ClearProgress of a missing key: %v", err)
	}
}

func TestStudyLogOrderAndDeleteDone(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	p := newProfile(t, s)
	t0 := time.Date(2026, 1, 2, 8, 0, 0, 0, time.UTC)
	in := []path.StudyEntry{
		{Key: "b", Kind: path.StudyDone, Minutes: 30, At: t0.Add(3 * time.Hour)},
		{Key: "a", Kind: path.StudyPart, Minutes: 10, At: t0},
		{Key: "a", Kind: path.StudyDone, Minutes: 20, At: t0.Add(time.Hour)},
		{Key: "a", Kind: path.StudySkip, Minutes: 0, At: t0.Add(2 * time.Hour)},
	}
	for _, e := range in {
		if err := s.LogStudy(ctx, p.ID, e); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.StudyLog(ctx, p.ID)
	if err != nil || len(got) != 4 {
		t.Fatalf("StudyLog = %+v, %v", got, err)
	}
	for i, wantKey := range []string{"a", "a", "a", "b"} {
		if got[i].Key != wantKey {
			t.Errorf("entry %d key = %q, want %q", i, got[i].Key, wantKey)
		}
		if i > 0 && got[i].At.Before(got[i-1].At) {
			t.Errorf("entry %d is out of time order", i)
		}
	}
	if err := s.DeleteStudyDone(ctx, p.ID, "a"); err != nil {
		t.Fatal(err)
	}
	got, err = s.StudyLog(ctx, p.ID)
	if err != nil || len(got) != 3 {
		t.Fatalf("StudyLog after delete = %+v, %v", got, err)
	}
	for _, e := range got {
		if e.Key == "a" && e.Kind == path.StudyDone {
			t.Errorf("done entry of a survived: %+v", e)
		}
	}
}

func TestPathVersionsNewestFirst(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	p := newProfile(t, s)
	for i := 0; i < 3; i++ {
		np := &path.Path{ProfileID: p.ID, Source: "rules", Provider: "rules",
			Steps: []path.Step{{Key: "k", SkillID: 2, Title: "T", Level: 1, BaseMinutes: 30, Minutes: 30, Mode: path.Full, Status: path.Todo}}}
		if err := s.SavePath(ctx, np, i); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.PathVersions(ctx, p.ID, 2)
	if err != nil || len(got) != 2 {
		t.Fatalf("PathVersions = %+v, %v", got, err)
	}
	if got[0].Version != 3 || got[1].Version != 2 {
		t.Errorf("versions = [%d %d], want [3 2]", got[0].Version, got[1].Version)
	}
	for _, v := range got {
		if len(v.Steps) != 1 || v.Steps[0].Key != "k" {
			t.Errorf("version %d steps = %+v", v.Version, v.Steps)
		}
	}
}

func TestLoadPathFillsDoneMinutes(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	p := newProfile(t, s)
	np := &path.Path{ProfileID: p.ID, Source: "rules", Provider: "rules",
		Steps: []path.Step{{Key: "k", SkillID: 2, Title: "T", Level: 1, BaseMinutes: 30, Minutes: 30, Mode: path.Full, Status: path.Todo}}}
	if err := s.SavePath(ctx, np, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddProgress(ctx, p.ID, "k", 12, time.Now()); err != nil {
		t.Fatal(err)
	}
	got, err := s.LatestPath(ctx, p.ID)
	if err != nil || got.Steps[0].DoneMinutes != 12 {
		t.Errorf("LatestPath = %+v, %v, want DoneMinutes 12", got.Steps, err)
	}
}

func TestCalendarToken(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	p := newProfile(t, s)
	tok, err := s.CalendarToken(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(tok) {
		t.Errorf("token %q is not 32 lowercase hex characters", tok)
	}
	if again, err := s.CalendarToken(ctx, p.ID); err != nil || again != tok {
		t.Errorf("second call = %q, %v, want %q", again, err, tok)
	}
	if id, err := s.ProfileByCalendarToken(ctx, tok); err != nil || id != p.ID {
		t.Errorf("ProfileByCalendarToken = %d, %v", id, err)
	}
	fresh, err := s.RotateCalendarToken(ctx, p.ID)
	if err != nil || fresh == tok || len(fresh) != 32 {
		t.Fatalf("RotateCalendarToken = %q, %v (old %q)", fresh, err, tok)
	}
	if _, err := s.ProfileByCalendarToken(ctx, tok); !errors.Is(err, ErrNotFound) {
		t.Errorf("old token err = %v, want ErrNotFound", err)
	}
	if _, err := s.RotateCalendarToken(ctx, 9999); !errors.Is(err, ErrNotFound) {
		t.Errorf("rotate unknown profile err = %v, want ErrNotFound", err)
	}
	if err := s.DeleteProfile(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ProfileByCalendarToken(ctx, fresh); !errors.Is(err, ErrNotFound) {
		t.Errorf("token of a deleted profile err = %v, want ErrNotFound", err)
	}
}

func TestMigration4FromV3(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "v3.db")
	db, err := sql.Open("sqlite", "file:"+file)
	if err != nil {
		t.Fatal(err)
	}
	ms, err := loadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ms[:3] {
		if _, err := db.ExecContext(ctx, m.sql); err != nil {
			t.Fatalf("applying %s: %v", m.name, err)
		}
	}
	for _, q := range []string{
		`INSERT INTO profiles VALUES (1, 'Ada', 5, 2, 'role', 'backend engineer', 60, '2026-01-01T00:00:00.000000000Z')`,
		`PRAGMA user_version = 3`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("seeding v3 database: %v\n%s", err, q)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, file)
	if err != nil {
		t.Fatalf("Open v3 database: %v", err)
	}
	defer s.Close()
	p, err := s.Profile(ctx, 1)
	if err != nil || p.StudyTime != "08:30" {
		t.Errorf("Profile = %+v, %v, want StudyTime 08:30", p, err)
	}
	if v, err := s.SchemaVersion(ctx); err != nil || v != len(ms) {
		t.Errorf("SchemaVersion = %d, %v, want %d", v, err, len(ms))
	}
}

func TestUpdateProfileStudyTime(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	p := newProfile(t, s)
	if got, _ := s.Profile(ctx, p.ID); got.StudyTime != "08:30" {
		t.Errorf("created StudyTime = %q, want 08:30", got.StudyTime)
	}
	p.StudyTime = "06:00"
	if err := s.UpdateProfile(ctx, p); err != nil {
		t.Fatal(err)
	}
	p.StudyTime = ""
	if err := s.UpdateProfile(ctx, p); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Profile(ctx, p.ID); got.StudyTime != "06:00" {
		t.Errorf("StudyTime after empty update = %q, want 06:00 kept", got.StudyTime)
	}
}
