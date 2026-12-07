package catalog

import (
	"slices"
	"strings"
	"testing"

	"github.com/Catlike14/stackbridge/internal/skillgraph"
)

func graph(t *testing.T) *skillgraph.Graph {
	t.Helper()
	g, err := skillgraph.Default()
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestLoadCatalog(t *testing.T) {
	g := graph(t)
	c, err := Load(g)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := len(c.Goals()); got != 6 {
		t.Errorf("goals = %d, want 6", got)
	}
	for _, goal := range c.Goals() {
		for _, r := range goal.Requires {
			if _, ok := g.Skill(r.SkillID); !ok {
				t.Errorf("goal %s requires unknown skill %d", goal.ID, r.SkillID)
			}
		}
	}
	topics := c.Topics(52)
	if len(topics) < 12 {
		t.Fatalf("Topics(52) = %d, want >= 12", len(topics))
	}
	if !slices.IsSortedFunc(topics, func(a, b Topic) int { return int(a.Level) - int(b.Level) }) {
		t.Error("Topics(52) not sorted by level")
	}
	first := topics[0]
	if first.Level != 1 || len(first.Requires) != 0 {
		t.Errorf("first Go topic = %+v, want level 1 without prerequisites", first)
	}
	if len(c.Transfers(1)) == 0 {
		t.Error("no transfers from PHP")
	}
	if _, ok := c.Topic("go-packages"); !ok {
		t.Error("Topic(go-packages) not found")
	}
	if g, ok := c.Goal("go-backend"); !ok || g.Kind != "stack" {
		t.Errorf("Goal(go-backend) = %+v, %v", g, ok)
	}
}

func TestMatch(t *testing.T) {
	c, err := Load(graph(t))
	if err != nil {
		t.Fatal(err)
	}
	g, ok := c.Match("I want to become a backend Go developer")
	if !ok || g.ID != "go-backend" {
		t.Errorf("Match = %q, %v; want go-backend", g.ID, ok)
	}
	if g, ok := c.Match("pottery"); ok {
		t.Errorf("Match(pottery) = %q, want no match", g.ID)
	}
}

const goalsJSON = `[{"id":"g","title":"G","kind":"stack","keywords":["go"],"requires":[{"skill_id":52,"level":3}]}]`

func topicsJSON(extra string) string {
	return `[
{"key":"a","skill_id":52,"title":"A","level":1,"minutes":30,"requires":[],"stack_specific":false,"resource":"https://go.dev/"},
{"key":"b","skill_id":52,"title":"B","level":2,"minutes":30,"requires":["a"],"stack_specific":true,"resource":"https://go.dev/"}` + extra + `]`
}

func TestParseValidation(t *testing.T) {
	tests := []struct {
		name      string
		topics    string
		transfers string
		wantErr   string
	}{
		{"valid", topicsJSON(""), `[{"from_skill_id":1,"topic_key":"a","mode":"skip","minutes":0,"reason":"r"}]`, ""},
		{"skip stack specific", topicsJSON(""), `[{"from_skill_id":1,"topic_key":"b","mode":"skip","minutes":0,"reason":"r"}]`, "stack-specific"},
		{"shorten stack specific ok", topicsJSON(""), `[{"from_skill_id":1,"topic_key":"b","mode":"shorten","minutes":15,"reason":"r"}]`, ""},
		{"shorten not shorter", topicsJSON(""), `[{"from_skill_id":1,"topic_key":"a","mode":"shorten","minutes":30,"reason":"r"}]`, "shorten"},
		{"bad mode", topicsJSON(""), `[{"from_skill_id":1,"topic_key":"a","mode":"nope","minutes":0,"reason":"r"}]`, "mode"},
		{"unknown transfer topic", topicsJSON(""), `[{"from_skill_id":1,"topic_key":"zz","mode":"skip","minutes":0,"reason":"r"}]`, "unknown topic"},
		{"unknown transfer skill", topicsJSON(""), `[{"from_skill_id":9999,"topic_key":"a","mode":"skip","minutes":0,"reason":"r"}]`, "unknown skill"},
		{"duplicate key", topicsJSON(`,{"key":"a","skill_id":52,"title":"A2","level":1,"minutes":30,"requires":[],"resource":"https://go.dev/"}`), `[]`, "duplicate"},
		{"unknown requires", topicsJSON(`,{"key":"c","skill_id":52,"title":"C","level":1,"minutes":30,"requires":["zz"],"resource":"https://go.dev/"}`), `[]`, "unknown topic"},
		{"unknown skill", topicsJSON(`,{"key":"c","skill_id":9999,"title":"C","level":1,"minutes":30,"requires":[],"resource":"https://go.dev/"}`), `[]`, "unknown skill"},
		{"minutes too low", topicsJSON(`,{"key":"c","skill_id":52,"title":"C","level":1,"minutes":4,"requires":[],"resource":"https://go.dev/"}`), `[]`, "minutes"},
		{"bad level", topicsJSON(`,{"key":"c","skill_id":52,"title":"C","level":6,"minutes":30,"requires":[],"resource":"https://go.dev/"}`), `[]`, "level"},
		{"bad key", topicsJSON(`,{"key":"Bad Key","skill_id":52,"title":"C","level":1,"minutes":30,"requires":[],"resource":"https://go.dev/"}`), `[]`, "kebab"},
		{"cycle", `[
{"key":"a","skill_id":52,"title":"A","level":1,"minutes":30,"requires":["b"],"resource":"https://go.dev/"},
{"key":"b","skill_id":52,"title":"B","level":2,"minutes":30,"requires":["a"],"resource":"https://go.dev/"}]`, `[]`, "cycle"},
		{"malformed json", `[`, `[]`, "parsing"},
	}
	g := graph(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parse(strings.NewReader(goalsJSON), strings.NewReader(tt.topics), strings.NewReader(tt.transfers), g)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestCatalogRejectsSkipOfStackSpecific(t *testing.T) {
	c, err := Load(graph(t))
	if err != nil {
		t.Fatal(err)
	}
	c.transfers = append(c.transfers, Transfer{FromSkillID: 1, TopicKey: "go-errors", Mode: "skip", Reason: "x"})
	if err := c.validate(graph(t)); err == nil {
		t.Fatal("validate accepted skip of a stack-specific topic")
	}
}

func TestSetupTopicsAreStackSpecific(t *testing.T) {
	c, err := Load(graph(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"go-toolchain-modules", "pg-psql-setup"} {
		topic, ok := c.Topic(key)
		if !ok || !topic.StackSpecific {
			t.Errorf("%s: found=%v stack_specific=%v, want a stack-specific setup topic", key, ok, topic.StackSpecific)
		}
	}
}
