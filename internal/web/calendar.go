package web

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Catlike14/stackbridge/internal/calendar"
	"github.com/Catlike14/stackbridge/internal/path"
	"github.com/Catlike14/stackbridge/internal/store"
)

// feedPathRE is the only path served without login: /calendar/ followed by a
// 32-character lowercase hex token and ".ics".
var feedPathRE = regexp.MustCompile(`^/calendar/[0-9a-f]{32}\.ics$`)

// isCalendarFeed reports whether r is a GET or HEAD for the public calendar
// feed. Some calendar apps check a subscription URL with HEAD first.
func isCalendarFeed(r *http.Request) bool {
	return (r.Method == http.MethodGet || r.Method == http.MethodHead) && feedPathRE.MatchString(r.URL.Path)
}

// logPath is the request path safe to log: the calendar token is a credential,
// so feed paths are redacted.
func logPath(r *http.Request) string {
	if strings.HasPrefix(r.URL.Path, "/calendar/") {
		return "/calendar/[redacted].ics"
	}
	return r.URL.Path
}

// feedNotFound is the one answer for every token that does not resolve, so
// callers cannot tell a rotated token from a deleted profile.
func feedNotFound(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte("not found\n"))
}

// feedURL builds the absolute subscription URL from the request's host and
// scheme (https when the request is TLS or cookies are marked Secure).
func (s *server) feedURL(r *http.Request, token string) string {
	scheme := "http"
	if r.TLS != nil || s.opts.Auth.secureCookies() {
		scheme = "https"
	}
	return scheme + "://" + r.Host + "/calendar/" + token + ".ics"
}

// stamp is the DTSTAMP of a generated feed.
func (s *server) stamp() time.Time {
	if s.svc.Now != nil {
		return s.svc.Now()
	}
	return time.Now()
}

// renderICS builds the feed of a profile.
func (s *server) renderICS(r *http.Request, id int64) ([]byte, error) {
	p, plan, err := s.svc.CalendarPlan(r.Context(), id)
	if err != nil {
		return nil, err
	}
	sessions := make([]path.Session, 0, 1+len(plan.Upcoming))
	sessions = append(sessions, plan.Today)
	sessions = append(sessions, plan.Upcoming...)
	return calendar.ICS(p.Name, p.ID, sessions, p.StudyTime, s.stamp()), nil
}

// calendarDownload serves the plan as a file, behind the login.
func (s *server) calendarDownload(w http.ResponseWriter, r *http.Request) {
	id, err := profileID(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data, err := s.renderICS(r, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="stackbridge.ics"`)
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(data)
}

// calendarFeed serves the plan to calendar apps by secret token, without login.
func (s *server) calendarFeed(w http.ResponseWriter, r *http.Request) {
	if !isCalendarFeed(r) {
		feedNotFound(w)
		return
	}
	token := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/calendar/"), ".ics")
	id, err := s.svc.ProfileByCalendarToken(r.Context(), token)
	if errors.Is(err, store.ErrNotFound) {
		feedNotFound(w)
		return
	}
	var data []byte
	if err == nil {
		data, err = s.renderICS(r, id)
	}
	if errors.Is(err, store.ErrNotFound) {
		feedNotFound(w)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(data)
}

// calendarRotate replaces the subscription token.
func (s *server) calendarRotate(w http.ResponseWriter, r *http.Request) {
	s.mutate(func(ctx context.Context, id int64, r *http.Request) (outcome, error) {
		_, err := s.svc.RotateCalendarToken(ctx, id)
		return outcome{notice: "New calendar link created. The old one no longer works."}, err
	})(w, r)
}
