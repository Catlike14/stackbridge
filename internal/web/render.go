package web

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Catlike14/stackbridge/internal/app"
	"github.com/Catlike14/stackbridge/internal/path"
	"github.com/Catlike14/stackbridge/internal/profile"
	"github.com/Catlike14/stackbridge/internal/store"
)

//go:embed templates/*.html
var templateFS embed.FS

// staticFS holds the embedded files served under /static/.
//
//go:embed static
var staticFS embed.FS

// pageFiles are the templates that define a full page via "content".
var pageFiles = map[string]string{
	"profiles":  "profiles.html",
	"dashboard": "dashboard.html",
	"journey":   "journey.html",
	"agent":     "agent.html",
	"settings":  "settings.html",
	"error":     "error.html",
	"login":     "login.html",
}

// renderer holds the parsed templates: one set per page, plus the shared partials.
type renderer struct {
	pages    map[string]*template.Template
	partials *template.Template
}

func newRenderer(svc *app.Service) (*renderer, error) {
	funcs := template.FuncMap{
		"levelName": levelName,
		"dayMonth":  func(t time.Time) string { return t.Format("Mon 2 Jan") },
		"counts":    stepCounts,
		"stepCtx": func(v dashView, st path.Step) stepView {
			return stepView{Step: st, PID: v.Profile.ID, IsNext: v.HasNext && v.Next.Key == st.Key}
		},
		"plural":             plural,
		"studied":            studied,
		"stagesCleared":      stagesCleared,
		"milestonesAchieved": milestonesAchieved,
		"minutes":            minutes,
		"skillName": func(id int) string {
			if s, ok := svc.Graph.Skill(id); ok {
				return s.Name
			}
			return fmt.Sprintf("skill %d", id)
		},
		"pathEscape":   url.PathEscape,
		"fallbackText": fallbackText,
		"isGenerated":  func(key string) bool { return strings.HasPrefix(key, "gen-") },
		"resourceHost": func(u string) string {
			if p, err := url.Parse(u); err == nil {
				return p.Hostname()
			}
			return ""
		},
		"httpsLink": func(u string) bool { return strings.HasPrefix(u, "https://") },
		"saved":     func(st path.Step) int { return st.BaseMinutes - st.Minutes },
	}
	partialFiles := []string{"layout.html", "dash.html", "gaps.html", "path.html", "ai_badge.html", "today.html", "debate.html", "coach.html", "agent_log.html", "notice.html", "test_result.html", "job.html"}
	base := template.New("").Funcs(funcs)
	for _, f := range partialFiles {
		if _, err := base.ParseFS(templateFS, "templates/"+f); err != nil {
			return nil, err
		}
	}
	r := &renderer{pages: map[string]*template.Template{}, partials: base}
	for name, file := range pageFiles {
		clone, err := base.Clone()
		if err != nil {
			return nil, err
		}
		if _, err := clone.ParseFS(templateFS, "templates/"+file); err != nil {
			return nil, err
		}
		r.pages[name] = clone
	}
	return r, nil
}

// minutes formats a duration given in minutes, e.g. "1 h 25 min".
func minutes(n int) string {
	switch {
	case n >= 60 && n%60 == 0:
		return fmt.Sprintf("%d h", n/60)
	case n >= 60:
		return fmt.Sprintf("%d h %d min", n/60, n%60)
	}
	return fmt.Sprintf("%d min", n)
}

// render writes a full page (when name is a page) or a partial with the status.
func (r *renderer) render(w http.ResponseWriter, status int, name string, data any) error {
	var buf bytes.Buffer
	var err error
	if t, ok := r.pages[name]; ok {
		err = t.ExecuteTemplate(&buf, "layout", data)
	} else {
		err = r.partials.ExecuteTemplate(&buf, name, data)
	}
	if err != nil {
		return fmt.Errorf("rendering %q: %w", name, err)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Pages and fragments can carry the calendar feed token.
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(v); err != nil {
		http.Error(w, `{"error":"encoding response"}`, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

// statusFor maps a service error to an HTTP status.
func statusFor(err error) int {
	var tooBig *http.MaxBytesError
	switch {
	case errors.Is(err, profile.ErrInvalid), errors.Is(err, path.ErrBadOrder):
		return http.StatusUnprocessableEntity
	case errors.Is(err, store.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, store.ErrStale):
		return http.StatusConflict
	case errors.As(err, &tooBig):
		return http.StatusRequestEntityTooLarge
	case errors.Is(err, errBadRequest):
		return http.StatusBadRequest
	case errors.Is(err, app.ErrShuttingDown), errors.Is(err, app.ErrBusy):
		return http.StatusServiceUnavailable
	}
	return http.StatusInternalServerError
}

// errBadRequest marks malformed requests (bad JSON, unparsable ids).
var errBadRequest = errors.New("bad request")

// userMessage is the error text shown to users; internal errors stay generic.
func userMessage(err error) string {
	switch statusFor(err) {
	case http.StatusRequestEntityTooLarge:
		return "Request body too large."
	case http.StatusBadRequest:
		if errors.Is(err, errBadRequest) {
			return strings.TrimPrefix(err.Error(), errBadRequest.Error()+": ")
		}
		return "Bad request."
	case http.StatusInternalServerError:
		return "Something went wrong on our side."
	case http.StatusConflict:
		return "Path changed meanwhile — reload"
	case http.StatusNotFound:
		return "Not found."
	case http.StatusServiceUnavailable:
		if errors.Is(err, app.ErrBusy) {
			return "Another AI job is running — try again shortly"
		}
		return "Server is restarting — try again"
	}
	_, msg, found := strings.Cut(err.Error(), profile.ErrInvalid.Error()+": ")
	if found {
		return msg
	}
	return err.Error()
}

// stepCounts returns how many steps are done and skipped.
func stepCounts(steps []path.Step) [2]int {
	var c [2]int
	for _, st := range steps {
		switch st.Status {
		case path.Done:
			c[0]++
		case path.Skipped:
			c[1]++
		}
	}
	return c
}

// plural returns "day" or "days" for n.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// stepView is a step with what its row needs from the dashboard.
type stepView struct {
	path.Step
	PID    int64
	IsNext bool
}

// levelName is the label of a skill level; level 0 reads "None".
func levelName(l profile.Level) string {
	if l == 0 {
		return "None"
	}
	return l.String()
}
