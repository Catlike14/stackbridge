package app

import (
	"context"
	"fmt"

	"github.com/Catlike14/stackbridge/internal/profile"
)

const (
	demoProfileName = "Demo: PHP developer"
	demoGoalID      = "go-backend"
)

// demoSkills are the demo profile's skills by name and level.
var demoSkills = []struct {
	name  string
	level profile.Level
}{
	{"PHP", profile.Advanced},
	{"Laravel", profile.Advanced},
	{"SQL", profile.Intermediate},
	{"MySQL", profile.Intermediate},
	{"Git", profile.Advanced},
	{"JavaScript", profile.Intermediate},
	{"Docker", profile.Novice},
}

// Seed creates the demo profile (a PHP developer heading for a Go backend
// role) and returns its id. It is idempotent: when a profile with the demo
// name exists, its id is returned unchanged. No path is generated.
func (s *Service) Seed(ctx context.Context) (int64, error) {
	existing, err := s.Store.Profiles(ctx)
	if err != nil {
		return 0, fmt.Errorf("listing profiles: %w", err)
	}
	for _, p := range existing {
		if p.Name == demoProfileName {
			return p.ID, nil
		}
	}
	p := profile.Profile{Name: demoProfileName, YearsExperience: 6, DailyMinutes: 20}
	for _, d := range demoSkills {
		sk, ok := s.Graph.ByName(d.name)
		if !ok {
			return 0, fmt.Errorf("seeding demo profile: unknown skill %q", d.name)
		}
		if d.name == "PHP" {
			p.HomeSkillID = sk.ID
		}
		p.Skills = append(p.Skills, profile.SkillLevel{SkillID: sk.ID, Level: d.level})
	}
	tpl, ok := s.Catalog.Goal(demoGoalID)
	if !ok {
		return 0, fmt.Errorf("seeding demo profile: unknown goal template %q", demoGoalID)
	}
	p.Goal = profile.Goal{Kind: tpl.Kind, Text: tpl.Title}
	id, err := s.CreateProfile(ctx, p)
	if err != nil {
		return 0, fmt.Errorf("creating demo profile: %w", err)
	}
	if _, err := s.SetGoal(ctx, id, p.Goal, demoGoalID); err != nil {
		return 0, fmt.Errorf("setting demo goal: %w", err)
	}
	return id, nil
}
