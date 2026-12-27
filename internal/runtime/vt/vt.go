// Package vt is a small terminal: it takes what a program writes to its
// terminal and keeps the screen that results, with scrollback. Orbyte's own
// terminal host (internal/runtime/ptyhost) uses it where tmux is not
// available, to answer "what is on the agent's screen?".
//
// It covers what full-screen programs such as Claude Code draw with: cursor
// movement, erasing, scroll regions, inserting and deleting, the alternate
// screen, colours, and wide characters. Its tests compare it with tmux.
package vt

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// Style is how a character is drawn. Colours are SGR parameters without the
// leading 3 or 4 ("1", "8;5;240", "8;2;1;2;3"); "" is the default.
type Style struct {
	Fg, Bg                                               string
	Bold, Dim, Italic, Underline, Blink, Reverse, Strike bool
}

type cell struct {
	r     rune // 0: never written, drawn as a space
	comb  string
	style Style
	cont  bool // the right half of a wide character
}

type line struct {
	cells []cell
	wrap  bool // the text goes on in the next line
}

type cursor struct {
	x, y    int
	style   Style
	pending bool // at the right edge: the next character wraps first
	origin  bool
	g1      bool // line drawing characters
}

// Term is one terminal. It is not safe for concurrent use.
type Term struct {
	w, h        int
	main, alt   []line
	scr         *[]line
	scroll      []line
	maxScroll   int
	cur, saved  cursor
	savedMain   cursor
	top, bottom int // scroll region, inclusive
	noWrap      bool
	insert      bool
	last        rune
	tabs        map[int]bool

	// BracketedPaste is on when the program asked for pastes to be marked.
	BracketedPaste bool
	// AppCursor is on when the program wants arrow keys as ESC O A.
	AppCursor    bool
	hideCursor   bool
	mouse        map[string]bool
	graphics     [2]bool // G0, G1 designated as line drawing
	shiftOut     bool
	Title        string
	Reply        func([]byte) // answers to the program's questions; may be nil
	state        int
	params       []byte
	inter        []byte
	osc          []byte
	utf          []byte
	oscEsc       bool
	stringIgnore bool
}

const (
	ground = iota
	escape
	csi
	oscState
	escInter
)

// New is a terminal of w columns and h rows that keeps up to maxScroll lines
// that scrolled off the top.
func New(w, h, maxScroll int) *Term {
	t := &Term{w: w, h: h, maxScroll: maxScroll, mouse: map[string]bool{}}
	t.main, t.alt = blank(w, h), blank(w, h)
	t.reset()
	return t
}

func blank(w, h int) []line {
	l := make([]line, h)
	for i := range l {
		l[i].cells = make([]cell, w)
	}
	return l
}

func (t *Term) reset() {
	t.main, t.alt = blank(t.w, t.h), blank(t.w, t.h)
	t.scr = &t.main
	t.cur, t.saved, t.savedMain = cursor{}, cursor{}, cursor{}
	t.top, t.bottom = 0, t.h-1
	t.noWrap, t.insert, t.BracketedPaste, t.AppCursor, t.hideCursor, t.shiftOut = false, false, false, false, false, false
	t.graphics = [2]bool{}
	t.mouse = map[string]bool{}
	t.resetTabs()
}

func (t *Term) resetTabs() {
	t.tabs = map[int]bool{}
	for i := 8; i < 1000; i += 8 {
		t.tabs[i] = true
	}
}

// Size is the terminal's columns and rows.
func (t *Term) Size() (w, h int) { return t.w, t.h }

// Resize changes the size. Text is cut or padded, not re-wrapped: the
// program redraws itself when told its new size.
func (t *Term) Resize(w, h int) {
	if w < 1 || h < 1 || w == t.w && h == t.h {
		return
	}
	fit := func(ls []line, scrolls bool) []line {
		for len(ls) > h {
			// Rows below the cursor go first, then the top scrolls away.
			if len(ls)-1 > t.cur.y {
				ls = ls[:len(ls)-1]
				continue
			}
			if scrolls {
				t.pushScroll(ls[0])
			}
			ls = ls[1:]
			t.cur.y--
		}
		for len(ls) < h {
			ls = append(ls, line{cells: make([]cell, w)})
		}
		for i := range ls {
			c := ls[i].cells
			if len(c) > w {
				c = c[:w]
			}
			for len(c) < w {
				c = append(c, cell{})
			}
			ls[i].cells = c
		}
		return ls
	}
	onAlt := t.scr == &t.alt
	if onAlt {
		t.alt = fit(t.alt, false)
		y := t.cur.y
		t.cur.y = t.savedMain.y
		t.main = fit(t.main, true)
		t.savedMain.y = clamp(t.cur.y, 0, h-1)
		t.cur.y = y
	} else {
		t.main = fit(t.main, true)
		t.alt = blank(w, h)
	}
	t.w, t.h = w, h
	t.top, t.bottom = 0, h-1
	t.cur.x, t.cur.y = clamp(t.cur.x, 0, w-1), clamp(t.cur.y, 0, h-1)
	t.cur.pending = false
}

func clamp(v, lo, hi int) int { return max(lo, min(v, hi)) }

// Write takes output from the program. It never fails.
func (t *Term) Write(p []byte) (int, error) {
	for _, b := range p {
		t.feed(b)
	}
	return len(p), nil
}

func (t *Term) feed(b byte) {
	if t.state == oscState {
		t.feedString(b)
		return
	}
	if len(t.utf) > 0 {
		if b&0xC0 == 0x80 {
			t.utf = append(t.utf, b)
			if utf8.FullRune(t.utf) {
				r, _ := utf8.DecodeRune(t.utf)
				t.utf = t.utf[:0]
				t.put(r)
			}
			return
		}
		t.utf = t.utf[:0]
		t.put(utf8.RuneError)
	}
	switch b {
	case 0x1b:
		t.state, t.params, t.inter = escape, t.params[:0], t.inter[:0]
		return
	case 0x18, 0x1a:
		t.state = ground
		return
	}
	if b < 0x20 {
		t.control(b)
		return
	}
	switch t.state {
	case ground:
		switch {
		case b == 0x7f:
		case b < 0x80:
			t.put(rune(b))
		case b >= 0xC2 && b < 0xF5:
			t.utf = append(t.utf, b)
		default:
			t.put(utf8.RuneError)
		}
	case escape:
		switch {
		case b == '[':
			t.state = csi
		case b == ']':
			t.state, t.osc, t.oscEsc, t.stringIgnore = oscState, t.osc[:0], false, false
		case b == 'P' || b == '_' || b == '^' || b == 'X':
			t.state, t.osc, t.oscEsc, t.stringIgnore = oscState, t.osc[:0], false, true
		case b < 0x30:
			t.inter = append(t.inter, b)
			t.state = escInter
		default:
			t.state = ground
			t.esc(b)
		}
	case escInter:
		if b < 0x30 {
			t.inter = append(t.inter, b)
			return
		}
		t.state = ground
		if len(t.inter) == 1 && (t.inter[0] == '(' || t.inter[0] == ')') {
			i := 0
			if t.inter[0] == ')' {
				i = 1
			}
			t.graphics[i] = b == '0'
		} else if string(t.inter) == "#" && b == '8' {
			for y := range *t.scr {
				for x := range (*t.scr)[y].cells {
					(*t.scr)[y].cells[x] = cell{r: 'E'}
				}
			}
		}
	case csi:
		switch {
		case b >= 0x30 && b <= 0x3f:
			if len(t.params) < 256 {
				t.params = append(t.params, b)
			}
		case b < 0x30:
			t.inter = append(t.inter, b)
		default:
			t.state = ground
			t.csi(b)
		}
	}
}

// feedString takes an OSC, DCS or similar string up to BEL or ESC \.
func (t *Term) feedString(b byte) {
	end := false
	switch {
	case b == 0x07 && !t.stringIgnore:
		end = true
	case t.oscEsc:
		t.oscEsc = false
		if b != '\\' {
			// Not a terminator: the ESC started something new.
			t.state = escape
			t.params, t.inter = t.params[:0], t.inter[:0]
			t.feed(b)
			return
		}
		end = true
	case b == 0x1b:
		t.oscEsc = true
		return
	case b == 0x18 || b == 0x1a:
		t.state = ground
		return
	}
	if !end {
		if len(t.osc) < 4096 {
			t.osc = append(t.osc, b)
		}
		return
	}
	t.state = ground
	if t.stringIgnore {
		return
	}
	if k, v, ok := strings.Cut(string(t.osc), ";"); ok && (k == "0" || k == "2") {
		t.Title = v
	}
}

func (t *Term) control(b byte) {
	switch b {
	case '\b':
		if t.cur.pending {
			t.cur.pending = false
		}
		if t.cur.x > 0 {
			t.cur.x--
		}
	case '\t':
		for x := t.cur.x + 1; ; x++ {
			if x >= t.w-1 {
				t.cur.x = t.w - 1
				break
			}
			if t.tabs[x] {
				t.cur.x = x
				break
			}
		}
	case '\n', '\v', '\f':
		t.lineFeed(false)
	case '\r':
		t.cur.x, t.cur.pending = 0, false
	case 0x0e:
		t.shiftOut = true
	case 0x0f:
		t.shiftOut = false
	}
}

func (t *Term) lineFeed(wrapped bool) {
	(*t.scr)[t.cur.y].wrap = wrapped
	t.cur.pending = false
	switch {
	case t.cur.y == t.bottom:
		t.scrollUp(1)
	case t.cur.y < t.h-1:
		t.cur.y++
	}
}

func (t *Term) pushScroll(l line) {
	if t.maxScroll <= 0 {
		return
	}
	if len(t.scroll) >= t.maxScroll {
		// Drop a tenth at a time, so this is not done for every line.
		n := max(1, t.maxScroll/10)
		t.scroll = append(t.scroll[:0:0], t.scroll[n:]...)
	}
	t.scroll = append(t.scroll, l)
}

// eraser is what erased cells hold: the current background.
func (t *Term) eraser() cell { return cell{style: Style{Bg: t.cur.style.Bg}} }

func (t *Term) newLine() line {
	l := line{cells: make([]cell, t.w)}
	if e := t.eraser(); e != (cell{}) {
		for i := range l.cells {
			l.cells[i] = e
		}
	}
	return l
}

func (t *Term) scrollUp(n int) {
	s := *t.scr
	for ; n > 0; n-- {
		if t.scr == &t.main {
			t.pushScroll(s[t.top]) // also under a fixed header, as in tmux
		}
		copy(s[t.top:t.bottom], s[t.top+1:t.bottom+1])
		s[t.bottom] = t.newLine()
	}
}

func (t *Term) scrollDown(n int) {
	s := *t.scr
	for ; n > 0; n-- {
		copy(s[t.top+1:t.bottom+1], s[t.top:t.bottom])
		s[t.top] = t.newLine()
	}
}

const lineDrawing = "◆▒␉␌␍␊°±␤␋┘┐┌└┼⎺⎻─⎼⎽├┤┴┬│≤≥π≠£·"

func (t *Term) put(r rune) {
	g := 0
	if t.shiftOut {
		g = 1
	}
	if t.graphics[g] && r >= 0x60 && r <= 0x7e {
		r = []rune(lineDrawing)[r-0x60]
	}
	w := Width(r)
	if w == 0 {
		x := t.cur.x
		if !t.cur.pending {
			x--
		}
		row := (*t.scr)[t.cur.y].cells
		if x > 0 && row[x].cont {
			x--
		}
		if x >= 0 && row[x].r != 0 && len(row[x].comb) < 32 {
			row[x].comb += string(r)
		}
		return
	}
	t.last = r
	if t.cur.pending && !t.noWrap {
		t.lineFeed(true)
		t.cur.x = 0
	}
	if t.cur.x+w > t.w {
		if t.noWrap || w > t.w {
			return
		}
		t.lineFeed(true)
		t.cur.x = 0
	}
	row := (*t.scr)[t.cur.y].cells
	if t.insert {
		copy(row[t.cur.x+w:], row[t.cur.x:])
	}
	t.split(row, t.cur.x)
	t.split(row, t.cur.x+w)
	row[t.cur.x] = cell{r: r, style: t.cur.style}
	if w == 2 {
		row[t.cur.x+1] = cell{style: t.cur.style, cont: true}
	}
	t.cur.x += w
	if t.cur.x >= t.w {
		t.cur.x = t.w - 1
		t.cur.pending = true
	}
}

// split blanks a wide character that would be cut in half at x.
func (t *Term) split(row []cell, x int) {
	if x > 0 && x < len(row) && row[x].cont {
		row[x-1], row[x] = cell{style: row[x-1].style}, cell{style: row[x].style}
	}
}

func (t *Term) esc(b byte) {
	switch b {
	case '7':
		t.saved = t.cur
	case '8':
		t.cur = t.saved
		t.cur.x, t.cur.y = clamp(t.cur.x, 0, t.w-1), clamp(t.cur.y, 0, t.h-1)
	case 'D':
		t.lineFeed(false)
	case 'E':
		t.lineFeed(false)
		t.cur.x = 0
	case 'H':
		t.tabs[t.cur.x] = true
	case 'M':
		t.cur.pending = false
		if t.cur.y == t.top {
			t.scrollDown(1)
		} else if t.cur.y > 0 {
			t.cur.y--
		}
	case 'c':
		t.reset()
	}
}

// args parses the numeric parameters; a missing one is -1.
func (t *Term) args() []int {
	if len(t.params) == 0 {
		return nil
	}
	var out []int
	for _, f := range strings.Split(string(t.params), ";") {
		f, _, _ = strings.Cut(f, ":")
		n, err := strconv.Atoi(f)
		if err != nil {
			n = -1
		}
		out = append(out, min(n, 1<<20))
	}
	return out
}

func (t *Term) csi(b byte) {
	private := byte(0)
	if len(t.params) > 0 && t.params[0] >= '<' {
		private = t.params[0]
		t.params = t.params[1:]
	}
	a := t.args()
	arg := func(i, def int) int {
		if i < len(a) && a[i] > 0 {
			return a[i]
		}
		return def
	}
	if len(t.inter) > 0 {
		if string(t.inter) == "!" && b == 'p' { // soft reset
			t.cur.style, t.cur.origin, t.insert, t.noWrap, t.AppCursor = Style{}, false, false, false, false
			t.top, t.bottom = 0, t.h-1
		}
		return
	}
	switch private {
	case '?':
		if b == 'h' || b == 'l' {
			for _, m := range a {
				t.mode(m, b == 'h')
			}
		}
		return
	case 0:
	case '>':
		if b == 'c' {
			t.reply("\x1b[>0;10;1c")
		}
		return
	default:
		return
	}
	row := (*t.scr)[t.cur.y].cells
	n := arg(0, 1)
	moved := true
	switch b {
	case 'A', 'F':
		if b == 'F' {
			t.cur.x = 0
		}
		lo := 0
		if t.cur.y >= t.top {
			lo = t.top
		}
		t.cur.y = max(lo, t.cur.y-n)
	case 'B', 'e', 'E':
		if b == 'E' {
			t.cur.x = 0
		}
		hi := t.h - 1
		if t.cur.y <= t.bottom {
			hi = t.bottom
		}
		t.cur.y = min(hi, t.cur.y+n)
	case 'C', 'a':
		t.cur.x = min(t.w-1, t.cur.x+n)
	case 'D':
		t.cur.x = max(0, t.cur.x-n)
	case 'G', '`':
		t.cur.x = clamp(n-1, 0, t.w-1)
	case 'd':
		t.row(n - 1)
	case 'H', 'f':
		t.row(n - 1)
		t.cur.x = clamp(arg(1, 1)-1, 0, t.w-1)
	case 'I':
		for ; n > 0; n-- {
			t.control('\t')
		}
	case 'Z':
		for ; n > 0 && t.cur.x > 0; n-- {
			for t.cur.x--; t.cur.x > 0 && !t.tabs[t.cur.x]; t.cur.x-- {
			}
		}
	default:
		moved = false
	}
	if moved {
		t.cur.pending = false
		return
	}
	switch b {
	case 'J':
		t.eraseDisplay(arg(0, 0))
	case 'K':
		switch arg(0, 0) {
		case 0:
			if t.cur.pending {
				return // past the last column: a full line keeps its last character
			}
			t.erase(t.cur.y, t.cur.x, t.w)
			(*t.scr)[t.cur.y].wrap = false
		case 1:
			t.erase(t.cur.y, 0, t.cur.x+1)
		case 2:
			t.erase(t.cur.y, 0, t.w)
			(*t.scr)[t.cur.y].wrap = false
		}
	case 'X':
		t.erase(t.cur.y, t.cur.x, min(t.w, t.cur.x+n))
	case 'P':
		n = min(n, t.w-t.cur.x)
		t.split(row, t.cur.x)
		t.split(row, t.cur.x+n)
		copy(row[t.cur.x:], row[t.cur.x+n:])
		t.erase(t.cur.y, t.w-n, t.w)
	case '@':
		n = min(n, t.w-t.cur.x)
		t.split(row, t.cur.x)
		copy(row[t.cur.x+n:], row[t.cur.x:])
		t.erase(t.cur.y, t.cur.x, t.cur.x+n)
	case 'L', 'M':
		if t.cur.y < t.top || t.cur.y > t.bottom {
			return
		}
		top := t.top
		t.top = t.cur.y
		n = min(n, t.bottom-t.top+1)
		if b == 'L' {
			t.scrollDown(n)
		} else {
			// Deleted lines are gone: they never go to the scrollback.
			keep := t.maxScroll
			t.maxScroll = 0
			t.scrollUp(n)
			t.maxScroll = keep
		}
		t.top = top
	case 'S':
		t.scrollUp(min(n, t.bottom-t.top+1))
	case 'T':
		t.scrollDown(min(n, t.bottom-t.top+1))
	case 'b':
		if t.last != 0 {
			for n = min(n, t.w*t.h); n > 0; n-- {
				t.put(t.last)
			}
		}
	case 'r':
		top, bottom := arg(0, 1)-1, arg(1, t.h)-1
		bottom = min(bottom, t.h-1)
		if top < bottom {
			t.top, t.bottom = top, bottom
			t.cur.x, t.cur.y, t.cur.pending = 0, 0, false
			if t.cur.origin {
				t.cur.y = top
			}
		}
	case 'm':
		t.sgr()
	case 'h', 'l':
		for _, m := range a {
			if m == 4 {
				t.insert = b == 'h'
			}
		}
	case 's':
		t.saved = t.cur
	case 'u':
		t.cur = t.saved
		t.cur.x, t.cur.y = clamp(t.cur.x, 0, t.w-1), clamp(t.cur.y, 0, t.h-1)
	case 'g':
		if arg(0, 0) == 3 {
			t.tabs = map[int]bool{}
		} else {
			delete(t.tabs, t.cur.x)
		}
	case 'n':
		switch arg(0, 0) {
		case 5:
			t.reply("\x1b[0n")
		case 6:
			t.reply("\x1b[" + strconv.Itoa(t.cur.y+1) + ";" + strconv.Itoa(t.cur.x+1) + "R")
		}
	case 'c':
		t.reply("\x1b[?1;2c")
	}
}

func (t *Term) reply(s string) {
	if t.Reply != nil {
		t.Reply([]byte(s))
	}
}

func (t *Term) row(y int) {
	if t.cur.origin {
		t.cur.y = clamp(y+t.top, t.top, t.bottom)
	} else {
		t.cur.y = clamp(y, 0, t.h-1)
	}
}

func (t *Term) erase(y, from, to int) {
	l := &(*t.scr)[y]
	t.split(l.cells, from)
	t.split(l.cells, to)
	e := t.eraser()
	for x := from; x < to; x++ {
		l.cells[x] = e
	}
}

func (t *Term) eraseDisplay(mode int) {
	from, to := 0, t.h
	if (mode == 2 || mode == 0 && t.cur.x == 0 && t.cur.y == 0) && t.scr == &t.main {
		// The whole screen goes: what was on it stays in the scrollback.
		used := t.h
		for used > 0 && !(*t.scr)[used-1].used() {
			used--
		}
		for y := 0; y < used; y++ {
			t.pushScroll((*t.scr)[y])
			(*t.scr)[y] = t.newLine()
		}
	}
	switch mode {
	case 0:
		t.erase(t.cur.y, t.cur.x, t.w)
		(*t.scr)[t.cur.y].wrap = false
		from = t.cur.y + 1
	case 1:
		t.erase(t.cur.y, 0, t.cur.x+1)
		to = t.cur.y
	case 2:
	case 3:
		t.scroll = nil
		return
	default:
		return
	}
	for y := from; y < to; y++ {
		t.erase(y, 0, t.w)
		(*t.scr)[y].wrap = false
	}
}

func (t *Term) mode(m int, on bool) {
	switch m {
	case 1:
		t.AppCursor = on
	case 6:
		t.cur.origin = on
		t.cur.x, t.cur.y, t.cur.pending = 0, 0, false
		if on {
			t.cur.y = t.top
		}
	case 7:
		t.noWrap = !on
	case 25:
		t.hideCursor = !on
	case 1000, 1002, 1003, 1004, 1006:
		t.mouse[strconv.Itoa(m)] = on
	case 47, 1047, 1049:
		if on == (t.scr == &t.alt) {
			return
		}
		if on {
			t.savedMain = t.cur
			t.alt = blank(t.w, t.h)
			t.scr = &t.alt
		} else {
			t.scr = &t.main
			if m == 1049 {
				style := t.cur.style
				t.cur = t.savedMain
				t.cur.style = style
				t.cur.x, t.cur.y = clamp(t.cur.x, 0, t.w-1), clamp(t.cur.y, 0, t.h-1)
			}
		}
		t.top, t.bottom = 0, t.h-1
	case 2004:
		t.BracketedPaste = on
	}
}

func (t *Term) sgr() {
	s := &t.cur.style
	if len(t.params) == 0 {
		*s = Style{}
		return
	}
	p := strings.Split(string(t.params), ";")
	for i := 0; i < len(p); i++ {
		// 38:5:n and 38:2::r:g:b, the forms with colons, are one parameter.
		if strings.Contains(p[i], ":") {
			f := strings.Split(p[i], ":")
			if f[0] == "4" {
				s.Underline = f[1] != "0"
				continue
			}
			if len(f) == 6 {
				f = append(f[:2], f[3:]...)
			}
			t.color(f)
			continue
		}
		n, err := strconv.Atoi(p[i])
		if err != nil {
			n = 0
		}
		switch {
		case n == 0:
			*s = Style{}
		case n == 1:
			s.Bold = true
		case n == 2:
			s.Dim = true
		case n == 3:
			s.Italic = true
		case n == 4 || n == 21:
			s.Underline = true
		case n == 5 || n == 6:
			s.Blink = true
		case n == 7:
			s.Reverse = true
		case n == 9:
			s.Strike = true
		case n == 22:
			s.Bold, s.Dim = false, false
		case n == 23:
			s.Italic = false
		case n == 24:
			s.Underline = false
		case n == 25:
			s.Blink = false
		case n == 27:
			s.Reverse = false
		case n == 29:
			s.Strike = false
		case n >= 30 && n <= 37:
			s.Fg = strconv.Itoa(n)
		case n == 39:
			s.Fg = ""
		case n >= 40 && n <= 47:
			s.Bg = strconv.Itoa(n)
		case n == 49:
			s.Bg = ""
		case n >= 90 && n <= 97:
			s.Fg = strconv.Itoa(n)
		case n >= 100 && n <= 107:
			s.Bg = strconv.Itoa(n)
		case n == 38 || n == 48 || n == 58:
			k := 0
			if i+1 < len(p) && p[i+1] == "5" {
				k = 3
			} else if i+1 < len(p) && p[i+1] == "2" {
				k = 5
			}
			if k == 0 || i+k > len(p) {
				return
			}
			t.color(p[i : i+k])
			i += k - 1
		}
	}
}

func (t *Term) color(f []string) {
	if len(f) < 3 {
		return
	}
	switch f[0] {
	case "38":
		t.cur.style.Fg = strings.Join(f, ";")
	case "48":
		t.cur.style.Bg = strings.Join(f, ";")
	}
}

func (s Style) sgr() string {
	out := "\x1b[0"
	for _, f := range []struct {
		on bool
		n  string
	}{{s.Bold, ";1"}, {s.Dim, ";2"}, {s.Italic, ";3"}, {s.Underline, ";4"}, {s.Blink, ";5"}, {s.Reverse, ";7"}, {s.Strike, ";9"}} {
		if f.on {
			out += f.n
		}
	}
	if s.Fg != "" {
		out += ";" + s.Fg
	}
	if s.Bg != "" {
		out += ";" + s.Bg
	}
	return out + "m"
}

func (l line) used() bool {
	for _, c := range l.cells {
		if c != (cell{}) {
			return true
		}
	}
	return false
}

// text writes one row. Cells after the last written one are left out;
// styled adds the colours.
func (l line) text(b *strings.Builder, styled, full bool) {
	end := len(l.cells)
	for !full && end > 0 && l.cells[end-1].r == 0 && !l.cells[end-1].cont && (!styled || l.cells[end-1].style == Style{}) {
		end--
	}
	var now Style
	for _, c := range l.cells[:end] {
		if c.cont {
			continue
		}
		if styled && c.style != now {
			if c.style == (Style{}) {
				b.WriteString("\x1b[0m")
			} else {
				b.WriteString(c.style.sgr())
			}
			now = c.style
		}
		if c.r == 0 {
			b.WriteByte(' ')
		} else {
			b.WriteRune(c.r)
			b.WriteString(c.comb)
		}
	}
	if styled && now != (Style{}) {
		b.WriteString("\x1b[0m")
	}
}

// Text is the screen, after up to history lines of scrollback. Rows that
// wrapped are joined into one line, as tmux's capture-pane -J does.
func (t *Term) Text(history int, styled bool) string { return t.text(history, styled, true) }

func (t *Term) text(history int, styled, join bool) string {
	var b strings.Builder
	rows := *t.scr
	if history > 0 && t.scr == &t.main {
		s := t.scroll[max(0, len(t.scroll)-history):]
		rows = append(append([]line{}, s...), rows...)
	}
	for i, l := range rows {
		wrap := join && l.wrap && i < len(rows)-1
		l.text(&b, styled, wrap)
		if !wrap {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// Redraw is the bytes that draw the current screen in another terminal of
// the same size, with the modes the program has set.
func (t *Term) Redraw() []byte {
	var b strings.Builder
	b.WriteString("\x1b[0m\x1b[2J")
	for y, l := range *t.scr {
		b.WriteString("\x1b[" + strconv.Itoa(y+1) + ";1H")
		l.text(&b, true, false)
	}
	set := func(on bool, m string) {
		b.WriteString("\x1b[?" + m)
		if on {
			b.WriteByte('h')
		} else {
			b.WriteByte('l')
		}
	}
	set(t.AppCursor, "1")
	set(t.BracketedPaste, "2004")
	for m, on := range t.mouse {
		if on {
			set(true, m)
		}
	}
	b.WriteString(t.cur.style.sgr())
	b.WriteString("\x1b[" + strconv.Itoa(t.cur.y+1) + ";" + strconv.Itoa(t.cur.x+1) + "H")
	set(!t.hideCursor, "25")
	return []byte(b.String())
}
