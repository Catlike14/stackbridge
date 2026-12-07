package skillgraph

import (
	"errors"
	"strings"
	"testing"
)

func names(ss []Skill) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = s.Name
	}
	return out
}

func contains(ss []Skill, id int) bool {
	for _, s := range ss {
		if s.ID == id {
			return true
		}
	}
	return false
}

func TestDefault(t *testing.T) {
	g, err := Default()
	if err != nil {
		t.Fatalf("Default: %v", err)
	}
	if n := len(g.All()); n != 100 {
		t.Fatalf("len(All) = %d, want 100", n)
	}

	t.Run("skill", func(t *testing.T) {
		s, ok := g.Skill(52)
		if !ok || s.Name != "Golang" {
			t.Fatalf("Skill(52) = %+v, %v", s, ok)
		}
		if _, ok := g.Skill(-1); ok {
			t.Fatal("Skill(-1) should not exist")
		}
	})
	t.Run("by name", func(t *testing.T) {
		for _, q := range []string{"golang", "  GOLANG "} {
			s, ok := g.ByName(q)
			if !ok || s.ID != 52 {
				t.Fatalf("ByName(%q) = %+v, %v", q, s, ok)
			}
		}
		if _, ok := g.ByName("nope"); ok {
			t.Fatal("ByName(nope) should not exist")
		}
	})
	t.Run("ancestors", func(t *testing.T) {
		got := g.Ancestors(14)
		if len(got) != 1 || got[0].ID != 92 {
			t.Fatalf("Ancestors(14) = %v", names(got))
		}
		if got := g.Ancestors(92); len(got) != 0 {
			t.Fatalf("Ancestors(root) = %v", names(got))
		}
	})
	t.Run("depth", func(t *testing.T) {
		if d := g.Depth(88); d != 1 {
			t.Fatalf("Depth(88) = %d, want 1", d)
		}
		if d := g.Depth(92); d != 0 {
			t.Fatalf("Depth(92) = %d, want 0", d)
		}
	})
	t.Run("children", func(t *testing.T) {
		got := g.Children(92)
		for _, id := range []int{14, 5, 277} {
			if !contains(got, id) {
				t.Errorf("Children(92) missing %d: %v", id, names(got))
			}
		}
		for i := 1; i < len(got); i++ {
			if got[i-1].Name > got[i].Name {
				t.Errorf("Children not sorted: %v", names(got))
			}
		}
	})
}

func TestParseUnknownParent(t *testing.T) {
	_, err := Parse(strings.NewReader(`[{"id":1,"name":"A","parent_id":9}]`))
	if !errors.Is(err, ErrUnknownParent) {
		t.Fatalf("err = %v, want ErrUnknownParent", err)
	}
}

func TestParseCycle(t *testing.T) {
	_, err := Parse(strings.NewReader(`[{"id":1,"name":"A","parent_id":2},{"id":2,"name":"B","parent_id":1}]`))
	if err == nil {
		t.Fatal("want error for cycle")
	}
}

func TestParseInvalid(t *testing.T) {
	tests := map[string]string{
		"bad json":     `[`,
		"duplicate id": `[{"id":1,"name":"A","parent_id":null},{"id":1,"name":"B","parent_id":null}]`,
	}
	for name, in := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse(strings.NewReader(in)); err == nil {
				t.Fatal("want error")
			}
		})
	}
}

func TestSearch(t *testing.T) {
	g, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	got := g.Search("sql", 10)
	if len(got) == 0 || got[0].ID != 92 {
		t.Fatalf("Search(sql) = %v, want SQL first", names(got))
	}
	for _, id := range []int{14, 5} {
		if !contains(got, id) {
			t.Errorf("Search(sql) missing %d: %v", id, names(got))
		}
	}
	if got := g.Search("sql", 2); len(got) != 2 {
		t.Errorf("limit not honoured: %v", names(got))
	}
	if got := g.Search("", 5); len(got) != 0 {
		t.Errorf("empty query should return nothing: %v", names(got))
	}
}
