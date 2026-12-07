package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Catlike14/stackbridge/internal/catalog"
	"github.com/Catlike14/stackbridge/internal/gap"
	"github.com/Catlike14/stackbridge/internal/path"
	"github.com/Catlike14/stackbridge/internal/profile"
	"github.com/Catlike14/stackbridge/internal/store"
)

// ExportFormatVersion is the only export format this build reads and writes.
const ExportFormatVersion = 1

// Bounds on an imported file. Curriculum steps last at most 90 minutes, so a
// day is generous, and it keeps the schedule loop short.
const (
	maxExportSteps = 1000
	maxStepMinutes = 24 * 60
	maxNameLen     = 200  // names, titles, keys, source and provider
	maxTextLen     = 2000 // goal text, reasons and resources
	maxListLen     = 500  // skills, requirements, overrides, completions
	maxRequires    = 20   // prerequisites of one step
	maxProgress    = 1000 // progress records
	maxStudyLog    = 5000 // study log entries
)

// Years an imported time may have, in UTC. Later code formats times as
// RFC3339 and parses them back, which fails outside this range.
const (
	minImportYear = 1970
	maxImportYear = 9999
)

// importTime converts t to UTC and reports whether its UTC year is in range.
func importTime(t time.Time) (time.Time, bool) {
	u := t.UTC()
	return u, u.Year() >= minImportYear && u.Year() <= maxImportYear
}

// Export is the portable JSON form of one profile: its skills, goal,
// requirements, gap overrides, step completions and latest path. Generated
// topics are per skill, not per profile, so they are not included.
type Export struct {
	FormatVersion int                `json:"format_version"`
	ExportedAt    time.Time          `json:"exported_at"`
	Profile       ExportProfile      `json:"profile"`
	Requirements  []ExportSkillLevel `json:"requirements"`
	Overrides     ExportOverrides    `json:"overrides"`
	Completions   []ExportCompletion `json:"completions"`
	// Progress and StudyLog are optional on import: older files lack them.
	Progress []ExportProgress   `json:"progress,omitempty"`
	StudyLog []ExportStudyEntry `json:"study_log,omitempty"`
	// Path is the latest path version; nil when the profile has none.
	Path *ExportPath `json:"path"`
}

// ExportSkillLevel is a skill with a level, used for skills and requirements.
type ExportSkillLevel struct {
	SkillID int           `json:"skill_id"`
	Level   profile.Level `json:"level"`
}

// ExportGoal is the goal of an exported profile.
type ExportGoal struct {
	Kind profile.GoalKind `json:"kind"`
	Text string           `json:"text"`
}

// ExportProfile is the profile part of an Export.
type ExportProfile struct {
	Name            string             `json:"name"`
	YearsExperience int                `json:"years_experience"`
	HomeSkillID     int                `json:"home_skill_id"`
	Skills          []ExportSkillLevel `json:"skills"`
	Goal            ExportGoal         `json:"goal"`
	DailyMinutes    int                `json:"daily_minutes"`
	// StudyTime is "HH:MM"; empty (older files) means the default.
	StudyTime string `json:"study_time,omitempty"`
}

// ExportProgress is the study time recorded on one step key.
type ExportProgress struct {
	Key     string `json:"key"`
	Minutes int    `json:"minutes"`
	Parts   int    `json:"parts"`
}

// ExportStudyEntry is one study log entry.
type ExportStudyEntry struct {
	Key     string         `json:"key"`
	Kind    path.StudyKind `json:"kind"`
	Minutes int            `json:"minutes"`
	At      time.Time      `json:"at"`
}

// ExportOverrides are the gap overrides of an exported profile.
type ExportOverrides struct {
	Add    []ExportSkillLevel `json:"add"`
	Remove []int              `json:"remove"`
}

// ExportCompletion is the recorded status of one step key.
type ExportCompletion struct {
	Key    string      `json:"key"`
	Status path.Status `json:"status"`
	At     time.Time   `json:"at"`
}

// ExportStep is one step of an exported path. Progress lives in Completions.
type ExportStep struct {
	Key             string        `json:"key"`
	SkillID         int           `json:"skill_id"`
	Title           string        `json:"title"`
	Level           profile.Level `json:"level"`
	BaseMinutes     int           `json:"base_minutes"`
	Minutes         int           `json:"minutes"`
	Mode            path.Mode     `json:"mode"`
	Reason          string        `json:"reason"`
	EvidenceSkillID int           `json:"evidence_skill_id"`
	Resource        string        `json:"resource"`
	Requires        []string      `json:"requires"`
	StackSpecific   bool          `json:"stack_specific"`
}

// ExportPath is the path part of an Export.
type ExportPath struct {
	Source        string       `json:"source"`
	Provider      string       `json:"provider"`
	CreatedAt     time.Time    `json:"created_at"`
	PlannedFinish *time.Time   `json:"planned_finish"`
	Steps         []ExportStep `json:"steps"`
}

func skillLevels(in []profile.SkillLevel) []ExportSkillLevel {
	out := make([]ExportSkillLevel, 0, len(in))
	for _, s := range in {
		out = append(out, ExportSkillLevel{SkillID: s.SkillID, Level: s.Level})
	}
	return out
}

func requirements(in []ExportSkillLevel) []catalog.Requirement {
	out := make([]catalog.Requirement, 0, len(in))
	for _, r := range in {
		out = append(out, catalog.Requirement{SkillID: r.SkillID, Level: r.Level})
	}
	return out
}

// Export returns the portable form of a profile.
func (s *Service) Export(ctx context.Context, profileID int64) (Export, error) {
	p, err := s.Store.Profile(ctx, profileID)
	if err != nil {
		return Export{}, fmt.Errorf("loading profile: %w", err)
	}
	reqs, err := s.Store.Requirements(ctx, profileID)
	if err != nil {
		return Export{}, fmt.Errorf("loading requirements: %w", err)
	}
	ov, err := s.Store.Overrides(ctx, profileID)
	if err != nil {
		return Export{}, fmt.Errorf("loading overrides: %w", err)
	}
	cs, err := s.Store.Completions(ctx, profileID)
	if err != nil {
		return Export{}, fmt.Errorf("loading completions: %w", err)
	}
	prog, err := s.Store.Progress(ctx, profileID)
	if err != nil {
		return Export{}, fmt.Errorf("loading progress: %w", err)
	}
	logs, err := s.Store.StudyLog(ctx, profileID)
	if err != nil {
		return Export{}, fmt.Errorf("loading study log: %w", err)
	}
	e := Export{
		FormatVersion: ExportFormatVersion,
		ExportedAt:    s.now(ctx).UTC(),
		Profile: ExportProfile{
			Name: p.Name, YearsExperience: p.YearsExperience, HomeSkillID: p.HomeSkillID,
			Skills: skillLevels(p.Skills), DailyMinutes: p.DailyMinutes, StudyTime: p.StudyTime,
			Goal: ExportGoal{Kind: p.Goal.Kind, Text: p.Goal.Text},
		},
		Requirements: make([]ExportSkillLevel, 0, len(reqs)),
		Overrides:    ExportOverrides{Add: []ExportSkillLevel{}, Remove: append([]int{}, ov.Remove...)},
		Completions:  make([]ExportCompletion, 0, len(cs)),
	}
	for _, r := range reqs {
		e.Requirements = append(e.Requirements, ExportSkillLevel{SkillID: r.SkillID, Level: r.Level})
	}
	for _, r := range ov.Add {
		e.Overrides.Add = append(e.Overrides.Add, ExportSkillLevel{SkillID: r.SkillID, Level: r.Level})
	}
	// Capped so that Import accepts the file: the newest completions win.
	if len(cs) > maxListLen {
		cs = slices.Clone(cs)
		slices.SortStableFunc(cs, func(a, b path.Completion) int { return b.At.Compare(a.At) })
		cs = cs[:maxListLen]
		slices.SortFunc(cs, func(a, b path.Completion) int { return strings.Compare(a.Key, b.Key) })
	}
	for _, c := range cs {
		e.Completions = append(e.Completions, ExportCompletion{Key: c.Key, Status: c.Status, At: c.At})
	}
	for _, k := range slices.Sorted(maps.Keys(prog))[:min(len(prog), maxProgress)] {
		e.Progress = append(e.Progress, ExportProgress{Key: k, Minutes: prog[k].Minutes, Parts: prog[k].Parts})
	}
	// The log is oldest first: keep the newest entries, still in that order.
	if len(logs) > maxStudyLog {
		logs = logs[len(logs)-maxStudyLog:]
	}
	for _, l := range logs {
		e.StudyLog = append(e.StudyLog, ExportStudyEntry{Key: l.Key, Kind: l.Kind, Minutes: l.Minutes, At: l.At})
	}
	latest, err := s.Store.LatestPath(ctx, profileID)
	if errors.Is(err, store.ErrNotFound) {
		return e, nil
	}
	if err != nil {
		return Export{}, fmt.Errorf("loading path: %w", err)
	}
	ep := &ExportPath{Source: latest.Source, Provider: latest.Provider, CreatedAt: latest.CreatedAt,
		Steps: make([]ExportStep, 0, len(latest.Steps))}
	if !latest.PlannedFinish.IsZero() {
		t := latest.PlannedFinish
		ep.PlannedFinish = &t
	}
	for _, st := range latest.Steps {
		ep.Steps = append(ep.Steps, ExportStep{
			Key: st.Key, SkillID: st.SkillID, Title: st.Title, Level: st.Level,
			BaseMinutes: st.BaseMinutes, Minutes: st.Minutes, Mode: st.Mode, Reason: st.Reason,
			EvidenceSkillID: st.EvidenceSkillID, Resource: st.Resource,
			Requires: append([]string{}, st.Requires...), StackSpecific: st.StackSpecific,
		})
	}
	e.Path = ep
	return e, nil
}

// Import validates e and stores it as a new profile, in one transaction. The
// path becomes version 1. Validation errors wrap profile.ErrInvalid and leave
// nothing written. It returns the new profile id.
func (s *Service) Import(ctx context.Context, e Export) (int64, error) {
	invalid := func(format string, a ...any) error {
		return fmt.Errorf("%w: "+format, append([]any{profile.ErrInvalid}, a...)...)
	}
	if e.FormatVersion != ExportFormatVersion {
		return 0, invalid("unsupported format_version %d, want %d", e.FormatVersion, ExportFormatVersion)
	}
	for what, n := range map[string]int{
		"skills": len(e.Profile.Skills), "requirements": len(e.Requirements),
		"override adds": len(e.Overrides.Add), "override removes": len(e.Overrides.Remove),
		"completions": len(e.Completions),
	} {
		if n > maxListLen {
			return 0, invalid("%d %s, at most %d", n, what, maxListLen)
		}
	}
	if n := len(e.Progress); n > maxProgress {
		return 0, invalid("%d progress records, at most %d", n, maxProgress)
	}
	if n := len(e.StudyLog); n > maxStudyLog {
		return 0, invalid("%d study log entries, at most %d", n, maxStudyLog)
	}
	if utf8.RuneCountInString(e.Profile.Name) > maxNameLen {
		return 0, invalid("name longer than %d characters", maxNameLen)
	}
	if utf8.RuneCountInString(e.Profile.Goal.Text) > maxTextLen {
		return 0, invalid("goal text longer than %d characters", maxTextLen)
	}
	p := profile.Profile{
		Name: e.Profile.Name, YearsExperience: e.Profile.YearsExperience, HomeSkillID: e.Profile.HomeSkillID,
		DailyMinutes: e.Profile.DailyMinutes, StudyTime: e.Profile.StudyTime, Goal: profile.Goal{Kind: e.Profile.Goal.Kind, Text: e.Profile.Goal.Text},
	}
	for _, sk := range e.Profile.Skills {
		p.Skills = append(p.Skills, profile.SkillLevel{SkillID: sk.SkillID, Level: sk.Level})
	}
	if err := p.Validate(s.Graph); err != nil {
		return 0, err
	}
	checkSL := func(what string, in []ExportSkillLevel) error {
		for _, r := range in {
			if _, ok := s.Graph.Skill(r.SkillID); !ok {
				return invalid("%s: unknown skill %d", what, r.SkillID)
			}
			if !r.Level.Valid() {
				return invalid("%s: skill %d has invalid level %d", what, r.SkillID, int(r.Level))
			}
		}
		return nil
	}
	if err := checkSL("requirement", e.Requirements); err != nil {
		return 0, err
	}
	if err := checkSL("override", e.Overrides.Add); err != nil {
		return 0, err
	}
	for _, id := range e.Overrides.Remove {
		if _, ok := s.Graph.Skill(id); !ok {
			return 0, invalid("override: unknown skill %d", id)
		}
	}
	pathKeys := map[string]bool{}
	if e.Path != nil {
		for _, st := range e.Path.Steps {
			pathKeys[st.Key] = true
		}
	}
	cs := make([]path.Completion, 0, len(e.Completions))
	for _, c := range e.Completions {
		if utf8.RuneCountInString(c.Key) > maxNameLen {
			return 0, invalid("completion key longer than %d characters", maxNameLen)
		}
		if c.Key != "" && !pathKeys[c.Key] && !s.knownKey(c.Key) {
			return 0, invalid("completion has unknown key %q", c.Key)
		}
		if c.Key == "" || (c.Status != path.Done && c.Status != path.Skipped) {
			return 0, invalid("completion %q has status %q", c.Key, c.Status)
		}
		at, ok := importTime(c.At)
		if !ok {
			return 0, invalid("completion %q has a time outside %d..%d", c.Key, minImportYear, maxImportYear)
		}
		cs = append(cs, path.Completion{Key: c.Key, Status: c.Status, At: at})
	}
	progress := make([]path.Progress, 0, len(e.Progress))
	seenProg := make(map[string]bool, len(e.Progress))
	for _, pr := range e.Progress {
		if pr.Key == "" || utf8.RuneCountInString(pr.Key) > maxNameLen {
			return 0, invalid("progress key must be 1..%d characters", maxNameLen)
		}
		if seenProg[pr.Key] {
			return 0, invalid("duplicate progress key %q", pr.Key)
		}
		seenProg[pr.Key] = true
		if pr.Minutes < 0 || pr.Minutes > maxStepMinutes || pr.Parts < 0 || pr.Parts > maxStepMinutes {
			return 0, invalid("progress %q has minutes or parts outside 0..%d", pr.Key, maxStepMinutes)
		}
		progress = append(progress, path.Progress{Key: pr.Key, Minutes: pr.Minutes, Parts: pr.Parts, At: s.now(ctx).UTC()})
	}
	studyLog := make([]path.StudyEntry, 0, len(e.StudyLog))
	for _, l := range e.StudyLog {
		if l.Key == "" || utf8.RuneCountInString(l.Key) > maxNameLen {
			return 0, invalid("study log key must be 1..%d characters", maxNameLen)
		}
		switch l.Kind {
		case path.StudyPart, path.StudyDone, path.StudySkip:
		default:
			return 0, invalid("study log entry %q has unknown kind %q", l.Key, l.Kind)
		}
		if l.Minutes < 0 || l.Minutes > maxStepMinutes {
			return 0, invalid("study log entry %q has minutes outside 0..%d", l.Key, maxStepMinutes)
		}
		// A missing time can't be placed on a day. Future times are kept (a
		// demo export can run ahead of the wall clock); the journey ignores
		// entries after now, so they can't fake a streak.
		at, ok := importTime(l.At)
		if !ok {
			return 0, invalid("study log entry %q needs a time between 1970 and 9999", l.Key)
		}
		studyLog = append(studyLog, path.StudyEntry{Key: l.Key, Kind: l.Kind, Minutes: l.Minutes, At: at})
	}
	var np *path.Path
	if e.Path != nil {
		var err error
		if np, err = s.importPath(*e.Path); err != nil {
			return 0, err
		}
	}
	ov := gap.Overrides{Add: requirements(e.Overrides.Add), Remove: append([]int(nil), e.Overrides.Remove...)}
	id, err := s.Store.ImportProfile(ctx, &p, requirements(e.Requirements), ov, cs, np, progress, studyLog)
	if err != nil {
		return 0, fmt.Errorf("importing profile: %w", err)
	}
	return id, nil
}

// importPath validates the exported path and converts it to a domain path.
func (s *Service) importPath(ep ExportPath) (*path.Path, error) {
	invalid := func(format string, a ...any) error {
		return fmt.Errorf("%w: path: "+format, append([]any{profile.ErrInvalid}, a...)...)
	}
	if len(ep.Steps) > maxExportSteps {
		return nil, invalid("%d steps, at most %d", len(ep.Steps), maxExportSteps)
	}
	for what, v := range map[string]string{"source": ep.Source, "provider": ep.Provider} {
		if utf8.RuneCountInString(v) > maxNameLen {
			return nil, invalid("%s longer than %d characters", what, maxNameLen)
		}
	}
	keys := make(map[string]bool, len(ep.Steps))
	for _, st := range ep.Steps {
		if st.Key == "" {
			return nil, invalid("step without a key")
		}
		if utf8.RuneCountInString(st.Key) > maxNameLen {
			return nil, invalid("step key longer than %d characters", maxNameLen)
		}
		if keys[st.Key] {
			return nil, invalid("duplicate step key %q", st.Key)
		}
		keys[st.Key] = true
	}
	created, ok := importTime(ep.CreatedAt)
	if !ok {
		return nil, invalid("created_at outside %d..%d", minImportYear, maxImportYear)
	}
	np := &path.Path{Source: ep.Source, Provider: ep.Provider, CreatedAt: created}
	if ep.PlannedFinish != nil {
		fin, ok := importTime(*ep.PlannedFinish)
		if !ok {
			return nil, invalid("planned_finish outside %d..%d", minImportYear, maxImportYear)
		}
		np.PlannedFinish = fin
	}
	for _, st := range ep.Steps {
		if _, ok := s.Graph.Skill(st.SkillID); !ok {
			return nil, invalid("step %q has unknown skill %d", st.Key, st.SkillID)
		}
		if st.EvidenceSkillID != 0 {
			if _, ok := s.Graph.Skill(st.EvidenceSkillID); !ok {
				return nil, invalid("step %q has unknown evidence skill %d", st.Key, st.EvidenceSkillID)
			}
		}
		if !st.Level.Valid() {
			return nil, invalid("step %q has invalid level %d", st.Key, int(st.Level))
		}
		switch st.Mode {
		case path.Full, path.Shorten, path.Skip:
		default:
			return nil, invalid("step %q has unknown mode %q", st.Key, st.Mode)
		}
		if st.BaseMinutes < 0 || st.Minutes < 0 || st.BaseMinutes > maxStepMinutes || st.Minutes > maxStepMinutes {
			return nil, invalid("step %q has minutes outside 0..%d", st.Key, maxStepMinutes)
		}
		if utf8.RuneCountInString(st.Title) > maxNameLen {
			return nil, invalid("step %q title longer than %d characters", st.Key, maxNameLen)
		}
		if utf8.RuneCountInString(st.Reason) > maxTextLen || utf8.RuneCountInString(st.Resource) > maxTextLen {
			return nil, invalid("step %q has text longer than %d characters", st.Key, maxTextLen)
		}
		if len(st.Requires) > maxRequires {
			return nil, invalid("step %q has %d prerequisites, at most %d", st.Key, len(st.Requires), maxRequires)
		}
		for _, r := range st.Requires {
			if r == st.Key {
				return nil, invalid("step %q requires itself", st.Key)
			}
			if !keys[r] && !s.knownKey(r) {
				return nil, invalid("step %q requires unknown step %q", st.Key, r)
			}
		}
		resource := ""
		if top, ok := s.Catalog.Topic(st.Key); ok {
			resource = top.Resource
		} else {
			resource = safeResource(st.Resource)
		}
		step := path.Step{
			Key: st.Key, SkillID: st.SkillID, Title: st.Title, Level: st.Level,
			BaseMinutes: st.BaseMinutes, Minutes: st.Minutes, Mode: st.Mode, Reason: st.Reason,
			EvidenceSkillID: st.EvidenceSkillID, Resource: resource, StackSpecific: st.StackSpecific,
			Status: path.Todo,
		}
		if len(st.Requires) > 0 {
			step.Requires = append([]string(nil), st.Requires...)
		}
		np.Steps = append(np.Steps, step)
	}
	if key, ok := requiresCycle(np.Steps); ok {
		return nil, invalid("step %q is part of a prerequisite cycle", key)
	}
	return np, nil
}

// requiresCycle reports a step key that sits on a dependency cycle, looking
// only at prerequisites that are keys of the given steps (Kahn's algorithm).
func requiresCycle(steps []path.Step) (string, bool) {
	in := make(map[string]int, len(steps))
	dependents := make(map[string][]string, len(steps))
	for _, st := range steps {
		in[st.Key] += 0
	}
	for _, st := range steps {
		for _, r := range st.Requires {
			if _, ok := in[r]; ok {
				in[st.Key]++
				dependents[r] = append(dependents[r], st.Key)
			}
		}
	}
	var queue []string
	for _, st := range steps {
		if in[st.Key] == 0 {
			queue = append(queue, st.Key)
		}
	}
	for len(queue) > 0 {
		k := queue[0]
		queue = queue[1:]
		in[k] = -1
		for _, d := range dependents[k] {
			if in[d]--; in[d] == 0 {
				queue = append(queue, d)
			}
		}
	}
	for _, st := range steps {
		if in[st.Key] > 0 {
			return st.Key, true
		}
	}
	return "", false
}

// knownKey reports whether key names a step that can exist outside the
// imported path: a curriculum topic, or a generic or AI-generated step. Built
// paths keep such prerequisites even when the path does not contain them.
func (s *Service) knownKey(key string) bool {
	if _, ok := s.Catalog.Topic(key); ok {
		return true
	}
	return generatedKey(key)
}

// generatedKey reports whether key has the shape of a generic step key
// (skill-<id>-l<level>) or an AI-generated one: gen-<id>-<n> (old format) or
// gen-<id>-<8 lowercase hex> (new format).
func generatedKey(key string) bool {
	digits := func(s string) bool {
		return s != "" && len(s) <= 9 && strings.Trim(s, "0123456789") == ""
	}
	if rest, ok := strings.CutPrefix(key, "gen-"); ok {
		a, b, ok := strings.Cut(rest, "-")
		return ok && digits(a) && (digits(b) || lowerHex8(b))
	}
	if rest, ok := strings.CutPrefix(key, "skill-"); ok {
		a, b, ok := strings.Cut(rest, "-l")
		return ok && digits(a) && digits(b)
	}
	return false
}

func lowerHex8(s string) bool {
	return len(s) == 8 && strings.Trim(s, "0123456789abcdef") == ""
}

// safeResource keeps a resource only when it is a plain https URL: no user
// info, no whitespace. Anything else is cleared.
func safeResource(r string) string {
	if r == "" || strings.IndexFunc(r, unicode.IsSpace) >= 0 {
		return ""
	}
	u, err := url.Parse(r)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return ""
	}
	return r
}

// DeleteProfile removes a profile with its skills, requirements, overrides,
// paths and completions. An unknown id wraps store.ErrNotFound.
func (s *Service) DeleteProfile(ctx context.Context, profileID int64) error {
	if err := s.Store.DeleteProfile(ctx, profileID); err != nil {
		return fmt.Errorf("deleting profile: %w", err)
	}
	return nil
}
