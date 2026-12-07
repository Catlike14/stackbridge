package advisor

import (
	"context"
	"strings"
	"testing"

	"github.com/Catlike14/stackbridge/internal/path"
	"github.com/Catlike14/stackbridge/internal/profile"
)

func debateSteps() []path.Step {
	a, b, c := step("a", 30, false), step("b", 30, false), step("c", 30, false)
	b.Requires = []string{"a"}
	return []path.Step{a, b, c}
}

func TestDebateDefend(t *testing.T) {
	f := &fakeCompleter{out: `{"verdict":"defend","message":"b builds on a.","order":[]}`}
	a, _ := newAdvisor(t, f)
	res := a.Debate(context.Background(), phpProfile(), debateSteps(), "Why not start with c?")
	if !res.AI || res.Value.Verdict != "defend" || len(res.Value.Order) != 0 {
		t.Fatalf("result = %+v", res)
	}
	if !strings.Contains(f.request().Prompt, "Why not start with c?") || strings.Contains(f.request().Prompt, "Secret Person") {
		t.Errorf("prompt = %s", f.request().Prompt)
	}
}

func TestDebateReorder(t *testing.T) {
	a, _ := newAdvisor(t, &fakeCompleter{out: `{"verdict":"reorder","message":"c first.","order":["c","a","b"]}`})
	res := a.Debate(context.Background(), phpProfile(), debateSteps(), "c first")
	if !res.AI || len(res.Value.Order) != 3 || res.Value.Order[0] != "c" {
		t.Fatalf("result = %+v", res)
	}
}

func TestDebateReorderMustBePermutation(t *testing.T) {
	for name, out := range map[string]string{
		"missing":             `{"verdict":"reorder","message":"m","order":["c","a"]}`,
		"unknown":             `{"verdict":"reorder","message":"m","order":["c","a","zzz"]}`,
		"duplicate":           `{"verdict":"reorder","message":"m","order":["c","a","a"]}`,
		"breaks prerequisite": `{"verdict":"reorder","message":"m","order":["b","a","c"]}`,
		"defend with order":   `{"verdict":"defend","message":"m","order":["a","b","c"]}`,
		"bad verdict":         `{"verdict":"maybe","message":"m","order":[]}`,
		"empty message":       `{"verdict":"defend","message":"","order":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			a, _ := newAdvisor(t, &fakeCompleter{out: out})
			res := a.Debate(context.Background(), phpProfile(), debateSteps(), "x")
			if res.AI {
				t.Error("accepted")
			}
			if res.Value.Verdict != "defend" || res.Value.Message == "" {
				t.Errorf("fallback = %+v", res.Value)
			}
		})
	}
}

func TestDebateFallbackUnrelatedSteps(t *testing.T) {
	a, _ := newAdvisor(t, nil)
	steps := []path.Step{step("x", 30, false), step("y", 30, false)}
	res := a.Debate(context.Background(), phpProfile(), steps, "why?")
	if res.AI || res.Value.Verdict != "defend" || strings.Contains(res.Value.Message, "builds on it") ||
		!strings.Contains(res.Value.Message, "gap priority") {
		t.Fatalf("result = %+v", res)
	}
}

func TestDebateSameOrderBecomesDefend(t *testing.T) {
	a, _ := newAdvisor(t, &fakeCompleter{out: `{"verdict":"reorder","message":"ok","order":["a","b","c"]}`})
	res := a.Debate(context.Background(), phpProfile(), debateSteps(), "x")
	if !res.AI || res.Value.Verdict != "defend" || len(res.Value.Order) != 0 {
		t.Fatalf("result = %+v", res)
	}
}

func TestDebateSkipsLLMWhenNothingToDebate(t *testing.T) {
	f := &fakeCompleter{out: `{}`}
	a, rec := newAdvisor(t, f)
	if res := a.Debate(context.Background(), phpProfile(), debateSteps(), "  "); res.AI || res.Value.Verdict != "defend" {
		t.Fatalf("result = %+v", res)
	}
	if res := a.Debate(context.Background(), phpProfile(), debateSteps()[:1], "hi"); res.AI {
		t.Fatalf("result = %+v", res)
	}
	if f.request().Feature != "" || len(rec.runs) != 0 {
		t.Error("LLM called or run recorded")
	}
}

func TestDebateFallbackDefends(t *testing.T) {
	a, rec := newAdvisor(t, nil)
	res := a.Debate(context.Background(), phpProfile(), debateSteps(), "x")
	if res.AI || res.Value.Verdict != "defend" || len(res.Value.Order) != 0 {
		t.Fatalf("result = %+v", res)
	}
	if !strings.Contains(res.Value.Message, "Title a comes before Title b because Title b builds on it") {
		t.Errorf("message = %q", res.Value.Message)
	}
	if len(rec.fallbacks()) != 1 {
		t.Error("no fallback run")
	}
}

func TestNonFailuresAreNotFallbacks(t *testing.T) {
	a, rec := newAdvisor(t, &fakeCompleter{out: `{}`})
	d := a.Debate(context.Background(), phpProfile(), debateSteps()[:1], "why?")
	if d.AI || d.Fallback != "" || d.Value.Message == "" {
		t.Errorf("debate with one step = %+v", d)
	}
	done := step("a", 30, false)
	done.Status = path.Done
	tr := a.Transfer(context.Background(), phpProfile(), []path.Step{done})
	if tr.AI || tr.Fallback != "" || len(tr.Value) != 0 {
		t.Errorf("transfer without open steps = %+v", tr)
	}
	if n := len(rec.fallbacks()); n != 0 {
		t.Errorf("%d fallback runs recorded, want 0", n)
	}
}

func TestCanceledCallRecordsNoFallback(t *testing.T) {
	a, rec := newAdvisor(t, &fakeCompleter{out: `{}`})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res := a.Debate(ctx, phpProfile(), debateSteps(), "x")
	if res.AI || res.Fallback == "" {
		t.Fatalf("result = %+v", res)
	}
	if n := len(rec.fallbacks()); n != 0 {
		t.Errorf("%d fallback runs recorded for a cancelled call", n)
	}
}

func TestDebateAndGoalRejectMissingFields(t *testing.T) {
	steps := []path.Step{step("a", 30, false), step("b", 30, false)}
	for name, out := range map[string]string{
		"empty object":    `{}`,
		"no verdict":      `{"message":"fine","order":[]}`,
		"no message":      `{"verdict":"defend","order":[]}`,
		"null verdict":    `{"verdict":null,"message":"x"}`,
		"reorder no list": `{"verdict":"reorder","message":"x"}`,
	} {
		t.Run("debate "+name, func(t *testing.T) {
			a, _ := newAdvisor(t, &fakeCompleter{out: out})
			if res := a.Debate(context.Background(), phpProfile(), steps, "why"); res.AI {
				t.Errorf("accepted %s", out)
			}
		})
	}
	for name, out := range map[string]string{"empty object": `{}`, "null": `{"requirements":null}`, "empty": `{"requirements":[]}`} {
		t.Run("goal "+name, func(t *testing.T) {
			a, _ := newAdvisor(t, &fakeCompleter{out: out})
			if res := a.InterpretGoal(context.Background(), profile.GoalRole, "zzz unknown"); res.AI {
				t.Errorf("accepted %s", out)
			}
		})
	}
}
