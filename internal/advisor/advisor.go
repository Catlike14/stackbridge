// Package advisor runs the AI features (goal interpretation, transfer
// adjustments, path debate and step coaching) through an agent chain and
// answers from deterministic rules when the AI cannot.
package advisor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Catlike14/stackbridge/internal/agent"
	"github.com/Catlike14/stackbridge/internal/catalog"
	"github.com/Catlike14/stackbridge/internal/profile"
	"github.com/Catlike14/stackbridge/internal/skillgraph"
)

// Feature names used in agent requests and the run log.
const (
	featureGoal     = "goal"
	featureTransfer = "transfer"
	featureDebate   = "debate"
	featureCoach    = "coach"
)

// rulesProvider labels run log entries answered without AI.
const rulesProvider = "rules"

const recordTimeout = 2 * time.Second

// Result is a feature answer together with how it was produced.
type Result[T any] struct {
	Value T
	// AI is true when the value came from a model.
	AI bool
	// Provider is the provider that answered when AI is true.
	Provider string
	// Fallback is the user-facing reason the rules answered, when AI is false.
	Fallback string
}

// Advisor bundles the dependencies of the AI features.
type Advisor struct {
	// Chain runs LLM calls; nil means no provider is installed.
	Chain    *agent.Chain
	Graph    *skillgraph.Graph
	Catalog  *catalog.Catalog
	Recorder agent.Recorder
	// Logger reports recording failures; nil means slog.Default().
	Logger *slog.Logger
}

// ask runs one feature through the chain. parse decodes and validates the
// output; it runs inside the chain (so a bad answer moves on to the next
// provider) and again on the accepted output. On failure it returns the chain
// error, or an error wrapping agent.ErrInvalidOutput.
func ask[T any](ctx context.Context, a *Advisor, req agent.Request, parse func(json.RawMessage) (T, error)) (v T, provider string, err error) {
	if a.Chain == nil {
		return v, "", agent.ErrNoProvider
	}
	res, err := a.Chain.Do(ctx, req, func(raw json.RawMessage) error {
		_, perr := parse(raw)
		return perr
	})
	if err != nil {
		return v, "", err
	}
	v, err = parse(res.Output)
	if err != nil {
		return v, "", fmt.Errorf("%w: %w", agent.ErrInvalidOutput, err)
	}
	return v, res.Provider, nil
}

// fallbackReason maps a chain error to a short user-facing reason and a log class.
func fallbackReason(err error) (reason, class string) {
	switch {
	case errors.Is(err, agent.ErrNoProvider):
		return "No AI provider installed", "no_provider"
	case errors.Is(err, agent.ErrCredentials):
		return "AI provider rejected the credentials — check Settings", "credentials"
	case errors.Is(err, agent.ErrTimeout):
		return "AI timed out", "timeout"
	case errors.Is(err, agent.ErrInvalidOutput):
		return "AI returned invalid output", "invalid_output"
	case errors.Is(err, context.Canceled):
		return "AI unavailable", "canceled"
	default:
		return "AI unavailable", "unavailable"
	}
}

// fell records a fallback run for feature and returns the user-facing reason.
func (a *Advisor) fell(ctx context.Context, feature string, cause error) string {
	reason, class := fallbackReason(cause)
	// A cancelled caller is not an AI failure worth logging.
	if a.Recorder != nil && !errors.Is(cause, context.Canceled) {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
		defer cancel()
		err := a.Recorder.RecordRun(rctx, agent.Run{
			Feature: feature, Provider: rulesProvider, Outcome: agent.Fallback,
			ErrorClass: class, Detail: reason, At: time.Now(),
		})
		if err != nil {
			logger := a.Logger
			if logger == nil {
				logger = slog.Default()
			}
			logger.Warn("advisor: recording fallback failed", "feature", feature, "error", err)
		}
	}
	return reason
}

// decodeStrict decodes raw into v and rejects unknown fields and trailing data.
func decodeStrict(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("decoding output: %w", err)
	}
	if dec.More() {
		return errors.New("trailing data after JSON value")
	}
	return nil
}

// skillName returns the graph name of a skill, or "skill <id>".
func (a *Advisor) skillName(id int) string {
	if a.Graph != nil {
		if s, ok := a.Graph.Skill(id); ok {
			return s.Name
		}
	}
	return fmt.Sprintf("skill %d", id)
}

// skillKnown reports whether the graph has the skill.
func (a *Advisor) skillKnown(id int) bool {
	if a.Graph == nil {
		return false
	}
	_, ok := a.Graph.Skill(id)
	return ok
}

// knownSkill is a skill of the developer in prompt form.
type knownSkill struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Level string `json:"level"`
}

func (a *Advisor) knownSkills(p profile.Profile) []knownSkill {
	out := make([]knownSkill, 0, len(p.Skills))
	for _, s := range p.Skills {
		out = append(out, knownSkill{ID: s.SkillID, Name: a.skillName(s.SkillID), Level: fmt.Sprintf("%d (%s)", int(s.Level), s.Level)})
	}
	return out
}

// profileBlock describes the developer without the name.
func (a *Advisor) profileBlock(p profile.Profile) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Developer: %d years of experience, home stack %s.\nSkills (levels 1-5): ", p.YearsExperience, a.skillName(p.HomeSkillID))
	for i, s := range p.Skills {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%s %d", a.skillName(s.SkillID), int(s.Level))
	}
	if len(p.Skills) == 0 {
		b.WriteString("none listed")
	}
	b.WriteString("\n")
	return b.String()
}

// clip shortens s to at most n runes.
func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

func runeLen(s string) int { return utf8.RuneCountInString(s) }

// marshal encodes v for a prompt; encoding plain structs cannot fail.
func marshal(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "null"
	}
	return string(b)
}
