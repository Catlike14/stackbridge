// Package path builds ordered learning paths from skill gaps and tracks
// progress, adjustments and diffs between path versions. It is pure.
package path

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Catlike14/stackbridge/internal/catalog"
	"github.com/Catlike14/stackbridge/internal/gap"
	"github.com/Catlike14/stackbridge/internal/profile"
)

// genericMinutes is the duration of a step generated when the curriculum has
// no topic for a missing level.
const genericMinutes = 45

// Mode says how a step is taken.
type Mode string

// Step modes.
const (
	Full    Mode = "full"
	Shorten Mode = "shorten"
	Skip    Mode = "skip"
)

// Status is the progress state of a step.
type Status string

// Step statuses.
const (
	Todo    Status = "todo"
	Done    Status = "done"
	Skipped Status = "skipped"
)

// Step is one unit of a learning path.
type Step struct {
	Key             string
	SkillID         int
	Title           string
	Level           profile.Level
	BaseMinutes     int
	Minutes         int
	Mode            Mode
	Reason          string
	EvidenceSkillID int
	Resource        string
	Requires        []string
	StackSpecific   bool
	Status          Status
	DoneAt          time.Time
	// DoneMinutes is the study time recorded on the step so far. It is not
	// stored with the step; the store fills it from Progress.
	DoneMinutes int
	// PartsDone counts the progress records added to the step so far. Like
	// DoneMinutes it is filled by the store.
	PartsDone int
}

// Left returns the minutes the step still has to be studied:
// Minutes - DoneMinutes, never negative. A step that is still to do but has
// nothing left (a Regenerate shortened it below its progress) counts as
// finished: Next and Schedule skip it, and recording a part on it marks it
// done with no extra minutes.
func (s Step) Left() int { return max(0, s.Minutes-s.DoneMinutes) }

// Path is a stored version of a learning path.
type Path struct {
	ID, ProfileID    int64
	Version          int
	Source, Provider string
	Steps            []Step
	CreatedAt        time.Time
	PlannedFinish    time.Time
}

// Completion records a status change of one step.
type Completion struct {
	Key    string
	Status Status
	At     time.Time
}

// Progress is the study time recorded on one step key. It is stored per
// profile and key, so it survives new path versions.
type Progress struct {
	Key     string
	Minutes int
	Parts   int
	At      time.Time
}

// StudyKind says what a study log entry records.
type StudyKind string

// Study log entry kinds.
const (
	StudyPart StudyKind = "part"
	StudyDone StudyKind = "done"
	StudySkip StudyKind = "skip"
)

// StudyEntry is one line of the study log.
type StudyEntry struct {
	Key     string
	Kind    StudyKind
	Minutes int
	At      time.Time
}

// Adjustment changes how a step is taken.
type Adjustment struct {
	Key             string
	Mode            Mode
	Minutes         int
	Reason          string
	EvidenceSkillID int
}

// Diff summarises the change between two paths.
type Diff struct {
	Added, Removed, Moved []string
	Kept                  int
}

// ErrBadOrder is returned by Reorder when the order is not a permutation of the open steps.
var ErrBadOrder = errors.New("path: order must list every open step exactly once")

// GenericKey returns the key of the generated step that raises a skill to a level.
func GenericKey(skillID int, level profile.Level) string {
	return fmt.Sprintf("skill-%d-l%d", skillID, int(level))
}

// TopicSource supplies the curriculum topics of a skill in order.
// *catalog.Catalog implements it.
type TopicSource interface {
	Topics(skillID int) []catalog.Topic
}

// Build turns gaps into ordered steps. Each gap contributes the curriculum
// topics above its current level up to its target, plus one generic step for
// every level in between that no topic reaches. Steps are ordered topologically
// by prerequisite; among ready steps the earliest (gap, curriculum) position wins.
func Build(gaps []gap.Gap, src TopicSource) []Step {
	var cands []Step // already in (gap index, curriculum index) order
	for _, g := range gaps {
		start := len(cands)
		for _, t := range src.Topics(g.SkillID) {
			if g.Current < t.Level && t.Level <= g.Target {
				cands = append(cands, Step{
					Key: t.Key, SkillID: t.SkillID, Title: t.Title, Level: t.Level,
					BaseMinutes: t.Minutes, Minutes: t.Minutes, Mode: Full,
					Resource: t.Resource, Requires: slices.Clone(t.Requires),
					StackSpecific: t.StackSpecific, Status: Todo,
				})
			}
		}
		topicEnd := len(cands)
		// Levels no curriculum topic reaches get a generic step so the path
		// never ends below the requested level.
		covered := map[profile.Level]bool{}
		for _, c := range cands[start:] {
			covered[c.Level] = true
		}
		for l := g.Current + 1; l <= g.Target; l++ {
			if covered[l] {
				continue
			}
			// A generic step comes after every step of this gap below its level.
			var requires []string
			for _, c := range cands[start:] {
				if c.Level < l {
					requires = append(requires, c.Key)
				}
			}
			// ...and before every curriculum topic of this gap above its level.
			for i := start; i < topicEnd; i++ {
				if cands[i].Level > l {
					cands[i].Requires = append(cands[i].Requires, GenericKey(g.SkillID, l))
				}
			}
			cands = append(cands, Step{
				Key: GenericKey(g.SkillID, l), SkillID: g.SkillID,
				Title: fmt.Sprintf("%s: reach %s", g.Name, l), Level: l,
				BaseMinutes: genericMinutes, Minutes: genericMinutes, Mode: Full,
				Requires: requires, Status: Todo,
			})
		}
	}
	return topoSort(cands)
}

// topoSort is Kahn's algorithm; prerequisites outside cands are ignored and
// the ready step with the smallest input position is taken first.
func topoSort(cands []Step) []Step {
	idx := make(map[string]int, len(cands))
	for i, s := range cands {
		if _, dup := idx[s.Key]; !dup {
			idx[s.Key] = i
		}
	}
	waiting := make([]int, len(cands))
	dependents := make([][]int, len(cands))
	for i, s := range cands {
		for _, r := range s.Requires {
			if j, ok := idx[r]; ok && j != i {
				waiting[i]++
				dependents[j] = append(dependents[j], i)
			}
		}
	}
	out := make([]Step, 0, len(cands))
	emitted := make([]bool, len(cands))
	for len(out) < len(cands) {
		next := -1
		for i := range cands {
			if !emitted[i] && waiting[i] == 0 {
				next = i
				break
			}
		}
		if next < 0 { // cycle; the catalog rejects these, but never loop forever
			for i := range cands {
				if !emitted[i] {
					next = i
					break
				}
			}
		}
		emitted[next] = true
		out = append(out, cands[next])
		for _, d := range dependents[next] {
			waiting[d]--
		}
	}
	return out
}
