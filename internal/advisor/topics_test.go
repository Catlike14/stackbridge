package advisor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Catlike14/stackbridge/internal/profile"
	"github.com/Catlike14/stackbridge/internal/skillgraph"
)

const skRedis = 19

func topicsJSON(items ...string) string {
	return `{"topics":[` + strings.Join(items, ",") + `]}`
}

func topicItem(title string, level, minutes int, resource string, requires ...int) string {
	r, _ := json.Marshal(requires)
	if requires == nil {
		r = []byte("[]")
	}
	t, _ := json.Marshal(title)
	return fmt.Sprintf(`{"title":%s,"level":%d,"minutes":%d,"resource":%q,"requires":%s}`, t, level, minutes, resource, r)
}

func TestGenerateTopicsValidation(t *testing.T) {
	good := []string{
		topicItem("Redis data types", 1, 30, "https://redis.io/docs/data-types/"),
		topicItem("Caching patterns", 2, 45, "", 0),
		topicItem("Persistence and replication", 3, 60, "https://redis.io/docs/management/", 0, 1),
	}
	nine := make([]string, 9)
	for i := range nine {
		nine[i] = topicItem(fmt.Sprintf("Redis topic %d", i), 1+i/4, 20, "")
	}
	tests := []struct {
		name  string
		out   string
		from  profile.Level
		ok    bool
		count int
	}{
		{"valid", topicsJSON(good...), 0, true, 3},
		{"valid empty resource", topicsJSON(topicItem("Redis basics", 1, 10, ""), topicItem("Redis more", 1, 90, "")), 0, true, 2},
		{"one topic", topicsJSON(good[0]), 0, false, 0},
		{"nine topics", topicsJSON(nine...), 0, false, 0},
		{"level not above from", topicsJSON(topicItem("Redis basics", 1, 30, ""), topicItem("Redis more", 2, 30, "")), 1, false, 0},
		{"level above to", topicsJSON(topicItem("Redis basics", 1, 30, ""), topicItem("Redis more", 4, 30, "")), 0, false, 0},
		{"levels decreasing", topicsJSON(topicItem("Redis more", 3, 30, ""), topicItem("Redis basics", 2, 30, "")), 0, false, 0},
		{"minutes too low", topicsJSON(topicItem("Redis basics", 1, 9, ""), topicItem("Redis more", 2, 30, "")), 0, false, 0},
		{"minutes too high", topicsJSON(topicItem("Redis basics", 1, 91, ""), topicItem("Redis more", 2, 30, "")), 0, false, 0},
		{"short title", topicsJSON(topicItem("ab", 1, 30, ""), topicItem("Redis more", 2, 30, "")), 0, false, 0},
		{"huge title", topicsJSON(topicItem(strings.Repeat("x", 10000), 1, 30, ""), topicItem("Redis more", 2, 30, "")), 0, false, 0},
		{"control char", topicsJSON(topicItem("Redis\x07basics", 1, 30, ""), topicItem("Redis more", 2, 30, "")), 0, false, 0},
		{"duplicate title", topicsJSON(topicItem("Redis basics", 1, 30, ""), topicItem("REDIS BASICS", 2, 30, "")), 0, false, 0},
		{"javascript url", topicsJSON(topicItem("Redis basics", 1, 30, "javascript:alert(1)"), topicItem("Redis more", 2, 30, "")), 0, false, 0},
		{"http url", topicsJSON(topicItem("Redis basics", 1, 30, "http://x"), topicItem("Redis more", 2, 30, "")), 0, false, 0},
		{"userinfo", topicsJSON(topicItem("Redis basics", 1, 30, "https://user:pw@redis.io/"), topicItem("Redis more", 2, 30, "")), 0, false, 0},
		{"whitespace", topicsJSON(topicItem("Redis basics", 1, 30, "https://redis.io/a b"), topicItem("Redis more", 2, 30, "")), 0, false, 0},
		{"no host", topicsJSON(topicItem("Redis basics", 1, 30, "https://"), topicItem("Redis more", 2, 30, "")), 0, false, 0},
		{"long url", topicsJSON(topicItem("Redis basics", 1, 30, "https://x.io/"+strings.Repeat("a", 200)), topicItem("Redis more", 2, 30, "")), 0, false, 0},
		{"self requires", topicsJSON(topicItem("Redis basics", 1, 30, "", 0), topicItem("Redis more", 2, 30, "")), 0, false, 0},
		{"forward requires", topicsJSON(topicItem("Redis basics", 1, 30, "", 1), topicItem("Redis more", 2, 30, "")), 0, false, 0},
		{"negative requires", topicsJSON(topicItem("Redis basics", 1, 30, ""), topicItem("Redis more", 2, 30, "", -1)), 0, false, 0},
		{"unknown field", `{"topics":[],"x":1}`, 0, false, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := newAdvisor(t, &fakeCompleter{out: tc.out})
			sk, _ := a.Graph.Skill(skRedis)
			res := a.GenerateTopics(context.Background(), sk, tc.from, 3)
			if res.AI != tc.ok {
				t.Fatalf("AI = %v (fallback %q), want %v", res.AI, res.Fallback, tc.ok)
			}
			if len(res.Value) != tc.count {
				t.Fatalf("got %d topics, want %d", len(res.Value), tc.count)
			}
		})
	}
}

func TestGenerateTopicsKeysAndFields(t *testing.T) {
	out := topicsJSON(
		topicItem("Redis data types", 1, 30, "https://redis.io/docs/"),
		topicItem("Caching patterns", 2, 45, "", 0),
	)
	f := &fakeCompleter{out: out}
	a, _ := newAdvisor(t, f)
	sk, _ := a.Graph.Skill(skRedis)
	res := a.GenerateTopics(context.Background(), sk, 0, 3)
	if !res.AI || len(res.Value) != 2 {
		t.Fatalf("res = %+v", res)
	}
	t0, t1 := res.Value[0], res.Value[1]
	if t0.Key != TopicKey(skRedis, "Redis data types") || t1.Key != TopicKey(skRedis, "Caching patterns") || t0.SkillID != skRedis || t0.StackSpecific {
		t.Errorf("topics = %+v", res.Value)
	}
	if len(t1.Requires) != 1 || t1.Requires[0] != t0.Key {
		t.Errorf("requires = %v", t1.Requires)
	}
	if f.request().Feature != "topics" || !strings.Contains(f.request().Prompt, "Redis") {
		t.Errorf("request = %+v", f.request())
	}
}

func TestGenerateTopicsFallback(t *testing.T) {
	a, _ := newAdvisor(t, nil)
	sk := skillgraph.Skill{ID: skRedis, Name: "Redis"}
	res := a.GenerateTopics(context.Background(), sk, 0, 3)
	if res.AI || res.Value != nil || res.Fallback == "" {
		t.Fatalf("res = %+v", res)
	}
}

func TestTopicKey(t *testing.T) {
	sum := sha256.Sum256([]byte("redis data types"))
	if got, want := TopicKey(19, "Redis data types"), "gen-19-"+hex.EncodeToString(sum[:])[:8]; got != want {
		t.Errorf("TopicKey = %q, want %q", got, want)
	}
	if TopicKey(19, "  Redis   DATA types ") != TopicKey(19, "redis data types") {
		t.Error("same normalized title must give the same key")
	}
	if TopicKey(19, "Redis data types") == TopicKey(19, "Redis caching") {
		t.Error("different titles must give different keys")
	}
}

func TestGenerateTopicsKeysFollowTitles(t *testing.T) {
	gen := func(titles ...string) []string {
		items := []string{topicItem(titles[0], 1, 30, ""), topicItem(titles[1], 2, 30, "", 0)}
		a, _ := newAdvisor(t, &fakeCompleter{out: topicsJSON(items...)})
		sk, _ := a.Graph.Skill(skRedis)
		res := a.GenerateTopics(context.Background(), sk, 0, 3)
		if !res.AI {
			t.Fatalf("fallback %q", res.Fallback)
		}
		return []string{res.Value[0].Key, res.Value[1].Key, res.Value[1].Requires[0]}
	}
	a := gen("Redis data types", "Caching patterns")
	b := gen("Redis data types", "Caching patterns")
	c := gen("Streams and pub/sub", "Redis data types")
	if a[0] != b[0] || a[1] != b[1] {
		t.Errorf("same titles, different keys: %v %v", a, b)
	}
	if c[0] == a[0] || c[1] != a[0] || c[2] != c[0] {
		t.Errorf("keys must follow titles, not positions: %v vs %v", c, a)
	}
}

func TestParseTopicsRejectsKeyCollision(t *testing.T) {
	// Titles that normalize equal collide on the hash.
	out := topicsJSON(topicItem("Redis basics", 1, 30, ""), topicItem("redis   BASICS", 2, 30, ""))
	if _, err := parseTopics(skRedis, 0, 3, json.RawMessage(out)); err == nil {
		t.Error("want error for colliding titles")
	}
}
