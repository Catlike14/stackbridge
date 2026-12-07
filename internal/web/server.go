// Package web serves the HTML (html/template + htmx) pages and the JSON API.
package web

import (
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/Catlike14/stackbridge/internal/agent"
	"github.com/Catlike14/stackbridge/internal/app"
)

// maxBody caps request bodies.
const maxBody = 1 << 20

// server holds the dependencies shared by all handlers.
type server struct {
	svc  *app.Service
	opts Options
	log  *slog.Logger
	tpl  *renderer
}

// Options configure the server.
type Options struct {
	// Faults is the active fault mode switch shared with the agent chain.
	Faults *agent.FaultSwitch
	// FaultInjection enables the fault form and route; Demo implies it.
	FaultInjection bool
	// Demo shows the demo banner and enables the simulated clock routes.
	Demo bool
	// Log receives request and error logs; nil means slog.Default().
	Log *slog.Logger
	// Providers describes the chain, in order, for the settings page.
	Providers []agent.ProviderInfo
	// AttemptTimeout and Deadline are the AI limits shown on the settings page.
	AttemptTimeout, Deadline time.Duration
	// Auth turns on the single-user login; nil leaves the server open.
	Auth *Auth
}

// NewServer returns the HTTP handler serving the pages, the JSON API and the
// static files. It panics only if the embedded templates are broken.
func NewServer(svc *app.Service, opts Options) http.Handler {
	log := opts.Log
	if log == nil {
		log = slog.Default()
	}
	tpl, err := newRenderer(svc)
	if err != nil {
		panic(fmt.Sprintf("web: parsing templates: %v", err))
	}
	s := &server{svc: svc, opts: opts, log: log, tpl: tpl}
	// Order: recover, log, security headers, cross-origin check, auth, mux.
	var h http.Handler = s.routes()
	h = opts.Auth.middleware(h)
	h = http.NewCrossOriginProtection().Handler(h)
	h = securityHeaders(h)
	return recoverMiddleware(log, logMiddleware(log, h))
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.profilesPage)
	mux.HandleFunc("POST /profiles", s.createProfilePage)
	mux.HandleFunc("POST /profiles/import", s.importProfilePage)
	mux.HandleFunc("POST /profiles/{id}/delete", s.deleteProfilePage)
	mux.HandleFunc("GET /profiles/{id}", s.dashboardPage)
	mux.HandleFunc("GET /profiles/{id}/journey", s.journeyPage)
	mux.HandleFunc("POST /profiles/{id}", s.updateProfilePage)
	mux.HandleFunc("POST /profiles/{id}/goal", s.goalPage)
	mux.HandleFunc("POST /profiles/{id}/gaps", s.addGapPage)
	mux.HandleFunc("POST /profiles/{id}/gaps/{skill}/remove", s.removeGapPage)
	mux.HandleFunc("POST /profiles/{id}/path", s.regeneratePage)
	mux.HandleFunc("GET /profiles/{id}/jobs/{job}", s.jobPage)
	mux.HandleFunc("POST /profiles/{id}/steps/{key}", s.stepPage)
	mux.HandleFunc("POST /profiles/{id}/debate", s.debatePage)
	mux.HandleFunc("POST /profiles/{id}/order", s.orderPage)
	mux.HandleFunc("POST /profiles/{id}/steps/{key}/progress", s.progressPage)
	mux.HandleFunc("GET /profiles/{id}/calendar.ics", s.calendarDownload)
	mux.HandleFunc("POST /profiles/{id}/calendar/rotate", s.calendarRotate)
	mux.HandleFunc("GET /calendar/{file}", s.calendarFeed)
	mux.HandleFunc("POST /profiles/{id}/steps/{key}/coach", s.coachPage)
	if s.opts.Demo {
		mux.HandleFunc("POST /demo/advance", s.demoAdvance)
		mux.HandleFunc("POST /demo/reset", s.demoReset)
	}
	mux.HandleFunc("GET /agent", s.agentPage)
	if s.faultsEnabled() {
		mux.HandleFunc("POST /agent/fault", s.faultPage)
	} else {
		mux.HandleFunc("POST /agent/fault", http.NotFound)
	}
	mux.HandleFunc("GET /settings", s.settingsPage)
	mux.HandleFunc("POST /settings/test", s.settingsTest)
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /login", s.loginPage)
	mux.HandleFunc("POST /login", s.loginSubmit)
	mux.HandleFunc("POST /logout", s.logout)
	mux.HandleFunc("GET /fragments/empty", s.emptyFragment)
	mux.HandleFunc("GET /api/v1/providers", s.apiProviders)
	mux.Handle("GET /static/", http.FileServerFS(staticFS))

	mux.HandleFunc("GET /api/v1/profiles", s.apiListProfiles)
	mux.HandleFunc("POST /api/v1/profiles", s.apiCreateProfile)
	mux.HandleFunc("POST /api/v1/profiles/import", s.apiImportProfile)
	mux.HandleFunc("GET /api/v1/profiles/{id}/export", s.apiExportProfile)
	mux.HandleFunc("DELETE /api/v1/profiles/{id}", s.apiDeleteProfile)
	mux.HandleFunc("GET /api/v1/profiles/{id}", s.apiGetProfile)
	mux.HandleFunc("PUT /api/v1/profiles/{id}", s.apiUpdateProfile)
	mux.HandleFunc("PUT /api/v1/profiles/{id}/goal", s.apiSetGoal)
	mux.HandleFunc("GET /api/v1/profiles/{id}/gaps", s.apiGaps)
	mux.HandleFunc("POST /api/v1/profiles/{id}/gaps", s.apiAddGap)
	mux.HandleFunc("DELETE /api/v1/profiles/{id}/gaps/{skill}", s.apiRemoveGap)
	mux.HandleFunc("GET /api/v1/profiles/{id}/path", s.apiPath)
	mux.HandleFunc("POST /api/v1/profiles/{id}/path", s.apiRegenerate)
	mux.HandleFunc("PUT /api/v1/profiles/{id}/steps/{key}", s.apiStep)
	mux.HandleFunc("POST /api/v1/profiles/{id}/steps/{key}/progress", s.apiProgress)
	mux.HandleFunc("POST /api/v1/profiles/{id}/debate", s.apiDebate)
	mux.HandleFunc("GET /api/v1/skills", s.apiSkills)
	mux.HandleFunc("DELETE /api/v1/skills/{id}/topics", s.apiDeleteTopics)
	mux.HandleFunc("GET /api/v1/agent/runs", s.apiRuns)
	return mux
}

// statusWriter records the response status for the request log.
type statusWriter struct {
	http.ResponseWriter
	status int
}

// Unwrap exposes the underlying writer to http.ResponseController.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func logMiddleware(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		log.Info("request", "method", r.Method, "path", logPath(r), "status", sw.status,
			"duration", time.Since(start).Round(time.Millisecond))
	})
}

func recoverMiddleware(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				log.Error("panic in handler", "method", r.Method, "path", logPath(r), "panic", fmt.Sprint(v))
				http.Error(w, "internal server error", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
