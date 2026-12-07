package path

import "time"

// DefaultBudget is the daily study budget in minutes used when none is given.
const DefaultBudget = 20

// SessionItem is a slice of one step scheduled in a session. A step that does
// not fit the remaining budget is split into Parts items, numbered from 1.
type SessionItem struct {
	Key, Title  string
	Minutes     int
	Part, Parts int
}

// Session is the work planned for one calendar day.
type Session struct {
	Date    time.Time
	Minutes int
	Items   []SessionItem
}

// Plan is the daily schedule of the open steps of a path.
type Plan struct {
	// Today is the first session; it is empty when nothing is left to do
	// today.
	Today Session
	// Upcoming holds the sessions of the following days, at most MaxUpcoming.
	Upcoming []Session
	// Finish is the date of the last session (today when there is none).
	Finish time.Time
	// MissedDays counts whole days without activity before today.
	MissedDays int
	// SlipDays counts days Finish is later than plannedFinish.
	SlipDays int
}

// MaxUpcoming bounds the sessions kept in Plan.Upcoming, so a huge path does
// not allocate one session per day; Plan.Finish still covers the whole path.
const MaxUpcoming = 366

// ScheduleInput is what ScheduleWith plans from.
type ScheduleInput struct {
	// Steps are planned in order; only open, non-skipped steps with minutes
	// left (Step.Left) are scheduled.
	Steps []Step
	// Budget is the daily study budget in minutes (DefaultBudget when <= 0).
	Budget int
	// LastActive is the latest activity; zero leaves MissedDays at 0.
	LastActive time.Time
	// Now fixes today and the location of every calendar day.
	Now time.Time
	// PlannedFinish is the finish date planned when the path was saved; zero
	// leaves SlipDays at 0.
	PlannedFinish time.Time
	// StudiedToday is the minutes already studied today. Today's session gets
	// only what is left of the budget; when nothing is left, Today is empty
	// and planning starts tomorrow.
	StudiedToday int
}

// Schedule is ScheduleWith with nothing studied today yet.
func Schedule(steps []Step, budget int, lastActive, now, plannedFinish time.Time) Plan {
	return ScheduleWith(ScheduleInput{
		Steps: steps, Budget: budget, LastActive: lastActive, Now: now, PlannedFinish: plannedFinish,
	})
}

// ScheduleWith packs the open steps into daily sessions of Budget minutes,
// starting today in Now's location with the budget left after StudiedToday.
// Steps are split across days when they exceed the remaining budget; part
// numbers continue after PartsDone. Sessions are packed contiguously, so
// Finish is computed from the total minutes, and at most MaxUpcoming
// upcoming sessions are built. LastActive and PlannedFinish (usually stored
// in UTC) are converted to Now's location before taking calendar days, so all
// dates are compared in one zone.
func ScheduleWith(in ScheduleInput) Plan {
	budget := in.Budget
	if budget <= 0 {
		budget = DefaultBudget
	}
	today := calendarDay(in.Now)
	// Day d covers the minutes [d*budget, (d+1)*budget) of a running clock
	// that starts today after the minutes already studied.
	pos := min(max(0, in.StudiedToday), budget)
	start := pos
	sessions := []Session{{Date: today}}
	for _, s := range in.Steps {
		left := s.Left()
		if s.Status != Todo || s.Mode == Skip || left <= 0 {
			continue
		}
		end := pos + left
		first, last := pos/budget, (end-1)/budget
		parts := s.PartsDone + last - first + 1
		for d := first; d <= min(last, MaxUpcoming); d++ {
			for len(sessions) <= d {
				sessions = append(sessions, Session{Date: today.AddDate(0, 0, len(sessions))})
			}
			n := min(end, (d+1)*budget) - max(pos, d*budget)
			sessions[d].Items = append(sessions[d].Items, SessionItem{
				Key: s.Key, Title: s.Title, Minutes: n, Part: s.PartsDone + d - first + 1, Parts: parts,
			})
			sessions[d].Minutes += n
		}
		pos = end
	}

	plan := Plan{Today: sessions[0], Upcoming: sessions[1:], Finish: today}
	if pos > start {
		plan.Finish = today.AddDate(0, 0, (pos-1)/budget)
	}
	if !in.LastActive.IsZero() {
		plan.MissedDays = max(0, daysBetween(calendarDay(in.LastActive.In(in.Now.Location())), today)-1)
	}
	if !in.PlannedFinish.IsZero() {
		plan.SlipDays = max(0, daysBetween(calendarDay(in.PlannedFinish.In(in.Now.Location())), plan.Finish))
	}
	return plan
}

// calendarDay truncates t to midnight of its calendar date in its location.
func calendarDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

// daysBetween returns the number of calendar days from a to b, robust to DST.
func daysBetween(a, b time.Time) int {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	ua := time.Date(ay, am, ad, 0, 0, 0, 0, time.UTC)
	ub := time.Date(by, bm, bd, 0, 0, 0, 0, time.UTC)
	return int(ub.Sub(ua).Hours() / 24)
}
