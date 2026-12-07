package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Catlike14/stackbridge/internal/advisor"
	"github.com/Catlike14/stackbridge/internal/agent"
	"github.com/Catlike14/stackbridge/internal/app"
	"github.com/Catlike14/stackbridge/internal/catalog"
	"github.com/Catlike14/stackbridge/internal/journey"
	"github.com/Catlike14/stackbridge/internal/path"
	"github.com/Catlike14/stackbridge/internal/profile"
	"github.com/Catlike14/stackbridge/internal/skillgraph"
	"github.com/Catlike14/stackbridge/internal/store"
)

// runLimit is how many agent runs the log page shows.
const runLimit = 50

var levels = []profile.Level{profile.Novice, profile.Beginner, profile.Intermediate, profile.Advanced, profile.Expert}

// base is embedded in every page view for the layout.
type base struct {
	Title string
	Demo  bool
	// Simulated is the demo clock date ("Mon 9 Dec") when it runs ahead.
	Simulated string
	// Authed shows the log out button; Bare hides the navigation (login page).
	Authed, Bare bool
}

type profilesView struct {
	base
	Profiles []profile.Profile
	Skills   []skillgraph.Skill
	Levels   []profile.Level
}

type dashView struct {
	base
	app.Dashboard
	Goals  []catalog.Goal
	Skills []skillgraph.Skill
	Levels []profile.Level
	// Notice is a one-off message shown on top of the dashboard.
	Notice string
	// NoticeKind is the CSS class of the notice ("ok" when empty).
	NoticeKind string
	// OOB makes the partial also refresh the #notice element out of band.
	OOB bool
	// Fallback is why the last AI call was replaced by rules, if it was.
	Fallback string
	// FeedURL is the calendar subscription URL shown in the Today card.
	FeedURL string
	// Journey feeds the strip at the top of the path card (no history).
	Journey journey.Journey
	// Job is the regenerate job panel, set while a job runs for the profile.
	Job *jobView
}

// badge describes where an AI-assisted result came from.
type badge struct {
	Source, Provider, Fallback string
	// RetryURL, when set, shows a "Retry with AI" button posting Base.
	RetryURL string
	Base     int
}

func (v dashView) Badge() badge {
	b := newBadge(v.Path.Source == "ai", v.Path.Provider, v.Fallback)
	b.RetryURL, b.Base = "/profiles/"+itoa(v.Profile.ID)+"/path", v.Path.Version
	return b
}

type debateView struct {
	ID      int64
	Base    int
	Message string
	Reply   advisor.DebateReply
	Titles  []string
	Badge   badge
}

type coachView struct {
	Step  path.Step
	Card  advisor.CoachCard
	Badge badge
}

type agentView struct {
	base
	Runs []agent.Run
	Mode agent.FaultMode
	// Faults is true when the fault form is available.
	Faults bool
}

type noticeView struct{ Kind, Message string }

type errorView struct {
	base
	Status  int
	Message string
}

func (s *server) base(title string) base {
	return base{Title: title, Demo: s.opts.Demo, Authed: s.opts.Auth.enabled()}
}

func isHX(r *http.Request) bool { return r.Header.Get("HX-Request") == "true" }

// fail renders err: a notice for htmx requests (retargeted, status 200 so htmx
// swaps it), an error page otherwise.
func (s *server) fail(w http.ResponseWriter, r *http.Request, err error) {
	status := statusFor(err)
	if status == http.StatusInternalServerError {
		s.log.Error("handler failed", "method", r.Method, "path", logPath(r), "err", err)
	}
	msg := userMessage(err)
	var rerr error
	if isHX(r) {
		w.Header().Set("HX-Retarget", "#notice")
		w.Header().Set("HX-Reswap", "innerHTML")
		kind := "warn"
		if status == http.StatusInternalServerError {
			kind = "error"
		}
		rerr = s.tpl.render(w, http.StatusOK, "notice", noticeView{Kind: kind, Message: msg})
	} else {
		rerr = s.tpl.render(w, status, "error", errorView{base: s.base("Error"), Status: status, Message: msg})
	}
	if rerr != nil {
		s.log.Error("rendering error page", "err", rerr)
		http.Error(w, msg, status)
	}
}

func (s *server) draw(w http.ResponseWriter, r *http.Request, status int, name string, data any) {
	if err := s.tpl.render(w, status, name, data); err != nil {
		s.fail(w, r, err)
	}
}

// profileID reads the profile id from the path, or from the "profile" query
// parameter on routes without {id}.
func profileID(r *http.Request) (int64, error) {
	raw := r.PathValue("id")
	if raw == "" {
		raw = r.URL.Query().Get("profile")
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("%w: bad profile id", store.ErrNotFound)
	}
	return id, nil
}

// parseForm limits and parses the request body.
func parseForm(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil {
		return fmt.Errorf("%w: reading form: %w", errBadRequest, err)
	}
	return nil
}

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", profile.ErrInvalid, fmt.Sprintf(format, a...))
}

// outcome is what a mutation tells the dashboard to show.
type outcome struct{ notice, fallback, kind string }

// mutate wraps a form action on one profile: parse, act, then answer with the
// refreshed dashboard (htmx) or a redirect.
func (s *server) mutate(act func(ctx context.Context, id int64, r *http.Request) (outcome, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := profileID(r)
		if err == nil {
			err = parseForm(w, r)
		}
		var out outcome
		if err == nil {
			out, err = act(r.Context(), id, r)
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if !isHX(r) {
			target := "/profiles/" + itoa(id)
			if out.notice != "" {
				target += "?notice=" + url.QueryEscape(out.notice)
			}
			http.Redirect(w, r, target, http.StatusSeeOther)
			return
		}
		s.drawDash(w, r, id, out)
	}
}

// drawDash answers with the refreshed dashboard and the outcome's notice.
func (s *server) drawDash(w http.ResponseWriter, r *http.Request, id int64, out outcome) {
	v, err := s.dashView(r, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v.Notice, v.NoticeKind, v.Fallback, v.OOB = out.notice, out.kind, out.fallback, true
	s.draw(w, r, http.StatusOK, "dash", v)
}

func (s *server) dashView(r *http.Request, id int64) (dashView, error) {
	ctx := r.Context()
	d, err := s.svc.Dashboard(ctx, id)
	if err != nil {
		return dashView{}, err
	}
	v := dashView{
		base: s.base(d.Profile.Name), Dashboard: d, Goals: s.svc.Catalog.Goals(),
		Skills: s.svc.Graph.All(), Levels: levels,
	}
	tok, err := s.svc.CalendarToken(ctx, id)
	if err != nil {
		return dashView{}, err
	}
	v.FeedURL = s.feedURL(r, tok)
	if v.Journey, err = s.svc.JourneyCore(ctx, id); err != nil {
		return dashView{}, err
	}
	if s.opts.Demo && d.ClockOffset > 0 {
		v.Simulated = d.Today.Format("Mon 2 Jan")
	}
	if j, ok := s.svc.RunningJob(id); ok {
		jv := s.jobView(j)
		v.Job = &jv
	}
	return v, nil
}

// demoClock handles the demo clock buttons: act changes the clock, then the
// dashboard of the "profile" query parameter is shown again.
func (s *server) demoClock(act func(ctx context.Context, r *http.Request) error) http.HandlerFunc {
	return s.mutate(func(ctx context.Context, _ int64, r *http.Request) (outcome, error) {
		return outcome{}, act(ctx, r)
	})
}

func (s *server) demoAdvance(w http.ResponseWriter, r *http.Request) {
	s.demoClock(func(ctx context.Context, r *http.Request) error {
		days, err := strconv.Atoi(r.URL.Query().Get("days"))
		if err != nil {
			return invalid("days must be a number")
		}
		return s.svc.AdvanceDay(ctx, days)
	})(w, r)
}

func (s *server) demoReset(w http.ResponseWriter, r *http.Request) {
	s.demoClock(func(ctx context.Context, _ *http.Request) error { return s.svc.ResetClock(ctx) })(w, r)
}

func (s *server) profilesPage(w http.ResponseWriter, r *http.Request) {
	ps, err := s.svc.Profiles(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.draw(w, r, http.StatusOK, "profiles", profilesView{
		base: s.base("Profiles"), Profiles: ps, Skills: s.svc.Graph.All(), Levels: levels,
	})
}

func (s *server) dashboardPage(w http.ResponseWriter, r *http.Request) {
	id, err := profileID(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v, err := s.dashView(r, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v.Notice = r.URL.Query().Get("notice")
	if strings.HasPrefix(v.Notice, "🎉") || strings.HasPrefix(v.Notice, "🏅") {
		v.NoticeKind = kindCelebrate
	} else if strings.HasPrefix(v.Notice, "⚠") {
		v.NoticeKind = "warn"
	}
	s.draw(w, r, http.StatusOK, "dashboard", v)
}

// skillRef resolves a skill typed as a name or given as an id.
func (s *server) skillRef(ref string) (int, error) {
	ref = strings.TrimSpace(ref)
	if n, err := strconv.Atoi(ref); err == nil {
		if _, ok := s.svc.Graph.Skill(n); ok {
			return n, nil
		}
	}
	if sk, ok := s.svc.Graph.ByName(ref); ok {
		return sk.ID, nil
	}
	return 0, invalid("unknown skill %q", ref)
}

func formInt(r *http.Request, field, label string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(r.FormValue(field)))
	if err != nil {
		return 0, invalid("%s must be a number", label)
	}
	return n, nil
}

// profileFromForm applies the submitted fields onto p.
func (s *server) profileFromForm(r *http.Request, p profile.Profile) (profile.Profile, error) {
	var err error
	p.Name = strings.TrimSpace(r.FormValue("name"))
	if p.YearsExperience, err = formInt(r, "years", "years of experience"); err != nil {
		return p, err
	}
	if p.DailyMinutes, err = formInt(r, "daily", "daily minutes"); err != nil {
		return p, err
	}
	if st := strings.TrimSpace(r.FormValue("study_time")); st != "" {
		p.StudyTime = st
	}
	p.HomeSkillID = 0
	if home := strings.TrimSpace(r.FormValue("home")); home != "" {
		if p.HomeSkillID, err = s.skillRef(home); err != nil {
			return p, err
		}
	}
	p.Skills = nil
	names, lvls := r.Form["skill"], r.Form["level"]
	for i, name := range names {
		if strings.TrimSpace(name) == "" || i >= len(lvls) {
			continue
		}
		lv, err := strconv.Atoi(lvls[i])
		if err != nil {
			return p, invalid("skill level must be a number")
		}
		if lv == 0 { // "remove" option
			continue
		}
		id, err := s.skillRef(name)
		if err != nil {
			return p, err
		}
		p.Skills = append(p.Skills, profile.SkillLevel{SkillID: id, Level: profile.Level(lv)})
	}
	return p, nil
}

func (s *server) createProfilePage(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		s.fail(w, r, err)
		return
	}
	p, err := s.profileFromForm(r, profile.Profile{})
	var id int64
	if err == nil {
		id, err = s.svc.CreateProfile(r.Context(), p)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/profiles/"+itoa(id), http.StatusSeeOther)
}

func (s *server) updateProfilePage(w http.ResponseWriter, r *http.Request) {
	s.mutate(func(ctx context.Context, id int64, r *http.Request) (outcome, error) {
		cur, err := s.svc.Profile(ctx, id)
		if err != nil {
			return outcome{}, err
		}
		p, err := s.profileFromForm(r, cur)
		if err != nil {
			return outcome{}, err
		}
		return outcome{notice: "Profile saved."}, s.svc.UpdateProfile(ctx, p)
	})(w, r)
}

func (s *server) goalPage(w http.ResponseWriter, r *http.Request) {
	s.mutate(func(ctx context.Context, id int64, r *http.Request) (outcome, error) {
		tplID := strings.TrimSpace(r.FormValue("template"))
		var goal profile.Goal
		if tplID != "" {
			g, ok := s.svc.Catalog.Goal(tplID)
			if !ok {
				return outcome{}, invalid("unknown goal template %q", tplID)
			}
			goal = profile.Goal{Kind: g.Kind, Text: g.Title}
		} else {
			goal = profile.Goal{Kind: profile.GoalKind(r.FormValue("kind")), Text: strings.TrimSpace(r.FormValue("text"))}
			if goal.Text == "" {
				return outcome{}, invalid("describe your goal or pick a template")
			}
		}
		res, err := s.svc.SetGoal(ctx, id, goal, tplID)
		if err != nil {
			return outcome{}, err
		}
		switch {
		case res.AI:
			return outcome{notice: "Goal interpreted by AI · " + res.Provider + "."}, nil
		case res.Fallback != "":
			return outcome{notice: "Goal matched to a template by rules (" + res.Fallback + ")."}, nil
		}
		return outcome{notice: "Goal saved."}, nil
	})(w, r)
}

func (s *server) addGapPage(w http.ResponseWriter, r *http.Request) {
	s.mutate(func(ctx context.Context, id int64, r *http.Request) (outcome, error) {
		skill, err := s.skillRef(r.FormValue("skill"))
		if err != nil {
			return outcome{}, err
		}
		lv, err := formInt(r, "level", "target level")
		if err != nil {
			return outcome{}, err
		}
		return outcome{}, s.svc.AddGap(ctx, id, skill, profile.Level(lv))
	})(w, r)
}

func (s *server) removeGapPage(w http.ResponseWriter, r *http.Request) {
	s.mutate(func(ctx context.Context, id int64, r *http.Request) (outcome, error) {
		skill, err := strconv.Atoi(r.PathValue("skill"))
		if err != nil {
			return outcome{}, invalid("bad skill id")
		}
		return outcome{}, s.svc.RemoveGap(ctx, id, skill)
	})(w, r)
}

func (s *server) regeneratePage(w http.ResponseWriter, r *http.Request) {
	if isHX(r) && truthy(r.FormValue("ai")) {
		s.startRegenerate(w, r)
		return
	}
	s.mutate(func(ctx context.Context, id int64, r *http.Request) (outcome, error) {
		base, err := regenBase(r)
		if err != nil {
			return outcome{}, err
		}
		res, err := s.svc.Regenerate(ctx, id, base, truthy(r.FormValue("ai")))
		return regenOutcome(res), err
	})(w, r)
}

// regenBase reads the "base" form value (0 when absent).
func regenBase(r *http.Request) (int, error) {
	v := strings.TrimSpace(r.FormValue("base"))
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, invalid("base must be a number")
	}
	return n, nil
}

// regenOutcome is the notice a Regenerate result shows; the synchronous and
// the background paths share it.
func regenOutcome(res app.Regenerated) outcome {
	if res.Fallback != "" {
		return outcome{fallback: res.Fallback, kind: "warn", notice: "⚠ " + fallbackText(res.Fallback) + ". Showing rule-based result."}
	}
	return outcome{}
}

// jobView is the data of the "job" panel.
type jobView struct {
	ProfileID int64
	JobID     string
	Elapsed   int
}

// startRegenerate starts the background job and answers with its panel.
func (s *server) startRegenerate(w http.ResponseWriter, r *http.Request) {
	id, err := profileID(r)
	if err == nil {
		err = parseForm(w, r)
	}
	base := 0
	if err == nil {
		base, err = regenBase(r)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if _, err := s.svc.Profile(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	j, err := s.svc.StartRegenerate(r.Context(), id, base)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.draw(w, r, http.StatusOK, "job", s.jobView(j))
}

func (s *server) jobView(j app.Job) jobView {
	return jobView{ProfileID: j.ProfileID, JobID: j.ID, Elapsed: int(j.Elapsed(s.svc.Clock()) / time.Second)}
}

// jobPage answers the polling request of the job panel: the panel while the
// job runs, the whole dashboard once it ended.
func (s *server) jobPage(w http.ResponseWriter, r *http.Request) {
	id, err := profileID(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	j, ok := s.svc.Job(id, r.PathValue("job"))
	if _, perr := s.svc.Profile(r.Context(), id); errors.Is(perr, store.ErrNotFound) {
		ok = false // the profile is gone: the job result has nowhere to go
	}
	if !ok {
		// htmx does not swap error statuses, so the panel only learns that the
		// job is gone when the answer is 200.
		status := http.StatusNotFound
		if isHX(r) {
			status = http.StatusOK
		}
		s.draw(w, r, status, "job_expired", nil)
		return
	}
	if j.State == app.JobRunning {
		s.draw(w, r, http.StatusOK, "job", s.jobView(j))
		return
	}
	out := regenOutcome(j.Result)
	if j.Err != nil {
		out = outcome{notice: userMessage(j.Err), kind: "warn"}
		if statusFor(j.Err) == http.StatusInternalServerError {
			s.log.Error("background regenerate failed", "profile", id, "job", j.ID, "err", j.Err)
			out.kind = "error"
		}
	}
	w.Header().Set("HX-Retarget", "#dash")
	w.Header().Set("HX-Reswap", "outerHTML")
	s.drawDash(w, r, id, out)
}

func truthy(v string) bool { return v == "1" || v == "true" || v == "on" }

func parseStatus(v string) (path.Status, error) {
	switch st := path.Status(v); st {
	case path.Todo, path.Done, path.Skipped:
		return st, nil
	}
	return "", invalid("unknown status %q", v)
}

func (s *server) stepPage(w http.ResponseWriter, r *http.Request) {
	s.mutate(func(ctx context.Context, id int64, r *http.Request) (outcome, error) {
		st, err := parseStatus(r.FormValue("status"))
		if err != nil {
			return outcome{}, err
		}
		return s.celebrate(ctx, id, func() error {
			return s.svc.SetStepStatus(ctx, id, r.PathValue("key"), st)
		})
	})(w, r)
}

func (s *server) progressPage(w http.ResponseWriter, r *http.Request) {
	s.mutate(func(ctx context.Context, id int64, r *http.Request) (outcome, error) {
		minutes, err := formInt(r, "minutes", "minutes")
		if err != nil {
			return outcome{}, err
		}
		return s.celebrate(ctx, id, func() error {
			_, err := s.svc.CompletePart(ctx, id, r.PathValue("key"), minutes)
			return err
		})
	})(w, r)
}

func (s *server) orderPage(w http.ResponseWriter, r *http.Request) {
	s.mutate(func(ctx context.Context, id int64, r *http.Request) (outcome, error) {
		base, err := formInt(r, "base", "base version")
		if err != nil {
			return outcome{}, err
		}
		_, err = s.svc.AcceptOrder(ctx, id, base, r.Form["order"])
		return outcome{notice: "New order accepted."}, err
	})(w, r)
}

// aiBadge converts an advisor result's provenance into a badge.
func aiBadge[T any](res advisor.Result[T]) badge {
	return newBadge(res.AI, res.Provider, res.Fallback)
}

// fallbackText turns a fallback reason into the sentence shown to the user.
// Reasons that already start with "AI" stand alone.
func fallbackText(reason string) string {
	if strings.HasPrefix(reason, "AI ") {
		return reason
	}
	return "AI unavailable — " + reason
}

func newBadge(ai bool, provider, fallback string) badge {
	if ai {
		return badge{Source: "ai", Provider: provider}
	}
	return badge{Source: "rules", Fallback: fallback}
}

func (s *server) debatePage(w http.ResponseWriter, r *http.Request) {
	id, err := profileID(r)
	if err == nil {
		err = parseForm(w, r)
	}
	msg := strings.TrimSpace(r.FormValue("message"))
	if err == nil && msg == "" {
		err = invalid("write a message first")
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := s.svc.Debate(r.Context(), id, msg)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v := debateView{ID: id, Base: res.Version, Message: msg, Reply: res.Reply.Value, Badge: aiBadge(res.Reply)}
	for _, key := range res.Reply.Value.Order {
		if i := slices.IndexFunc(res.Steps, func(st path.Step) bool { return st.Key == key }); i >= 0 {
			v.Titles = append(v.Titles, res.Steps[i].Title)
		}
	}
	s.draw(w, r, http.StatusOK, "debate", v)
}

func (s *server) coachPage(w http.ResponseWriter, r *http.Request) {
	id, err := profileID(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	key := r.PathValue("key")
	res, err := s.svc.Coach(r.Context(), id, key)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v := coachView{Step: res.Step, Card: res.Card.Value, Badge: aiBadge(res.Card)}
	s.draw(w, r, http.StatusOK, "coach", v)
}

func (s *server) agentView(ctx context.Context) (agentView, error) {
	runs, err := s.svc.Runs(ctx, runLimit)
	if err != nil {
		return agentView{}, err
	}
	return agentView{base: s.base("Agent log"), Runs: runs, Mode: s.opts.Faults.Mode(), Faults: s.faultsEnabled()}, nil
}

func (s *server) agentPage(w http.ResponseWriter, r *http.Request) {
	v, err := s.agentView(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.draw(w, r, http.StatusOK, "agent", v)
}

func (s *server) faultPage(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		s.fail(w, r, err)
		return
	}
	mode := agent.FaultMode(r.FormValue("mode"))
	switch mode {
	case agent.NoFault, agent.FaultError, agent.FaultTimeout, agent.FaultGarbage:
		s.opts.Faults.Set(mode)
	default:
		s.fail(w, r, invalid("Unknown fault mode %q", string(mode)))
		return
	}
	if !isHX(r) {
		http.Redirect(w, r, "/agent", http.StatusSeeOther)
		return
	}
	v, err := s.agentView(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.draw(w, r, http.StatusOK, "agent_log", v)
}
