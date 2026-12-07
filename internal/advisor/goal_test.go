package advisor

import (
	"context"
	"strings"
	"testing"

	"github.com/Catlike14/stackbridge/internal/agent"
	"github.com/Catlike14/stackbridge/internal/profile"
)

func TestInterpretGoalAI(t *testing.T) {
	f := &fakeCompleter{out: `{"requirements":[{"skill_id":52,"level":4},{"skill_id":377,"level":3}]}`}
	a, _ := newAdvisor(t, f)
	res := a.InterpretGoal(context.Background(), profile.GoalRole, "Go backend dev")
	if !res.AI || res.Provider != "fake" || res.Fallback != "" {
		t.Fatalf("result = %+v", res)
	}
	if len(res.Value) != 2 || res.Value[0].SkillID != 52 || res.Value[0].Level != 4 {
		t.Fatalf("value = %+v", res.Value)
	}
	if f.request().Feature != "goal" || !strings.Contains(f.request().Prompt, "Golang") {
		t.Errorf("request = %+v", f.request())
	}
}

func TestInterpretGoalUnknownSkillFallsBack(t *testing.T) {
	f := &fakeCompleter{out: `{"requirements":[{"skill_id":99999,"level":3}]}`}
	a, rec := newAdvisor(t, f)
	res := a.InterpretGoal(context.Background(), profile.GoalRole, "golang backend server")
	if res.AI {
		t.Fatal("AI should be false")
	}
	if res.Fallback != "AI returned invalid output" {
		t.Errorf("fallback = %q", res.Fallback)
	}
	if len(res.Value) == 0 {
		t.Error("expected catalog Match requirements")
	}
	if len(rec.fallbacks()) != 1 {
		t.Errorf("fallback runs = %d", len(rec.fallbacks()))
	}
}

func TestInterpretGoalNoMatch(t *testing.T) {
	a, _ := newAdvisor(t, nil)
	res := a.InterpretGoal(context.Background(), profile.GoalRole, "zzz qqq")
	if res.AI || len(res.Value) != 0 || res.Fallback != "Couldn't map the goal; pick a template" {
		t.Fatalf("result = %+v", res)
	}
}

func TestInterpretGoalRejects(t *testing.T) {
	for name, out := range map[string]string{
		"empty":     `{"requirements":[]}`,
		"duplicate": `{"requirements":[{"skill_id":52,"level":3},{"skill_id":52,"level":4}]}`,
		"bad level": `{"requirements":[{"skill_id":52,"level":7}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			a, _ := newAdvisor(t, &fakeCompleter{out: out})
			if res := a.InterpretGoal(context.Background(), profile.GoalRole, "golang"); res.AI {
				t.Error("accepted invalid output")
			}
		})
	}
	_ = agent.Fallback
}
