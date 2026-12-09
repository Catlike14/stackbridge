package web

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"
)

func (f *fixture) profileCount(t *testing.T) int {
	t.Helper()
	ps, err := f.svc.Profiles(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return len(ps)
}

func TestExportImportAPI(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	rec := f.do("GET", "/api/v1/profiles/"+itoa(id)+"/export", "", nil)
	if rec.Code != 200 {
		t.Fatalf("export = %d %s", rec.Code, rec.Body)
	}
	if cd := rec.Header().Get("Content-Disposition"); cd != `attachment; filename="stackbridge-profile-`+itoa(id)+`.json"` {
		t.Errorf("Content-Disposition = %q", cd)
	}
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"format_version", "exported_at", "profile", "requirements", "overrides", "completions", "path"} {
		if _, ok := doc[k]; !ok {
			t.Errorf("export lacks %q", k)
		}
	}
	rec2 := f.do("POST", "/api/v1/profiles/import", rec.Body.String(), nil)
	if rec2.Code != 201 {
		t.Fatalf("import = %d %s", rec2.Code, rec2.Body)
	}
	var out struct{ ID int64 }
	if err := json.Unmarshal(rec2.Body.Bytes(), &out); err != nil || out.ID == 0 || out.ID == id {
		t.Fatalf("import body %s", rec2.Body)
	}
	if rec := f.do("GET", "/profiles/"+itoa(out.ID), "", nil); rec.Code != 200 {
		t.Errorf("imported dashboard = %d", rec.Code)
	}
	if rec := f.do("GET", "/api/v1/profiles/999/export", "", nil); rec.Code != 404 {
		t.Errorf("unknown export = %d", rec.Code)
	}
}

func TestImportRejectsAPI(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	good := f.do("GET", "/api/v1/profiles/"+itoa(id)+"/export", "", nil).Body.String()
	tests := []struct {
		name, body string
		want       int
	}{
		{"wrong version", strings.Replace(good, `"format_version": 1`, `"format_version": 7`, 1), 422},
		{"unknown skill", strings.Replace(good, `"skill_id": 1,`, `"skill_id": 99999,`, 1), 422},
		{"invalid level", strings.Replace(good, `"level": 5`, `"level": 9`, 1), 422},
		{"unknown requires key", strings.Replace(good, `"requires": []`, `"requires": ["nope"]`, 1), 422},
		{"truncated", good[:len(good)/2], 400},
		{"unknown field", strings.Replace(good, `"profile"`, `"extra": 1, "profile"`, 1), 400},
		{"not json", "nope", 400},
		{"trailing data", good + ` {}`, 400},
		{"huge minutes", strings.Replace(good, `"minutes": 45`, `"minutes": 2000000000`, 1), 422},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.body == good {
				t.Fatal("test mutation did not change the body")
			}
			body := tt.body
			if !strings.HasPrefix(body, "{") {
				body = "{" + body
			}
			rec := f.do("POST", "/api/v1/profiles/import", body, nil)
			if rec.Code != tt.want {
				t.Errorf("status %d, want %d: %s", rec.Code, tt.want, rec.Body)
			}
			if n := f.profileCount(t); n != 1 {
				t.Errorf("%d profiles, want 1", n)
			}
		})
	}
}

func TestImportTooLarge(t *testing.T) {
	f := newFixture(t, false)
	big := `{"format_version":1,"profile":{"name":"` + strings.Repeat("a", 9<<20) + `"}}`
	if rec := f.do("POST", "/api/v1/profiles/import", big, nil); rec.Code != 413 && rec.Code != 400 {
		t.Errorf("api = %d", rec.Code)
	}
	rec := f.upload(t, big)
	if rec.Code != 413 && rec.Code != 400 {
		t.Errorf("html = %d", rec.Code)
	}
	if n := f.profileCount(t); n != 0 {
		t.Errorf("%d profiles", n)
	}
}

func (f *fixture) upload(t *testing.T, content string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "p.json")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte(content))
	_ = mw.Close()
	req := httptest.NewRequest("POST", "/profiles/import", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	return rec
}

func TestImportHTML(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	doc := f.do("GET", "/api/v1/profiles/"+itoa(id)+"/export", "", nil).Body.String()
	rec := f.upload(t, doc)
	if rec.Code != 303 || !strings.HasPrefix(rec.Header().Get("Location"), "/profiles/") {
		t.Fatalf("upload = %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if n := f.profileCount(t); n != 2 {
		t.Errorf("%d profiles, want 2", n)
	}
	if rec := f.upload(t, "{broken"); rec.Code != 400 {
		t.Errorf("broken upload = %d", rec.Code)
	}
	if n := f.profileCount(t); n != 2 {
		t.Errorf("%d profiles, want 2", n)
	}
}

func TestDeleteProfileRoutes(t *testing.T) {
	f := newFixture(t, false)
	a, b := f.seed(t), f.seed(t)
	if rec := f.do("DELETE", "/api/v1/profiles/"+itoa(a), "", nil); rec.Code != 204 {
		t.Fatalf("api delete = %d", rec.Code)
	}
	if rec := f.do("GET", "/api/v1/profiles/"+itoa(a), "", nil); rec.Code != 404 {
		t.Errorf("after delete = %d", rec.Code)
	}
	if rec := f.do("DELETE", "/api/v1/profiles/"+itoa(a), "", nil); rec.Code != 404 {
		t.Errorf("second delete = %d", rec.Code)
	}
	rec := f.do("POST", "/profiles/"+itoa(b)+"/delete", "x=1", nil)
	if rec.Code != 303 || rec.Header().Get("Location") != "/" {
		t.Errorf("html delete = %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if n := f.profileCount(t); n != 0 {
		t.Errorf("%d profiles", n)
	}
	c := f.seed(t)
	rec = f.do("POST", "/profiles/"+itoa(c)+"/delete", "x=1", map[string]string{"HX-Request": "true"})
	if rec.Code != 200 || rec.Header().Get("HX-Redirect") != "/" {
		t.Errorf("htmx delete = %d %v", rec.Code, rec.Header())
	}
}

func TestExportControlsInPages(t *testing.T) {
	f := newFixture(t, false)
	id := f.seed(t)
	dash := f.do("GET", "/profiles/"+itoa(id), "", nil).Body.String()
	for _, want := range []string{`/api/v1/profiles/` + itoa(id) + `/export`, `hx-confirm=`, `/profiles/` + itoa(id) + `/delete`} {
		if !strings.Contains(dash, want) {
			t.Errorf("dashboard lacks %q", want)
		}
	}
	home := f.do("GET", "/", "", nil).Body.String()
	if !strings.Contains(home, `enctype="multipart/form-data"`) || !strings.Contains(home, `action="/profiles/import"`) {
		t.Error("profiles page lacks the import form")
	}
}
