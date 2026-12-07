package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/Catlike14/stackbridge/internal/journey"
	"github.com/Catlike14/stackbridge/internal/store"
)

// journeyVersions is how many path versions feed the journey history.
const journeyVersions = 20

// Journey derives the learner's journey from the latest path, up to 20 path
// versions and the study log. A profile without a path gets an empty Journey.
func (s *Service) Journey(ctx context.Context, id int64) (journey.Journey, error) {
	latest, err := s.Store.LatestPath(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return journey.Journey{}, nil
	}
	if err != nil {
		return journey.Journey{}, fmt.Errorf("loading latest path: %w", err)
	}
	versions, err := s.Store.PathVersions(ctx, id, journeyVersions)
	if err != nil {
		return journey.Journey{}, fmt.Errorf("loading path versions: %w", err)
	}
	log, err := s.Store.StudyLog(ctx, id)
	if err != nil {
		return journey.Journey{}, fmt.Errorf("loading study log: %w", err)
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
// It returns act's error without lines when act fails.
func (s *Service) Celebrate(ctx context.Context, id int64, act func() error) ([]string, error) {
	before, err := s.Journey(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := act(); err != nil {
		return nil, err
	}
	after, err := s.Journey(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.Celebrations(before, after), nil
}
