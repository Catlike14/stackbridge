// Package skillgraph loads and queries the embedded skill taxonomy: a forest of
// skills where each skill has at most one parent.
package skillgraph

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
)

//go:embed skills.json
var defaultData []byte

// ErrUnknownParent reports a skill whose parent_id matches no skill.
var ErrUnknownParent = errors.New("skillgraph: unknown parent")

// Skill is a node of the skill graph.
type Skill struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	ParentID int    `json:"-"` // 0 means the skill is a root
}

// Graph is an immutable, validated skill forest.
type Graph struct {
	byID     map[int]Skill
	byName   map[string]Skill
	children map[int][]Skill
	all      []Skill
}

type rawSkill struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	ParentID *int   `json:"parent_id"`
}

// Parse reads a JSON array of skills and validates parents, IDs and cycles.
func Parse(r io.Reader) (*Graph, error) {
	var raw []rawSkill
	if err := json.NewDecoder(r).Decode(&raw); err != nil {
		return nil, fmt.Errorf("decoding skills: %w", err)
	}
	g := &Graph{
		byID:     make(map[int]Skill, len(raw)),
		byName:   make(map[string]Skill, len(raw)),
		children: make(map[int][]Skill),
	}
	for _, rs := range raw {
		if rs.ID <= 0 {
			return nil, fmt.Errorf("skillgraph: invalid id %d", rs.ID)
		}
		if _, dup := g.byID[rs.ID]; dup {
			return nil, fmt.Errorf("skillgraph: duplicate id %d", rs.ID)
		}
		s := Skill{ID: rs.ID, Name: rs.Name}
		if rs.ParentID != nil {
			s.ParentID = *rs.ParentID
		}
		g.byID[s.ID] = s
		g.byName[normalize(s.Name)] = s
		g.all = append(g.all, s)
	}
	for _, s := range g.all {
		if s.ParentID == 0 {
			continue
		}
		if _, ok := g.byID[s.ParentID]; !ok {
			return nil, fmt.Errorf("skill %d (%s) has parent %d: %w", s.ID, s.Name, s.ParentID, ErrUnknownParent)
		}
		g.children[s.ParentID] = append(g.children[s.ParentID], s)
	}
	for _, s := range g.all {
		seen := map[int]bool{s.ID: true}
		for p := s.ParentID; p != 0; p = g.byID[p].ParentID {
			if seen[p] {
				return nil, fmt.Errorf("skillgraph: cycle through skill %d", s.ID)
			}
			seen[p] = true
		}
	}
	sortByName(g.all)
	for _, cs := range g.children {
		sortByName(cs)
	}
	return g, nil
}

// Default parses the embedded skills.json.
func Default() (*Graph, error) {
	return Parse(strings.NewReader(string(defaultData)))
}

// Skill returns the skill with the given ID.
func (g *Graph) Skill(id int) (Skill, bool) {
	s, ok := g.byID[id]
	return s, ok
}

// ByName finds a skill by name, ignoring case and surrounding spaces.
func (g *Graph) ByName(name string) (Skill, bool) {
	s, ok := g.byName[normalize(name)]
	return s, ok
}

// Children returns the direct children of a skill, sorted by name.
func (g *Graph) Children(id int) []Skill {
	return append([]Skill(nil), g.children[id]...)
}

// Ancestors returns the parents of a skill, nearest parent first.
func (g *Graph) Ancestors(id int) []Skill {
	var out []Skill
	for p := g.byID[id].ParentID; p != 0; p = g.byID[p].ParentID {
		out = append(out, g.byID[p])
	}
	return out
}

// Depth returns the number of ancestors of a skill; roots have depth 0.
func (g *Graph) Depth(id int) int {
	return len(g.Ancestors(id))
}

// All returns every skill sorted by name.
func (g *Graph) All() []Skill {
	return append([]Skill(nil), g.all...)
}

// Search returns up to limit skills whose name contains q, ignoring case.
// Names starting with q come first; each group is sorted by name.
func (g *Graph) Search(q string, limit int) []Skill {
	q = normalize(q)
	if q == "" || limit <= 0 {
		return nil
	}
	var prefix, rest []Skill
	for _, s := range g.all {
		n := normalize(s.Name)
		switch {
		case strings.HasPrefix(n, q):
			prefix = append(prefix, s)
		case strings.Contains(n, q):
			rest = append(rest, s)
		}
	}
	out := append(prefix, rest...)
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func normalize(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

func sortByName(ss []Skill) {
	sort.Slice(ss, func(i, j int) bool { return ss[i].Name < ss[j].Name })
}
