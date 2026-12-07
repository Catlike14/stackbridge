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
	// Today is the first session; it is empty when nothing is left to do.
	Today Session
	// Upcoming holds the sessions of the following days.
	Upcoming []Session
	// Finish is the date of the last session (today when there is none).
	Finish time.Time
	// MissedDays counts whole days without activity before today.
	MissedDays int
	// SlipDays counts days Finish is later than plannedFinish.
	SlipDays int
}

// Schedule packs the open, non-skipped steps into daily sessions of budget
// minutes (20 when budget <= 0), starting today in now's location. Steps are
// split across days when they exceed the remaining budget. Only the minutes
// not yet done (Minutes - DoneMinutes, never negative) are planned, and part
// numbers continue after PartsDone. MissedDays and
// SlipDays are 0 when lastActive or plannedFinish are zero. lastActive and
// plannedFinish (usually stored in UTC) are converted to now's location before
// taking calendar days, so all dates are compared in one zone.
func Schedule(steps []Step, budget int, lastActive, now, plannedFinish time.Time) Plan {
	if budget <= 0 {
		budget = DefaultBudget
	}
	today := calendarDay(now)
	var sessions []Session
	type loc struct{ session, item int }

	cur := Session{Date: today}
	flush := func() {
		sessions = append(sessions, cur)
		cur = Session{Date: today.AddDate(0, 0, len(sessions))}
	}
	type split struct {
		locs  []loc
		total int
	}
	var parts []split // item locations of each split step
	for _, s := range steps {
		left := max(0, s.Minutes-s.DoneMinutes)
		if s.Status != Todo || s.Mode == Skip || left <= 0 {
			continue
		}
		var locs []loc
		for left > 0 {
			n := min(left, budget-cur.Minutes)
			locs = append(locs, loc{len(sessions), len(cur.Items)})
			cur.Items = append(cur.Items, SessionItem{Key: s.Key, Title: s.Title, Minutes: n, Part: s.PartsDone + len(locs)})
			cur.Minutes += n
			left -= n
			if cur.Minutes == budget {
				flush()
			}
		}
		parts = append(parts, split{locs, s.PartsDone + len(locs)})
	}
	if len(cur.Items) > 0 {
		sessions = append(sessions, cur)
	}
	for _, p := range parts {
		for _, l := range p.locs {
			sessions[l.session].Items[l.item].Parts = p.total
		}
	}

	plan := Plan{Today: Session{Date: today}, Finish: today}
	if len(sessions) > 0 {
		plan.Today = sessions[0]
		plan.Upcoming = sessions[1:]
		plan.Finish = sessions[len(sessions)-1].Date
	}
	if !lastActive.IsZero() {
		plan.MissedDays = max(0, daysBetween(calendarDay(lastActive.In(now.Location())), today)-1)
	}
	if !plannedFinish.IsZero() {
		plan.SlipDays = max(0, daysBetween(calendarDay(plannedFinish.In(now.Location())), plan.Finish))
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
