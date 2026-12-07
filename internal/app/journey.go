package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/Catlike14/stackbridge/internal/journey"
	"github.com/Catlike14/stackbridge/internal/path"
	"github.com/Catlike14/stackbridge/internal/store"
)

// journeyVersions is how many path versions feed the journey history.
const journeyVersions = 20

// Journey derives the learner's journey from the latest path, up to 20 path
// versions and the study log. A profile without a path gets an empty Journey.
func (s *Service) Journey(ctx context.Context, id int64) (journey.Journey, error) {
	return s.loadJourney(ctx, id, true)
}

// JourneyCore is Journey without the history: it skips the path versions.
// Use it where only stages, streaks, totals and milestones are shown.
func (s *Service) JourneyCore(ctx context.Context, id int64) (journey.Journey, error) {
	return s.loadJourney(ctx, id, false)
}

func (s *Service) loadJourney(ctx context.Context, id int64, withHistory bool) (journey.Journey, error) {
	latest, err := s.Store.LatestPath(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return journey.Journey{}, nil
	}
	if err != nil {
		return journey.Journey{}, fmt.Errorf("loading latest path: %w", err)
	}
	var versions []path.Path
	if withHistory {
		if versions, err = s.Store.PathVersions(ctx, id, journeyVersions); err != nil {
			return journey.Journey{}, fmt.Errorf("loading path versions: %w", err)
		}
	}
	log, err := s.Store.StudyLog(ctx, id)
	if err != nil {
		return journey.Journey{}, fmt.Errorf("loading study log: %w", err)
	}
	if !withHistory {
		return journey.BuildCore(latest, log, s.now(ctx)), nil
	}
	return journey.Build(latest, versions, log, s.now(ctx)), nil
}

// Celebrations lists the notice lines for what an action changed between two
// journeys: stages newly cleared and milestones newly achieved.
func (s *Service) Celebrations(before, after journey.Journey) []string {
	was := map[int]bool{}
	for _, st := range before.Stages {
		was[st.SkillID] = st.State == journey.Cleared
	}
	var lines []string
	for _, st := range after.Stages {
		if st.State == journey.Cleared && !was[st.SkillID] {
			name := fmt.Sprintf("skill %d", st.SkillID)
			if sk, ok := s.Graph.Skill(st.SkillID); ok {
				name = sk.Name
			}
			lines = append(lines, "🎉 Stage cleared: "+name)
		}
	}
	got := map[string]bool{}
	for _, m := range before.Milestones {
		got[m.ID] = m.Achieved
	}
	for _, m := range after.Milestones {
		if m.Achieved && !got[m.ID] {
			lines = append(lines, "🏅 Milestone: "+m.Title)
		}
	}
	return lines
}

// Celebrate runs act and returns the celebration lines for what it changed.
// Only act's error is returned: if the journey cannot be read before act,
// act runs without celebrating; if it cannot be read after, the failure is
// logged and no lines are returned. Undoing a step and doing it again
// celebrates again, because each call compares the journey before and after.
func (s *Service) Celebrate(ctx context.Context, id int64, act func() error) ([]string, error) {
	before, err := s.JourneyCore(ctx, id)
	if err != nil {
		s.logger().Warn("reading journey before action", "profile", id, "err", err)
		return nil, act()
	}
	if err := act(); err != nil {
		return nil, err
	}
	after, err := s.JourneyCore(ctx, id)
	if err != nil {
		s.logger().Warn("reading journey after action", "profile", id, "err", err)
		return nil, nil
	}
	return s.Celebrations(before, after), nil
}
