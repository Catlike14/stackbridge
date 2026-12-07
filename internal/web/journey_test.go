package web

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/Catlike14/stackbridge/internal/path"
	"github.com/Catlike14/stackbridge/internal/profile"
)

// firstStageKeys returns the keys of the open steps of the first stage of the path.
func firstStageKeys(t *testing.T, f *fixture, id int64) []string {
	t.Helper()
	d, err := f.svc.Dashboard(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	skill := d.Path.Steps[0].SkillID
	for _, st := range d.Path.Steps {
		if st.SkillID == skill && st.Status == path.Todo {
			keys = append(keys, st.Key)
		}
	}
	return keys
}

func TestJourneyPage(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, false)
	id := f.seed(t)
	keys := firstStageKeys(t, f, id)
	if err := f.svc.SetStepStatus(ctx, id, keys[0], path.Done); err != nil {
		t.Fatal(err)
	}
	rec := f.do("GET", idPath(id, "/journey"), "", nil)
	if rec.Code != 200 {
		t.Fatalf("journey = %d %.300s", rec.Code, rec.Body)
	}
	b := rec.Body.String()
	for _, want := range []string{
		`<ol class="trail">`, `class="stage current`, `class="stage ahead`, "You are here",
		"🔥", "Streak", "Minutes studied", "Stages cleared", "Milestones",
		"First step", "Study 3 days in a row", "milestone locked", "milestone achieved",
		"🏁", "Today", "Path created", "<progress",
	} {
		if !strings.Contains(b, want) {
			t.Errorf("journey page lacks %q", want)
		}
	}
	if strings.Index(b, `class="stage current`) > strings.Index(b, `class="stage ahead`) {
		t.Error("current stage must come before ahead stages")
	}
	for _, bad := range []string{"<script>", "style=", "hx-on", "onclick="} {
		if strings.Contains(b, bad) {
			t.Errorf("journey page contains %q", bad)
		}
	}
}

func TestJourneyPageClearedStage(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, false)
	id := f.seed(t)
	for _, k := range firstStageKeys(t, f, id) {
		if err := f.svc.SetStepStatus(ctx, id, k, path.Done); err != nil {
			t.Fatal(err)
		}
	}
	b := f.do("GET", idPath(id, "/journey"), "", nil).Body.String()
	for _, want := range []string{`class="stage cleared`, "✓", "Stage cleared:", "First stage cleared"} {
		if !strings.Contains(b, want) {
			t.Errorf("page lacks %q", want)
		}
	}
}

func TestJourneyPageWithoutPath(t *testing.T) {
	f := newFixture(t, false)
	id, err := f.svc.CreateProfile(context.Background(), profile.Profile{Name: "Empty", DailyMinutes: 30})
	if err != nil {
		t.Fatal(err)
	}
	rec := f.do("GET", idPath(id, "/journey"), "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "No journey yet. Generate a path to start.") {
		t.Errorf("journey = %d %.300s", rec.Code, rec.Body)
	}
	if rec := f.do("GET", "/profiles/999/journey", "", nil); rec.Code != 404 {
		t.Errorf("unknown profile = %d, want 404", rec.Code)
	}
}

func TestDashboardJourneyStrip(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	b := f.do("GET", idPath(id, ""), "", nil).Body.String()
	for _, want := range []string{`class="journey-strip"`, `href="/profiles/` + itoa(id) + `/journey"`, "Open your journey", "🔥", "stages"} {
		if !strings.Contains(b, want) {
			t.Errorf("dashboard lacks %q", want)
		}
	}
	if regexp.MustCompile(` style=|<script[^>]*>[^<]`).MatchString(b) {
		t.Error("inline style or script in dashboard")
	}
}

func TestStageClearedNotice(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, false)
	id := f.seed(t)
	keys := firstStageKeys(t, f, id)
	for _, k := range keys[:len(keys)-1] {
		if err := f.svc.SetStepStatus(ctx, id, k, path.Done); err != nil {
			t.Fatal(err)
		}
	}
	hx := map[string]string{"HX-Request": "true"}
	rec := f.do("POST", idPath(id, "/steps/"+keys[len(keys)-1]), "status=done", hx)
	b := rec.Body.String()
	if !strings.Contains(b, "🎉 Stage cleared: ") || !strings.Contains(b, "notice celebrate") {
		t.Errorf("no celebration in notice:\n%.800s", b)
	}
	// A later action that clears nothing stays quiet.
	d, _ := f.svc.Dashboard(ctx, id)
	rec = f.do("POST", idPath(id, "/steps/"+d.Next.Key), "status=skipped", hx)
	if strings.Contains(rec.Body.String(), "🎉") && !strings.Contains(rec.Body.String(), "Stage cleared") {
		t.Error("unexpected celebration")
	}
}

func TestProgressMilestoneNotice(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	key := bigStepKey(t, f, id)
	hx := map[string]string{"HX-Request": "true"}
	rec := f.do("POST", idPath(id, "/steps/"+key+"/progress"), "minutes=10", hx)
	if !strings.Contains(rec.Body.String(), "🏅 Milestone: First step") {
		t.Errorf("first part gave no milestone:\n%.800s", rec.Body)
	}
	rec = f.do("POST", idPath(id, "/steps/"+key+"/progress"), "minutes=5", hx)
	if strings.Contains(rec.Body.String(), "🏅") {
		t.Error("second part repeated the milestone")
	}
}
