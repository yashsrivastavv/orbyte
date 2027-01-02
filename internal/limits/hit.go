package limits

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	// What Claude Code and Codex print when the plan's limit stops a turn:
	// "You've hit your session limit · resets 3:45pm (Asia/Kolkata)",
	// "Usage limit reached · limit resets 3:45pm",
	// "You've hit your usage limit … try again in 2 hours 5 minutes".
	hitRE = regexp.MustCompile(`(?i)^(you(’|'|')?ve hit your [\w .'’-]{0,40}limit|(claude )?(usage|session|weekly|5-hour) limit reached)`)
	// Not limits that reset with time, and the extra time Claude Code gives
	// an agent to wrap up (it is still working then).
	notHitRE = regexp.MustCompile(`(?i)spend limit|out of usage credits|wrapping up|fast limit`)

	atRE = regexp.MustCompile(`(?i)(?:resets?|again)\s+(?:at\s+|on\s+)?` +
		`(?:(mon|tue|wed|thu|fri|sat|sun)[a-z]*,?\s+(?:at\s+)?)?` +
		`(?:(jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]*\.?\s+(\d{1,2})(?:st|nd|rd|th)?(?:,?\s+(\d{4}))?,?\s+(?:at\s+)?)?` +
		`(\d{1,2})(?::(\d{2}))?\s*(am|pm)?\b(?:\s*\(([A-Za-z_+\-/0-9]+)\))?`)
	inRE   = regexp.MustCompile(`(?i)(?:resets?|again)\s+in\s+((?:(?:about\s+)?\d+\s*(?:days?|d|hours?|hrs?|hr|h|minutes?|mins?|min|m|seconds?|secs?|sec|s)\b[\s,and]*)+)`)
	partRE = regexp.MustCompile(`(?i)(\d+)\s*([dhms])`)
)

// Hit reports whether text (an agent's error message, or a line of its
// screen) says the plan's usage limit stopped it, and when it resets (zero
// when the text does not say).
func Hit(text string, now time.Time) (resets time.Time, ok bool) {
	line := ""
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimLeft(l, " \t│┃|⎿└●○⚠■✗×•*-!>")
		if hitRE.MatchString(l) && !notHitRE.MatchString(l) {
			line = l
			break
		}
	}
	if line == "" {
		return time.Time{}, false
	}
	return ResetTime(line, now), true
}

// ResetTime reads "resets 3:45pm", "resets May 28 at 7pm (Asia/Kolkata)",
// "again in 2h 5m" from text; zero when there is none.
func ResetTime(text string, now time.Time) time.Time {
	if m := inRE.FindStringSubmatch(text); m != nil {
		var d time.Duration
		for _, p := range partRE.FindAllStringSubmatch(m[1], -1) {
			n, _ := strconv.Atoi(p[1])
			d += time.Duration(n) * map[string]time.Duration{"d": 24 * time.Hour, "h": time.Hour, "m": time.Minute, "s": time.Second}[strings.ToLower(p[2])]
		}
		if d > 0 {
			return now.Add(d)
		}
	}
	m := atRE.FindStringSubmatch(text)
	if m == nil || (m[6] == "" && m[7] == "") { // a bare number is not a time
		return time.Time{}
	}
	loc := now.Location()
	if m[8] != "" {
		if l, err := time.LoadLocation(m[8]); err == nil {
			loc = l
		}
	}
	here := now.In(loc)
	hour, _ := strconv.Atoi(m[5])
	minute, _ := strconv.Atoi(m[6])
	switch strings.ToLower(m[7]) {
	case "pm":
		if hour < 12 {
			hour += 12
		}
	case "am":
		if hour == 12 {
			hour = 0
		}
	}
	if hour > 23 || minute > 59 {
		return time.Time{}
	}
	year, month, day := here.Date()
	if m[2] != "" {
		month = time.Month(strings.Index("janfebmaraprmayjunjulaugsepoctnovdec", strings.ToLower(m[2]))/3 + 1)
		day, _ = strconv.Atoi(m[3])
		if m[4] != "" {
			year, _ = strconv.Atoi(m[4])
		}
		t := time.Date(year, month, day, hour, minute, 0, 0, loc)
		if m[4] == "" && t.Before(here.AddDate(0, -6, 0)) { // read in December for January
			t = t.AddDate(1, 0, 0)
		}
		return t
	}
	t := time.Date(year, month, day, hour, minute, 0, 0, loc)
	if m[1] != "" {
		want := strings.Index("sunmontuewedthufrisat", strings.ToLower(m[1])) / 3
		t = t.AddDate(0, 0, (want-int(t.Weekday())+7)%7)
		if t.Before(here.Add(-30 * time.Minute)) {
			t = t.AddDate(0, 0, 7)
		}
		return t
	}
	// A time of day: the next one, unless it passed only just now.
	if t.Before(here.Add(-30 * time.Minute)) {
		t = t.AddDate(0, 0, 1)
	}
	return t
}

// Full is when the windows that are used up have all reset; zero when none is.
func (l *Limits) Full() time.Time {
	var t time.Time
	if l == nil {
		return t
	}
	for _, w := range []*Window{l.FiveHour, l.Week} {
		if w != nil && w.UsedPercent >= 99.5 && w.ResetsAt.After(t) {
			t = w.ResetsAt
		}
	}
	return t
}
