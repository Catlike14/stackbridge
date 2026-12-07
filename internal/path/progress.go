package path

import (
	"fmt"
	"slices"
	"sort"
)

// Apply returns a copy of steps with the adjustments applied. Unknown keys are ignored.
func Apply(steps []Step, adj []Adjustment) []Step {
	out := slices.Clone(steps)
	byKey := make(map[string]int, len(out))
	for i, s := range out {
		byKey[s.Key] = i
	}
	for _, a := range adj {
		i, ok := byKey[a.Key]
		if !ok {
			continue
		}
		s := &out[i]
		s.Mode = a.Mode
		s.Reason = a.Reason
		s.EvidenceSkillID = a.EvidenceSkillID
		switch a.Mode {
		case Skip:
			s.Minutes = 0
		case Shorten:
			s.Minutes = a.Minutes
		default:
			s.Minutes = s.BaseMinutes
		}
	}
	return out
}

// WithProgress returns a copy of steps with the completions applied. Unknown keys are ignored.
func WithProgress(steps []Step, cs []Completion) []Step {
	out := slices.Clone(steps)
	byKey := make(map[string]int, len(out))
	for i, s := range out {
		byKey[s.Key] = i
	}
	for _, c := range cs {
		if i, ok := byKey[c.Key]; ok {
			out[i].Status = c.Status
			out[i].DoneAt = c.At
		}
	}
	return out
}

// Next returns the first step that is still to do, not skipped and has
// minutes left (see Step.Left).
func Next(steps []Step) (Step, bool) {
	for _, s := range steps {
		if s.Status == Todo && s.Mode != Skip && s.Left() > 0 {
			return s, true
		}
	}
	return Step{}, false
}

// Totals returns the minutes still to do (Step.Left of the open steps), the
// minutes planned in total and the minutes saved against the base durations.
func Totals(steps []Step) (remaining, planned, saved int) {
	for _, s := range steps {
		planned += s.Minutes
		saved += s.BaseMinutes - s.Minutes
		if s.Status == Todo && s.Mode != Skip {
			remaining += s.Left()
		}
	}
	return remaining, planned, saved
}

// Compare diffs two paths by step key. Among the keys common to both paths,
// those on a longest increasing subsequence of their old positions (read in
// new order) stayed in place; every other common key is reported as moved, so
// moving one step is one move. Moved lists keys in new-path order; when
// several subsequences are equally long, the one ending earliest in the new
// path is kept.
func Compare(old, updated []Step) Diff {
	oldPos := make(map[string]int, len(old))
	newSet := make(map[string]bool, len(updated))
	for _, s := range updated {
		newSet[s.Key] = true
	}
	var d Diff
	n := 0
	for _, s := range old {
		if newSet[s.Key] {
			oldPos[s.Key] = n
			n++
		} else {
			d.Removed = append(d.Removed, s.Key)
		}
	}
	var common []string // keys in new order
	for _, s := range updated {
		if _, ok := oldPos[s.Key]; ok {
			common = append(common, s.Key)
		} else {
			d.Added = append(d.Added, s.Key)
		}
	}
	d.Kept = len(common)
	stayed := longestIncreasing(common, oldPos)
	for _, k := range common {
		if !stayed[k] {
			d.Moved = append(d.Moved, k)
		}
	}
	return d
}

// longestIncreasing returns the set of keys on a longest subsequence of keys
// whose pos values increase.
func longestIncreasing(keys []string, pos map[string]int) map[string]bool {
	tails := []int{} // tails[l] = index in keys ending the best subsequence of length l+1
	prev := make([]int, len(keys))
	for i, k := range keys {
		l := sort.Search(len(tails), func(l int) bool { return pos[keys[tails[l]]] >= pos[k] })
		if l > 0 {
			prev[i] = tails[l-1]
		} else {
			prev[i] = -1
		}
		if l == len(tails) {
			tails = append(tails, i)
		} else {
			tails[l] = i
		}
	}
	in := make(map[string]bool, len(tails))
	if len(tails) == 0 {
		return in
	}
	for i := tails[len(tails)-1]; i >= 0; i = prev[i] {
		in[keys[i]] = true
	}
	return in
}

// Reorder returns steps with the done and skipped ones first, in their current
// order, followed by the open steps in the given order. order must list every
// open step exactly once and must not put an open step before one of its open
// prerequisites (ErrBadOrder).
func Reorder(steps []Step, order []string) ([]Step, error) {
	open := map[string]Step{}
	var out []Step
	for _, s := range steps {
		if s.Status == Todo {
			open[s.Key] = s
		} else {
			out = append(out, s)
		}
	}
	if len(order) != len(open) {
		return nil, ErrBadOrder
	}
	for _, k := range order {
		s, ok := open[k]
		if !ok {
			return nil, ErrBadOrder
		}
		delete(open, k)
		out = append(out, s)
	}
	if err := checkPrerequisites(out); err != nil {
		return nil, err
	}
	return out, nil
}

// checkPrerequisites rejects an order that puts an open step before an open
// prerequisite of it. Prerequisites that are done or skipped never constrain.
func checkPrerequisites(steps []Step) error {
	pos := make(map[string]int, len(steps))
	for i, s := range steps {
		if s.Status == Todo {
			pos[s.Key] = i
		}
	}
	for i, s := range steps {
		if s.Status != Todo {
			continue
		}
		for _, r := range s.Requires {
			if j, ok := pos[r]; ok && j > i {
				return fmt.Errorf("%w: %q is placed before its prerequisite %q", ErrBadOrder, s.Key, r)
			}
		}
	}
	return nil
}
