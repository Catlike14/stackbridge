package advisor

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Catlike14/stackbridge/internal/agent"
	"github.com/Catlike14/stackbridge/internal/path"
	"github.com/Catlike14/stackbridge/internal/profile"
)

const (
	minExercise = 20
	maxExercise = 800
	maxRead     = 3
	maxReadItem = 200
)

// defaultCoachMinutes is the fallback session length when nothing else is known.
const defaultCoachMinutes = 20

const coachSystem = `You are a practical coach for one learning step. Write a single hands-on
exercise (20 to 800 characters) that a developer can finish in the step's
time, builds something small and runnable, and uses the developer's existing
stack as a reference point where that helps. List 1 to 3 things to read:
prefer the step's resource when given, otherwise official documentation
names or URLs you are sure exist; never invent links. Give one observable
done_when criterion (a test passes, a command prints something). No
motivational filler. Answer with JSON only.`

const coachSchema = `{
  "type": "object",
  "properties": {
    "exercise": {"type": "string"},
    "read": {"type": "array", "items": {"type": "string"}},
    "done_when": {"type": "string"}
  },
  "required": ["exercise", "read", "done_when"],
  "additionalProperties": false
}`

// CoachCard is a hands-on exercise for one step.
type CoachCard struct {
	Exercise string   `json:"exercise"`
	Read     []string `json:"read"`
	DoneWhen string   `json:"done_when"`
}

// Coach writes an exercise card for a step. The fallback is a generic card
// built from the step title and resource.
func (a *Advisor) Coach(ctx context.Context, p profile.Profile, step path.Step) Result[CoachCard] {
	var b strings.Builder
	b.WriteString(a.profileBlock(p))
	fmt.Fprintf(&b, "Step: %q (skill %s, level %d, about %d minutes)\n", step.Title, a.skillName(step.SkillID), int(step.Level), step.Minutes)
	if step.Resource != "" {
		fmt.Fprintf(&b, "Step resource: %s\n", step.Resource)
	}
	if step.Reason != "" {
		fmt.Fprintf(&b, "Why it is adjusted: %s\n", step.Reason)
	}
	b.WriteString("\nReturn {\"exercise\",\"read\",\"done_when\"}.")

	req := agent.Request{Feature: featureCoach, System: coachSystem, Prompt: b.String(), Schema: json.RawMessage(coachSchema)}
	card, provider, err := ask(ctx, a, req, parseCoach)
	if err == nil {
		return Result[CoachCard]{Value: card, AI: true, Provider: provider}
	}
	return Result[CoachCard]{Value: ruleCoach(step, p.DailyMinutes), Fallback: a.fell(ctx, featureCoach, err)}
}

func parseCoach(raw json.RawMessage) (CoachCard, error) {
	var c CoachCard
	if err := decodeStrict(raw, &c); err != nil {
		return CoachCard{}, err
	}
	c.Exercise = strings.TrimSpace(c.Exercise)
	c.DoneWhen = strings.TrimSpace(c.DoneWhen)
	if n := runeLen(c.Exercise); n < minExercise || n > maxExercise {
		return CoachCard{}, fmt.Errorf("exercise length %d, want %d..%d", n, minExercise, maxExercise)
	}
	if n := len(c.Read); n < 1 || n > maxRead {
		return CoachCard{}, fmt.Errorf("%d read items, want 1..%d", n, maxRead)
	}
	read := make([]string, len(c.Read))
	for i, r := range c.Read {
		r = strings.TrimSpace(r)
		if r == "" || runeLen(r) > maxReadItem {
			return CoachCard{}, fmt.Errorf("read item %d is empty or longer than %d characters", i+1, maxReadItem)
		}
		read[i] = r
	}
	c.Read = read
	if c.DoneWhen == "" {
		return CoachCard{}, fmt.Errorf("empty done_when")
	}
	return c, nil
}

// ruleCoach builds the fallback card. The session lasts the step's minutes,
// capped by the daily budget.
func ruleCoach(step path.Step, budget int) CoachCard {
	minutes := step.Minutes
	if minutes <= 0 {
		minutes = step.BaseMinutes
	}
	if budget > 0 && (minutes <= 0 || budget < minutes) {
		minutes = budget
	}
	if minutes <= 0 {
		minutes = defaultCoachMinutes
	}
	c := CoachCard{
		Exercise: fmt.Sprintf("Spend %d minutes on %s: read the resource, then write a small program that uses it.", minutes, step.Title),
		DoneWhen: "Your small program runs and you can explain what it does.",
	}
	if step.Resource != "" {
		c.Read = []string{step.Resource}
	}
	return c
}
