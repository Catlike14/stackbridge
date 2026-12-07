package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Catlike14/stackbridge/internal/advisor"
	"github.com/Catlike14/stackbridge/internal/agent"
	"github.com/Catlike14/stackbridge/internal/app"
	"github.com/Catlike14/stackbridge/internal/catalog"
	"github.com/Catlike14/stackbridge/internal/path"
	"github.com/Catlike14/stackbridge/internal/profile"
	"github.com/Catlike14/stackbridge/internal/skillgraph"
	"github.com/Catlike14/stackbridge/internal/store"
)

const skPHP = 1

var keyRE = regexp.MustCompile(`"key":"([^"]+)"`)

// fakeAI shortens the first open step on "transfer" and is unavailable otherwise.
type fakeAI struct {
	// err, when set, fails every call.
	err error
	// answers holds canned replies for the other features.
	answers map[string]string
	// calls counts provider calls.
	calls atomic.Int32
}

func (*fakeAI) Name() string { return "fake" }

func (f *fakeAI) Complete(ctx context.Context, req agent.Request) (agent.Completion, error) {
	f.calls.Add(1)
	out, err := f.complete(ctx, req)
	return agent.Completion{Output: out}, err
}

func (f *fakeAI) complete(_ context.Context, req agent.Request) (json.RawMessage, error) {
	if f.err != nil {
		return nil, f.err
	}
	if req.Feature != "transfer" {
		if a, ok := f.answers[req.Feature]; ok {
			return json.RawMessage(a), nil
		}
		return nil, agent.ErrUnavailable
	}
	m := keyRE.FindStringSubmatch(req.Prompt)
	if m == nil {
		return json.RawMessage(`{"adjustments":[]}`), nil
	}
	return json.RawMessage(`{"adjustments":[{"key":"` + m[1] +
		`","mode":"shorten","minutes":5,"reason":"You know this from PHP","evidence_skill_id":1}]}`), nil
}

type fixture struct {
	h      http.Handler
	svc    *app.Service
	faults *agent.FaultSwitch
	ai     *fakeAI
}

func newFixture(t *testing.T, demo bool) *fixture {
	t.Helper()
	return newFixtureOpts(t, demo, true)
}

// newFixtureOpts builds a fixture; faultInjection enables the fault routes.
func newFixtureOpts(t *testing.T, demo, faultInjection bool) *fixture {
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
	ai := &fakeAI{}
	chain := &agent.Chain{
		Providers:      []agent.Completer{ai},
		AttemptTimeout: time.Second,
		Deadline:       2 * time.Second,
		Recorder:       st,
	}
	svc := &app.Service{
		Store: st, Graph: g, Catalog: cat,
		Advisor: &advisor.Advisor{Chain: chain, Graph: g, Catalog: cat, Recorder: st},
		Demo:    demo,
	}
	faults := &agent.FaultSwitch{}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	opts := Options{
		Faults: faults, FaultInjection: faultInjection, Demo: demo, Log: log,
		Providers:      []agent.ProviderInfo{agent.Describe(&agent.ClaudeCLI{}), {Name: "openai", Kind: "api", Model: "gpt-x"}},
		AttemptTimeout: 30 * time.Second, Deadline: time.Minute,
	}
	return &fixture{h: NewServer(svc, opts), svc: svc, faults: faults, ai: ai}
}

func (f *fixture) do(method, target, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		if strings.HasPrefix(body, "{") {
			req.Header.Set("Content-Type", "application/json")
		} else {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	return rec
}

// seed creates the PHP developer profile with the Go goal and a first path.
func (f *fixture) seed(t *testing.T) int64 {
	t.Helper()
	ctx := context.Background()
	id, err := f.svc.CreateProfile(ctx, profile.Profile{
		Name: "Ada Seed", YearsExperience: 8, HomeSkillID: skPHP, DailyMinutes: 60,
		Skills: []profile.SkillLevel{{SkillID: skPHP, Level: profile.Expert}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetGoal(ctx, id, profile.Goal{Kind: profile.GoalStack, Text: "Go backend"}, "go-backend"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Regenerate(ctx, id, 0, true); err != nil {
		t.Fatal(err)
	}
	return id
}

func idPath(id int64, suffix string) string { return "/profiles/" + itoa(id) + suffix }

func TestCreateProfileAPI(t *testing.T) {
	f := newFixture(t, false)
	body := `{"name":"Grace","years_experience":5,"home_skill_id":1,"daily_minutes":45,"skills":[{"skill_id":1,"level":4}]}`
	rec := f.do("POST", "/api/v1/profiles", body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	var out struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.ID == 0 {
		t.Fatalf("body = %s, err %v", rec.Body, err)
	}
	rec = f.do("GET", "/api/v1/profiles/"+itoa(out.ID), "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"daily_minutes":45`) {
		t.Fatalf("get = %d %s", rec.Code, rec.Body)
	}
}

func TestInvalidProfile422(t *testing.T) {
	f := newFixture(t, false)
	rec := f.do("POST", "/api/v1/profiles", `{"name":"","years_experience":5,"daily_minutes":45}`, nil)
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), `"error"`) {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	rec = f.do("POST", "/api/v1/profiles", `{"name":"x","bogus":1}`, nil)
	if rec.Code != 400 {
		t.Errorf("unknown field status = %d, want 400", rec.Code)
	}
}

func TestDashboardHTML(t *testing.T) {
	f := newFixture(t, true)
	id := f.seed(t)
	rec := f.do("GET", idPath(id, ""), "", nil)
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	b := rec.Body.String()
	for _, want := range []string{"Ada Seed", "Skill profile", "Goal", "Gap analysis", "Learning path",
		"✨ AI · fake", "Next up", "Regenerate with AI", "Regenerate (rules only)", "Coach me", "saved", "Agent log", "<datalist"} {
		if !strings.Contains(b, want) {
			t.Errorf("dashboard lacks %q", want)
		}
	}
}

func TestHTMXPartial(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	form := url.Values{"skill": {"Docker"}, "level": {"3"}}.Encode()
	rec := f.do("POST", idPath(id, "/gaps"), form, map[string]string{"HX-Request": "true"})
	if rec.Code != 200 {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "<html") || !strings.Contains(rec.Body.String(), "Gap analysis") {
		t.Errorf("expected a partial with the gaps section, got %.200s", rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "Docker") {
		t.Errorf("added gap missing from partial")
	}
	if !hasGap(t, f, id, "Docker") {
		t.Errorf("gap not stored")
	}
}

func hasGap(t *testing.T, f *fixture, id int64, name string) bool {
	t.Helper()
	d, err := f.svc.Dashboard(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range d.Gaps {
		if g.Name == name {
			return true
		}
	}
	return false
}

func TestNoJSFormFallback(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	rec := f.do("POST", idPath(id, "/gaps"), url.Values{"skill": {"Docker"}, "level": {"3"}}.Encode(), nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != idPath(id, "") {
		t.Errorf("non-HX = %d -> %q", rec.Code, rec.Header().Get("Location"))
	}
	if !hasGap(t, f, id, "Docker") {
		t.Errorf("gap not added without JS")
	}
	// every hx-post form must carry the same action for the no-JS path
	b := f.do("GET", idPath(id, ""), "", nil).Body.String()
	for _, m := range regexp.MustCompile(`<form[^>]*>`).FindAllString(b, -1) {
		if strings.Contains(m, "hx-post=") && !strings.Contains(m, "action=") {
			t.Errorf("form without action: %s", m)
		}
	}
}

func TestEscapesProfileName(t *testing.T) {
	f := newFixture(t, false)
	id, err := f.svc.CreateProfile(context.Background(), profile.Profile{Name: "<script>alert(1)</script>", DailyMinutes: 30})
	if err != nil {
		t.Fatal(err)
	}
	b := f.do("GET", idPath(id, ""), "", nil).Body.String()
	if strings.Contains(b, "<script>alert") || !strings.Contains(b, "&lt;script&gt;") {
		t.Errorf("profile name not escaped")
	}
}

func TestBodyTooLarge413(t *testing.T) {
	f := newFixture(t, false)
	big := `{"name":"` + strings.Repeat("a", 2<<20) + `"}`
	if rec := f.do("POST", "/api/v1/profiles", big, nil); rec.Code != 413 {
		t.Errorf("json = %d", rec.Code)
	}
	if rec := f.do("POST", "/profiles", "name="+strings.Repeat("a", 2<<20), nil); rec.Code != 413 {
		t.Errorf("form = %d", rec.Code)
	}
	rec := f.do("POST", "/api/v1/profiles", `{"name": nope}`, nil)
	if rec.Code != 400 || strings.Contains(rec.Body.String(), "character") {
		t.Errorf("bad json = %d %s", rec.Code, rec.Body)
	}
}

func TestJSONDeleteGap(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	base := "/api/v1/profiles/" + itoa(id)
	if rec := f.do("POST", base+"/gaps", `{"skill_id":13,"level":4}`, nil); rec.Code/100 != 2 {
		t.Fatalf("add = %d %s", rec.Code, rec.Body)
	}
	d, _ := f.svc.Dashboard(context.Background(), id)
	var name string
	for _, g := range d.Gaps {
		if g.SkillID == 13 {
			name = g.Name
		}
	}
	if name == "" {
		t.Fatal("gap 13 not added")
	}
	if rec := f.do("DELETE", base+"/gaps/13", "", nil); rec.Code != 204 && rec.Code != 200 {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body)
	}
	if hasGap(t, f, id, name) {
		t.Errorf("gap still present after DELETE")
	}
}

func TestStepStatusChanges(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	key := firstStepKey(t, f, id)
	rec := f.do("POST", idPath(id, "/steps/"+key), "status=done", map[string]string{"HX-Request": "true"})
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	d, _ := f.svc.Dashboard(context.Background(), id)
	if d.Path.Steps[0].Status != "done" {
		t.Errorf("step status = %q", d.Path.Steps[0].Status)
	}
}

func TestStale409(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	rec := f.do("POST", "/api/v1/profiles/"+itoa(id)+"/path", `{"base":0,"ai":false}`, nil)
	if rec.Code != 409 {
		t.Fatalf("json status = %d, body %s", rec.Code, rec.Body)
	}
	rec = f.do("POST", idPath(id, "/path"), "base=0&ai=0", map[string]string{"HX-Request": "true"})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Path changed meanwhile") ||
		rec.Header().Get("HX-Retarget") != "#notice" {
		t.Errorf("htmx stale = %d %q %s", rec.Code, rec.Header().Get("HX-Retarget"), rec.Body)
	}
	rec = f.do("POST", idPath(id, "/path"), "base=0&ai=0", nil)
	if rec.Code != 409 {
		t.Errorf("html stale = %d", rec.Code)
	}
}

func TestUnknownProfile404(t *testing.T) {
	f := newFixture(t, false)
	for _, target := range []string{"/api/v1/profiles/999", "/profiles/999", "/api/v1/profiles/abc"} {
		if rec := f.do("GET", target, "", nil); rec.Code != 404 {
			t.Errorf("GET %s = %d, want 404", target, rec.Code)
		}
	}
}

func TestStaticHTMX(t *testing.T) {
	f := newFixture(t, false)
	rec := f.do("GET", "/static/htmx.min.js", "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("htmx = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if rec = f.do("GET", "/static/app.css", "", nil); rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Type"), "css") {
		t.Errorf("css = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

func TestPagesRender(t *testing.T) {
	f := newFixture(t, true)
	empty, err := f.svc.CreateProfile(context.Background(), profile.Profile{Name: "Empty", DailyMinutes: 30})
	if err != nil {
		t.Fatal(err)
	}
	id := f.seed(t)
	hx := map[string]string{"HX-Request": "true"}
	first := firstStepKey(t, f, id)
	cases := []struct {
		name, method, target, body string
		hdr                        map[string]string
		want                       string
	}{
		{"profiles", "GET", "/", "", nil, "Create profile"},
		{"empty dashboard", "GET", idPath(empty, ""), "", nil, "No learning path yet"},
		{"agent", "GET", "/agent", "", nil, "Fault injection"},
		{"coach", "POST", idPath(id, "/steps/"+first+"/coach"), "", hx, "Done when"},
		{"debate", "POST", idPath(id, "/debate"), "message=Why+so+long", hx, "You asked"},
		{"status", "POST", idPath(id, "/steps/"+first), "status=done", hx, "Learning path"},
		{"goal text", "POST", idPath(id, "/goal"), "kind=stack&text=Rust+services", hx, "Goal"},
		{"goal template", "POST", idPath(id, "/goal"), "template=go-backend", hx, "Goal"},
		{"profile update", "POST", idPath(id, ""), "name=Ada&years=9&home=PHP&daily=50&skill=PHP&level=5", hx, "Skill profile"},
		{"regenerate rules", "POST", idPath(id, "/path"), "base=1&ai=0", hx, "⚙ rules"},
		{"remove gap", "POST", idPath(id, "/gaps/13/remove"), "", hx, "Gap analysis"},
		{"fault", "POST", "/agent/fault", "mode=garbage", hx, "garbage"},
		{"bad fault", "POST", "/agent/fault", "mode=nope", hx, "Unknown fault mode"},
		{"invalid profile", "POST", idPath(id, ""), "name=&years=1&daily=50", hx, "name is required"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := f.do(c.method, c.target, c.body, c.hdr)
			if rec.Code != 200 {
				t.Fatalf("status = %d, body %.300s", rec.Code, rec.Body)
			}
			if !strings.Contains(rec.Body.String(), c.want) {
				t.Errorf("body lacks %q:\n%.600s", c.want, rec.Body)
			}
		})
	}
	if f.faults.Mode() != agent.FaultGarbage {
		t.Errorf("fault mode = %q", f.faults.Mode())
	}
}

func TestDemoFlagReachesTemplates(t *testing.T) {
	for _, demo := range []bool{true, false} {
		f := newFixture(t, demo)
		got := strings.Contains(f.do("GET", "/", "", nil).Body.String(), "Demo mode")
		if got != demo {
			t.Errorf("demo=%v: banner present = %v", demo, got)
		}
	}
}

func TestJSONFlow(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	base := "/api/v1/profiles/" + itoa(id)
	for _, c := range []struct{ method, target, body string }{
		{"GET", "/api/v1/profiles", ""},
		{"GET", base + "/gaps", ""},
		{"GET", base + "/path", ""},
		{"GET", "/api/v1/skills?q=doc", ""},
		{"GET", "/api/v1/agent/runs", ""},
		{"POST", base + "/gaps", `{"skill_id":13,"level":4}`},
		{"PUT", base + "/steps/" + firstStepKey(t, f, id), `{"status":"done"}`},
		{"POST", base + "/path", `{"base":1,"ai":false}`},
		{"POST", base + "/debate", `{"message":"why?"}`},
		{"PUT", base + "/goal", `{"template_id":"go-backend","kind":"stack","text":"Go backend"}`},
		{"DELETE", base + "/gaps/13", ""},
	} {
		rec := f.do(c.method, c.target, c.body, nil)
		if rec.Code/100 != 2 {
			t.Errorf("%s %s = %d %s", c.method, c.target, rec.Code, rec.Body)
		} else if rec.Code != 204 && !json.Valid(rec.Body.Bytes()) {
			t.Errorf("%s %s: invalid JSON %s", c.method, c.target, rec.Body)
		}
	}
	rec := f.do("PUT", base+"/steps/nope", `{"status":"done"}`, nil)
	if rec.Code != 404 {
		t.Errorf("unknown step = %d", rec.Code)
	}
	rec = f.do("PUT", base+"/steps/"+firstStepKey(t, f, id), `{"status":"weird"}`, nil)
	if rec.Code != 422 {
		t.Errorf("bad status = %d", rec.Code)
	}
}

func TestRecoverPanic(t *testing.T) {
	h := recoverMiddleware(slog.New(slog.NewTextHandler(io.Discard, nil)),
		http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 500 {
		t.Errorf("status = %d", rec.Code)
	}
}

func firstStepKey(t *testing.T, f *fixture, id int64) string {
	t.Helper()
	d, err := f.svc.Dashboard(context.Background(), id)
	if err != nil || len(d.Path.Steps) == 0 {
		t.Fatalf("dashboard: %v", err)
	}
	return d.Path.Steps[0].Key
}

func TestDashboardShowsTodayCard(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	b := f.do("GET", idPath(id, ""), "", nil).Body.String()
	d, err := f.svc.Dashboard(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	want0 := d.Today.Format("Mon 2 Jan")
	for _, want := range []string{"Today", "min</span>", "Finish ≈", want0} {
		if !strings.Contains(b, want) {
			t.Errorf("dashboard lacks %q", want)
		}
	}
	if strings.Contains(b, "Next day") {
		t.Error("demo buttons shown with demo=false")
	}
}

func TestDemoRoutesOnlyInDemo(t *testing.T) {
	f := newFixture(t, false)
	f.seed(t)
	for _, target := range []string{"/demo/advance?days=1", "/demo/reset"} {
		if rec := f.do("POST", target, "", nil); rec.Code != 404 {
			t.Errorf("POST %s with demo=false = %d, want 404", target, rec.Code)
		}
	}

	d := newFixture(t, true)
	id := d.seed(t)
	hx := map[string]string{"HX-Request": "true"}
	rec := d.do("POST", "/demo/advance?days=2&profile="+itoa(id), "", hx)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "You missed 1 day") {
		t.Fatalf("advance 2 = %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "Reset clock") {
		t.Error("no reset button")
	}
	rec = d.do("POST", "/demo/reset?profile="+itoa(id), "", hx)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "You missed") {
		t.Fatalf("reset = %d", rec.Code)
	}
	if rec := d.do("POST", "/demo/advance?days=9&profile="+itoa(id), "", hx); !strings.Contains(rec.Body.String(), "notice") {
		t.Errorf("days=9 should answer a notice, got %d", rec.Code)
	}
}

func TestAPIPathHasPlan(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	rec := f.do("GET", "/api/v1/profiles/"+itoa(id)+"/path", "", nil)
	var out struct {
		Plan struct {
			Today      []map[string]any `json:"today"`
			Finish     string           `json:"finish"`
			MissedDays *int             `json:"missed_days"`
			SlipDays   *int             `json:"slip_days"`
		} `json:"plan"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Plan.Today) == 0 || out.Plan.Finish == "" || out.Plan.MissedDays == nil || out.Plan.SlipDays == nil {
		t.Errorf("plan = %+v", out.Plan)
	}
}

func TestLevelNone(t *testing.T) {
	if got := levelName(0); got != "None" {
		t.Errorf("levelName(0) = %q, want None", got)
	}
	if got := levelName(profile.Expert); got != profile.Expert.String() {
		t.Errorf("levelName(Expert) = %q", got)
	}
}

func TestDoneStepsCollapsed(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	key := firstStepKey(t, f, id)
	f.do("POST", idPath(id, "/steps/"+key), "status=done", nil)
	b := f.do("GET", idPath(id, ""), "", nil).Body.String()
	if !strings.Contains(b, "✓ 1 done · 0 skipped") || !strings.Contains(b, "<details") {
		t.Error("done steps not collapsed into a summary")
	}
}

func TestDebateReorderAccept(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	ctx := context.Background()
	d, err := f.svc.Dashboard(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(d.Path.Steps))
	for _, st := range d.Path.Steps {
		keys = append(keys, st.Key)
	}
	var order []string
	for i := 0; i+1 < len(keys) && order == nil; i++ {
		cand := slices.Clone(keys)
		cand[i], cand[i+1] = cand[i+1], cand[i]
		if validOrder(d.Path.Steps, cand) {
			order = cand
		}
	}
	if order == nil {
		t.Fatal("no valid swap in seed path")
	}
	ob, _ := json.Marshal(map[string]any{"verdict": "reorder", "message": "Fair point, swapping these two.", "order": order})
	f.ai.answers = map[string]string{"debate": string(ob)}

	rec := f.do("POST", idPath(id, "/debate"), "message="+url.QueryEscape("swap them"), map[string]string{"HX-Request": "true"})
	b := rec.Body.String()
	for _, want := range []string{"Fair point", "✨ AI · fake", "Accept", "Keep mine", "Proposed order"} {
		if !strings.Contains(b, want) {
			t.Errorf("debate reply lacks %q", want)
		}
	}
	form := url.Values{"base": {"1"}, "order": order}
	rec = f.do("POST", idPath(id, "/order"), form.Encode(), map[string]string{"HX-Request": "true"})
	if rec.Code != 200 {
		t.Fatalf("order = %d %s", rec.Code, rec.Body)
	}
	d, err = f.svc.Dashboard(ctx, id)
	if err != nil || d.Path.Version != 2 || d.Diff == nil || len(d.Diff.Moved) == 0 {
		t.Fatalf("dashboard = v%d diff %+v err %v", d.Path.Version, d.Diff, err)
	}
	if !strings.Contains(rec.Body.String(), "moved") || !strings.Contains(rec.Body.String(), "Path v2") {
		t.Error("diff banner missing")
	}
}

func TestCoachPartial(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	f.ai.answers = map[string]string{"coach": `{"exercise":"Write a tiny HTTP server","read":["Effective Go"],"done_when":"curl returns 200"}`}
	key := firstStepKey(t, f, id)
	rec := f.do("POST", idPath(id, "/steps/"+key+"/coach"), "", map[string]string{"HX-Request": "true"})
	b := rec.Body.String()
	for _, want := range []string{"Write a tiny HTTP server", "Effective Go", "curl returns 200", "Done when"} {
		if !strings.Contains(b, want) {
			t.Errorf("coach lacks %q: %s", want, b)
		}
	}
}

// validOrder reports whether order is a permutation that keeps every step
// after its prerequisites.
func validOrder(steps []path.Step, order []string) bool {
	re, err := path.Reorder(steps, order)
	if err != nil {
		return false
	}
	pos := map[string]int{}
	for i, st := range re {
		pos[st.Key] = i
	}
	for _, st := range re {
		for _, r := range st.Requires {
			if j, ok := pos[r]; ok && j > pos[st.Key] {
				return false
			}
		}
	}
	return true
}

func TestUnmappableGoalShowsInlineError(t *testing.T) {
	f := newFixture(t, false)
	id, err := f.svc.CreateProfile(context.Background(), profile.Profile{
		Name: "Grace", YearsExperience: 3, HomeSkillID: skPHP, DailyMinutes: 60,
		Skills: []profile.SkillLevel{{SkillID: skPHP, Level: profile.Advanced}},
	})
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{"kind": {"role"}, "text": {"Become a Rust embedded engineer"}}.Encode()
	rec := f.do("POST", idPath(id, "/goal"), form, map[string]string{"HX-Request": "true"})
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "Couldn&#39;t map the goal") && !strings.Contains(body, "Couldn't map the goal") {
		t.Fatalf("status %d, want the inline map message, got %s", rec.Code, body)
	}
	if strings.Contains(body, "Nothing to learn") {
		t.Error("unmappable goal shows Nothing to learn")
	}
}

func TestGapsEmptyStates(t *testing.T) {
	f := newFixture(t, false)
	id, err := f.svc.CreateProfile(context.Background(), profile.Profile{
		Name: "Linus", YearsExperience: 3, HomeSkillID: skPHP, DailyMinutes: 60,
		Skills: []profile.SkillLevel{{SkillID: skPHP, Level: profile.Advanced}},
	})
	if err != nil {
		t.Fatal(err)
	}
	b := f.do("GET", idPath(id, ""), "", nil).Body.String()
	if !strings.Contains(b, "Set a goal to see your gaps") || strings.Contains(b, "Nothing to learn") {
		t.Error("profile without requirements must ask for a goal")
	}
	// Requirements exist and the user removes every resulting gap.
	if _, err := f.svc.SetGoal(context.Background(), id, profile.Goal{Kind: profile.GoalStack, Text: "Go backend"}, "go-backend"); err != nil {
		t.Fatal(err)
	}
	gaps, err := f.svc.Gaps(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range gaps {
		if err := f.svc.RemoveGap(context.Background(), id, g.SkillID); err != nil {
			t.Fatal(err)
		}
	}
	b = f.do("GET", idPath(id, ""), "", nil).Body.String()
	if !strings.Contains(b, "Nothing to learn for this goal") {
		t.Error("requirements without gaps must show Nothing to learn")
	}
}

func TestUpdateProfileAPIIgnoresGoal(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	before, err := f.svc.Profile(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"name":"Ada Seed","years_experience":8,"home_skill_id":1,"daily_minutes":60,"skills":[{"skill_id":1,"level":4}],"goal":{"kind":"bogus","text":"x"}}`
	rec := f.do("PUT", "/api/v1/profiles/"+itoa(id), body, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	after, err := f.svc.Profile(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if after.Goal != before.Goal {
		t.Errorf("goal changed: %+v -> %+v", before.Goal, after.Goal)
	}
}

func TestGeneratedTopicBadgeAndResource(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, false)
	id := f.seed(t)
	// Stored topics bypass the advisor validation here on purpose: the
	// template must still refuse unsafe links.
	topics := []catalog.Topic{
		{Key: "gen-19-1", SkillID: 19, Title: "Redis data types", Level: 1, Minutes: 30, Resource: "https://redis.io/docs/"},
		{Key: "gen-19-2", SkillID: 19, Title: "Evil <b>topic</b>", Level: 2, Minutes: 30, Resource: "javascript:alert(1)"},
		{Key: "gen-19-3", SkillID: 19, Title: "Plain http topic", Level: 3, Minutes: 30, Resource: "http://example.com/x"},
	}
	if err := f.svc.Store.SaveGeneratedTopics(ctx, 19, "fake", topics); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.AddGap(ctx, id, 19, profile.Advanced); err != nil {
		t.Fatal(err)
	}
	d, _ := f.svc.Dashboard(ctx, id)
	if _, err := f.svc.Regenerate(ctx, id, d.Path.Version, false); err != nil {
		t.Fatal(err)
	}
	body := f.do("GET", idPath(id, ""), "", nil).Body.String()
	if strings.Count(body, "✨ AI topic") != 3 {
		t.Errorf("badge count = %d", strings.Count(body, "✨ AI topic"))
	}
	if !strings.Contains(body, `href="https://redis.io/docs/"`) || !strings.Contains(body, `rel="noopener noreferrer nofollow"`) || !strings.Contains(body, "Resource (redis.io) ↗") {
		t.Error("https resource link missing")
	}
	for _, bad := range []string{"javascript:", `href="http://example.com`, "<b>topic</b>"} {
		if strings.Contains(body, bad) {
			t.Errorf("body contains %q", bad)
		}
	}
	if strings.Contains(body, " style=") || strings.Contains(body, "hx-on") {
		t.Error("inline style or hx-on in the page")
	}
}

func TestJSONDeleteSkillTopics(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, false)
	topics := []catalog.Topic{{Key: "gen-19-1", SkillID: 19, Title: "Redis data types", Level: 1, Minutes: 30}}
	if err := f.svc.Store.SaveGeneratedTopics(ctx, 19, "fake", topics); err != nil {
		t.Fatal(err)
	}
	if rec := f.do("DELETE", "/api/v1/skills/19/topics", "", nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body)
	}
	if got, _ := f.svc.Store.GeneratedTopics(ctx, 19); len(got) != 0 {
		t.Errorf("topics remain: %v", got)
	}
	if rec := f.do("DELETE", "/api/v1/skills/abc/topics", "", nil); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("bad id = %d", rec.Code)
	}
	if rec := f.do("DELETE", "/api/v1/skills/999999/topics", "", nil); rec.Code != http.StatusNotFound {
		t.Errorf("unknown skill = %d", rec.Code)
	}
}

func TestCoachGetDoesNotCallProvider(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	key := firstStepKey(t, f, id)
	before := f.ai.calls.Load()
	rec := f.do("GET", idPath(id, "/steps/"+key+"/coach"), "", map[string]string{"HX-Request": "true"})
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET status = %d, want 405", rec.Code)
	}
	if got := f.ai.calls.Load(); got != before {
		t.Errorf("GET made %d provider calls", got-before)
	}
	rec = f.do("POST", idPath(id, "/steps/"+key+"/coach"), "", map[string]string{"Sec-Fetch-Site": "cross-site"})
	if rec.Code != http.StatusForbidden {
		t.Errorf("cross-origin POST status = %d, want 403", rec.Code)
	}
	if got := f.ai.calls.Load(); got != before {
		t.Errorf("blocked POST made %d provider calls", got-before)
	}
}

func TestCredentialsFallbackBadge(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	f.ai.err = fmt.Errorf("x: %w: %w: %w", agent.ErrCredentials, agent.ErrUnavailable, agent.ErrPermanent)
	rec := f.do("POST", idPath(id, "/path"), "base=1&ai=1", map[string]string{"HX-Request": "true"})
	rec = f.pollJob(t, id, rec)
	b := rec.Body.String()
	if !strings.Contains(b, "AI provider rejected the credentials — check Settings") {
		t.Errorf("badge lacks the credentials message:\n%.800s", b)
	}
	if strings.Contains(b, "AI unavailable") {
		t.Errorf("badge still says AI unavailable:\n%.800s", b)
	}
}

func TestHeaderClassDoesNotCollideWithProgressBar(t *testing.T) {
	f := newFixture(t, true)
	b := f.do("GET", "/", "", nil).Body.String()
	if !strings.Contains(b, `class="wrap topbar-in"`) || strings.Contains(b, `class="wrap bar"`) {
		t.Errorf("header container must not use the .bar progress class:\n%.600s", b)
	}
}
