package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

var feedURLRE = regexp.MustCompile(`/calendar/[0-9a-f]{32}\.ics`)

func feedPath(t *testing.T, f *fixture, id int64) string {
	t.Helper()
	tok, err := f.svc.CalendarToken(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return "/calendar/" + tok + ".ics"
}

func TestCalendarDownloadNeedsAuth(t *testing.T) {
	f := authFixture(t, nil)
	id := f.seed(t)
	target := idPath(id, "/calendar.ics")
	if rec := f.do("GET", target, "", nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("anonymous download = %d, want 303", rec.Code)
	}
	if rec := f.do("POST", idPath(id, "/calendar/rotate"), "", nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("anonymous rotate = %d, want 303", rec.Code)
	}
	c := sessionCookie(login(f, testPassword))
	rec := f.do("GET", target, "", map[string]string{"Cookie": c.String()})
	if rec.Code != 200 {
		t.Fatalf("download = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/calendar; charset=utf-8" {
		t.Errorf("content type %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); cd != `attachment; filename="stackbridge.ics"` {
		t.Errorf("disposition %q", cd)
	}
	b := rec.Body.String()
	if !strings.HasPrefix(b, "BEGIN:VCALENDAR\r\n") || !strings.Contains(b, "BEGIN:VEVENT") || !strings.Contains(b, "DTSTART:") {
		t.Errorf("body = %q", b)
	}
}

func TestCalendarFeedPublic(t *testing.T) {
	f := authFixture(t, nil)
	id := f.seed(t)
	rec := f.do("GET", feedPath(t, f, id), "", nil)
	if rec.Code != 200 || !strings.HasPrefix(rec.Body.String(), "BEGIN:VCALENDAR\r\n") {
		t.Fatalf("feed = %d %q", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/calendar; charset=utf-8" {
		t.Errorf("content type %q", ct)
	}
}

func TestCalendarFeedNotFoundIsUniform(t *testing.T) {
	f := authFixture(t, nil)
	id := f.seed(t)
	old := feedPath(t, f, id)
	c := sessionCookie(login(f, testPassword))
	if rec := f.do("POST", idPath(id, "/calendar/rotate"), "", map[string]string{"Cookie": c.String()}); rec.Code != http.StatusSeeOther {
		t.Fatalf("rotate = %d", rec.Code)
	}
	fresh := feedPath(t, f, id)
	if fresh == old {
		t.Fatal("token did not change")
	}
	if rec := f.do("GET", fresh, "", nil); rec.Code != 200 {
		t.Errorf("new token = %d", rec.Code)
	}
	if err := f.svc.DeleteProfile(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	var first string
	for name, target := range map[string]string{
		"rotated":   old,
		"deleted":   fresh,
		"unknown":   "/calendar/" + strings.Repeat("0", 32) + ".ics",
		"malformed": "/calendar/x.ics",
		"uppercase": "/calendar/" + strings.Repeat("A", 32) + ".ics",
		"long":      "/calendar/" + strings.Repeat("a", 33) + ".ics",
	} {
		rec := f.do("GET", target, "", nil)
		if name == "malformed" || name == "uppercase" || name == "long" {
			// Not exempt from auth: these go to the login page.
			if rec.Code != http.StatusSeeOther {
				t.Errorf("%s = %d, want login redirect", name, rec.Code)
			}
			continue
		}
		if rec.Code != 404 {
			t.Errorf("%s = %d, want 404", name, rec.Code)
			continue
		}
		if first == "" {
			first = rec.Body.String()
		} else if rec.Body.String() != first {
			t.Errorf("%s body %q differs from %q", name, rec.Body, first)
		}
	}
}

func TestCalendarFeedMalformedWithoutAuthIs404(t *testing.T) {
	f := newFixture(t, false)
	f.seed(t)
	for _, target := range []string{"/calendar/x.ics", "/calendar/" + strings.Repeat("g", 32) + ".ics", "/calendar/" + strings.Repeat("a", 32)} {
		if rec := f.do("GET", target, "", nil); rec.Code != 404 {
			t.Errorf("%s = %d, want 404", target, rec.Code)
		}
	}
}

func TestCalendarExemptionIsStrict(t *testing.T) {
	f := authFixture(t, nil)
	id := f.seed(t)
	good := feedPath(t, f, id)
	tok := strings.TrimSuffix(strings.TrimPrefix(good, "/calendar/"), ".ics")
	for _, target := range []string{
		"/calendar/x.ics/../profiles",
		"/calendar/" + tok + ".ics/../../profiles",
		"/calendar/../profiles/" + itoa(id),
		"/calendar/" + tok + ".ics/",
		"/calendar/" + tok + ".ics/extra",
		"/calendar/" + tok + ".ics%2F..%2Fprofiles",
		"/calendar/" + tok + ".ICS",
		"/calendar//" + tok + ".ics",
		"/calendar/" + tok + ".ics.txt",
		"/calendar/" + strings.ToUpper(tok) + ".ics",
		"/calendar/" + tok[:31] + ".ics",
	} {
		rec := f.do("GET", target, "", nil)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
			t.Errorf("GET %s = %d %q, want login redirect", target, rec.Code, rec.Header().Get("Location"))
		}
	}
	for _, m := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		if rec := f.do(m, good, "", nil); rec.Code == 200 {
			t.Errorf("%s feed = 200", m)
		}
	}
	if rec := f.do("POST", good, "", nil); rec.Code != http.StatusSeeOther {
		t.Errorf("POST feed = %d, want login redirect", rec.Code)
	}
}

func TestStudyTimeFormAndFeedURL(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	form := url.Values{"name": {"Ada Seed"}, "years": {"8"}, "daily": {"60"}, "study_time": {"07:15"}}
	if rec := f.do("POST", idPath(id, ""), form.Encode(), nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("save = %d %s", rec.Code, rec.Body)
	}
	p, err := f.svc.Profile(context.Background(), id)
	if err != nil || p.StudyTime != "07:15" {
		t.Fatalf("study time = %q, %v", p.StudyTime, err)
	}
	// A form without study_time keeps the stored value.
	form.Del("study_time")
	f.do("POST", idPath(id, ""), form.Encode(), nil)
	if p, _ = f.svc.Profile(context.Background(), id); p.StudyTime != "07:15" {
		t.Errorf("study time reset to %q", p.StudyTime)
	}
	form.Set("study_time", "25:99")
	if rec := f.do("POST", idPath(id, ""), form.Encode(), nil); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("bad study time = %d, want 422", rec.Code)
	}
	body := f.do("GET", idPath(id, ""), "", nil).Body.String()
	for _, want := range []string{`<input name="study_time" type="time" value="07:15">`, "Add to calendar", "http://example.com/calendar/", "New link"} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if !feedURLRE.MatchString(body) {
		t.Error("page lacks a feed URL")
	}
	// The ICS uses the study time.
	if b := f.do("GET", feedPath(t, f, id), "", nil).Body.String(); !strings.Contains(b, "T071500\r\n") {
		t.Errorf("feed ignores study time: %q", b)
	}
}

func TestFeedURLSchemeAndEscaping(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	req := httptestRequest("GET", idPath(id, ""))
	req.Host = `evil"><script>x</script>.test`
	rec := serve(f, req)
	if strings.Contains(rec.Body.String(), "<script>x") {
		t.Error("host header not escaped")
	}
	req = httptestRequest("GET", idPath(id, ""))
	req.Header.Set("X-Forwarded-Proto", "https")
	if b := serve(f, req).Body.String(); strings.Contains(b, "https://example.com/calendar/") {
		t.Error("forwarded proto must not be trusted")
	}
}

func TestRotateFromPageShowsNewLink(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	old := feedPath(t, f, id)
	rec := f.do("POST", idPath(id, "/calendar/rotate"), "", map[string]string{"HX-Request": "true"})
	if rec.Code != 200 || strings.Contains(rec.Body.String(), old) {
		t.Fatalf("rotate = %d, old link still shown", rec.Code)
	}
	if rec := f.do("GET", old, "", nil); rec.Code != 404 {
		t.Errorf("old link = %d", rec.Code)
	}
}

func httptestRequest(method, target string) *http.Request {
	return httptest.NewRequest(method, target, nil)
}

func serve(f *fixture, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	return rec
}

func TestCalendarFeedHeadIsPublic(t *testing.T) {
	f := authFixture(t, nil)
	id := f.seed(t)
	if rec := f.do("HEAD", feedPath(t, f, id), "", nil); rec.Code != 200 {
		t.Fatalf("HEAD feed = %d, want 200", rec.Code)
	}
}

func TestLogPathRedactsFeedToken(t *testing.T) {
	tok := strings.Repeat("ab", 16)
	tests := []struct{ path, want string }{
		{"/calendar/" + tok + ".ics", "/calendar/[redacted].ics"},
		{"/calendar/whatever", "/calendar/[redacted].ics"},
		{"/profiles/1", "/profiles/1"},
	}
	for _, tt := range tests {
		r := httptest.NewRequest("GET", tt.path, nil)
		if got := logPath(r); got != tt.want {
			t.Errorf("logPath(%q) = %q, want %q", tt.path, got, tt.want)
		}
	}
}
