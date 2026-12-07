package gap_test

import (
	"reflect"
	"testing"

	"github.com/Catlike14/stackbridge/internal/catalog"
	"github.com/Catlike14/stackbridge/internal/gap"
	"github.com/Catlike14/stackbridge/internal/profile"
	"github.com/Catlike14/stackbridge/internal/skillgraph"
)

const (
	idPHP      = 1
	idSQL      = 92
	idGit      = 233
	idDocker   = 13
	idRedis    = 19
	idGolang   = 52
	idLinux    = 204
	idREST     = 377
	idPostgres = 14
)

func setup(t *testing.T) (*skillgraph.Graph, []catalog.Requirement) {
	t.Helper()
	g, err := skillgraph.Default()
	if err != nil {
		t.Fatalf("Default: %v", err)
	}
	c, err := catalog.Load(g)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	goal, ok := c.Goal("go-backend")
	if !ok {
		t.Fatal("goal go-backend not found")
	}
	return g, goal.Requires
}

func phpDev() profile.Profile {
	return profile.Profile{Skills: []profile.SkillLevel{
		{SkillID: idPHP, Level: 4},
		{SkillID: idSQL, Level: 3},
		{SkillID: idGit, Level: 4},
	}}
}

func ids(gs []gap.Gap) []int {
	out := make([]int, 0, len(gs))
	for _, x := range gs {
		out = append(out, x.SkillID)
	}
	return out
}

func TestAnalyze(t *testing.T) {
	g, reqs := setup(t)
	full := profile.Profile{}
	for _, r := range reqs {
		full.Skills = append(full.Skills, profile.SkillLevel{SkillID: r.SkillID, Level: r.Level})
	}

	tests := []struct {
		name string
		p    profile.Profile
		reqs []catalog.Requirement
		ov   gap.Overrides
		want []int
	}{
		{"php dev vs go-backend", phpDev(), reqs, gap.Overrides{},
			[]int{idGolang, idDocker, idLinux, idREST, idPostgres}},
		{"remove drops docker", phpDev(), reqs, gap.Overrides{Remove: []int{idDocker}},
			[]int{idGolang, idLinux, idREST, idPostgres}},
		{"add appended as user", phpDev(), reqs, gap.Overrides{Add: []catalog.Requirement{{SkillID: idRedis, Level: 2}}},
			[]int{idGolang, idDocker, idLinux, idRedis, idREST, idPostgres}},
		{"unknown skill dropped", phpDev(), []catalog.Requirement{{SkillID: 999999, Level: 3}}, gap.Overrides{}, []int{}},
		{"everything at target", full, reqs, gap.Overrides{}, []int{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := gap.Analyze(tt.p, tt.reqs, tt.ov, g)
			if got == nil || !reflect.DeepEqual(ids(got), tt.want) {
				t.Fatalf("ids = %v, want %v", ids(got), tt.want)
			}
		})
	}
}

func TestAnalyzeDetails(t *testing.T) {
	g, reqs := setup(t)

	t.Run("fields", func(t *testing.T) {
		got := gap.Analyze(phpDev(), reqs, gap.Overrides{}, g)
		if len(got) == 0 {
			t.Fatal("no gaps")
		}
		want := gap.Gap{SkillID: idGolang, Name: "Golang", Current: 0, Target: 4, Source: gap.FromGoal}
		if got[0] != want {
			t.Errorf("first gap = %+v, want %+v", got[0], want)
		}
	})

	t.Run("add is user sourced", func(t *testing.T) {
		ov := gap.Overrides{Add: []catalog.Requirement{{SkillID: idRedis, Level: 2}}}
		for _, x := range gap.Analyze(phpDev(), reqs, ov, g) {
			if x.SkillID == idRedis && (x.Source != gap.FromUser || x.Target != 2) {
				t.Errorf("redis gap = %+v", x)
			}
		}
	})

	t.Run("higher add target wins, source stays goal", func(t *testing.T) {
		ov := gap.Overrides{Add: []catalog.Requirement{{SkillID: idDocker, Level: 5}}}
		for _, x := range gap.Analyze(phpDev(), reqs, ov, g) {
			if x.SkillID == idDocker && (x.Target != 5 || x.Source != gap.FromGoal) {
				t.Errorf("docker gap = %+v", x)
			}
		}
	})

	t.Run("parent before child", func(t *testing.T) {
		rs := []catalog.Requirement{{SkillID: idPostgres, Level: 3}, {SkillID: idSQL, Level: 5}}
		got := ids(gap.Analyze(phpDev(), rs, gap.Overrides{}, g))
		want := []int{idSQL, idPostgres}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("ids = %v, want %v", got, want)
		}
	})
}
