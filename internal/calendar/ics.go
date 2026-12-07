// Package calendar renders a study plan as an iCalendar (RFC 5545) feed.
package calendar

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Catlike14/stackbridge/internal/path"
	"github.com/Catlike14/stackbridge/internal/profile"
)

// MaxSessions caps the number of events in a feed.
const MaxSessions = 60

// maxLine is the folding limit in octets, excluding the CRLF.
const maxLine = 75

// ICS renders the sessions as a VCALENDAR with one floating-time event per
// session at studyTime (HH:MM; an invalid value means the default). Sessions
// with no items or minutes are skipped and at most MaxSessions are written.
func ICS(name string, profileID int64, sessions []path.Session, studyTime string, stamp time.Time) []byte {
	hh, mm := parseClock(studyTime)
	var b strings.Builder
	line := func(s string) { writeFolded(&b, s) }
	line("BEGIN:VCALENDAR")
	line("VERSION:2.0")
	line("PRODID:-//StackBridge//Journey//EN")
	line("CALSCALE:GREGORIAN")
	line("X-WR-CALNAME:" + escape("StackBridge · "+name))
	n := 0
	for _, s := range sessions {
		if n == MaxSessions {
			break
		}
		if len(s.Items) == 0 || s.Minutes <= 0 {
			continue
		}
		n++
		d := s.Date.Format("20060102")
		summary := "Study: " + s.Items[0].Title
		if more := len(s.Items) - 1; more > 0 {
			summary += fmt.Sprintf(" (+%d more)", more)
		}
		desc := make([]string, len(s.Items))
		for i, it := range s.Items {
			desc[i] = escape(fmt.Sprintf("%s · part %d/%d · %d min", it.Title, it.Part, it.Parts, it.Minutes))
		}
		line("BEGIN:VEVENT")
		line(fmt.Sprintf("UID:%s-p%d@stackbridge", d, profileID))
		line("DTSTAMP:" + stamp.UTC().Format("20060102T150405Z"))
		line(fmt.Sprintf("DTSTART:%sT%02d%02d00", d, hh, mm))
		line(fmt.Sprintf("DURATION:PT%dM", s.Minutes))
		line("SUMMARY:" + escape(summary))
		line("DESCRIPTION:" + strings.Join(desc, `\n`))
		line("END:VEVENT")
	}
	line("END:VCALENDAR")
	return []byte(b.String())
}

func parseClock(s string) (h, m int) {
	if _, err := fmt.Sscanf(s, "%02d:%02d", &h, &m); err != nil || len(s) != 5 || h > 23 || m > 59 || h < 0 || m < 0 {
		_, _ = fmt.Sscanf(profile.DefaultStudyTime, "%02d:%02d", &h, &m)
	}
	return h, m
}

// escape applies the RFC 5545 section 3.3.11 TEXT escaping.
func escape(s string) string {
	// Invalid UTF-8 can't be folded on rune boundaries; replace it first.
	s = strings.ToValidUTF8(s, "\uFFFD")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\n", `\n`).Replace(s)
}

// writeFolded writes s as content lines of at most maxLine octets, folding
// on rune boundaries; continuation lines start with one space.
func writeFolded(b *strings.Builder, s string) {
	limit := maxLine
	for len(s) > limit {
		cut := limit
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		if cut == 0 {
			// No rune start within the limit (invalid input): cut after one
			// rune so the loop always advances.
			_, cut = utf8.DecodeRuneInString(s)
		}
		b.WriteString(s[:cut])
		b.WriteString("\r\n ")
		s = s[cut:]
		limit = maxLine - 1
	}
	b.WriteString(s)
	b.WriteString("\r\n")
}
