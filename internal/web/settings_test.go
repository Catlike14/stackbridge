package web

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/Catlike14/stackbridge/internal/agent"
)

func TestSettingsPage(t *testing.T) {
	f := newFixture(t, false)
	rec := f.do("GET", "/settings", "", nil)
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"claude-cli", "default", "openai", "gpt-x", "30s", "60s", "Schema version", "Test",
		`hx-post="/settings/test?provider=claude-cli"`} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(body, "<script>") || strings.Contains(body, "style=") || strings.Contains(body, "hx-on") {
		t.Error("page has inline script, style or hx-on")
	}
	if i, j := strings.Index(body, "claude-cli"), strings.Index(body, ">openai<"); i < 0 || j < i {
		t.Error("providers are not in chain order")
	}
}

func TestSettingsTest(t *testing.T) {
	f := newFixture(t, false)
	f.ai.answers = map[string]string{"ping": `{"ok":true}`}
	hx := map[string]string{"HX-Request": "true"}
	// The fixture chain only holds "fake".
	rec := f.do("POST", "/settings/test?provider=fake", "", hx)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "OK in") {
		t.Fatalf("fake = %d %s", rec.Code, rec.Body)
	}
	f.ai.answers = nil
	rec = f.do("POST", "/settings/test?provider=fake", "", hx)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Failed") {
		t.Fatalf("failing fake = %d %s", rec.Code, rec.Body)
	}
	rec = f.do("POST", "/settings/test?provider=nope", "", hx)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Unknown provider") {
		t.Fatalf("unknown = %d %s", rec.Code, rec.Body)
	}
}

func TestHealthz(t *testing.T) {
	f := newFixture(t, false)
	rec := f.do("GET", "/healthz", "", nil)
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "ok" {
		t.Fatalf("healthz = %d %q", rec.Code, rec.Body)
	}
	if err := f.svc.Store.Close(); err != nil {
		t.Fatal(err)
	}
	if rec := f.do("GET", "/healthz", "", nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("closed store = %d", rec.Code)
	}
}

func TestFaultRoutesGated(t *testing.T) {
	off := newFixtureOpts(t, false, false)
	if rec := off.do("POST", "/agent/fault", "mode=error", nil); rec.Code != http.StatusNotFound {
		t.Errorf("fault route off = %d", rec.Code)
	}
	if rec := off.do("GET", "/agent", "", nil); rec.Code != 200 || strings.Contains(rec.Body.String(), "Fault injection") {
		t.Errorf("agent page off = %d, form present: %v", rec.Code, strings.Contains(rec.Body.String(), "Fault injection"))
	}
	demo := newFixtureOpts(t, true, false)
	if rec := demo.do("POST", "/agent/fault", "mode=error", nil); rec.Code != http.StatusSeeOther {
		t.Errorf("demo fault route = %d", rec.Code)
	}
	on := newFixtureOpts(t, false, true)
	if rec := on.do("GET", "/agent", "", nil); !strings.Contains(rec.Body.String(), "Fault injection") {
		t.Error("fault form missing with FaultInjection")
	}
}

func TestProvidersAPI(t *testing.T) {
	f := newFixture(t, false)
	rec := f.do("GET", "/api/v1/providers", "", nil)
	want := `[{"name":"claude-cli","kind":"cli","model":"default"},{"name":"openai","kind":"api","model":"gpt-x"}]`
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("providers = %d %s", rec.Code, rec.Body)
	}
}

func TestSecretsNeverRendered(t *testing.T) {
	const key, base = "sk-test-SECRET123", "https://user:pass@example.invalid/v1"
	ps, _ := agent.Providers(agent.ProviderConfig{
		Spec: "openai", OpenAIKey: key, OpenAIBaseURL: base,
		Getenv: func(string) string { return "" },
	})
	if len(ps) != 1 {
		t.Fatalf("providers = %d", len(ps))
	}
	f := newFixture(t, false)
	// Rebuild the server with the described real provider.
	f.h = NewServer(f.svc, Options{
		Faults: f.faults, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Providers: []agent.ProviderInfo{agent.Describe(ps[0])},
	})
	f.ai.answers = nil
	hx := map[string]string{"HX-Request": "true"}
	for _, target := range []string{"/settings", "/api/v1/providers"} {
		body := f.do("GET", target, "", nil).Body.String()
		if !strings.Contains(body, "openai") {
			t.Errorf("%s lacks the provider: %s", target, body)
		}
		for _, secret := range []string{key, "pass", "user:", "example.invalid"} {
			if strings.Contains(body, secret) {
				t.Errorf("%s leaks %q", target, secret)
			}
		}
	}
	rec := f.do("POST", "/settings/test?provider=fake", "", hx)
	if strings.Contains(rec.Body.String(), key) || strings.Contains(rec.Body.String(), "pass") {
		t.Errorf("test result leaks: %s", rec.Body)
	}
}

func TestSettingsTestShowsProviderError(t *testing.T) {
	f := newFixture(t, false)
	f.ai.err = errors.New(`AI provider rejected the request: model "x" not found`)
	rec := f.do("POST", "/settings/test?provider=fake", "", map[string]string{"HX-Request": "true"})
	// html/template escapes the quotes.
	if want := "AI provider rejected the request: model &#34;x&#34; not found"; !strings.Contains(rec.Body.String(), want) {
		t.Fatalf("body = %s", rec.Body)
	}
	if strings.Contains(rec.Body.String(), "ping fake") {
		t.Error("prefix not stripped")
	}
}
