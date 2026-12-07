package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Catlike14/stackbridge/internal/catalog"
	"github.com/Catlike14/stackbridge/internal/gap"
	"github.com/Catlike14/stackbridge/internal/path"
	"github.com/Catlike14/stackbridge/internal/profile"
	"github.com/Catlike14/stackbridge/internal/store"
)

// ExportFormatVersion is the only export format this build reads and writes.
const ExportFormatVersion = 1

// maxExportSteps bounds the path of an imported file.
const maxExportSteps = 1000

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
	e := Export{
		FormatVersion: ExportFormatVersion,
		ExportedAt:    s.now(ctx).UTC(),
		Profile: ExportProfile{
			Name: p.Name, YearsExperience: p.YearsExperience, HomeSkillID: p.HomeSkillID,
			Skills: skillLevels(p.Skills), DailyMinutes: p.DailyMinutes,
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
	for _, c := range cs {
		e.Completions = append(e.Completions, ExportCompletion{Key: c.Key, Status: c.Status, At: c.At})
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
	p := profile.Profile{
		Name: e.Profile.Name, YearsExperience: e.Profile.YearsExperience, HomeSkillID: e.Profile.HomeSkillID,
		DailyMinutes: e.Profile.DailyMinutes, Goal: profile.Goal{Kind: e.Profile.Goal.Kind, Text: e.Profile.Goal.Text},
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
	cs := make([]path.Completion, 0, len(e.Completions))
	for _, c := range e.Completions {
		if c.Key == "" || (c.Status != path.Done && c.Status != path.Skipped) {
			return 0, invalid("completion %q has status %q", c.Key, c.Status)
		}
		cs = append(cs, path.Completion{Key: c.Key, Status: c.Status, At: c.At})
	}
	var np *path.Path
	if e.Path != nil {
		var err error
		if np, err = s.importPath(*e.Path); err != nil {
			return 0, err
		}
	}
	ov := gap.Overrides{Add: requirements(e.Overrides.Add), Remove: append([]int(nil), e.Overrides.Remove...)}
	id, err := s.Store.ImportProfile(ctx, &p, requirements(e.Requirements), ov, cs, np)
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
	keys := make(map[string]bool, len(ep.Steps))
	for _, st := range ep.Steps {
		if st.Key == "" {
			return nil, invalid("step without a key")
		}
		if keys[st.Key] {
			return nil, invalid("duplicate step key %q", st.Key)
		}
		keys[st.Key] = true
	}
	np := &path.Path{Source: ep.Source, Provider: ep.Provider, CreatedAt: ep.CreatedAt}
	if ep.PlannedFinish != nil {
		np.PlannedFinish = *ep.PlannedFinish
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
		if st.BaseMinutes < 0 || st.Minutes < 0 {
			return nil, invalid("step %q has negative minutes", st.Key)
		}
		for _, r := range st.Requires {
			if !keys[r] && !s.knownKey(r) {
				return nil, invalid("step %q requires unknown step %q", st.Key, r)
			}
		}
		step := path.Step{
			Key: st.Key, SkillID: st.SkillID, Title: st.Title, Level: st.Level,
			BaseMinutes: st.BaseMinutes, Minutes: st.Minutes, Mode: st.Mode, Reason: st.Reason,
			EvidenceSkillID: st.EvidenceSkillID, Resource: st.Resource, StackSpecific: st.StackSpecific,
			Status: path.Todo,
		}
		if len(st.Requires) > 0 {
			step.Requires = append([]string(nil), st.Requires...)
		}
		np.Steps = append(np.Steps, step)
	}
	return np, nil
}

// knownKey reports whether key names a step that can exist outside the
// imported path: a curriculum topic, or a generic or AI-generated step. Built
// paths keep such prerequisites even when the path does not contain them.
func (s *Service) knownKey(key string) bool {
	if _, ok := s.Catalog.Topic(key); ok {
		return true
	}
	return strings.HasPrefix(key, "skill-") || strings.HasPrefix(key, "gen-")
}

// DeleteProfile removes a profile with its skills, requirements, overrides,
// paths and completions. An unknown id wraps store.ErrNotFound.
func (s *Service) DeleteProfile(ctx context.Context, profileID int64) error {
	if err := s.Store.DeleteProfile(ctx, profileID); err != nil {
		return fmt.Errorf("deleting profile: %w", err)
	}
	return nil
}
