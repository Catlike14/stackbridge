package path_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/Catlike14/stackbridge/internal/path"
)

func openStep(key string, minutes int) path.Step {
	return path.Step{Key: key, Title: key, Minutes: minutes, Mode: path.Full, Status: path.Todo}
}

func TestScheduleSplitsLongStep(t *testing.T) {
	now := time.Date(2026, 12, 7, 15, 30, 0, 0, time.UTC)
	tests := []struct {
		name   string
		steps  []path.Step
		budget int
		want   [][]path.SessionItem
	}{
		{
			name:   "single long step",
			steps:  []path.Step{openStep("a", 50)},
			budget: 20,
			want: [][]path.SessionItem{
				{{Key: "a", Title: "a", Minutes: 20, Part: 1, Parts: 3}},
				{{Key: "a", Title: "a", Minutes: 20, Part: 2, Parts: 3}},
				{{Key: "a", Title: "a", Minutes: 10, Part: 3, Parts: 3}},
			},
		},
		{
			name:   "short step then long step fills the session",
			steps:  []path.Step{openStep("a", 15), openStep("b", 30)},
			budget: 20,
			want: [][]path.SessionItem{
				{{Key: "a", Title: "a", Minutes: 15, Part: 1, Parts: 1}, {Key: "b", Title: "b", Minutes: 5, Part: 1, Parts: 3}},
				{{Key: "b", Title: "b", Minutes: 20, Part: 2, Parts: 3}},
				{{Key: "b", Title: "b", Minutes: 5, Part: 3, Parts: 3}},
			},
		},
		{
			name: "non-open steps are ignored and zero budget defaults to 20",
			steps: []path.Step{
				{Key: "s", Minutes: 30, Mode: path.Skip, Status: path.Todo},
				{Key: "d", Minutes: 30, Mode: path.Full, Status: path.Done},
				openStep("a", 20),
			},
			budget: 0,
			want:   [][]path.SessionItem{{{Key: "a", Title: "a", Minutes: 20, Part: 1, Parts: 1}}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := path.Schedule(tc.steps, tc.budget, time.Time{}, now, time.Time{})
			sessions := append([]path.Session{got.Today}, got.Upcoming...)
			if len(sessions) != len(tc.want) {
				t.Fatalf("sessions = %d, want %d: %+v", len(sessions), len(tc.want), sessions)
			}
			for i, s := range sessions {
				if !reflect.DeepEqual(s.Items, tc.want[i]) {
					t.Errorf("session %d items = %+v, want %+v", i, s.Items, tc.want[i])
				}
				wantDate := time.Date(2026, 12, 7+i, 0, 0, 0, 0, time.UTC)
				if !s.Date.Equal(wantDate) {
					t.Errorf("session %d date = %v, want %v", i, s.Date, wantDate)
				}
			}
			last := sessions[len(sessions)-1].Date
			if !got.Finish.Equal(last) {
				t.Errorf("Finish = %v, want %v", got.Finish, last)
			}
		})
	}
}

func TestScheduleMissedDays(t *testing.T) {
	now := time.Date(2026, 12, 7, 23, 0, 0, 0, time.UTC)
	steps := []path.Step{openStep("a", 20)}
	tests := []struct {
		name                string
		lastActive, planned time.Time
		missed, slip        int
	}{
		{"three days ago, nothing done", now.AddDate(0, 0, -3), now.AddDate(0, 0, -2), 2, 2},
		{"yesterday", now.AddDate(0, 0, -1), now, 0, 0},
		{"today", now, now.AddDate(0, 0, 1), 0, 0},
		{"zero lastActive and plannedFinish", time.Time{}, time.Time{}, 0, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := path.Schedule(steps, 20, tc.lastActive, now, tc.planned)
			if got.MissedDays != tc.missed || got.SlipDays != tc.slip {
				t.Errorf("MissedDays, SlipDays = %d, %d, want %d, %d", got.MissedDays, got.SlipDays, tc.missed, tc.slip)
			}
		})
	}
}

func TestScheduleEmpty(t *testing.T) {
	loc := time.FixedZone("x", 2*3600)
	now := time.Date(2026, 12, 7, 15, 0, 0, 0, loc)
	got := path.Schedule(nil, 20, time.Time{}, now, time.Time{})
	today := time.Date(2026, 12, 7, 0, 0, 0, 0, loc)
	if !got.Today.Date.Equal(today) || got.Today.Minutes != 0 || len(got.Today.Items) != 0 {
		t.Errorf("Today = %+v, want empty session on %v", got.Today, today)
	}
	if len(got.Upcoming) != 0 || !got.Finish.Equal(today) {
		t.Errorf("Upcoming = %v, Finish = %v", got.Upcoming, got.Finish)
	}
}

func TestScheduleMissedDaysMixedZones(t *testing.T) {
	plus2 := time.FixedZone("UTC+2", 2*3600)
	// 23:30 UTC on the 6th is 01:30 on the 7th in UTC+2, the same calendar day as now.
	lastActive := time.Date(2026, 12, 6, 23, 30, 0, 0, time.UTC)
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, plus2)
	plan := path.Schedule([]path.Step{openStep("a", 20)}, 20, lastActive, now, time.Time{})
	if plan.MissedDays != 0 {
		t.Errorf("MissedDays = %d, want 0", plan.MissedDays)
	}
	// planned finish stored as local midnight of the 8th (22:00 UTC on the 7th): no slip.
	planned := time.Date(2026, 12, 7, 22, 0, 0, 0, time.UTC)
	plan = path.Schedule([]path.Step{openStep("a", 40)}, 20, lastActive, now, planned)
	if plan.SlipDays != 0 {
		t.Errorf("SlipDays = %d, want 0 (finish %v)", plan.SlipDays, plan.Finish)
	}
}

func TestScheduleUsesProgress(t *testing.T) {
	now := time.Date(2026, 12, 7, 15, 30, 0, 0, time.UTC)
	st := openStep("a", 45)
	st.DoneMinutes, st.PartsDone = 20, 1
	got := path.Schedule([]path.Step{st}, 20, time.Time{}, now, time.Time{})
	want := []path.SessionItem{{Key: "a", Title: "a", Minutes: 20, Part: 2, Parts: 3}}
	if !reflect.DeepEqual(got.Today.Items, want) {
		t.Errorf("today = %+v, want %+v", got.Today.Items, want)
	}
	wantNext := []path.SessionItem{{Key: "a", Title: "a", Minutes: 5, Part: 3, Parts: 3}}
	if len(got.Upcoming) != 1 || !reflect.DeepEqual(got.Upcoming[0].Items, wantNext) {
		t.Errorf("upcoming = %+v, want %+v", got.Upcoming, wantNext)
	}
}

func TestScheduleClampsProgress(t *testing.T) {
	now := time.Date(2026, 12, 7, 15, 30, 0, 0, time.UTC)
	st := openStep("a", 45)
	st.DoneMinutes, st.PartsDone = 60, 3
	got := path.Schedule([]path.Step{st}, 20, time.Time{}, now, time.Time{})
	if len(got.Today.Items) != 0 || len(got.Upcoming) != 0 || got.Today.Minutes != 0 {
		t.Errorf("plan = %+v, want nothing scheduled", got)
	}
}
