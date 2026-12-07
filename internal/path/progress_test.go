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
	d := path.Compare(mk("a", "b", "c", "d"), mk("a", "c", "b", "e"))
	if !reflect.DeepEqual(d.Added, []string{"e"}) || !reflect.DeepEqual(d.Removed, []string{"d"}) {
		t.Errorf("added/removed = %v %v", d.Added, d.Removed)
	}
	if !reflect.DeepEqual(d.Moved, []string{"c", "b"}) && !reflect.DeepEqual(d.Moved, []string{"b", "c"}) {
		t.Errorf("moved = %v", d.Moved)
	}
	if d.Kept != 3 {
		t.Errorf("kept = %d", d.Kept)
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
