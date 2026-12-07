// Package profile defines the developer profile domain types and their validation.
package profile

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Catlike14/stackbridge/internal/skillgraph"
)

// Level is a self-assessed proficiency from 1 (Novice) to 5 (Expert).
type Level int

// Proficiency levels.
const (
	Novice Level = iota + 1
	Beginner
	Intermediate
	Advanced
	Expert
)

var levelNames = [...]string{"Novice", "Beginner", "Intermediate", "Advanced", "Expert"}

// String returns the level name, or "Unknown" for an invalid level.
func (l Level) String() string {
	if !l.Valid() {
		return "Unknown"
	}
	return levelNames[l-1]
}

// Valid reports whether l is between Novice and Expert.
func (l Level) Valid() bool { return l >= Novice && l <= Expert }

// SkillLevel is a skill with the developer's level in it.
type SkillLevel struct {
	SkillID int
	Level   Level
}

// GoalKind classifies what the developer wants to reach.
type GoalKind string

// Goal kinds.
const (
	GoalRole    GoalKind = "role"
	GoalProject GoalKind = "project"
	GoalStack   GoalKind = "stack"
)

// Goal is the free-text target of a learning path.
type Goal struct {
	Kind GoalKind
	Text string
}

// Profile is a developer's skills, goal and available study time.
type Profile struct {
	ID              int64
	Name            string
	YearsExperience int
	HomeSkillID     int
	Skills          []SkillLevel
	Goal            Goal
	DailyMinutes    int
	// StudyTime is the daily study start as "HH:MM", 24 h. Empty means
	// DefaultStudyTime.
	StudyTime string
	CreatedAt time.Time
}

// DefaultStudyTime is the study time of a profile that sets none.
const DefaultStudyTime = "08:30"

var studyTimeRE = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

// ErrInvalid is wrapped by every validation failure.
var ErrInvalid = errors.New("profile: invalid")

// Validate checks the profile against the skill graph.
func (p Profile) Validate(g *skillgraph.Graph) error {
	if !utf8.ValidString(p.Name) || !utf8.ValidString(p.Goal.Text) {
		return fmt.Errorf("%w: text must be valid UTF-8", ErrInvalid)
	}
	if strings.TrimSpace(p.Name) == "" {
		return fmt.Errorf("%w: name is required", ErrInvalid)
	}
	if p.YearsExperience < 0 || p.YearsExperience > 60 {
		return fmt.Errorf("%w: years of experience %d out of range 0..60", ErrInvalid, p.YearsExperience)
	}
	seen := make(map[int]bool, len(p.Skills))
	for _, s := range p.Skills {
		if _, ok := g.Skill(s.SkillID); !ok {
			return fmt.Errorf("%w: unknown skill %d", ErrInvalid, s.SkillID)
		}
		if seen[s.SkillID] {
			return fmt.Errorf("%w: duplicate skill %d", ErrInvalid, s.SkillID)
		}
		seen[s.SkillID] = true
		if !s.Level.Valid() {
			return fmt.Errorf("%w: skill %d has invalid level %d", ErrInvalid, s.SkillID, int(s.Level))
		}
	}
	if p.HomeSkillID != 0 {
		if _, ok := g.Skill(p.HomeSkillID); !ok {
			return fmt.Errorf("%w: unknown home skill %d", ErrInvalid, p.HomeSkillID)
		}
	}
	if p.DailyMinutes < 5 || p.DailyMinutes > 240 {
		return fmt.Errorf("%w: daily minutes %d out of range 5..240", ErrInvalid, p.DailyMinutes)
	}
	if p.StudyTime != "" && !studyTimeRE.MatchString(p.StudyTime) {
		return fmt.Errorf("%w: study time %q is not HH:MM", ErrInvalid, p.StudyTime)
	}
	switch p.Goal.Kind {
	case GoalRole, GoalProject, GoalStack:
	case "":
		if p.Goal.Text != "" {
			return fmt.Errorf("%w: goal text without a kind", ErrInvalid)
		}
	default:
		return fmt.Errorf("%w: unknown goal kind %q", ErrInvalid, p.Goal.Kind)
	}
	return nil
}

// LevelOf returns the level the profile has in a skill, or 0 if absent.
func (p Profile) LevelOf(skillID int) Level {
	for _, s := range p.Skills {
		if s.SkillID == skillID {
			return s.Level
		}
	}
	return 0
}
