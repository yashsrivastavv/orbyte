package limits

import (
	"testing"
	"time"
)

func TestHit(t *testing.T) {
	ist, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		t.Skip("no time zones here")
	}
	now := time.Date(2026, 12, 30, 14, 0, 0, 0, ist)
	at := func(day, h, m int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, ist) }
	for text, want := range map[string]time.Time{
		"You've hit your session limit · resets 3:45pm (Asia/Kolkata)":                     at(30, 15, 45),
		"  ⎿  You’ve hit your 5-hour limit · resets 3pm":                                   at(30, 15, 0),
		"You've hit your limit · resets 1am":                                               at(31, 1, 0),
		"You've hit your limit · resets 1:45pm":                                            at(30, 13, 45), // passed 15 minutes ago
		"You've hit your weekly limit · resets Jan 2 at 7pm (Asia/Kolkata)":                time.Date(2027, 1, 2, 19, 0, 0, 0, ist),
		"You've hit your weekly limit · resets Jan 2, 7pm":                                 time.Date(2027, 1, 2, 19, 0, 0, 0, ist),
		"You've hit your weekly limit · resets Fri 12:00 AM":                               time.Date(2027, 1, 1, 0, 0, 0, 0, ist),
		"You've hit your session limit · resets 9:30am (UTC)":                              at(30, 15, 0),
		"Usage limit reached · limit resets 3:45pm":                                        at(30, 15, 45),
		"■ You've hit your usage limit. Upgrade to Pro or try again in 2 hours 5 minutes.": at(30, 16, 5),
		"You've hit your usage limit. Try again at 15:45.":                                 at(30, 15, 45),
		"You've hit your usage limit. Try again at Jan 5th, 2027 3:45 PM.":                 time.Date(2027, 1, 5, 15, 45, 0, 0, ist),
		"You've hit your usage limit.":                                                     {},
	} {
		got, ok := Hit(text, now)
		if !ok || !got.Equal(want) {
			t.Errorf("%q: %v %v, want %v", text, ok, got, want)
		}
	}
	for _, text := range []string{
		"", "Approaching usage limit · resets at 7pm",
		"Usage limit reached · wrapping up · limit resets 3:45pm · clau.de/wrap-up",
		"You've hit your monthly spend limit · /usage-credits to raise it",
		"The test checks that “You've hit your session limit” is shown",
		"API Error: Rate limit reached", "Fast limit reached, fast mode paused · resets in 5m",
	} {
		if _, ok := Hit(text, now); ok {
			t.Errorf("%q counted as a limit", text)
		}
	}
}
