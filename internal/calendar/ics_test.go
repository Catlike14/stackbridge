package calendar

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Catlike14/stackbridge/internal/path"
)

var stamp = time.Date(2026, 12, 7, 10, 30, 0, 0, time.UTC)

func day(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC) }

func TestICSGolden(t *testing.T) {
	sessions := []path.Session{
		{Date: day(7), Minutes: 60, Items: []path.SessionItem{
			{Key: "a", Title: "Go modules", Minutes: 40, Part: 1, Parts: 2},
			{Key: "b", Title: "Docker basics", Minutes: 20, Part: 1, Parts: 1},
		}},
		{Date: day(8), Minutes: 30, Items: []path.SessionItem{
			{Key: "a", Title: "Go modules", Minutes: 30, Part: 2, Parts: 2},
		}},
	}
	got := string(ICS("Ada", 7, sessions, "08:30", stamp))
	want := strings.Join([]string{
		"BEGIN:VCALENDAR",
		"VERSION:2.0",
		"PRODID:-//StackBridge//Journey//EN",
		"CALSCALE:GREGORIAN",
		"X-WR-CALNAME:StackBridge · Ada",
		"BEGIN:VEVENT",
		"UID:20261207-p7@stackbridge",
		"DTSTAMP:20261207T103000Z",
		"DTSTART:20261207T083000",
		"DURATION:PT60M",
		"SUMMARY:Study: Go modules (+1 more)",
		`DESCRIPTION:Go modules · part 1/2 · 40 min\nDocker basics · part 1/1 · `,
		" 20 min",
		"END:VEVENT",
		"BEGIN:VEVENT",
		"UID:20261208-p7@stackbridge",
		"DTSTAMP:20261207T103000Z",
		"DTSTART:20261208T083000",
		"DURATION:PT30M",
		"SUMMARY:Study: Go modules",
		`DESCRIPTION:Go modules · part 2/2 · 30 min`,
		"END:VEVENT",
		"END:VCALENDAR",
		"",
	}, "\r\n")
	if got != want {
		t.Errorf("got:\n%q\nwant:\n%q", got, want)
	}
}

func TestICSEscapesAndFolds(t *testing.T) {
	title := "a,b;c\\d\nnext" + strings.Repeat("é", 100)
	out := string(ICS("N", 1, []path.Session{{Date: day(7), Minutes: 10, Items: []path.SessionItem{
		{Title: title, Minutes: 10, Part: 1, Parts: 1},
	}}}, "09:05", stamp))
	if !strings.Contains(out, `a\,b\;c\\d\nnext`) {
		t.Errorf("escaping missing in %q", out)
	}
	if !strings.HasSuffix(out, "\r\n") {
		t.Error("no final CRLF")
	}
	if strings.Contains(strings.ReplaceAll(out, "\r\n", ""), "\n") || strings.Contains(strings.ReplaceAll(out, "\r\n", ""), "\r") {
		t.Error("bare CR or LF inside a line")
	}
	lines := strings.Split(strings.TrimSuffix(out, "\r\n"), "\r\n")
	for _, l := range lines {
		if len(l) > 75 {
			t.Errorf("line of %d octets: %q", len(l), l)
		}
		if !utf8.ValidString(l) {
			t.Errorf("invalid UTF-8 line: %q", l)
		}
	}
	// Unfolding restores the escaped summary.
	un := strings.ReplaceAll(out, "\r\n ", "")
	if !strings.Contains(un, `SUMMARY:Study: a\,b\;c\\d\nnext`+strings.Repeat("é", 100)) {
		t.Error("unfolded summary differs")
	}
}

func TestICSInvalidUTF8Terminates(t *testing.T) {
	bad := strings.Repeat("\x80", 200)
	done := make(chan string, 1)
	go func() {
		done <- string(ICS(bad, 1, []path.Session{{Date: day(7), Minutes: 5, Items: []path.SessionItem{
			{Title: bad, Minutes: 5, Part: 1, Parts: 1},
		}}}, "08:30", stamp))
	}()
	select {
	case out := <-done:
		for _, l := range strings.Split(strings.TrimSuffix(out, "\r\n"), "\r\n") {
			if len(l) > 75 || !utf8.ValidString(l) {
				t.Fatalf("bad line %q", l)
			}
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ICS did not terminate on invalid UTF-8")
	}
}

func TestICSEmptyPlan(t *testing.T) {
	got := string(ICS("Ada", 1, nil, "08:30", stamp))
	if strings.Contains(got, "VEVENT") || !strings.HasPrefix(got, "BEGIN:VCALENDAR\r\n") || !strings.HasSuffix(got, "END:VCALENDAR\r\n") {
		t.Errorf("got %q", got)
	}
}

func TestICSLimitsSessions(t *testing.T) {
	var ss []path.Session
	for i := range 80 {
		ss = append(ss, path.Session{Date: day(1).AddDate(0, 0, i), Minutes: 5, Items: []path.SessionItem{{Title: "x", Minutes: 5, Part: 1, Parts: 1}}})
	}
	if n := strings.Count(string(ICS("A", 1, ss, "08:30", stamp)), "BEGIN:VEVENT"); n != MaxSessions {
		t.Errorf("events = %d, want %d", n, MaxSessions)
	}
}

func TestICSBadStudyTimeFallsBack(t *testing.T) {
	out := string(ICS("A", 1, []path.Session{{Date: day(7), Minutes: 5, Items: []path.SessionItem{{Title: "x", Minutes: 5, Part: 1, Parts: 1}}}}, "bogus", stamp))
	if !strings.Contains(out, "DTSTART:20261207T083000\r\n") {
		t.Errorf("got %q", out)
	}
}
