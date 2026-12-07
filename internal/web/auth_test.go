package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

const testPassword = "s3cret-pass"

// authFixture is a fixture whose server requires testPassword. now is the
// clock used for cookie expiry.
func authFixture(t *testing.T, now *time.Time) *fixture {
	t.Helper()
	f := newFixture(t, false)
	auth, err := NewAuth(context.Background(), testPassword, f.svc.Store)
	if err != nil {
		t.Fatal(err)
	}
	if now != nil {
		auth.Now = func() time.Time { return *now }
	}
	f.h = NewServer(f.svc, Options{
		Faults: f.faults, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth: auth,
	})
	return f
}

func login(f *fixture, password string) *httptest.ResponseRecorder {
	return f.do("POST", "/login", url.Values{"password": {password}}.Encode(), nil)
}

func sessionCookie(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookieName {
			return c
		}
	}
	return nil
}

func TestAuth(t *testing.T) {
	t.Run("no cookie redirects", func(t *testing.T) {
		f := authFixture(t, nil)
		rec := f.do("GET", "/", "", nil)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
			t.Fatalf("got %d %q", rec.Code, rec.Header().Get("Location"))
		}
		rec = f.do("POST", "/settings/test?provider=x", "", map[string]string{"HX-Request": "true"})
		if rec.Code != http.StatusUnauthorized || rec.Header().Get("HX-Redirect") != "/login" {
			t.Fatalf("htmx got %d %q", rec.Code, rec.Header().Get("HX-Redirect"))
		}
	})
	t.Run("wrong password", func(t *testing.T) {
		f := authFixture(t, nil)
		rec := login(f, "nope")
		if rec.Code != http.StatusUnauthorized || sessionCookie(rec) != nil {
			t.Fatalf("got %d cookie=%v", rec.Code, sessionCookie(rec))
		}
		if !strings.Contains(rec.Body.String(), "Incorrect password") {
			t.Errorf("no error message: %s", rec.Body.String())
		}
	})
	t.Run("correct password", func(t *testing.T) {
		f := authFixture(t, nil)
		rec := login(f, testPassword)
		c := sessionCookie(rec)
		if rec.Code != http.StatusSeeOther || c == nil {
			t.Fatalf("got %d cookie=%v", rec.Code, c)
		}
		if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.MaxAge != 30*24*3600 {
			t.Errorf("cookie attributes: %+v", c)
		}
		rec = f.do("GET", "/", "", map[string]string{"Cookie": c.Name + "=" + c.Value})
		if rec.Code != http.StatusOK {
			t.Fatalf("dashboard %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Log out") {
			t.Error("no logout button")
		}
	})
	t.Run("tampered cookie", func(t *testing.T) {
		f := authFixture(t, nil)
		c := sessionCookie(login(f, testPassword))
		v := c.Value[:len(c.Value)-1] + "0"
		if v == c.Value {
			v = c.Value[:len(c.Value)-1] + "1"
		}
		rec := f.do("GET", "/", "", map[string]string{"Cookie": c.Name + "=" + v})
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("got %d", rec.Code)
		}
	})
	t.Run("expired cookie", func(t *testing.T) {
		now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		f := authFixture(t, &now)
		c := sessionCookie(login(f, testPassword))
		hdr := map[string]string{"Cookie": c.Name + "=" + c.Value}
		now = now.Add(29 * 24 * time.Hour)
		if rec := f.do("GET", "/", "", hdr); rec.Code != http.StatusOK {
			t.Fatalf("before expiry %d", rec.Code)
		}
		now = now.Add(2 * 24 * time.Hour)
		if rec := f.do("GET", "/", "", hdr); rec.Code != http.StatusSeeOther {
			t.Fatalf("after expiry %d", rec.Code)
		}
	})
	t.Run("api basic auth", func(t *testing.T) {
		f := authFixture(t, nil)
		rec := f.do("GET", "/api/v1/skills", "", nil)
		if rec.Code != http.StatusUnauthorized || rec.Header().Get("WWW-Authenticate") != `Basic realm="stackbridge"` {
			t.Fatalf("got %d %q", rec.Code, rec.Header().Get("WWW-Authenticate"))
		}
		req := httptest.NewRequest("GET", "/api/v1/skills", nil)
		req.SetBasicAuth("anyone", testPassword)
		out := httptest.NewRecorder()
		f.h.ServeHTTP(out, req)
		if out.Code != http.StatusOK {
			t.Fatalf("basic ok: %d", out.Code)
		}
		req = httptest.NewRequest("GET", "/api/v1/skills", nil)
		req.SetBasicAuth("anyone", "wrong")
		out = httptest.NewRecorder()
		f.h.ServeHTTP(out, req)
		if out.Code != http.StatusUnauthorized {
			t.Fatalf("basic wrong: %d", out.Code)
		}
	})
	t.Run("api accepts cookie", func(t *testing.T) {
		f := authFixture(t, nil)
		c := sessionCookie(login(f, testPassword))
		rec := f.do("GET", "/api/v1/skills", "", map[string]string{"Cookie": c.Name + "=" + c.Value})
		if rec.Code != http.StatusOK {
			t.Fatalf("got %d", rec.Code)
		}
	})
	t.Run("rate limit", func(t *testing.T) {
		f := authFixture(t, nil)
		for i := 1; i <= 5; i++ {
			if rec := login(f, "bad"); rec.Code != http.StatusUnauthorized {
				t.Fatalf("attempt %d: %d", i, rec.Code)
			}
		}
		if rec := login(f, "bad"); rec.Code != http.StatusTooManyRequests {
			t.Fatalf("attempt 6: %d", rec.Code)
		}
		if rec := login(f, testPassword); rec.Code != http.StatusTooManyRequests {
			t.Fatalf("correct while limited: %d", rec.Code)
		}
	})
	t.Run("healthz and static are public", func(t *testing.T) {
		f := authFixture(t, nil)
		for _, p := range []string{"/healthz", "/static/app.css", "/login"} {
			if rec := f.do("GET", p, "", nil); rec.Code != http.StatusOK {
				t.Errorf("%s: %d", p, rec.Code)
			}
		}
	})
	t.Run("logout clears the cookie", func(t *testing.T) {
		f := authFixture(t, nil)
		in := sessionCookie(login(f, testPassword))
		rec := f.do("POST", "/logout", "", map[string]string{"Cookie": in.Name + "=" + in.Value})
		c := sessionCookie(rec)
		if rec.Code != http.StatusSeeOther || c == nil || c.MaxAge >= 0 {
			t.Fatalf("got %d %+v", rec.Code, c)
		}
	})
	t.Run("secret persists", func(t *testing.T) {
		f := newFixture(t, false)
		a, err := NewAuth(context.Background(), "x", f.svc.Store)
		if err != nil {
			t.Fatal(err)
		}
		b, err := NewAuth(context.Background(), "x", f.svc.Store)
		if err != nil {
			t.Fatal(err)
		}
		if len(a.Secret) != 32 || string(a.Secret) != string(b.Secret) {
			t.Fatalf("secrets differ or wrong length: %d", len(a.Secret))
		}
	})
	t.Run("no password is open", func(t *testing.T) {
		f := newFixture(t, false)
		if rec := f.do("GET", "/", "", nil); rec.Code != http.StatusOK {
			t.Fatalf("got %d", rec.Code)
		}
		if rec := f.do("GET", "/api/v1/skills", "", nil); rec.Code != http.StatusOK {
			t.Fatalf("api got %d", rec.Code)
		}
		if rec := f.do("GET", "/login", "", nil); rec.Code != http.StatusSeeOther {
			t.Fatalf("login without password: %d", rec.Code)
		}
	})
}

func TestSecurityHeaders(t *testing.T) {
	f := newFixture(t, false)
	for _, target := range []string{"/", "/static/app.css", "/healthz", "/api/v1/skills"} {
		h := f.do("GET", target, "", nil).Header()
		want := map[string]string{
			"Content-Security-Policy": "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'self'; form-action 'self'",
			"X-Content-Type-Options":  "nosniff",
			"Referrer-Policy":         "same-origin",
			"X-Frame-Options":         "DENY",
		}
		for k, v := range want {
			if got := h.Get(k); got != v {
				t.Errorf("%s %s = %q, want %q", target, k, got, v)
			}
		}
	}
}

func TestCrossOriginPostRejected(t *testing.T) {
	f := newFixture(t, false)
	body := url.Values{"name": {"X"}}.Encode()
	if rec := f.do("POST", "/profiles", body, map[string]string{"Sec-Fetch-Site": "cross-site"}); rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site got %d", rec.Code)
	}
	if rec := f.do("POST", "/profiles", body, map[string]string{"Origin": "https://evil.example"}); rec.Code != http.StatusForbidden {
		t.Fatalf("foreign origin got %d", rec.Code)
	}
	// Same-origin htmx and non-browser clients are not blocked.
	for _, hdr := range []map[string]string{
		{"Sec-Fetch-Site": "same-origin", "HX-Request": "true"},
		nil,
	} {
		if rec := f.do("POST", "/profiles", body, hdr); rec.Code == http.StatusForbidden {
			t.Errorf("headers %v rejected", hdr)
		}
	}
}

var scriptRE = regexp.MustCompile(`(?s)<script[^>]*>`)

func TestNoInlineScriptOrStyle(t *testing.T) {
	f := newFixture(t, true)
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
	ob, _ := json.Marshal(map[string]any{"verdict": "reorder", "message": "Swapping.", "order": order})
	f.ai.answers = map[string]string{
		"debate": string(ob),
		"coach":  `{"exercise":"Write a tiny HTTP server","read":["Effective Go"],"done_when":"curl returns 200"}`,
	}
	hx := map[string]string{"HX-Request": "true"}
	pages := map[string]string{
		"dashboard": f.do("GET", idPath(id, ""), "", nil).Body.String(),
		"profiles":  f.do("GET", "/", "", nil).Body.String(),
		"settings":  f.do("GET", "/settings", "", nil).Body.String(),
		"agent":     f.do("GET", "/agent", "", nil).Body.String(),
		"login":     f.do("GET", "/login", "", nil).Body.String(),
		"debate":    f.do("POST", idPath(id, "/debate"), "message=swap", hx).Body.String(),
		"coach":     f.do("GET", idPath(id, "/steps/"+keys[0]+"/coach"), "", hx).Body.String(),
	}
	for name, body := range pages {
		if strings.Contains(body, "hx-on") || strings.Contains(body, " style=") {
			t.Errorf("%s has hx-on or inline style", name)
		}
		for _, m := range scriptRE.FindAllString(body, -1) {
			if !strings.Contains(m, "src=") {
				t.Errorf("%s has an inline script: %s", name, m)
			}
		}
	}
	if !strings.Contains(pages["dashboard"], "htmx-config") {
		t.Error("dashboard lacks the htmx-config meta tag")
	}
	if !strings.Contains(pages["debate"], `hx-get="/fragments/empty"`) {
		t.Errorf("debate lacks the Keep mine hx-get: %s", pages["debate"])
	}
	rec := f.do("GET", "/fragments/empty", "", hx)
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Errorf("empty fragment: %d %q", rec.Code, rec.Body)
	}
}
