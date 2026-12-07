package path

import "slices"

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

// Next returns the first step that is still to do and not skipped.
func Next(steps []Step) (Step, bool) {
	for _, s := range steps {
		if s.Status == Todo && s.Mode != Skip {
			return s, true
		}
	}
	return Step{}, false
}

// Totals returns the minutes still to do, the minutes planned in total and the
// minutes saved against the base durations.
func Totals(steps []Step) (remaining, planned, saved int) {
	for _, s := range steps {
		planned += s.Minutes
		saved += s.BaseMinutes - s.Minutes
		if s.Status == Todo && s.Mode != Skip {
			remaining += s.Minutes
		}
	}
	return remaining, planned, saved
}

// Compare diffs two paths by step key. A key is moved when its index among
// the keys common to both paths differs.
func Compare(old, updated []Step) Diff {
	oldSet := make(map[string]bool, len(old))
	for _, s := range old {
		oldSet[s.Key] = true
	}
	newSet := make(map[string]bool, len(updated))
	for _, s := range updated {
		newSet[s.Key] = true
	}
	var d Diff
	oldCommon := map[string]int{}
	for _, s := range old {
		if newSet[s.Key] {
			oldCommon[s.Key] = len(oldCommon)
		} else {
			d.Removed = append(d.Removed, s.Key)
		}
	}
	n := 0
	for _, s := range updated {
		if !oldSet[s.Key] {
			d.Added = append(d.Added, s.Key)
			continue
		}
		if oldCommon[s.Key] != n {
			d.Moved = append(d.Moved, s.Key)
		}
		n++
	}
	d.Kept = n
	return d
}

// Reorder returns steps with the done and skipped ones first, in their current
// order, followed by the open steps in the given order. order must list every
// open step exactly once.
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
	return out, nil
}
