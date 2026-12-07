// Package catalog holds the embedded goals, curriculum and transfer tables.
package catalog

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/Catlike14/stackbridge/internal/profile"
	"github.com/Catlike14/stackbridge/internal/skillgraph"
)

//go:embed data/*.json
var dataFS embed.FS

// Transfer modes.
const (
	ModeSkip    = "skip"
	ModeShorten = "shorten"
)

// Requirement is a skill level a goal needs.
type Requirement struct {
	SkillID int           `json:"skill_id"`
	Level   profile.Level `json:"level"`
}

// Goal is a predefined learning target.
type Goal struct {
	ID       string           `json:"id"`
	Title    string           `json:"title"`
	Kind     profile.GoalKind `json:"kind"`
	Keywords []string         `json:"keywords"`
	Requires []Requirement    `json:"requires"`
}

// Topic is one learnable unit of the curriculum.
type Topic struct {
	Key           string        `json:"key"`
	SkillID       int           `json:"skill_id"`
	Title         string        `json:"title"`
	Level         profile.Level `json:"level"`
	Minutes       int           `json:"minutes"`
	Requires      []string      `json:"requires"`
	StackSpecific bool          `json:"stack_specific"`
	Resource      string        `json:"resource"`
}

// Transfer says how knowing one skill lets a developer skip or shorten a topic.
// For ModeShorten, Minutes is the reduced duration; for ModeSkip it is 0.
type Transfer struct {
	FromSkillID int    `json:"from_skill_id"`
	TopicKey    string `json:"topic_key"`
	Mode        string `json:"mode"`
	Minutes     int    `json:"minutes"`
	Reason      string `json:"reason"`
}

// Catalog is the validated, immutable set of goals, topics and transfers.
type Catalog struct {
	goals      []Goal
	topics     []Topic
	transfers  []Transfer
	topicByKey map[string]Topic
}

var keyPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// Load reads the embedded data files and validates them against the graph.
func Load(g *skillgraph.Graph) (*Catalog, error) {
	open := func(name string) ([]byte, error) { return dataFS.ReadFile("data/" + name) }
	goals, err := open("goals.json")
	if err != nil {
		return nil, fmt.Errorf("reading goals: %w", err)
	}
	topics, err := open("curriculum.json")
	if err != nil {
		return nil, fmt.Errorf("reading curriculum: %w", err)
	}
	transfers, err := open("transfers.json")
	if err != nil {
		return nil, fmt.Errorf("reading transfers: %w", err)
	}
	return parse(bytes.NewReader(goals), bytes.NewReader(topics), bytes.NewReader(transfers), g)
}

func decode(r io.Reader, what string, v any) error {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("parsing %s: %w", what, err)
	}
	return nil
}

func parse(goals, topics, transfers io.Reader, g *skillgraph.Graph) (*Catalog, error) {
	c := &Catalog{}
	if err := decode(goals, "goals", &c.goals); err != nil {
		return nil, err
	}
	if err := decode(topics, "curriculum", &c.topics); err != nil {
		return nil, err
	}
	if err := decode(transfers, "transfers", &c.transfers); err != nil {
		return nil, err
	}
	if err := c.validate(g); err != nil {
		return nil, err
	}
	return c, nil
}

// validate checks every reference and invariant of the catalog data.
func (c *Catalog) validate(g *skillgraph.Graph) error {
	skillExists := func(id int) bool { _, ok := g.Skill(id); return ok }

	goalIDs := map[string]bool{}
	for _, goal := range c.goals {
		if goal.ID == "" || goalIDs[goal.ID] {
			return fmt.Errorf("catalog: empty or duplicate goal id %q", goal.ID)
		}
		goalIDs[goal.ID] = true
		for _, r := range goal.Requires {
			if !skillExists(r.SkillID) {
				return fmt.Errorf("catalog: goal %s: unknown skill %d", goal.ID, r.SkillID)
			}
			if !r.Level.Valid() {
				return fmt.Errorf("catalog: goal %s: invalid level %d", goal.ID, int(r.Level))
			}
		}
	}

	byKey := make(map[string]Topic, len(c.topics))
	for _, t := range c.topics {
		if !keyPattern.MatchString(t.Key) {
			return fmt.Errorf("catalog: topic key %q is not kebab-case", t.Key)
		}
		if _, dup := byKey[t.Key]; dup {
			return fmt.Errorf("catalog: duplicate topic key %q", t.Key)
		}
		if !skillExists(t.SkillID) {
			return fmt.Errorf("catalog: topic %s: unknown skill %d", t.Key, t.SkillID)
		}
		if !t.Level.Valid() {
			return fmt.Errorf("catalog: topic %s: invalid level %d", t.Key, int(t.Level))
		}
		if t.Minutes < 5 || t.Minutes > 240 {
			return fmt.Errorf("catalog: topic %s: minutes %d out of range 5..240", t.Key, t.Minutes)
		}
		byKey[t.Key] = t
	}
	for _, t := range c.topics {
		for _, r := range t.Requires {
			if _, ok := byKey[r]; !ok {
				return fmt.Errorf("catalog: topic %s requires unknown topic %q", t.Key, r)
			}
		}
	}
	if err := checkCycles(c.topics); err != nil {
		return err
	}

	type pair struct {
		from int
		key  string
	}
	seen := map[pair]bool{}
	for _, tr := range c.transfers {
		if !skillExists(tr.FromSkillID) {
			return fmt.Errorf("catalog: transfer from unknown skill %d", tr.FromSkillID)
		}
		t, ok := byKey[tr.TopicKey]
		if !ok {
			return fmt.Errorf("catalog: transfer to unknown topic %q", tr.TopicKey)
		}
		p := pair{tr.FromSkillID, tr.TopicKey}
		if seen[p] {
			return fmt.Errorf("catalog: duplicate transfer from skill %d to topic %q", tr.FromSkillID, tr.TopicKey)
		}
		seen[p] = true
		switch tr.Mode {
		case ModeSkip:
			if t.StackSpecific {
				return fmt.Errorf("catalog: transfer cannot skip stack-specific topic %q", t.Key)
			}
			if tr.Minutes != 0 {
				return fmt.Errorf("catalog: skip transfer to %q must have 0 minutes", t.Key)
			}
		case ModeShorten:
			if tr.Minutes < 5 || tr.Minutes >= t.Minutes {
				return fmt.Errorf("catalog: shorten transfer to %q: minutes %d must be 5..%d", t.Key, tr.Minutes, t.Minutes-1)
			}
		default:
			return fmt.Errorf("catalog: transfer to %q has unknown mode %q", tr.TopicKey, tr.Mode)
		}
	}

	c.topicByKey = byKey
	return nil
}

// checkCycles reports a prerequisite cycle among topics, if any.
func checkCycles(topics []Topic) error {
	reqs := make(map[string][]string, len(topics))
	for _, t := range topics {
		reqs[t.Key] = t.Requires
	}
	const (
		visiting = 1
		done     = 2
	)
	state := map[string]int{}
	var visit func(key string) error
	visit = func(key string) error {
		switch state[key] {
		case visiting:
			return fmt.Errorf("catalog: prerequisite cycle through topic %q", key)
		case done:
			return nil
		}
		state[key] = visiting
		for _, r := range reqs[key] {
			if err := visit(r); err != nil {
				return err
			}
		}
		state[key] = done
		return nil
	}
	for _, t := range topics {
		if err := visit(t.Key); err != nil {
			return err
		}
	}
	return nil
}

// Goals returns all goals in file order.
func (c *Catalog) Goals() []Goal {
	out := make([]Goal, len(c.goals))
	for i, g := range c.goals {
		out[i] = cloneGoal(g)
	}
	return out
}

func cloneGoal(g Goal) Goal {
	g.Keywords = slices.Clone(g.Keywords)
	g.Requires = slices.Clone(g.Requires)
	return g
}

func cloneTopic(t Topic) Topic {
	t.Requires = slices.Clone(t.Requires)
	return t
}

// Goal returns the goal with the given id.
func (c *Catalog) Goal(id string) (Goal, bool) {
	for _, g := range c.goals {
		if g.ID == id {
			return cloneGoal(g), true
		}
	}
	return Goal{}, false
}

func words(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		out[w] = true
	}
	return out
}

// Match returns the goal whose keywords overlap most with the words of text.
// Ties go to the goal listed first. A zero score returns false.
func (c *Catalog) Match(text string) (Goal, bool) {
	ws := words(text)
	best, bestScore := Goal{}, 0
	for _, g := range c.goals {
		score := 0
		for _, k := range g.Keywords {
			if ws[strings.ToLower(k)] {
				score++
			}
		}
		if score > bestScore {
			best, bestScore = cloneGoal(g), score
		}
	}
	return best, bestScore > 0
}

// Topics returns the topics of a skill in curriculum order.
func (c *Catalog) Topics(skillID int) []Topic {
	var out []Topic
	for _, t := range c.topics {
		if t.SkillID == skillID {
			out = append(out, cloneTopic(t))
		}
	}
	return out
}

// Topic returns the topic with the given key.
func (c *Catalog) Topic(key string) (Topic, bool) {
	t, ok := c.topicByKey[key]
	return cloneTopic(t), ok
}

// Transfers returns the transfers that apply to a developer who knows fromSkillID.
func (c *Catalog) Transfers(fromSkillID int) []Transfer {
	var out []Transfer
	for _, tr := range c.transfers {
		if tr.FromSkillID == fromSkillID {
			out = append(out, tr)
		}
	}
	return out
}
