package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/Catlike14/stackbridge/internal/agent"
)

// storePingTimeout bounds the health check's database ping.
const storePingTimeout = 2 * time.Second

func (s *server) faultsEnabled() bool { return s.opts.FaultInjection || s.opts.Demo }

type settingsView struct {
	base
	Providers      []agent.ProviderInfo
	AttemptTimeout time.Duration
	Deadline       time.Duration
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
		AttemptTimeout: s.opts.AttemptTimeout,
		Deadline:       s.opts.Deadline,
		Schema:         schema,
	})
}

// settingsTest pings one provider and answers with a short result line. The
// text never contains configuration values.
func (s *server) settingsTest(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("provider")
	res := testResultView{}
	var chain *agent.Chain
	if s.svc.Advisor != nil {
		chain = s.svc.Advisor.Chain
	}
	if chain == nil {
		res.Message = "No AI provider is configured."
	} else if d, err := chain.Ping(r.Context(), name); errors.Is(err, agent.ErrNoProvider) {
		res.Message = "Unknown provider."
	} else if err != nil {
		res.Message = "Failed: " + pingFailure(err)
	} else {
		res.OK = true
		res.Message = "OK in " + strconv.FormatFloat(d.Seconds(), 'f', 1, 64) + " s"
	}
	s.draw(w, r, http.StatusOK, "test_result", res)
}

// pingFailure is a short, fixed description of a failed ping. Provider error
// text is logged by the run log, not echoed to the page.
func pingFailure(err error) string {
	switch {
	case errors.Is(err, agent.ErrTimeout):
		return "timed out."
	case errors.Is(err, agent.ErrInvalidOutput):
		return "invalid answer."
	case errors.Is(err, agent.ErrPermanent):
		return "provider rejected the request (check login or key)."
	case errors.Is(err, agent.ErrUnavailable):
		return "provider unavailable."
	case errors.Is(err, context.Canceled):
		return "canceled."
	}
	return "error."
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
