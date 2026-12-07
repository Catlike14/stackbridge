package web

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// bigStepKey returns the key of the first open step with at least 40 minutes.
func bigStepKey(t *testing.T, f *fixture, id int64) string {
	t.Helper()
	d, err := f.svc.Dashboard(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range d.Path.Steps {
		if st.Status == "todo" && st.Mode != "skip" && st.Minutes >= 40 {
			return st.Key
		}
	}
	t.Fatal("no step with at least 40 minutes")
	return ""
}

func TestTodayItemHasDoneButton(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	d, err := f.svc.Dashboard(context.Background(), id)
	if err != nil || len(d.Plan.Today.Items) == 0 {
		t.Fatalf("dashboard: %v", err)
	}
	it := d.Plan.Today.Items[0]
	b := f.do("GET", idPath(id, ""), "", nil).Body.String()
	for _, want := range []string{
		`hx-post="/profiles/` + itoa(id) + `/steps/` + it.Key + `/progress"`,
		`name="minutes" value="` + itoa(int64(it.Minutes)) + `"`,
	} {
		if !strings.Contains(b, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	for _, bad := range []string{"hx-on", "onclick=", "style="} {
		if strings.Contains(b, bad) {
			t.Errorf("page contains %q", bad)
		}
	}
}

func TestProgressPage(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	d, _ := f.svc.Dashboard(context.Background(), id)
	it := d.Plan.Today.Items[0]
	hx := map[string]string{"HX-Request": "true"}
	rec := f.do("POST", idPath(id, "/steps/"+it.Key+"/progress"), "minutes="+itoa(int64(it.Minutes)), hx)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Learning path") {
		t.Fatalf("progress = %d %s", rec.Code, rec.Body)
	}
	d, _ = f.svc.Dashboard(context.Background(), id)
	for _, st := range d.Path.Steps {
		if st.Key == it.Key && st.DoneMinutes != it.Minutes {
			t.Errorf("done minutes = %d, want %d", st.DoneMinutes, it.Minutes)
		}
	}
	rec = f.do("POST", idPath(id, "/steps/"+it.Key+"/progress"), "minutes=abc", hx)
	if rec.Header().Get("HX-Retarget") != "#notice" {
		t.Errorf("bad minutes: retarget %q, status %d", rec.Header().Get("HX-Retarget"), rec.Code)
	}
	if rec := f.do("POST", idPath(id, "/steps/"+bigStepKey(t, f, id)+"/progress"), "minutes=5", nil); rec.Code != 303 {
		t.Errorf("no-JS post = %d, want 303", rec.Code)
	}
}

func TestPathListShowsProgress(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	key := bigStepKey(t, f, id)
	if _, err := f.svc.CompletePart(context.Background(), id, key, 10); err != nil {
		t.Fatal(err)
	}
	b := f.do("GET", idPath(id, ""), "", nil).Body.String()
	if !strings.Contains(b, "10 of ") {
		t.Errorf("path list lacks \"10 of N min\"")
	}
}

func TestProgressAPI(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	base := "/api/v1/profiles/" + itoa(id)
	key := bigStepKey(t, f, id)
	rec := f.do("POST", base+"/steps/"+key+"/progress", `{"minutes":10}`, nil)
	if rec.Code != 200 {
		t.Fatalf("progress = %d %s", rec.Code, rec.Body)
	}
	var got stepDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Key != key || got.DoneMinutes != 10 {
		t.Errorf("step = %+v, want key %s done_minutes 10", got, key)
	}
	for _, c := range []struct {
		name, key, body string
		want            int
	}{
		{"bad json", key, `{"minutes":`, 400},
		{"unknown field", key, `{"mins":5}`, 400},
		{"too many minutes", key, `{"minutes":100000}`, 422},
		{"zero minutes", key, `{"minutes":0}`, 422},
		{"unknown key", "nope", `{"minutes":5}`, 404},
	} {
		if rec := f.do("POST", base+"/steps/"+c.key+"/progress", c.body, nil); rec.Code != c.want {
			t.Errorf("%s = %d %s, want %d", c.name, rec.Code, rec.Body, c.want)
		}
	}
}
