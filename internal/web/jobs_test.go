package web

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Catlike14/stackbridge/internal/agent"
	"github.com/Catlike14/stackbridge/internal/app"
)

var jobHrefRE = regexp.MustCompile(`hx-get="(/profiles/\d+/jobs/[0-9a-f]+)"`)

var hxHdr = map[string]string{"HX-Request": "true"}

// pollJob follows the job panel in rec until the poll answer is no longer the
// panel, and returns that answer. Polling is bounded to 5 s.
func (f *fixture) pollJob(t *testing.T, id int64, rec *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		m := jobHrefRE.FindStringSubmatch(rec.Body.String())
		if m == nil {
			return rec
		}
		time.Sleep(5 * time.Millisecond)
		rec = f.do("GET", m[1], "", hxHdr)
		if rec.Code != http.StatusOK {
			t.Fatalf("poll status = %d: %.200s", rec.Code, rec.Body)
		}
	}
	t.Fatal("job still running after 5 s")
	return rec
}

// gateProvider blocks every call until release is closed.
type gateProvider struct {
	*fakeAI
	started chan struct{}
	release chan struct{}
}

func (g *gateProvider) Complete(ctx context.Context, req agent.Request) (agent.Completion, error) {
	select {
	case g.started <- struct{}{}:
	default:
	}
	select {
	case <-g.release:
	case <-ctx.Done():
		return agent.Completion{}, ctx.Err()
	}
	return g.fakeAI.Complete(ctx, req)
}

func gated(t *testing.T, f *fixture) *gateProvider {
	t.Helper()
	g := &gateProvider{fakeAI: f.ai, started: make(chan struct{}, 1), release: make(chan struct{})}
	f.svc.Advisor.Chain.Providers = []agent.Completer{g}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = f.svc.Shutdown(ctx)
	})
	return g
}

func TestRegenerateAIRunsInBackground(t *testing.T) {
	f := newFixture(t, true)
	id := f.seed(t)
	g := gated(t, f)

	start := time.Now()
	rec := f.do("POST", idPath(id, "/path"), "base=1&ai=1", hxHdr)
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Errorf("start took %v, want < 100 ms", d)
	}
	b := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(b, `id="regen-job"`) || !strings.Contains(b, "The AI is working") ||
		!strings.Contains(b, `hx-trigger="every 2s"`) {
		t.Fatalf("start = %d, want the job panel:\n%.500s", rec.Code, b)
	}
	select {
	case <-g.started:
	case <-time.After(5 * time.Second):
		t.Fatal("AI call never started")
	}
	// A second click shares the job.
	again := f.do("POST", idPath(id, "/path"), "base=1&ai=1", hxHdr)
	if jobHrefRE.FindString(again.Body.String()) != jobHrefRE.FindString(b) {
		t.Errorf("second start created another job:\n%s\n%s", b, again.Body)
	}
	// While it runs, polling returns the panel again.
	poll := f.do("GET", jobHrefRE.FindStringSubmatch(b)[1], "", hxHdr)
	if poll.Code != 200 || !strings.Contains(poll.Body.String(), `id="regen-job"`) || poll.Header().Get("HX-Retarget") != "" {
		t.Errorf("poll while running = %d %q:\n%.300s", poll.Code, poll.Header().Get("HX-Retarget"), poll.Body)
	}
	close(g.release)
	done := f.pollJob(t, id, poll)
	if done.Header().Get("HX-Retarget") != "#dash" || done.Header().Get("HX-Reswap") != "outerHTML" {
		t.Errorf("done headers = %q %q", done.Header().Get("HX-Retarget"), done.Header().Get("HX-Reswap"))
	}
	db := done.Body.String()
	if !strings.Contains(db, `id="dash"`) || !strings.Contains(db, "✨ AI · fake") || strings.Contains(db, `id="regen-job"`) {
		t.Errorf("done body lacks the dashboard with the AI badge:\n%.800s", db)
	}
}

func TestJobFallbackNoticeMatchesSync(t *testing.T) {
	f := newFixture(t, true)
	id := f.seed(t)
	f.svc.Advisor.Chain.Faults = f.faults
	if rec := f.do("POST", "/agent/fault", "mode=garbage", hxHdr); rec.Code != 200 {
		t.Fatalf("fault = %d", rec.Code)
	}
	// Synchronous reference: the same request without htmx's ai=1 shortcut is
	// the JSON-less form post, answered with a redirect carrying the notice.
	sync := f.do("POST", idPath(id, "/path"), "base=1&ai=1", nil)
	loc := sync.Header().Get("Location")
	if sync.Code != http.StatusSeeOther || !strings.Contains(loc, "notice=") {
		t.Fatalf("sync = %d %q", sync.Code, loc)
	}

	u, err := url.Parse(loc)
	if err != nil {
		t.Fatal(err)
	}
	syncNotice := u.Query().Get("notice")

	rec := f.pollJob(t, id, f.do("POST", idPath(id, "/path"), "base=2&ai=1", hxHdr))
	b := rec.Body.String()
	if !strings.Contains(b, `<div class="notice warn">`+html.EscapeString(syncNotice)+`</div>`) {
		t.Errorf("job notice differs from the synchronous one %q:\n%.1200s", syncNotice, b)
	}
	want := "⚠ AI returned invalid output. Showing rule-based result."
	if !strings.Contains(b, "AI returned invalid output. Showing rule-based result.") {
		t.Errorf("job result lacks the fallback notice:\n%.1200s", b)
	}
	if !strings.Contains(b, want) {
		t.Errorf("job result lacks the badge %q", want)
	}
	if !strings.Contains(b, `hx-swap-oob="true"`) {
		t.Error("notice is not out of band")
	}
}

func TestJobStaleBaseShowsNotice(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	rec := f.pollJob(t, id, f.do("POST", idPath(id, "/path"), "base=0&ai=1", hxHdr))
	b := rec.Body.String()
	if rec.Code != 200 || rec.Header().Get("HX-Retarget") != "#dash" || !strings.Contains(b, "Path changed meanwhile — reload") ||
		!strings.Contains(b, `class="notice warn"`) {
		t.Errorf("stale job = %d %q:\n%.600s", rec.Code, rec.Header().Get("HX-Retarget"), b)
	}
}

func TestJobUnknown(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	rec := f.do("GET", idPath(id, "/jobs/deadbeef"), "", nil)
	if rec.Code != 404 || !strings.Contains(rec.Body.String(), "This job has expired — reload") {
		t.Errorf("plain = %d %s", rec.Code, rec.Body)
	}
	rec = f.do("GET", idPath(id, "/jobs/deadbeef"), "", hxHdr)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "This job has expired — reload") {
		t.Errorf("htmx = %d %s", rec.Code, rec.Body)
	}
}

func TestRulesRegenerateStaysSynchronous(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	rec := f.do("POST", idPath(id, "/path"), "base=1&ai=0", hxHdr)
	if strings.Contains(rec.Body.String(), "regen-job") || !strings.Contains(rec.Body.String(), "⚙ rules") {
		t.Errorf("rules regenerate = %d:\n%.400s", rec.Code, rec.Body)
	}
}

func TestJobPanelSurvivesDashRerender(t *testing.T) {
	f := newFixture(t, true)
	id := f.seed(t)
	g := gated(t, f)
	rec := f.do("POST", idPath(id, "/path"), "base=1&ai=1", hxHdr)
	if !strings.Contains(rec.Body.String(), `id="regen-job"`) {
		t.Fatalf("no panel: %.300s", rec.Body)
	}
	rec = f.do("POST", idPath(id, "/steps/"+bigStepKey(t, f, id)+"/progress"), "minutes=5", hxHdr)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `id="regen-job"`) || !strings.Contains(rec.Body.String(), `id="regen-slot"`) {
		t.Errorf("dash re-render lost the panel: %d %.300s", rec.Code, rec.Body)
	}
	if page := f.do("GET", idPath(id, ""), "", nil); !strings.Contains(page.Body.String(), `id="regen-job"`) {
		t.Error("reload lost the panel")
	}
	close(g.release)
	done := f.pollJob(t, id, f.do("GET", jobHrefRE.FindStringSubmatch(rec.Body.String())[1], "", hxHdr))
	if strings.Contains(done.Body.String(), `id="regen-job"`) {
		t.Error("final dash still has the panel")
	}
	if page := f.do("GET", idPath(id, ""), "", nil); strings.Contains(page.Body.String(), `id="regen-job"`) {
		t.Error("page after the job still has the panel")
	}
}

func TestJobProfileDeletedShowsExpired(t *testing.T) {
	f := newFixture(t, true)
	id := f.seed(t)
	g := gated(t, f)
	rec := f.do("POST", idPath(id, "/path"), "base=1&ai=1", hxHdr)
	href := jobHrefRE.FindStringSubmatch(rec.Body.String())[1]
	if d := f.do("POST", idPath(id, "/delete"), "", hxHdr); d.Code >= 400 {
		t.Fatalf("delete = %d", d.Code)
	}
	close(g.release)
	time.Sleep(100 * time.Millisecond)
	poll := f.do("GET", href, "", hxHdr)
	if poll.Code != 200 || !strings.Contains(poll.Body.String(), "This job has expired") {
		t.Errorf("poll = %d %.300s", poll.Code, poll.Body)
	}
}

func TestStartRegenerateShuttingDown(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = f.svc.Shutdown(ctx)
	rec := f.do("POST", idPath(id, "/path"), "base=1&ai=1", hxHdr)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Server is restarting — try again") || !strings.Contains(rec.Body.String(), "notice warn") {
		t.Errorf("= %d %.300s", rec.Code, rec.Body)
	}
}

func TestStatusForShuttingDown(t *testing.T) {
	if got := statusFor(fmt.Errorf("x: %w", app.ErrShuttingDown)); got != http.StatusServiceUnavailable {
		t.Errorf("status = %d", got)
	}
}
