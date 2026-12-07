package path_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/Catlike14/stackbridge/internal/path"
)

func sample() []path.Step {
	mk := func(k string, m int) path.Step {
		return path.Step{Key: k, BaseMinutes: m, Minutes: m, Mode: path.Full, Status: path.Todo}
	}
	return []path.Step{mk("a", 30), mk("b", 40), mk("c", 50)}
}

func keys(steps []path.Step) []string {
	var out []string
	for _, s := range steps {
		out = append(out, s.Key)
	}
	return out
}

func TestApply(t *testing.T) {
	in := sample()
	out := path.Apply(in, []path.Adjustment{
		{Key: "a", Mode: path.Skip, Reason: "known", EvidenceSkillID: 1},
		{Key: "b", Mode: path.Shorten, Minutes: 15},
		{Key: "zzz", Mode: path.Skip},
	})
	if out[0].Minutes != 0 || out[0].Mode != path.Skip || out[0].Reason != "known" || out[0].EvidenceSkillID != 1 {
		t.Errorf("skip not applied: %+v", out[0])
	}
	if out[1].Minutes != 15 || out[1].Mode != path.Shorten {
		t.Errorf("shorten not applied: %+v", out[1])
	}
	if in[0].Minutes != 30 {
		t.Error("input mutated")
	}
	if _, planned, saved := path.Totals(out); planned != 65 || saved != 30+25 {
		t.Errorf("planned=%d saved=%d", planned, saved)
	}
}

func TestWithProgressAndNext(t *testing.T) {
	at := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	steps := path.Apply(sample(), []path.Adjustment{{Key: "b", Mode: path.Skip}})
	out := path.WithProgress(steps, []path.Completion{{Key: "a", Status: path.Done, At: at}, {Key: "nope", Status: path.Done}})
	if out[0].Status != path.Done || !out[0].DoneAt.Equal(at) {
		t.Errorf("a not done: %+v", out[0])
	}
	next, ok := path.Next(out)
	if !ok || next.Key != "c" {
		t.Errorf("Next = %v %v, want c", next.Key, ok)
	}
	if rem, _, _ := path.Totals(out); rem != 50 {
		t.Errorf("remaining = %d", rem)
	}
	if steps[0].Status != path.Todo {
		t.Error("input mutated")
	}
}

func TestCompare(t *testing.T) {
	mk := func(ks ...string) []path.Step {
		var s []path.Step
		for _, k := range ks {
			s = append(s, path.Step{Key: k})
		}
		return s
	}
	tests := []struct {
		name         string
		old, updated []string
		want         path.Diff
	}{
		{"swap with add and remove", []string{"a", "b", "c", "d"}, []string{"a", "c", "b", "e"},
			path.Diff{Added: []string{"e"}, Removed: []string{"d"}, Moved: []string{"c"}, Kept: 3}},
		{"one step moved to the front", []string{"a", "b", "c", "d", "e"}, []string{"e", "a", "b", "c", "d"},
			path.Diff{Moved: []string{"e"}, Kept: 5}},
		{"one step moved to the back", []string{"a", "b", "c", "d"}, []string{"b", "c", "d", "a"},
			path.Diff{Moved: []string{"a"}, Kept: 4}},
		{"insert shifts nothing", []string{"a", "b"}, []string{"a", "x", "b"},
			path.Diff{Added: []string{"x"}, Kept: 2}},
		{"removal shifts nothing", []string{"a", "x", "b"}, []string{"a", "b"},
			path.Diff{Removed: []string{"x"}, Kept: 2}},
		{"identical", []string{"a", "b"}, []string{"a", "b"}, path.Diff{Kept: 2}},
		{"reversed", []string{"a", "b", "c"}, []string{"c", "b", "a"},
			path.Diff{Moved: []string{"c", "b"}, Kept: 3}},
		{"no common keys", []string{"a"}, []string{"b"},
			path.Diff{Added: []string{"b"}, Removed: []string{"a"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := path.Compare(mk(tc.old...), mk(tc.updated...))
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Compare = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestReorder(t *testing.T) {
	steps := path.WithProgress(sample(), []path.Completion{{Key: "b", Status: path.Done}})
	got, err := path.Reorder(steps, []string{"c", "a"})
	if err != nil {
		t.Fatalf("Reorder: %v", err)
	}
	if want := []string{"b", "c", "a"}; !reflect.DeepEqual(keys(got), want) {
		t.Errorf("order = %v, want %v", keys(got), want)
	}
	for name, order := range map[string][]string{
		"missing":   {"a"},
		"duplicate": {"a", "a"},
		"unknown":   {"a", "x"},
		"done key":  {"a", "b", "c"},
	} {
		if _, err := path.Reorder(steps, order); !errors.Is(err, path.ErrBadOrder) {
			t.Errorf("%s: err = %v, want ErrBadOrder", name, err)
		}
	}
}

func TestReorderRejectsBrokenPrerequisites(t *testing.T) {
	steps := sample()
	steps[1].Requires = []string{"a"} // b needs a
	steps[2].Requires = []string{"b"} // c needs b
	if _, err := path.Reorder(steps, []string{"b", "a", "c"}); !errors.Is(err, path.ErrBadOrder) {
		t.Errorf("b before a: err = %v, want ErrBadOrder", err)
	}
	if _, err := path.Reorder(steps, []string{"c", "a", "b"}); !errors.Is(err, path.ErrBadOrder) {
		t.Errorf("c before its prerequisites: err = %v, want ErrBadOrder", err)
	}
	if got, err := path.Reorder(steps, []string{"a", "b", "c"}); err != nil || len(got) != 3 {
		t.Errorf("valid order: %v %v", got, err)
	}
	// A prerequisite that is already done does not constrain the order.
	done := path.WithProgress(steps, []path.Completion{{Key: "a", Status: path.Done}})
	if _, err := path.Reorder(done, []string{"b", "c"}); err != nil {
		t.Errorf("done prerequisite: %v", err)
	}
}

func TestLeft(t *testing.T) {
	tests := []struct {
		name          string
		minutes, done int
		want          int
	}{
		{"untouched", 30, 0, 30},
		{"part done", 30, 20, 10},
		{"exactly done", 30, 30, 0},
		{"shortened below progress", 15, 20, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := path.Step{Minutes: tc.minutes, DoneMinutes: tc.done}
			if got := s.Left(); got != tc.want {
				t.Errorf("Left() = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestNextAndTotalsUseProgress(t *testing.T) {
	steps := sample()                               // a 30, b 40, c 50
	steps[0].Minutes, steps[0].DoneMinutes = 15, 20 // shortened below its progress
	steps[1].DoneMinutes = 25
	next, ok := path.Next(steps)
	if !ok || next.Key != "b" {
		t.Errorf("Next = %q %v, want b (a has nothing left)", next.Key, ok)
	}
	if rem, _, _ := path.Totals(steps); rem != 0+15+50 {
		t.Errorf("remaining = %d, want %d", rem, 65)
	}
}
