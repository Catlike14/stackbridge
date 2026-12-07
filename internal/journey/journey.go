// Package journey derives the learner's journey from a path and the study
// log: stages, streak, milestones and history. It is pure: it does no I/O.
package journey

import (
	"fmt"
	"sort"
	"time"

	"github.com/Catlike14/stackbridge/internal/path"
	"github.com/Catlike14/stackbridge/internal/profile"
)

// historyCap is the most history events a Journey keeps.
const historyCap = 50

// StageState says where a stage stands.
type StageState string

// Stage states.
const (
	Cleared StageState = "cleared"
	Current StageState = "current"
	Ahead   StageState = "ahead"
)

// Stage groups the steps of one skill in the latest path.
type Stage struct {
	SkillID     int
	Target      profile.Level
	State       StageState
	Steps       int
	Finished    int
	Minutes     int
	MinutesDone int
	ClearedAt   time.Time
}

// Milestone is a reachable achievement; locked ones have Achieved false.
type Milestone struct {
	ID, Title string
	Achieved  bool
	At        time.Time
}

// Event is one line of the journey history. Text is plain English with no
// skill names; callers format names from SkillID.
type Event struct {
	At   time.Time
	Kind string // version, done, stage or milestone
	Text string
	// Title is the step title of a done event ("Step done" when the step is
	// no longer in the path).
	Title   string
	Version int
	SkillID int
}

// Journey is everything the journey page shows.
type Journey struct {
	Stages         []Stage
	Streak         int
	BestStreak     int
	MinutesStudied int
	Milestones     []Milestone
	History        []Event
}

// Build derives the journey. versions is newest first; days are taken in
// now's location; the history is newest first and capped at 50 events.
func Build(latest path.Path, versions []path.Path, log []path.StudyEntry, now time.Time) Journey {
	log = upTo(log, now)
	j := BuildCore(latest, log, now)
	j.History = history(latest, versions, log, j.Stages, j.Milestones)
	return j
}

// BuildCore derives the journey without its history: stages, streaks,
// totals and milestones. It is the cheap variant for callers that do not
// show the history.
func BuildCore(latest path.Path, log []path.StudyEntry, now time.Time) Journey {
	var j Journey
	log = upTo(log, now)
	j.Stages = buildStages(latest.Steps)

	entries := make([]path.StudyEntry, 0, len(log))
	for _, e := range log {
		if e.Kind == path.StudyPart || e.Kind == path.StudyDone {
			entries = append(entries, e)
			j.MinutesStudied += e.Minutes
		}
	}
	sort.SliceStable(entries, func(a, b int) bool { return entries[a].At.Before(entries[b].At) })

	days, first := studyDays(entries, now.Location())
	j.Streak, j.BestStreak = streaks(days, dayIndex(now))
	j.Milestones = milestones(latest.Steps, j.Stages, entries, days, first)
	return j
}

// upTo drops study entries after now: imports may carry entries up to a day ahead.
func upTo(log []path.StudyEntry, now time.Time) []path.StudyEntry {
	out := make([]path.StudyEntry, 0, len(log))
	for _, e := range log {
		if !e.At.After(now) {
			out = append(out, e)
		}
	}
	return out
}

// finished reports whether a step no longer blocks its stage: done, skipped,
// or a todo step with no minutes left.
func finished(s path.Step) bool {
	return s.Status == path.Done || s.Status == path.Skipped || s.Mode == path.Skip ||
		max(0, s.Minutes-s.DoneMinutes) <= 0
}

func buildStages(steps []path.Step) []Stage {
	idx := map[int]int{}
	var stages []Stage
	for _, s := range steps {
		i, ok := idx[s.SkillID]
		if !ok {
			i = len(stages)
			idx[s.SkillID] = i
			stages = append(stages, Stage{SkillID: s.SkillID})
		}
		st := &stages[i]
		st.Steps++
		if s.Level > st.Target {
			st.Target = s.Level
		}
		if finished(s) {
			st.Finished++
			if s.DoneAt.After(st.ClearedAt) {
				st.ClearedAt = s.DoneAt
			}
		}
		if s.Mode != path.Skip {
			st.Minutes += s.Minutes
			st.MinutesDone += doneMinutes(s)
		}
	}
	current := false
	for i := range stages {
		switch {
		case stages[i].Finished == stages[i].Steps:
			stages[i].State = Cleared
		case !current:
			stages[i].State = Current
			current = true
		default:
			stages[i].State = Ahead
		}
		if stages[i].State != Cleared {
			stages[i].ClearedAt = time.Time{}
		}
	}
	return stages
}

// doneMinutes is the study time counted on a non-skip step, never above its minutes.
func doneMinutes(s path.Step) int {
	if s.Status == path.Done {
		return s.Minutes
	}
	return max(0, min(s.DoneMinutes, s.Minutes))
}

// dayIndex numbers the calendar day of t in its own location.
func dayIndex(t time.Time) int {
	y, m, d := t.Date()
	return int(time.Date(y, m, d, 12, 0, 0, 0, time.UTC).Unix() / 86400)
}

// studyDays returns the sorted distinct study days and the first entry time of each.
func studyDays(entries []path.StudyEntry, loc *time.Location) ([]int, map[int]time.Time) {
	first := map[int]time.Time{}
	var days []int
	for _, e := range entries {
		d := dayIndex(e.At.In(loc))
		if _, ok := first[d]; !ok {
			first[d] = e.At
			days = append(days, d)
		}
	}
	sort.Ints(days)
	return days, first
}

// streaks returns the live streak and the longest run. The live streak ends
// today, or yesterday when nothing happened yet today.
func streaks(days []int, today int) (current, best int) {
	run := 0
	for i, d := range days {
		if i > 0 && d == days[i-1]+1 {
			run++
		} else {
			run = 1
		}
		best = max(best, run)
		if (d == today || d == today-1) && (i == len(days)-1 || days[i+1] > today) {
			current = run
		}
	}
	return current, best
}

// runReaching returns the earliest time a run of n consecutive days was reached.
func runReaching(days []int, first map[int]time.Time, n int) (time.Time, bool) {
	run := 0
	for i, d := range days {
		if i > 0 && d == days[i-1]+1 {
			run++
		} else {
			run = 1
		}
		if run >= n {
			return first[d], true
		}
	}
	return time.Time{}, false
}

func milestones(steps []path.Step, stages []Stage, entries []path.StudyEntry, days []int, first map[int]time.Time) []Milestone {
	ms := []Milestone{
		{ID: "first-step", Title: "First step"},
		{ID: "streak-3", Title: "3-day streak"},
		{ID: "streak-7", Title: "7-day streak"},
		{ID: "first-stage", Title: "First stage cleared"},
		{ID: "halfway", Title: "Halfway"},
		{ID: "finish", Title: "Finish line"},
	}
	set := func(i int, at time.Time) { ms[i].Achieved, ms[i].At = true, at }
	if len(entries) > 0 {
		set(0, entries[0].At)
	}
	if at, ok := runReaching(days, first, 3); ok {
		set(1, at)
	}
	if at, ok := runReaching(days, first, 7); ok {
		set(2, at)
	}
	var firstCleared, lastCleared time.Time
	cleared := 0
	for _, st := range stages {
		if st.State != Cleared {
			continue
		}
		cleared++
		if st.ClearedAt.IsZero() {
			continue
		}
		if firstCleared.IsZero() || st.ClearedAt.Before(firstCleared) {
			firstCleared = st.ClearedAt
		}
		if st.ClearedAt.After(lastCleared) {
			lastCleared = st.ClearedAt
		}
	}
	var lastEntry time.Time
	if len(entries) > 0 {
		lastEntry = entries[len(entries)-1].At
	}
	if !firstCleared.IsZero() {
		set(3, firstCleared)
	}
	total, done := 0, 0
	counted := map[string]bool{}
	for _, s := range steps {
		if s.Mode != path.Skip {
			total += s.Minutes
			done += doneMinutes(s)
			counted[s.Key] = true
		}
	}
	if total > 0 && done*2 >= total {
		var at time.Time
		sum := 0
		for _, e := range entries {
			if !counted[e.Key] {
				continue
			}
			if sum += e.Minutes; sum*2 >= total {
				at = e.At
				break
			}
		}
		if at.IsZero() {
			at = lastEntry
		}
		if at.IsZero() {
			at = lastCleared
		}
		if !at.IsZero() {
			set(4, at)
		}
	}
	if len(stages) > 0 && cleared == len(stages) && (len(entries) > 0 || !lastCleared.IsZero()) {
		at := lastCleared
		if at.IsZero() {
			at = lastEntry
		}
		set(5, at)
	}
	return ms
}

// kindRank orders events that share a second, newest first: effects above causes.
var kindRank = map[string]int{"milestone": 0, "stage": 1, "done": 2, "version": 3}

func history(latest path.Path, versions []path.Path, log []path.StudyEntry, stages []Stage, ms []Milestone) []Event {
	var ev []Event
	for i, v := range versions {
		var prev []path.Step
		if i+1 < len(versions) {
			prev = versions[i+1].Steps
		}
		d := path.Compare(prev, v.Steps)
		saved := 0
		for _, s := range v.Steps {
			saved += max(0, s.BaseMinutes-s.Minutes)
		}
		src := "rules"
		if v.Source == "ai" {
			src = "AI"
			if v.Provider != "" {
				src = fmt.Sprintf("AI (%s)", v.Provider)
			}
		}
		text := fmt.Sprintf("+%d −%d · saved %d min · %s", len(d.Added), len(d.Removed), saved, src)
		if i == len(versions)-1 {
			text = fmt.Sprintf("Path created · %d steps · %s", len(v.Steps), src)
		}
		ev = append(ev, Event{At: v.CreatedAt, Kind: "version", Version: v.Version, Text: text})
	}
	skill := map[string]int{}
	title := map[string]string{}
	for _, s := range latest.Steps {
		skill[s.Key] = s.SkillID
		title[s.Key] = s.Title
	}
	for _, e := range log {
		if e.Kind == path.StudyDone {
			t := title[e.Key]
			if t == "" {
				t = "Step done"
			}
			text := t
			if e.Minutes > 0 {
				text = fmt.Sprintf("%s · %d min", t, e.Minutes)
			}
			ev = append(ev, Event{At: e.At, Kind: "done", Text: text, Title: t, SkillID: skill[e.Key]})
		}
	}
	for _, st := range stages {
		if st.State == Cleared && !st.ClearedAt.IsZero() {
			ev = append(ev, Event{At: st.ClearedAt, Kind: "stage", Text: "Stage cleared", SkillID: st.SkillID})
		}
	}
	for _, m := range ms {
		if m.Achieved {
			ev = append(ev, Event{At: m.At, Kind: "milestone", Text: m.Title})
		}
	}
	kept := ev[:0]
	for _, e := range ev {
		if !e.At.IsZero() {
			kept = append(kept, e)
		}
	}
	ev = kept
	sort.SliceStable(ev, func(a, b int) bool {
		ta, tb := ev[a].At.Truncate(time.Second), ev[b].At.Truncate(time.Second)
		if !ta.Equal(tb) {
			return ta.After(tb)
		}
		return kindRank[ev[a].Kind] < kindRank[ev[b].Kind]
	})
	if len(ev) > historyCap {
		ev = ev[:historyCap]
	}
	return ev
}
