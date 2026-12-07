package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Catlike14/stackbridge/internal/agent"
)

// storePingTimeout bounds the health check's database ping.
const storePingTimeout = 2 * time.Second

func (s *server) faultsEnabled() bool { return s.opts.FaultInjection || s.opts.Demo }

type settingsView struct {
	base
	Providers      []agent.ProviderInfo
	AttemptTimeout string
	Deadline       string
	Schema         int
}

type testResultView struct {
	OK      bool
	Message string
}

func (s *server) settingsPage(w http.ResponseWriter, r *http.Request) {
	schema, err := s.svc.Store.SchemaVersion(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.draw(w, r, http.StatusOK, "settings", settingsView{
		base:           s.base("Settings"),
		Providers:      s.opts.Providers,
		AttemptTimeout: seconds(s.opts.AttemptTimeout),
		Deadline:       seconds(s.opts.Deadline),
		Schema:         schema,
	})
}

// settingsTest pings one provider and answers with a short result line. The
// text never contains configuration values.
func (s *server) settingsTest(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("provider")
	var chain *agent.Chain
	if s.svc.Advisor != nil {
		chain = s.svc.Advisor.Chain
	}
	var res testResultView
	if chain == nil {
		res.Message = "No AI provider is configured."
	} else {
		d, err := chain.Ping(r.Context(), name)
		switch {
		case errors.Is(err, agent.ErrNoProvider):
			res.Message = "Unknown provider."
		case err != nil:
			res.Message = "Failed: " + pingFailure(err, name)
		default:
			res.OK = true
			res.Message = "OK in " + strconv.FormatFloat(d.Seconds(), 'f', 1, 64) + " s"
		}
	}
	s.draw(w, r, http.StatusOK, "test_result", res)
}

// maxPingMessage caps the error text shown after a failed test.
const maxPingMessage = 200

// pingFailure is the provider's error on one line, without the "ping NAME:"
// prefix, cut to maxPingMessage characters. Providers never put keys in their
// errors; the fixed text is only a fallback for an empty message.
func pingFailure(err error, name string) string {
	msg := strings.Join(strings.Fields(strings.TrimPrefix(err.Error(), "ping "+name+": ")), " ")
	if msg == "" {
		return "provider error."
	}
	if r := []rune(msg); len(r) > maxPingMessage {
		msg = string(r[:maxPingMessage]) + "…"
	}
	return msg
}

func (s *server) healthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), storePingTimeout)
	defer cancel()
	if err := s.svc.Store.Ping(ctx); err != nil {
		s.log.Error("health check failed", "err", err)
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("ok\n"))
}

func (s *server) apiProviders(w http.ResponseWriter, _ *http.Request) {
	infos := s.opts.Providers
	if infos == nil {
		infos = []agent.ProviderInfo{}
	}
	writeJSON(w, http.StatusOK, infos)
}

// seconds renders d as whole seconds, such as "60s".
func seconds(d time.Duration) string {
	return strconv.Itoa(int(d.Round(time.Second)/time.Second)) + "s"
}
