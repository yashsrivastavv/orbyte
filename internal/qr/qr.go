// Package qr draws QR codes (byte mode, error correction level M, versions
// 1 to 10: up to 213 bytes) as SVG, for the phone pairing link. It follows
// ISO/IEC 18004; no dependencies.
package qr

import (
	"errors"
	"fmt"
	"strings"
)

// block layout per version at level M: error correction codewords per
// block, and the groups of (blocks, data codewords per block).
type layout struct {
	ec     int
	groups [][2]int
}

var levelM = [...]layout{
	1:  {10, [][2]int{{1, 16}}},
	2:  {16, [][2]int{{1, 28}}},
	3:  {26, [][2]int{{1, 44}}},
	4:  {18, [][2]int{{2, 32}}},
	5:  {24, [][2]int{{2, 43}}},
	6:  {16, [][2]int{{4, 27}}},
	7:  {18, [][2]int{{4, 31}}},
	8:  {22, [][2]int{{2, 38}, {2, 39}}},
	9:  {22, [][2]int{{3, 36}, {2, 37}}},
	10: {26, [][2]int{{4, 43}, {1, 44}}},
}

var alignment = [...][]int{
	2: {6, 18}, 3: {6, 22}, 4: {6, 26}, 5: {6, 30}, 6: {6, 34},
	7: {6, 22, 38}, 8: {6, 24, 42}, 9: {6, 26, 46}, 10: {6, 28, 50},
}

func (l layout) dataCodewords() int {
	n := 0
	for _, g := range l.groups {
		n += g[0] * g[1]
	}
	return n
}

// Code is a finished symbol: Modules[y][x] is true for a dark module.
type Code struct {
	Size    int
	Modules [][]bool
}

// ErrTooLong means the text does not fit in version 10 at level M.
var ErrTooLong = errors.New("qr: text too long")

// Encode makes the smallest symbol that holds text.
func Encode(text string) (*Code, error) {
	data := []byte(text)
	for v := 1; v <= 10; v++ {
		countBits := 8
		if v >= 10 {
			countBits = 16
		}
		capBits := levelM[v].dataCodewords() * 8
		if 4+countBits+8*len(data) > capBits {
			continue
		}
		return build(v, data, countBits), nil
	}
	return nil, ErrTooLong
}

type bitbuf []bool

func (b *bitbuf) put(v, n int) {
	for i := n - 1; i >= 0; i-- {
		*b = append(*b, v>>i&1 == 1)
	}
}

func build(v int, data []byte, countBits int) *Code {
	l := levelM[v]
	var bits bitbuf
	bits.put(0b0100, 4) // byte mode
	bits.put(len(data), countBits)
	for _, c := range data {
		bits.put(int(c), 8)
	}
	capBits := l.dataCodewords() * 8
	for i := 0; i < 4 && len(bits) < capBits; i++ { // terminator
		bits = append(bits, false)
	}
	for len(bits)%8 != 0 {
		bits = append(bits, false)
	}
	for pad := 0xEC; len(bits) < capBits; pad ^= 0xEC ^ 0x11 {
		bits.put(pad, 8)
	}
	codewords := make([]byte, len(bits)/8)
	for i, b := range bits {
		if b {
			codewords[i/8] |= 1 << (7 - i%8)
		}
	}

	// Split into blocks, add error correction, interleave.
	var blocks, ecs [][]byte
	off := 0
	gen := generator(l.ec)
	for _, g := range l.groups {
		for i := 0; i < g[0]; i++ {
			blk := codewords[off : off+g[1]]
			off += g[1]
			blocks = append(blocks, blk)
			ecs = append(ecs, remainder(blk, gen))
		}
	}
	var final []byte
	for i := 0; ; i++ {
		any := false
		for _, b := range blocks {
			if i < len(b) {
				final = append(final, b[i])
				any = true
			}
		}
		if !any {
			break
		}
	}
	for i := 0; i < l.ec; i++ {
		for _, e := range ecs {
			final = append(final, e[i])
		}
	}

	m := newMatrix(v)
	m.place(final)
	best, bestPenalty := -1, 0
	for mask := 0; mask < 8; mask++ {
		m.apply(mask)
		m.format(mask)
		if p := m.penalty(); best < 0 || p < bestPenalty {
			best, bestPenalty = mask, p
		}
		m.apply(mask) // undo (XOR)
	}
	m.apply(best)
	m.format(best)
	return &Code{Size: m.size, Modules: m.mod}
}

// ----- Reed-Solomon over GF(256), polynomial 0x11D -----

var gfExp, gfLog [512]int

func init() {
	x := 1
	for i := 0; i < 255; i++ {
		gfExp[i] = x
		gfLog[x] = i
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11D
		}
	}
	for i := 255; i < 512; i++ {
		gfExp[i] = gfExp[i-255]
	}
}

func gfMul(a, b int) int {
	if a == 0 || b == 0 {
		return 0
	}
	return gfExp[gfLog[a]+gfLog[b]]
}

// generator returns the coefficients of prod(x - a^i), highest first.
func generator(n int) []int {
	g := []int{1}
	for i := 0; i < n; i++ {
		next := make([]int, len(g)+1)
		for j, c := range g {
			next[j] ^= c
			next[j+1] ^= gfMul(c, gfExp[i])
		}
		g = next
	}
	return g
}

func remainder(msg []byte, gen []int) []byte {
	n := len(gen) - 1
	res := make([]int, len(msg)+n)
	for i, c := range msg {
		res[i] = int(c)
	}
	for i := 0; i < len(msg); i++ {
		coef := res[i]
		if coef == 0 {
			continue
		}
		for j, g := range gen {
			res[i+j] ^= gfMul(g, coef)
		}
	}
	out := make([]byte, n)
	for i := range out {
		out[i] = byte(res[len(msg)+i])
	}
	return out
}

// ----- the matrix -----

type matrix struct {
	v, size int
	mod     [][]bool
	fn      [][]bool // function modules (not data, never masked)
}

func newMatrix(v int) *matrix {
	size := 17 + 4*v
	m := &matrix{v: v, size: size, mod: make([][]bool, size), fn: make([][]bool, size)}
	for i := range m.mod {
		m.mod[i] = make([]bool, size)
		m.fn[i] = make([]bool, size)
	}
	for i := 0; i < size; i++ { // timing patterns
		m.set(6, i, i%2 == 0)
		m.set(i, 6, i%2 == 0)
	}
	m.finder(3, 3)
	m.finder(size-4, 3)
	m.finder(3, size-4)
	if v >= 2 {
		pos := alignment[v]
		last := len(pos) - 1
		for i, y := range pos {
			for j, x := range pos {
				if (i == 0 && j == 0) || (i == 0 && j == last) || (i == last && j == 0) {
					continue
				}
				for dy := -2; dy <= 2; dy++ {
					for dx := -2; dx <= 2; dx++ {
						m.set(x+dx, y+dy, max(abs(dx), abs(dy)) != 1)
					}
				}
			}
		}
	}
	m.format(0) // reserve the format areas (redrawn after masking)
	if v >= 7 {
		rem := v
		for i := 0; i < 12; i++ {
			rem = rem<<1 ^ (rem>>11)*0x1F25
		}
		bits := v<<12 | rem
		for i := 0; i < 18; i++ {
			bit := bits>>i&1 == 1
			a, b := size-11+i%3, i/3
			m.set(a, b, bit)
			m.set(b, a, bit)
		}
	}
	return m
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func (m *matrix) set(x, y int, dark bool) {
	m.mod[y][x] = dark
	m.fn[y][x] = true
}

func (m *matrix) finder(cx, cy int) {
	for dy := -4; dy <= 4; dy++ {
		for dx := -4; dx <= 4; dx++ {
			x, y := cx+dx, cy+dy
			if x < 0 || y < 0 || x >= m.size || y >= m.size {
				continue
			}
			d := max(abs(dx), abs(dy))
			m.set(x, y, d != 2 && d != 4)
		}
	}
}

// format draws the 15 format bits (level M, mask) in both places, and the
// dark module.
func (m *matrix) format(mask int) {
	data := 0<<3 | mask // level M is 00
	rem := data
	for i := 0; i < 10; i++ {
		rem = rem<<1 ^ (rem>>9)*0x537
	}
	bits := (data<<10 | rem) ^ 0x5412
	bit := func(i int) bool { return bits>>i&1 == 1 }
	for i := 0; i <= 5; i++ {
		m.set(8, i, bit(i))
	}
	m.set(8, 7, bit(6))
	m.set(8, 8, bit(7))
	m.set(7, 8, bit(8))
	for i := 9; i < 15; i++ {
		m.set(14-i, 8, bit(i))
	}
	for i := 0; i < 8; i++ {
		m.set(m.size-1-i, 8, bit(i))
	}
	for i := 8; i < 15; i++ {
		m.set(8, m.size-15+i, bit(i))
	}
	m.set(8, m.size-8, true)
}

func (m *matrix) place(data []byte) {
	i := 0
	for right := m.size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := 0; vert < m.size; vert++ {
			for j := 0; j < 2; j++ {
				x := right - j
				y := vert
				if (right+1)&2 == 0 {
					y = m.size - 1 - vert
				}
				if !m.fn[y][x] && i < len(data)*8 {
					m.mod[y][x] = data[i>>3]>>(7-i&7)&1 == 1
					i++
				}
			}
		}
	}
}

func (m *matrix) apply(mask int) {
	for y := 0; y < m.size; y++ {
		for x := 0; x < m.size; x++ {
			if m.fn[y][x] {
				continue
			}
			var flip bool
			switch mask {
			case 0:
				flip = (x+y)%2 == 0
			case 1:
				flip = y%2 == 0
			case 2:
				flip = x%3 == 0
			case 3:
				flip = (x+y)%3 == 0
			case 4:
				flip = (x/3+y/2)%2 == 0
			case 5:
				flip = x*y%2+x*y%3 == 0
			case 6:
				flip = (x*y%2+x*y%3)%2 == 0
			case 7:
				flip = ((x+y)%2+x*y%3)%2 == 0
			}
			if flip {
				m.mod[y][x] = !m.mod[y][x]
			}
		}
	}
}

// penalty scores a masked symbol by the standard's four rules.
func (m *matrix) penalty() int {
	n := m.size
	p := 0
	at := func(x, y int, row bool) bool {
		if row {
			return m.mod[y][x]
		}
		return m.mod[x][y]
	}
	for _, row := range []bool{true, false} {
		for a := 0; a < n; a++ {
			run, prev := 0, false
			for b := 0; b < n; b++ {
				c := at(b, a, row)
				if b > 0 && c == prev {
					run++
				} else {
					if run >= 5 {
						p += 3 + run - 5
					}
					run = 1
				}
				prev = c
			}
			if run >= 5 {
				p += 3 + run - 5
			}
			// finder-like 1011101 with four light modules on a side
			for b := 0; b+10 < n; b++ {
				pat := [11]bool{}
				for k := 0; k < 11; k++ {
					pat[k] = at(b+k, a, row)
				}
				core := pat[0] && !pat[1] && pat[2] && pat[3] && pat[4] && !pat[5] && pat[6]
				if core && !pat[7] && !pat[8] && !pat[9] && !pat[10] {
					p += 40
				}
				core2 := pat[4] && !pat[5] && pat[6] && pat[7] && pat[8] && !pat[9] && pat[10]
				if core2 && !pat[0] && !pat[1] && !pat[2] && !pat[3] {
					p += 40
				}
			}
		}
	}
	dark := 0
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if m.mod[y][x] {
				dark++
			}
			if x+1 < n && y+1 < n {
				c := m.mod[y][x]
				if m.mod[y][x+1] == c && m.mod[y+1][x] == c && m.mod[y+1][x+1] == c {
					p += 3
				}
			}
		}
	}
	total := n * n
	k := (abs(dark*20-total*10)+total-1)/total - 1
	if k > 0 {
		p += k * 10
	}
	return p
}

// SVG draws the code with a four-module quiet zone, dark modules in dark
// and the background in light, at scale pixels per module.
func (c *Code) SVG(scale int, dark, light string) string {
	n := c.Size + 8
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="%d" height="%d" shape-rendering="crispEdges">`, n, n, n*scale, n*scale)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="%s"/><path fill="%s" d="`, n, n, light, dark)
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			if c.Modules[y][x] {
				fmt.Fprintf(&b, "M%d %dh1v1h-1z", x+4, y+4)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String()
}
