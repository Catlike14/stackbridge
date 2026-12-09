// Package app holds the use-cases shared by the HTML and JSON handlers.
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/Catlike14/stackbridge/internal/advisor"
	"github.com/Catlike14/stackbridge/internal/agent"
	"github.com/Catlike14/stackbridge/internal/catalog"
	"github.com/Catlike14/stackbridge/internal/gap"
	"github.com/Catlike14/stackbridge/internal/path"
	"github.com/Catlike14/stackbridge/internal/profile"
	"github.com/Catlike14/stackbridge/internal/skillgraph"
	"github.com/Catlike14/stackbridge/internal/store"
)

// templateProvider labels goal requirements taken from a catalog template.
const templateProvider = "template"

// Service implements the learning-path use-cases.
type Service struct {
	Store   *store.Store
	Graph   *skillgraph.Graph
	Catalog *catalog.Catalog
	Advisor *advisor.Advisor
	// Now supplies timestamps; nil means time.Now.
	Now func() time.Time
	// Demo enables the simulated clock offset; without it the offset is ignored.
	Demo bool
	// TopicsBudget bounds one round of AI topic generation; cmd sets it to the
	// AI deadline. 0 falls back to topicsTimeout.
	TopicsBudget time.Duration
	// AIDeadline is the AI call deadline (cmd sets it from the config); it
	// only sizes the timeout of background jobs. 0 means 60 s.
	AIDeadline time.Duration
	// topicsTimeout bounds one round of AI topic generation; 0 means
	// defaultTopicsTimeout.
	topicsTimeout time.Duration
	// Log receives warnings; nil means slog.Default.
	Log *slog.Logger

	// jobs holds the background Regenerate jobs.
	jobs jobRegistry
}

func (s *Service) logger() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

// Dashboard is everything the main page shows for one profile.
type Dashboard struct {
	Profile      profile.Profile
	Requirements []catalog.Requirement
	Gaps         []gap.Gap
	Path         path.Path
	HasPath      bool
	Next         path.Step
	HasNext      bool
	Remaining    int
	Planned      int
	Saved        int
	// Diff is the change against the previous version; nil for version 1.
	Diff *path.Diff
	// Plan is the daily schedule of the open steps, starting today.
	Plan path.Plan
	// ClockOffset is the demo clock offset in days (0 in normal use).
	ClockOffset int
	// Today is the (possibly simulated) current time.
	Today time.Time
}

// clockOffsetKey is the setting holding the demo clock offset in days.
const clockOffsetKey = "clock_offset_days"

// maxAdvance is the largest step of AdvanceDay.
const maxAdvance = 7

// Regenerated is the outcome of building or reordering a path.
type Regenerated struct {
	Path     path.Path
	Diff     path.Diff
	AI       bool
	Provider string
	Fallback string
}

// ClockOffset returns the demo clock offset in days (0 when unset or invalid).
func (s *Service) ClockOffset(ctx context.Context) int {
	v, err := s.Store.Setting(ctx, clockOffsetKey)
	if err != nil {
		s.logger().Warn("reading demo clock offset", "err", err)
		return 0
	}
	if v == "" {
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		s.logger().Warn("invalid demo clock offset", "value", v)
		return 0
	}
	return n
}

// now is the injectable base clock, moved forward by the demo clock offset in
// demo mode only.
func (s *Service) now(ctx context.Context) time.Time {
	t := time.Now()
	if s.Now != nil {
		t = s.Now()
	}
	if !s.Demo {
		return t
	}
	return t.AddDate(0, 0, s.ClockOffset(ctx))
}

// AdvanceDay moves the demo clock forward by days (1..7).
func (s *Service) AdvanceDay(ctx context.Context, days int) error {
	if days < 1 || days > maxAdvance {
		return fmt.Errorf("%w: days must be between 1 and %d", profile.ErrInvalid, maxAdvance)
	}
	off := s.ClockOffset(ctx) + days
	if err := s.Store.SetSetting(ctx, clockOffsetKey, strconv.Itoa(off)); err != nil {
		return fmt.Errorf("advancing clock: %w", err)
	}
	return nil
}

// ResetClock sets the demo clock offset back to 0.
func (s *Service) ResetClock(ctx context.Context) error {
	if err := s.Store.SetSetting(ctx, clockOffsetKey, "0"); err != nil {
		return fmt.Errorf("resetting clock: %w", err)
	}
	return nil
}

// CreateProfile validates and stores a new profile and returns its id.
func (s *Service) CreateProfile(ctx context.Context, p profile.Profile) (int64, error) {
	if err := p.Validate(s.Graph); err != nil {
		return 0, err
	}
	if err := s.Store.CreateProfile(ctx, &p); err != nil {
		return 0, fmt.Errorf("creating profile: %w", err)
	}
	return p.ID, nil
}

// UpdateProfile validates and stores changes to an existing profile. The goal
// in p is ignored and the stored goal is kept; use SetGoal to change it.
func (s *Service) UpdateProfile(ctx context.Context, p profile.Profile) error {
	if err := p.Validate(s.Graph); err != nil {
		return err
	}
	if err := s.Store.UpdateProfile(ctx, p); err != nil {
		return fmt.Errorf("updating profile: %w", err)
	}
	return nil
}

// SetGoal stores the goal and its requirements. A non-empty templateID takes
// the requirements from the catalog without AI; otherwise the advisor
// interprets the goal text. When the advisor cannot map a free-text goal to
// any requirement nothing is saved and the error wraps profile.ErrInvalid.
func (s *Service) SetGoal(ctx context.Context, id int64, g profile.Goal, templateID string) (advisor.Result[[]catalog.Requirement], error) {
	var res advisor.Result[[]catalog.Requirement]
	p, err := s.Store.Profile(ctx, id)
	if err != nil {
		return res, fmt.Errorf("loading profile: %w", err)
	}
	p.Goal = g
	if err := p.Validate(s.Graph); err != nil {
		return res, err
	}
	if templateID != "" {
		tpl, ok := s.Catalog.Goal(templateID)
		if !ok {
			return res, fmt.Errorf("%w: unknown goal template %q", profile.ErrInvalid, templateID)
		}
		res = advisor.Result[[]catalog.Requirement]{Value: slices.Clone(tpl.Requires), Provider: templateProvider}
	} else {
		res = s.Advisor.InterpretGoal(ctx, g.Kind, g.Text)
	}
	if len(res.Value) == 0 {
		msg := "Couldn't map the goal — pick a template"
		if res.Fallback != "" {
			msg += " (" + res.Fallback + ")"
		}
		return res, fmt.Errorf("%w: %s", profile.ErrInvalid, msg)
	}
	// Only the goal and its requirements are written, in one transaction: p was
	// loaded before the AI call and must not overwrite later profile edits.
	if err := s.Store.SetGoal(ctx, id, g, res.Value); err != nil {
		return res, fmt.Errorf("saving goal: %w", err)
	}
	return res, nil
}

// AddGap adds a skill the user wants to reach, overriding the goal.
func (s *Service) AddGap(ctx context.Context, id int64, skillID int, level profile.Level) error {
	if _, ok := s.Graph.Skill(skillID); !ok {
		return fmt.Errorf("%w: unknown skill %d", profile.ErrInvalid, skillID)
	}
	if !level.Valid() {
		return fmt.Errorf("%w: invalid level %d", profile.ErrInvalid, int(level))
	}
	if err := s.Store.AddOverride(ctx, id, catalog.Requirement{SkillID: skillID, Level: level}); err != nil {
		return fmt.Errorf("saving override: %w", err)
	}
	return nil
}

// RemoveGap drops a skill from the gaps.
func (s *Service) RemoveGap(ctx context.Context, id int64, skillID int) error {
	if err := s.Store.RemoveOverride(ctx, id, skillID); err != nil {
		return fmt.Errorf("saving override: %w", err)
	}
	return nil
}

// gaps computes the current gaps of a profile.
func (s *Service) gaps(ctx context.Context, p profile.Profile) ([]gap.Gap, []catalog.Requirement, error) {
	reqs, err := s.Store.Requirements(ctx, p.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("loading requirements: %w", err)
	}
	if len(reqs) == 0 {
		if g, ok := s.Catalog.Match(p.Goal.Text); ok {
			reqs = g.Requires
		}
	}
	ov, err := s.Store.Overrides(ctx, p.ID)
	if err != nil {
		return nil, nil, fmt.Errorf("loading overrides: %w", err)
	}
	return gap.Analyze(p, reqs, ov, s.Graph), reqs, nil
}

// sameGaps reports whether two gap lists ask for the same skills and targets.
func sameGaps(a, b []gap.Gap) bool {
	return slices.EqualFunc(a, b, func(x, y gap.Gap) bool {
		return x.SkillID == y.SkillID && x.Target == y.Target
	})
}

// Gaps returns the current gaps of a profile.
func (s *Service) Gaps(ctx context.Context, id int64) ([]gap.Gap, error) {
	p, err := s.Store.Profile(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("loading profile: %w", err)
	}
	gaps, _, err := s.gaps(ctx, p)
	return gaps, err
}

// previous returns the steps of the latest stored path (nil when none exists)
// and fails with store.ErrStale when its version is not baseVersion, so stale
// requests are rejected before any AI call. SavePath stays the authority.
func (s *Service) previous(ctx context.Context, id int64, baseVersion int) ([]path.Step, error) {
	prev, err := s.Store.LatestPath(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		prev = path.Path{}
	} else if err != nil {
		return nil, fmt.Errorf("loading latest path: %w", err)
	}
	if prev.Version != baseVersion {
		return nil, fmt.Errorf("path is at version %d, not %d: %w", prev.Version, baseVersion, store.ErrStale)
	}
	return prev.Steps, nil
}

// Regenerate builds a new path version from the current gaps. baseVersion is
// the latest version the caller saw (0 for none); a mismatch is store.ErrStale.
func (s *Service) Regenerate(ctx context.Context, id int64, baseVersion int, useAI bool) (Regenerated, error) {
	p, err := s.Store.Profile(ctx, id)
	if err != nil {
		return Regenerated{}, fmt.Errorf("loading profile: %w", err)
	}
	gaps, _, err := s.gaps(ctx, p)
	if err != nil {
		return Regenerated{}, err
	}
	old, err := s.previous(ctx, id, baseVersion)
	if err != nil {
		return Regenerated{}, err
	}
	cs, err := s.Store.Completions(ctx, id)
	if err != nil {
		return Regenerated{}, fmt.Errorf("loading completions: %w", err)
	}
	stored, err := s.storedTopics(ctx, gaps)
	if err != nil {
		return Regenerated{}, err
	}
	if useAI {
		// Generated topics are per skill and reusable, so they are saved even
		// when the path save below turns out to be stale.
		s.generateTopics(ctx, gaps, stored)
	}
	prog, err := s.Store.Progress(ctx, id)
	if err != nil {
		return Regenerated{}, fmt.Errorf("loading progress: %w", err)
	}
	steps := path.WithProgress(path.Build(gaps, topicSource{cat: s.Catalog, stored: stored}), cs)
	for i := range steps {
		steps[i].DoneMinutes, steps[i].PartsDone = prog[steps[i].Key].Minutes, prog[steps[i].Key].Parts
	}

	out := Regenerated{}
	var adj []path.Adjustment
	if useAI {
		res := s.Advisor.Transfer(ctx, p, steps)
		adj, out.AI, out.Provider, out.Fallback = res.Value, res.AI, res.Provider, res.Fallback
		// The AI call can take long; a skill or gap edit meanwhile makes the
		// result stale. Compare against freshly loaded data, not p.
		fresh, err := s.Store.Profile(ctx, id)
		if err != nil {
			return Regenerated{}, fmt.Errorf("reloading profile: %w", err)
		}
		current, _, err := s.gaps(ctx, fresh)
		if err != nil {
			return Regenerated{}, err
		}
		if !slices.Equal(p.Skills, fresh.Skills) || !sameGaps(gaps, current) {
			return Regenerated{}, fmt.Errorf("skills or gaps changed during regeneration: %w", store.ErrStale)
		}
	} else {
		adj = s.Advisor.RuleTransfer(p, steps)
	}
	source := "rules"
	if out.AI {
		source = "ai"
	}
	now := s.now(ctx)
	np := path.Path{ProfileID: id, Source: source, Provider: out.Provider, Steps: path.Apply(steps, adj), CreatedAt: now}
	if np.PlannedFinish, err = s.plannedFinish(ctx, id, np.Steps, p.DailyMinutes, now); err != nil {
		return Regenerated{}, err
	}
	if err := s.Store.SavePath(ctx, &np, baseVersion); err != nil {
		return Regenerated{}, fmt.Errorf("saving path: %w", err)
	}
	saved, err := s.Store.LatestPath(ctx, id)
	if err != nil {
		return Regenerated{}, fmt.Errorf("reloading path: %w", err)
	}
	out.Path = saved
	out.Diff = path.Compare(old, saved.Steps)
	return out, nil
}

// maxGeneratedSkills bounds the skills one Regenerate asks the AI to write
// topics for.
const maxGeneratedSkills = 3

// defaultTopicsTimeout bounds the whole concurrent topic generation so
// Regenerate stays within the server's write timeout.
const defaultTopicsTimeout = 60 * time.Second

// topicSource serves catalog topics first and stored AI-written topics for
// skills the catalog does not cover.
type topicSource struct {
	cat    *catalog.Catalog
	stored map[int][]catalog.Topic
}

// Topics implements path.TopicSource.
func (t topicSource) Topics(skillID int) []catalog.Topic {
	if ts := t.cat.Topics(skillID); len(ts) > 0 {
		return ts
	}
	return t.stored[skillID]
}

// storedTopics loads the stored generated topics of every gap skill the
// catalog has no topics for.
func (s *Service) storedTopics(ctx context.Context, gaps []gap.Gap) (map[int][]catalog.Topic, error) {
	stored := map[int][]catalog.Topic{}
	for _, g := range gaps {
		if len(s.Catalog.Topics(g.SkillID)) > 0 {
			continue
		}
		ts, err := s.Store.GeneratedTopics(ctx, g.SkillID)
		if err != nil {
			return nil, fmt.Errorf("loading generated topics: %w", err)
		}
		if len(ts) > 0 {
			stored[g.SkillID] = ts
		}
	}
	return stored, nil
}

// generateTopics asks the AI, concurrently, for topics of up to
// maxGeneratedSkills gap skills that have neither catalog nor stored topics.
// It saves the answers and adds them to stored; failures are not errors, the
// path then uses generic steps for those skills.
func (s *Service) generateTopics(ctx context.Context, gaps []gap.Gap, stored map[int][]catalog.Topic) {
	var todo []gap.Gap
	for _, g := range gaps {
		if len(todo) == maxGeneratedSkills {
			break
		}
		if len(s.Catalog.Topics(g.SkillID)) == 0 && len(stored[g.SkillID]) == 0 {
			todo = append(todo, g)
		}
	}
	timeout := s.topicsTimeout
	if s.TopicsBudget > 0 {
		timeout = s.TopicsBudget
	}
	if timeout <= 0 {
		timeout = defaultTopicsTimeout
	}
	gctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	results := make([]advisor.Result[[]catalog.Topic], len(todo))
	var wg sync.WaitGroup
	for i, g := range todo {
		sk, ok := s.Graph.Skill(g.SkillID)
		if !ok {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = s.Advisor.GenerateTopics(gctx, sk, g.Current, g.Target)
		}()
	}
	wg.Wait()
	for i, g := range todo {
		res := results[i]
		if len(res.Value) == 0 {
			continue
		}
		// A concurrent Regenerate may have stored its own set first; build the
		// path from whatever was persisted so every step key exists in the store.
		kept, err := s.Store.FillGeneratedTopics(ctx, g.SkillID, res.Provider, res.Value)
		if err != nil {
			s.logger().Warn("saving generated topics", "skill", g.SkillID, "err", err)
			continue
		}
		stored[g.SkillID] = kept
		s.logger().Info("saved generated topics", "skill", g.SkillID, "count", len(kept), "provider", res.Provider)
	}
}

// DeleteGeneratedTopics forgets the AI-written topics of a skill; the next
// Regenerate with AI writes new ones.
func (s *Service) DeleteGeneratedTopics(ctx context.Context, skillID int) error {
	if _, ok := s.Graph.Skill(skillID); !ok {
		return fmt.Errorf("unknown skill %d: %w", skillID, store.ErrNotFound)
	}
	if err := s.Store.DeleteGeneratedTopics(ctx, skillID); err != nil {
		return fmt.Errorf("deleting generated topics: %w", err)
	}
	return nil
}

// AcceptOrder saves the latest path with its open steps in the given order.
func (s *Service) AcceptOrder(ctx context.Context, id int64, baseVersion int, order []string) (Regenerated, error) {
	latest, err := s.Store.LatestPath(ctx, id)
	if err != nil {
		return Regenerated{}, fmt.Errorf("loading latest path: %w", err)
	}
	if latest.Version != baseVersion {
		return Regenerated{}, fmt.Errorf("path is at version %d, not %d: %w", latest.Version, baseVersion, store.ErrStale)
	}
	steps, err := path.Reorder(latest.Steps, order)
	if err != nil {
		return Regenerated{}, fmt.Errorf("reordering path: %w", err)
	}
	p, err := s.Store.Profile(ctx, id)
	if err != nil {
		return Regenerated{}, fmt.Errorf("loading profile: %w", err)
	}
	now := s.now(ctx)
	np := path.Path{ProfileID: id, Source: latest.Source, Provider: latest.Provider, Steps: steps, CreatedAt: now}
	if np.PlannedFinish, err = s.plannedFinish(ctx, id, steps, p.DailyMinutes, now); err != nil {
		return Regenerated{}, err
	}
	if err := s.Store.SavePath(ctx, &np, baseVersion); err != nil {
		return Regenerated{}, fmt.Errorf("saving path: %w", err)
	}
	saved, err := s.Store.LatestPath(ctx, id)
	if err != nil {
		return Regenerated{}, fmt.Errorf("reloading path: %w", err)
	}
	return Regenerated{
		Path: saved, Diff: path.Compare(latest.Steps, saved.Steps),
		AI: latest.Source == "ai", Provider: latest.Provider,
	}, nil
}

// plannedFinish is the finish date of steps scheduled from now, after the
// minutes already studied today.
func (s *Service) plannedFinish(ctx context.Context, id int64, steps []path.Step, budget int, now time.Time) (time.Time, error) {
	studied, err := s.studiedToday(ctx, id, now)
	if err != nil {
		return time.Time{}, err
	}
	in := path.ScheduleInput{Steps: steps, Budget: budget, Now: now, StudiedToday: studied}
	return path.ScheduleWith(in).Finish, nil
}

// studiedToday sums the part and done minutes logged on now's calendar day,
// in now's location, up to now.
func (s *Service) studiedToday(ctx context.Context, id int64, now time.Time) (int, error) {
	y, m, d := now.Date()
	from := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	// Up to now only: an imported entry later today must not spend today's budget.
	n, err := s.Store.StudyMinutesBetween(ctx, id, from, now.Add(time.Second))
	if err != nil {
		return 0, fmt.Errorf("loading minutes studied today: %w", err)
	}
	return n, nil
}

// plan schedules the latest path of a profile from now. The latest activity
// (path creation, status change or study log entry) gives the missed days,
// and the minutes studied today come off today's budget.
func (s *Service) plan(ctx context.Context, p profile.Profile, latest path.Path, now time.Time) (path.Plan, error) {
	cs, err := s.Store.Completions(ctx, p.ID)
	if err != nil {
		return path.Plan{}, fmt.Errorf("loading completions: %w", err)
	}
	// Activity after now (imported or from a reset demo clock) is ignored, so
	// it can't hide missed days.
	lastActive := latest.CreatedAt
	for _, c := range cs {
		if c.At.After(lastActive) && !c.At.After(now) {
			lastActive = c.At
		}
	}
	studied, err := s.Store.LastStudyAt(ctx, p.ID, now)
	if err != nil {
		return path.Plan{}, fmt.Errorf("loading last study: %w", err)
	}
	if studied.After(lastActive) {
		lastActive = studied
	}
	today, err := s.studiedToday(ctx, p.ID, now)
	if err != nil {
		return path.Plan{}, err
	}
	return path.ScheduleWith(path.ScheduleInput{
		Steps: latest.Steps, Budget: p.DailyMinutes, LastActive: lastActive, Now: now,
		PlannedFinish: latest.PlannedFinish, StudiedToday: today,
	}), nil
}

// step finds a step of the latest path by key.
func (s *Service) step(ctx context.Context, id int64, key string) (path.Step, error) {
	latest, err := s.Store.LatestPath(ctx, id)
	if err != nil {
		return path.Step{}, fmt.Errorf("loading latest path: %w", err)
	}
	for _, st := range latest.Steps {
		if st.Key == key {
			return st, nil
		}
	}
	return path.Step{}, fmt.Errorf("step %q: %w", key, store.ErrNotFound)
}

// SetStepStatus marks a step of the latest path done, skipped or to do again.
// Marking done logs the minutes the step still had left and skipping logs 0.
// Marking to do clears the step's progress and its done log entries; part
// entries stay because that time was really studied.
func (s *Service) SetStepStatus(ctx context.Context, id int64, key string, st path.Status) error {
	step, err := s.step(ctx, id, key)
	if err != nil {
		return err
	}
	now := s.now(ctx)
	c := path.Completion{Key: key, Status: st}
	if st != path.Todo {
		c.At = now
	}
	if err := s.Store.SetCompletion(ctx, id, c); err != nil {
		return fmt.Errorf("setting step status: %w", err)
	}
	if step.Status == st {
		return nil
	}
	// Leaving Done takes its minutes out of the study log, so a step that is
	// undone or skipped afterwards no longer counts as studied.
	if step.Status == path.Done {
		if err := s.Store.DeleteStudyDone(ctx, id, key); err != nil {
			return fmt.Errorf("clearing study log: %w", err)
		}
	}
	switch st {
	case path.Todo:
		if err := s.Store.ClearProgress(ctx, id, key); err != nil {
			return fmt.Errorf("clearing progress: %w", err)
		}
	case path.Done, path.Skipped:
		e := path.StudyEntry{Key: key, Kind: path.StudySkip, At: now}
		if st == path.Done {
			e.Kind, e.Minutes = path.StudyDone, step.Left()
		}
		if err := s.Store.LogStudy(ctx, id, e); err != nil {
			return fmt.Errorf("logging study: %w", err)
		}
	}
	return nil
}

// CompletePart records minutes studied on a step that is still to do. It
// fails with profile.ErrInvalid when the step is not to do, minutes is not
// positive or minutes exceed what the step has left. When nothing is left the
// step becomes done. A step with nothing left before the call (a Regenerate
// shortened it below its progress, see path.Step.Left) becomes done with no
// extra minutes. The check and every write happen in one store transaction,
// so concurrent calls cannot record more than the step has.
func (s *Service) CompletePart(ctx context.Context, id int64, key string, minutes int) (path.Step, error) {
	step, err := s.step(ctx, id, key)
	if err != nil {
		return path.Step{}, err
	}
	left := step.Left()
	switch {
	case step.Status != path.Todo:
		return path.Step{}, fmt.Errorf("%w: step %q is not to do", profile.ErrInvalid, key)
	case minutes <= 0:
		return path.Step{}, fmt.Errorf("%w: minutes must be positive", profile.ErrInvalid)
	case left > 0 && minutes > left:
		return path.Step{}, fmt.Errorf("%w: %d minutes is more than the %d left", profile.ErrInvalid, minutes, left)
	}
	_, _, err = s.Store.RecordPart(ctx, id, key, minutes, step.Minutes, s.now(ctx))
	switch {
	case errors.Is(err, store.ErrStepClosed):
		return path.Step{}, fmt.Errorf("%w: step %q is not to do", profile.ErrInvalid, key)
	case errors.Is(err, store.ErrTooManyMinutes):
		return path.Step{}, fmt.Errorf("%w: %d minutes is more than the step has left", profile.ErrInvalid, minutes)
	case err != nil:
		return path.Step{}, fmt.Errorf("recording part: %w", err)
	}
	return s.step(ctx, id, key)
}

// Dashboard gathers the profile, gaps and latest path with progress.
func (s *Service) Dashboard(ctx context.Context, id int64) (Dashboard, error) {
	p, err := s.Store.Profile(ctx, id)
	if err != nil {
		return Dashboard{}, fmt.Errorf("loading profile: %w", err)
	}
	gaps, reqs, err := s.gaps(ctx, p)
	if err != nil {
		return Dashboard{}, err
	}
	d := Dashboard{Profile: p, Requirements: reqs, Gaps: gaps, Today: s.now(ctx), ClockOffset: s.ClockOffset(ctx)}
	latest, err := s.Store.LatestPath(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return d, nil
	}
	if err != nil {
		return Dashboard{}, fmt.Errorf("loading latest path: %w", err)
	}
	d.Path, d.HasPath = latest, true
	d.Next, d.HasNext = path.Next(latest.Steps)
	d.Remaining, d.Planned, d.Saved = path.Totals(latest.Steps)
	if d.Plan, err = s.plan(ctx, p, latest, d.Today); err != nil {
		return Dashboard{}, err
	}
	if latest.Version > 1 {
		prev, err := s.Store.PathVersion(ctx, id, latest.Version-1)
		if err != nil {
			return Dashboard{}, fmt.Errorf("loading previous path: %w", err)
		}
		diff := path.Compare(prev.Steps, latest.Steps)
		d.Diff = &diff
	}
	return d, nil
}

// DebateResult is the answer to a debate message together with the path
// version and steps it was about.
type DebateResult struct {
	Reply   advisor.Result[advisor.DebateReply]
	Version int
	Steps   []path.Step
}

// Debate answers a user message about the latest path. It fails with
// profile.ErrInvalid when the profile has no path yet.
func (s *Service) Debate(ctx context.Context, id int64, msg string) (DebateResult, error) {
	p, err := s.Store.Profile(ctx, id)
	if err != nil {
		return DebateResult{}, fmt.Errorf("loading profile: %w", err)
	}
	latest, err := s.Store.LatestPath(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return DebateResult{}, fmt.Errorf("%w: no learning path yet", profile.ErrInvalid)
	}
	if err != nil {
		return DebateResult{}, fmt.Errorf("loading latest path: %w", err)
	}
	return DebateResult{
		Reply:   s.Advisor.Debate(ctx, p, latest.Steps, msg),
		Version: latest.Version,
		Steps:   latest.Steps,
	}, nil
}

// CoachResult is an exercise card together with the step it is for.
type CoachResult struct {
	Card advisor.Result[advisor.CoachCard]
	Step path.Step
}

// Coach writes an exercise card for one step of the latest path.
func (s *Service) Coach(ctx context.Context, id int64, key string) (CoachResult, error) {
	p, err := s.Store.Profile(ctx, id)
	if err != nil {
		return CoachResult{}, fmt.Errorf("loading profile: %w", err)
	}
	st, err := s.step(ctx, id, key)
	if err != nil {
		return CoachResult{}, err
	}
	return CoachResult{Card: s.Advisor.Coach(ctx, p, st), Step: st}, nil
}

// Profiles lists all profiles.
func (s *Service) Profiles(ctx context.Context) ([]profile.Profile, error) {
	ps, err := s.Store.Profiles(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing profiles: %w", err)
	}
	return ps, nil
}

// Profile loads one profile.
func (s *Service) Profile(ctx context.Context, id int64) (profile.Profile, error) {
	p, err := s.Store.Profile(ctx, id)
	if err != nil {
		return profile.Profile{}, fmt.Errorf("loading profile: %w", err)
	}
	return p, nil
}

// Step returns one step of the latest path by key.
func (s *Service) Step(ctx context.Context, id int64, key string) (path.Step, error) {
	return s.step(ctx, id, key)
}

// Runs lists the most recent agent runs.
func (s *Service) Runs(ctx context.Context, limit int) ([]agent.Run, error) {
	runs, err := s.Store.Runs(ctx, limit)
	if err != nil {
		return nil, fmt.Errorf("listing runs: %w", err)
	}
	return runs, nil
}

// CalendarPlan returns the profile and its daily schedule for the calendar
// feed; a profile without a path has an empty plan. It schedules like
// Dashboard but skips the gaps and the diff the feed does not need.
func (s *Service) CalendarPlan(ctx context.Context, id int64) (profile.Profile, path.Plan, error) {
	p, err := s.Store.Profile(ctx, id)
	if err != nil {
		return profile.Profile{}, path.Plan{}, fmt.Errorf("loading profile: %w", err)
	}
	latest, err := s.Store.LatestPath(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return p, path.Plan{}, nil
	}
	if err != nil {
		return profile.Profile{}, path.Plan{}, fmt.Errorf("loading latest path: %w", err)
	}
	plan, err := s.plan(ctx, p, latest, s.now(ctx))
	if err != nil {
		return profile.Profile{}, path.Plan{}, err
	}
	return p, plan, nil
}

// CalendarToken returns the calendar subscription token of a profile,
// creating it on first use.
func (s *Service) CalendarToken(ctx context.Context, id int64) (string, error) {
	tok, err := s.Store.CalendarToken(ctx, id)
	if err != nil {
		return "", fmt.Errorf("loading calendar token: %w", err)
	}
	return tok, nil
}

// RotateCalendarToken replaces the calendar token; the old link stops working.
func (s *Service) RotateCalendarToken(ctx context.Context, id int64) (string, error) {
	tok, err := s.Store.RotateCalendarToken(ctx, id)
	if err != nil {
		return "", fmt.Errorf("rotating calendar token: %w", err)
	}
	return tok, nil
}

// ProfileByCalendarToken returns the profile id owning a calendar token, or
// an error wrapping store.ErrNotFound.
func (s *Service) ProfileByCalendarToken(ctx context.Context, token string) (int64, error) {
	id, err := s.Store.ProfileByCalendarToken(ctx, token)
	if err != nil {
		return 0, fmt.Errorf("looking up calendar token: %w", err)
	}
	return id, nil
}
