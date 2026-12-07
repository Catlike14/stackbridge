package advisor

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Catlike14/stackbridge/internal/agent"
	"github.com/Catlike14/stackbridge/internal/path"
)

func TestCoachAI(t *testing.T) {
	f := &fakeCompleter{out: `{"exercise":"Write a small Go CLI that reads a file and counts words, then add a test.","read":["https://go.dev/tour"],"done_when":"The CLI passes go test."}`}
	a, _ := newAdvisor(t, f)
	res := a.Coach(context.Background(), phpProfile(), step("a", 30, false))
	if !res.AI || res.Value.DoneWhen == "" || len(res.Value.Read) != 1 {
		t.Fatalf("result = %+v", res)
	}
	if strings.Contains(f.request().Prompt, "Secret Person") || f.request().Feature != "coach" {
		t.Errorf("request = %+v", f.request())
	}
}

func TestCoachRejects(t *testing.T) {
	for name, out := range map[string]string{
		"short exercise":  `{"exercise":"do it","read":["x"],"done_when":"d"}`,
		"no read":         `{"exercise":"Write a small Go CLI that reads a file and counts words.","read":[],"done_when":"d"}`,
		"too many read":   `{"exercise":"Write a small Go CLI that reads a file and counts words.","read":["a","b","c","d"],"done_when":"d"}`,
		"long read item":  `{"exercise":"Write a small Go CLI that reads a file and counts words.","read":["` + strings.Repeat("x", 201) + `"],"done_when":"d"}`,
		"blank read item": `{"exercise":"Write a small Go CLI that reads a file and counts words.","read":["  "],"done_when":"d"}`,
		"no done":         `{"exercise":"Write a small Go CLI that reads a file and counts words.","read":["a"],"done_when":""}`,
	} {
		t.Run(name, func(t *testing.T) {
			a, _ := newAdvisor(t, &fakeCompleter{out: out})
			s := step("a", 30, false)
			s.Resource = "https://example.org/r"
			res := a.Coach(context.Background(), phpProfile(), s)
			if res.AI {
				t.Fatal("accepted")
			}
			if !strings.HasPrefix(res.Value.Exercise, "Spend 30 minutes on Title a:") || len(res.Value.Read) != 1 || res.Value.DoneWhen == "" {
				t.Errorf("fallback = %+v", res.Value)
			}
		})
	}
}

func TestNilChainFallsBack(t *testing.T) {
	a, rec := newAdvisor(t, nil)
	res := a.Coach(context.Background(), phpProfile(), path.Step{Title: "T"})
	if res.AI || res.Fallback != "No AI provider installed" {
		t.Fatalf("result = %+v", res)
	}
	runs := rec.fallbacks()
	if len(runs) != 1 || runs[0].Provider != "rules" || runs[0].Feature != "coach" || runs[0].Detail == "" || runs[0].ErrorClass == "" {
		t.Errorf("runs = %+v", runs)
	}
}

func TestFallbackReasons(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"timeout":     {agent.ErrTimeout, "AI timed out"},
		"unavailable": {agent.ErrUnavailable, "AI unavailable"},
		"other":       {errors.New("boom"), "AI unavailable"},
		"credentials": {fmt.Errorf("x: %w: %w: %w", agent.ErrCredentials, agent.ErrUnavailable, agent.ErrPermanent), "AI provider rejected the credentials — check Settings"},
	} {
		t.Run(name, func(t *testing.T) {
			a, _ := newAdvisor(t, &fakeCompleter{err: c.err})
			if res := a.Coach(context.Background(), phpProfile(), path.Step{Title: "T"}); res.Fallback != c.want {
				t.Errorf("fallback = %q, want %q", res.Fallback, c.want)
			}
		})
	}
}

func TestRuleCoachMinutes(t *testing.T) {
	tests := []struct {
		name   string
		step   path.Step
		budget int
		want   string
	}{
		{"step minutes", path.Step{Title: "T", Minutes: 35, BaseMinutes: 45}, 60, "Spend 35 minutes"},
		{"capped by budget", path.Step{Title: "T", Minutes: 45}, 30, "Spend 30 minutes"},
		{"base minutes when skipped", path.Step{Title: "T", BaseMinutes: 40}, 60, "Spend 40 minutes"},
		{"default", path.Step{Title: "T"}, 0, "Spend 20 minutes"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ruleCoach(tc.step, tc.budget).Exercise; !strings.HasPrefix(got, tc.want) {
				t.Errorf("exercise = %q, want prefix %q", got, tc.want)
			}
		})
	}
}
