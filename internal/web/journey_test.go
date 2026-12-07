package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/Catlike14/stackbridge/internal/app"
	"github.com/Catlike14/stackbridge/internal/path"
	"github.com/Catlike14/stackbridge/internal/profile"
	"github.com/Catlike14/stackbridge/internal/skillgraph"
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
	// Marking the cleared step done again clears nothing: it stays quiet.
	rec = f.do("POST", idPath(id, "/steps/"+keys[len(keys)-1]), "status=done", hx)
	if strings.Contains(rec.Body.String(), "🎉") || strings.Contains(rec.Body.String(), "celebrate") {
		t.Errorf("unexpected celebration:\n%.800s", rec.Body)
	}
}

func TestSkippingLastStepClearsStage(t *testing.T) {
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
	rec := f.do("POST", idPath(id, "/steps/"+keys[len(keys)-1]), "status=skipped", hx)
	if !strings.Contains(rec.Body.String(), "🎉 Stage cleared: ") {
		t.Errorf("skipping the last step did not celebrate:\n%.800s", rec.Body)
	}
}

// Undo then Done celebrates the stage again: each action compares the journey
// before and after, so a re-cleared stage counts as newly cleared.
func TestRecelebrationAfterUndo(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, false)
	id := f.seed(t)
	keys := firstStageKeys(t, f, id)
	for _, k := range keys[:len(keys)-1] {
		if err := f.svc.SetStepStatus(ctx, id, k, path.Done); err != nil {
			t.Fatal(err)
		}
	}
	last := keys[len(keys)-1]
	hx := map[string]string{"HX-Request": "true"}
	for i := range 2 {
		rec := f.do("POST", idPath(id, "/steps/"+last), "status=done", hx)
		if !strings.Contains(rec.Body.String(), "🎉 Stage cleared: ") {
			t.Fatalf("round %d: no celebration:\n%.600s", i, rec.Body)
		}
		rec = f.do("POST", idPath(id, "/steps/"+last), "status=todo", hx)
		if strings.Contains(rec.Body.String(), "🎉") {
			t.Fatalf("round %d: undo celebrated", i)
		}
	}
}

func TestCelebrationWithoutJS(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, false)
	id := f.seed(t)
	keys := firstStageKeys(t, f, id)
	for _, k := range keys[:len(keys)-1] {
		if err := f.svc.SetStepStatus(ctx, id, k, path.Done); err != nil {
			t.Fatal(err)
		}
	}
	rec := f.do("POST", idPath(id, "/steps/"+keys[len(keys)-1]), "status=done", nil)
	if rec.Code != 303 {
		t.Fatalf("POST = %d, want 303", rec.Code)
	}
	loc := rec.Header().Get("Location")
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(u.Query().Get("notice"), "🎉 Stage cleared: ") {
		t.Fatalf("redirect %q lacks the celebration", loc)
	}
	b := f.do("GET", loc, "", nil).Body.String()
	if !strings.Contains(b, `class="notice celebrate"`) || !strings.Contains(b, "🎉 Stage cleared: ") {
		t.Errorf("dashboard lacks the celebrate notice:\n%.800s", b)
	}
	assertCSPClean(t, b)
}

func assertCSPClean(t *testing.T, b string) {
	t.Helper()
	if regexp.MustCompile(` style=|<script[^>]*>[^<]|hx-on|\bon[a-z]+=`).MatchString(b) {
		t.Error("inline style, script or event handler in page")
	}
}

func TestCelebrateNoticeCSP(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	key := bigStepKey(t, f, id)
	hx := map[string]string{"HX-Request": "true"}
	b := f.do("POST", idPath(id, "/steps/"+key+"/progress"), "minutes=10", hx).Body.String()
	if !strings.Contains(b, "notice celebrate") {
		t.Fatalf("no celebrate notice:\n%.600s", b)
	}
	assertCSPClean(t, b)
	assertCSPClean(t, f.do("GET", idPath(id, "/journey"), "", nil).Body.String())
}

func TestJourneyPageEscapesSkillNames(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	var raw []map[string]any
	for _, sk := range f.svc.Graph.All() {
		e := map[string]any{"id": sk.ID, "name": `<b>"x"&` + sk.Name}
		if sk.ParentID != 0 {
			e["parent_id"] = sk.ParentID
		}
		raw = append(raw, e)
	}
	data, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	g, err := skillgraph.Parse(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	f.svc.Graph = g
	for _, target := range []string{idPath(id, "/journey"), idPath(id, "")} {
		b := f.do("GET", target, "", nil).Body.String()
		if strings.Contains(b, `<b>"x"`) || !strings.Contains(b, "&lt;b&gt;") {
			t.Errorf("%s: skill name not escaped", target)
		}
	}
}

func TestJourneyEmptyStates(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, false)
	id := f.seed(t)
	b := f.do("GET", idPath(id, "/journey"), "", nil).Body.String()
	if !strings.Contains(b, "<strong>0</strong>") || strings.Contains(b, "Path complete!") {
		t.Errorf("fresh path should show a zero streak and no completion:\n%.600s", b)
	}
	d, err := f.svc.Dashboard(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range d.Path.Steps {
		if err := f.svc.SetStepStatus(ctx, id, st.Key, path.Done); err != nil {
			t.Fatal(err)
		}
	}
	b = f.do("GET", idPath(id, "/journey"), "", nil).Body.String()
	if !strings.Contains(b, "Path complete!") || strings.Contains(b, `class="stage current`) {
		t.Errorf("all cleared page lacks the completion text:\n%.600s", b)
	}
}

func TestJourneyAccessibility(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, false)
	id := f.seed(t)
	keys := firstStageKeys(t, f, id)
	if err := f.svc.SetStepStatus(ctx, id, keys[0], path.Done); err != nil {
		t.Fatal(err)
	}
	b := f.do("GET", idPath(id, "/journey"), "", nil).Body.String()
	for _, want := range []string{`aria-current="step"`, ` progress" max=`, `<span class="sr-only">Locked</span>`} {
		if !strings.Contains(b, want) {
			t.Errorf("journey page lacks %q", want)
		}
	}
	b = f.do("GET", idPath(id, ""), "", nil).Body.String()
	for _, want := range []string{`<span class="sr-only">(current)</span>`, `aria-label="Finish line"`} {
		if !strings.Contains(b, want) {
			t.Errorf("dashboard lacks %q", want)
		}
	}
}

func TestJourneyCoreSkipsHistory(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, false)
	id := f.seed(t)
	core, err := f.svc.JourneyCore(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	full, err := f.svc.Journey(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(core.History) != 0 || len(full.History) == 0 {
		t.Errorf("history: core %d, full %d events", len(core.History), len(full.History))
	}
	if len(core.Stages) != len(full.Stages) || len(core.Milestones) != len(full.Milestones) {
		t.Error("core and full journeys differ in stages or milestones")
	}
}

func TestCelebrateJourneyFailures(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	boom := errors.New("boom")

	// The journey cannot be read before the action: the action still runs.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ran := false
	lines, err := f.svc.Celebrate(ctx, id, func() error { ran = true; return nil })
	if err != nil || len(lines) != 0 || !ran {
		t.Errorf("before fails: lines %v err %v ran %v", lines, err, ran)
	}

	// The journey cannot be read after the action: no lines, no error.
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	lines, err = f.svc.Celebrate(ctx, id, func() error { cancel(); return nil })
	if err != nil || len(lines) != 0 {
		t.Errorf("after fails: lines %v err %v", lines, err)
	}

	// Only the action's error propagates.
	if _, err := f.svc.Celebrate(context.Background(), id, func() error { return boom }); !errors.Is(err, boom) {
		t.Errorf("err = %v, want boom", err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	if _, err := f.svc.Celebrate(ctx, id, func() error { return boom }); !errors.Is(err, boom) {
		t.Errorf("err with failing journey = %v, want boom", err)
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

func TestHTMLResponsesNoStore(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	hx := map[string]string{"HX-Request": "true"}
	for _, target := range []string{"/", idPath(id, ""), idPath(id, "/journey")} {
		if got := f.do("GET", target, "", nil).Header().Get("Cache-Control"); got != "private, no-store" {
			t.Errorf("GET %s Cache-Control = %q", target, got)
		}
	}
	keys := firstStageKeys(t, f, id)
	rec := f.do("POST", idPath(id, "/steps/"+keys[0]), "status=done", hx)
	if got := rec.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Errorf("fragment Cache-Control = %q", got)
	}
}

func TestStreakWording(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	b := f.do("GET", idPath(id, ""), "", nil).Body.String()
	if !strings.Contains(b, "No streak yet") || strings.Contains(b, "0-day") {
		t.Errorf("zero streak wording wrong:\n%.300s", b)
	}
}

func TestBusyMapsTo503(t *testing.T) {
	err := fmt.Errorf("starting: %w", app.ErrBusy)
	if got := statusFor(err); got != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", got)
	}
	if got := userMessage(err); got != "Another AI job is running — try again shortly" {
		t.Errorf("message = %q", got)
	}
}
