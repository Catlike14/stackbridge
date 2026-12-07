//go:build integration

package advisor

import (
	"context"
	"os/exec"
	"testing"
	"time"

	"github.com/Catlike14/stackbridge/internal/agent"
	"github.com/Catlike14/stackbridge/internal/gap"
	"github.com/Catlike14/stackbridge/internal/path"
	"github.com/Catlike14/stackbridge/internal/profile"
)

// TestAdvisorTransferLive asks the real claude CLI for transfer adjustments
// of a PHP developer heading for the go-backend goal.
func TestAdvisorTransferLive(t *testing.T) {
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skip("claude CLI not installed")
	}
	providers := []agent.Completer{&agent.ClaudeCLI{}}
	a, _ := newAdvisor(t, nil)
	a.Chain = &agent.Chain{Providers: providers}

	goal, ok := a.Catalog.Goal("go-backend")
	if !ok {
		t.Fatal("go-backend goal missing")
	}
	p := profile.Profile{
		YearsExperience: 8, HomeSkillID: skPHP,
		Skills: []profile.SkillLevel{{SkillID: skPHP, Level: 4}},
		Goal:   profile.Goal{Kind: profile.GoalStack, Text: goal.Title},
	}
	gaps := gap.Analyze(p, goal.Requires, gap.Overrides{}, a.Graph)
	steps := path.Build(gaps, a.Catalog)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	res := a.Transfer(ctx, p, steps)
	t.Logf("steps=%d ai=%v provider=%s fallback=%q adjustments=%d", len(steps), res.AI, res.Provider, res.Fallback, len(res.Value))
	for _, adj := range res.Value {
		t.Logf("  %s -> %s %dmin (evidence %d): %s", adj.Key, adj.Mode, adj.Minutes, adj.EvidenceSkillID, adj.Reason)
	}
	if !res.AI {
		t.Errorf("AI did not answer: %s", res.Fallback)
	}
}
