package qr

import (
	"strings"
	"testing"
)

func TestEncode(t *testing.T) {
	for _, tc := range []struct {
		text string
		size int
	}{{"A", 21}, {"https://mac.tail1234.ts.net/pair?code=ABCD-EFGH", 33}, {strings.Repeat("y", 200), 57}} {
		c, err := Encode(tc.text)
		if err != nil || c.Size != tc.size {
			t.Fatalf("%q: size %d err %v, want %d", tc.text, c.Size, err, tc.size)
		}
		// The three finder patterns: dark 7x7 ring with a dark 3x3 centre.
		for _, o := range [][2]int{{0, 0}, {c.Size - 7, 0}, {0, c.Size - 7}} {
			for i := 0; i < 7; i++ {
				if !c.Modules[o[1]][o[0]+i] || !c.Modules[o[1]+6][o[0]+i] || !c.Modules[o[1]+3][o[0]+3] || c.Modules[o[1]+1][o[0]+1] {
					t.Fatalf("%q: finder at %v is wrong", tc.text, o)
				}
			}
		}
	}
	if _, err := Encode(strings.Repeat("z", 300)); err != ErrTooLong {
		t.Fatalf("too long: %v", err)
	}
	svg := mustSVG(t, "hi")
	if !strings.HasPrefix(svg, "<svg") || !strings.Contains(svg, `viewBox="0 0 29 29"`) {
		t.Fatalf("svg %s", svg[:80])
	}
}

func mustSVG(t *testing.T, s string) string {
	c, err := Encode(s)
	if err != nil {
		t.Fatal(err)
	}
	return c.SVG(4, "#000", "#fff")
}
