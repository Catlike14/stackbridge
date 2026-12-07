package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Catlike14/stackbridge/internal/journey"
)

// kindCelebrate is the notice class of a stage or milestone celebration.
const kindCelebrate = "celebrate"

// celebrate runs act and turns the stages and milestones it unlocked into a
// celebration notice (empty when it unlocked nothing).
func (s *server) celebrate(ctx context.Context, id int64, act func() error) (outcome, error) {
	lines, err := s.svc.Celebrate(ctx, id, act)
	if err != nil || len(lines) == 0 {
		return outcome{}, err
	}
	return outcome{notice: strings.Join(lines, " · "), kind: kindCelebrate}, nil
}

// studied formats minutes studied as "6h 20m".
func studied(n int) string {
	switch {
	case n >= 60 && n%60 == 0:
		return fmt.Sprintf("%dh", n/60)
	case n >= 60:
		return fmt.Sprintf("%dh %dm", n/60, n%60)
	}
	return fmt.Sprintf("%dm", n)
}

func stagesCleared(j journey.Journey) int {
	n := 0
	for _, st := range j.Stages {
		if st.State == journey.Cleared {
			n++
		}
	}
	return n
}

func milestonesAchieved(j journey.Journey) int {
	n := 0
	for _, m := range j.Milestones {
		if m.Achieved {
			n++
		}
	}
	return n
}

// milestoneInfo is the icon and how-to hint of a milestone.
var milestoneInfo = map[string][2]string{
	"first-step":  {"👣", "Complete your first part or step"},
	"streak-3":    {"🔥", "Study 3 days in a row"},
	"streak-7":    {"⚡", "Study 7 days in a row"},
	"first-stage": {"🗺", "Finish every step of one skill"},
	"halfway":     {"⛰️", "Study half of your path's minutes"},
	"finish":      {"🏁", "Clear every stage"},
}

// eventLabels is the screen-reader text of an event icon.
var eventLabels = map[string]string{"version": "Path", "done": "Done", "stage": "Stage", "milestone": "Milestone"}

var eventIcons = map[string]string{"version": "🧭", "done": "✓", "stage": "🎉", "milestone": "🏅"}

type stageView struct {
	journey.Stage
	Skill string
	// Title is "<Skill> → <target level>".
	Title string
	// Cleared is the date the stage was cleared, e.g. "Mon 7 Dec".
	Cleared string
	// Left is the minutes still to study in the stage.
	Left int
}

type milestoneView struct {
	journey.Milestone
	Icon, Hint, Date string
}

type eventView struct {
	Icon, Label, Text, Time string
	// Sub is a muted suffix (the skill of a done step).
	Sub string
}

type dayView struct {
	Label  string
	Events []eventView
}

type journeyView struct {
	base
	ProfileID int64
	HasPath   bool
	Journey   journey.Journey
	Stages    []stageView
	Finish    string
	// AllClear is true when every stage is cleared.
	AllClear   bool
	Milestones []milestoneView
	Days       []dayView
}

func (s *server) journeyPage(w http.ResponseWriter, r *http.Request) {
	id, err := profileID(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ctx := r.Context()
	d, err := s.svc.Dashboard(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	j, err := s.svc.Journey(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v := journeyView{base: s.base("Journey · " + d.Profile.Name), ProfileID: id, HasPath: d.HasPath, Journey: j}
	if s.opts.Demo && d.ClockOffset > 0 {
		v.Simulated = d.Today.Format("Mon 2 Jan")
	}
	loc := d.Today.Location()
	for _, st := range j.Stages {
		sv := stageView{Stage: st, Skill: s.skillName(st.SkillID), Left: max(0, st.Minutes-st.MinutesDone)}
		sv.Title = sv.Skill + " → " + levelName(st.Target)
		if !st.ClearedAt.IsZero() {
			sv.Cleared = dayMonth(st.ClearedAt.In(loc))
		}
		v.Stages = append(v.Stages, sv)
	}
	v.AllClear = len(j.Stages) > 0 && stagesCleared(j) == len(j.Stages)
	if !d.Plan.Finish.IsZero() {
		v.Finish = dayMonth(d.Plan.Finish)
	}
	for _, m := range j.Milestones {
		info := milestoneInfo[m.ID]
		mv := milestoneView{Milestone: m, Icon: info[0], Hint: info[1]}
		if m.Achieved {
			mv.Date = dayMonth(m.At.In(loc))
		}
		v.Milestones = append(v.Milestones, mv)
	}
	v.Days = s.historyDays(j.History, d.Today)
	s.draw(w, r, http.StatusOK, "journey", v)
}

func (s *server) skillName(id int) string {
	if sk, ok := s.svc.Graph.Skill(id); ok {
		return sk.Name
	}
	return fmt.Sprintf("skill %d", id)
}

func dayMonth(t time.Time) string { return t.Format("Mon 2 Jan") }

// historyDays groups events (newest first) by calendar day in today's zone.
func (s *server) historyDays(events []journey.Event, today time.Time) []dayView {
	loc := today.Location()
	y, m, d := today.Date()
	midnight := time.Date(y, m, d, 0, 0, 0, 0, loc)
	var days []dayView
	last := ""
	for _, e := range events {
		at := e.At.In(loc)
		label := dayMonth(at)
		switch {
		case !at.Before(midnight):
			label = "Today"
		case !at.Before(midnight.AddDate(0, 0, -1)):
			label = "Yesterday"
		}
		if label != last || len(days) == 0 {
			days = append(days, dayView{Label: label})
			last = label
		}
		ev := eventView{Icon: eventIcons[e.Kind], Label: eventLabels[e.Kind], Text: e.Text, Time: at.Format("15:04")}
		if e.SkillID != 0 {
			name := s.skillName(e.SkillID)
			switch e.Kind {
			case "stage":
				ev.Text = "Stage cleared: " + name
			case "done":
				ev.Sub = name
			}
		}
		if e.Kind == "version" {
			ev.Text = fmt.Sprintf("v%d · %s", e.Version, e.Text)
		}
		days[len(days)-1].Events = append(days[len(days)-1].Events, ev)
	}
	return days
}
