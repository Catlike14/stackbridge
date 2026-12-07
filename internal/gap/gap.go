// Package gap computes the skills a profile is missing for a goal.
package gap

import (
	"cmp"
	"slices"

	"github.com/Catlike14/stackbridge/internal/catalog"
	"github.com/Catlike14/stackbridge/internal/profile"
	"github.com/Catlike14/stackbridge/internal/skillgraph"
)

// Source says where a gap's requirement came from.
type Source string

// Gap sources.
const (
	FromGoal Source = "goal"
	FromUser Source = "user"
)

// Gap is a skill the profile must raise from Current to Target.
type Gap struct {
	SkillID int
	Name    string
	Current profile.Level
	Target  profile.Level
	Source  Source
}

// Overrides lets the user adjust the goal's requirements.
type Overrides struct {
	Add    []catalog.Requirement
	Remove []int
}

// Analyze returns the gaps between a profile and the requirements, after
// applying the overrides. Unknown skills are dropped. Gaps are ordered by
// graph depth (parents first), then by first appearance (reqs, then Add).
func Analyze(p profile.Profile, reqs []catalog.Requirement, ov Overrides, g *skillgraph.Graph) []Gap {
	removed := make(map[int]bool, len(ov.Remove))
	for _, id := range ov.Remove {
		removed[id] = true
	}

	var merged []Gap
	index := map[int]int{} // skill id -> position in merged
	add := func(r catalog.Requirement, src Source) {
		if removed[r.SkillID] {
			return
		}
		if i, ok := index[r.SkillID]; ok {
			merged[i].Target = max(merged[i].Target, r.Level)
			return
		}
		s, ok := g.Skill(r.SkillID)
		if !ok {
			return
		}
		index[r.SkillID] = len(merged)
		merged = append(merged, Gap{
			SkillID: s.ID,
			Name:    s.Name,
			Current: p.LevelOf(s.ID),
			Target:  r.Level,
			Source:  src,
		})
	}
	for _, r := range reqs {
		add(r, FromGoal)
	}
	for _, r := range ov.Add {
		add(r, FromUser)
	}

	out := make([]Gap, 0, len(merged))
	for _, x := range merged {
		if x.Current < x.Target {
			out = append(out, x)
		}
	}
	slices.SortStableFunc(out, func(a, b Gap) int {
		return cmp.Compare(g.Depth(a.SkillID), g.Depth(b.SkillID))
	})
	return out
}
