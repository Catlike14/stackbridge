package profile

import (
	"errors"
	"testing"

	"github.com/Catlike14/stackbridge/internal/skillgraph"
)

func TestLevelString(t *testing.T) {
	tests := []struct {
		l     Level
		want  string
		valid bool
	}{
		{Novice, "Novice", true},
		{Beginner, "Beginner", true},
		{Intermediate, "Intermediate", true},
		{Advanced, "Advanced", true},
		{Expert, "Expert", true},
		{0, "Unknown", false},
		{6, "Unknown", false},
	}
	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			if got := tt.l.String(); got != tt.want {
				t.Errorf("String() = %q, want %q", got, tt.want)
			}
			if got := tt.l.Valid(); got != tt.valid {
				t.Errorf("Valid() = %v, want %v", got, tt.valid)
			}
		})
	}
}

func TestValidate(t *testing.T) {
	g, err := skillgraph.Default()
	if err != nil {
		t.Fatal(err)
	}
	valid := func() Profile {
		return Profile{
			Name:            "Ada",
			YearsExperience: 5,
			HomeSkillID:     1,
			Skills:          []SkillLevel{{SkillID: 1, Level: Advanced}, {SkillID: 52, Level: Novice}},
			Goal:            Goal{Kind: GoalStack, Text: "Go backend"},
			DailyMinutes:    45,
		}
	}
	tests := []struct {
		name    string
		mutate  func(*Profile)
		wantErr bool
	}{
		{"valid", func(*Profile) {}, false},
		{"no goal", func(p *Profile) { p.Goal = Goal{} }, false},
		{"no home skill", func(p *Profile) { p.HomeSkillID = 0 }, false},
		{"empty name", func(p *Profile) { p.Name = "  " }, true},
		{"invalid UTF-8 name", func(p *Profile) { p.Name = "Bad\x80\x80" }, true},
		{"invalid UTF-8 goal", func(p *Profile) { p.Goal.Text = "Go\xff" }, true},
		{"negative years", func(p *Profile) { p.YearsExperience = -1 }, true},
		{"too many years", func(p *Profile) { p.YearsExperience = 61 }, true},
		{"unknown skill", func(p *Profile) { p.Skills[0].SkillID = 9999 }, true},
		{"duplicate skill", func(p *Profile) { p.Skills[1].SkillID = 1 }, true},
		{"level 6", func(p *Profile) { p.Skills[0].Level = 6 }, true},
		{"level 0", func(p *Profile) { p.Skills[0].Level = 0 }, true},
		{"unknown home skill", func(p *Profile) { p.HomeSkillID = 9999 }, true},
		{"daily minutes 0", func(p *Profile) { p.DailyMinutes = 0 }, true},
		{"daily minutes 241", func(p *Profile) { p.DailyMinutes = 241 }, true},
		{"bad goal kind", func(p *Profile) { p.Goal.Kind = "wish" }, true},
		{"study time 7:30", func(p *Profile) { p.StudyTime = "7:30" }, true},
		{"study time 24:00", func(p *Profile) { p.StudyTime = "24:00" }, true},
		{"study time 08:60", func(p *Profile) { p.StudyTime = "08:60" }, true},
		{"study time ok", func(p *Profile) { p.StudyTime = "23:59" }, false},
		{"study time empty", func(p *Profile) { p.StudyTime = "" }, false},
		{"empty kind with text", func(p *Profile) { p.Goal = Goal{Text: "x"} }, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := valid()
			tt.mutate(&p)
			err := p.Validate(g)
			if !tt.wantErr {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestLevelOf(t *testing.T) {
	p := Profile{Skills: []SkillLevel{{SkillID: 1, Level: Advanced}}}
	if got := p.LevelOf(1); got != Advanced {
		t.Errorf("LevelOf(1) = %v", got)
	}
	if got := p.LevelOf(2); got != 0 {
		t.Errorf("LevelOf(2) = %v, want 0", got)
	}
}
