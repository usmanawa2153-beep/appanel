// Package qr is a small QR Code encoder (byte mode, error correction level M,
// versions 1 to 10) with no dependencies. It exists so the 2FA setup page can
// show a code to scan.
package qr

import (
	"errors"
	"strings"
)

// Tables for error correction level M, indexed by version (1..10).
var (
	eccPerBlock = [...]int{0, 10, 16, 26, 18, 24, 16, 18, 22, 22, 26}
	numBlocks   = [...]int{0, 1, 1, 1, 2, 2, 4, 4, 4, 5, 5}
)

// MaxBytes is the largest input Encode accepts.
const MaxBytes = 213

func rawModules(ver int) int {
	r := (16*ver+128)*ver + 64
	if ver >= 2 {
		n := ver/7 + 2
		r -= (25*n-10)*n - 55
		if ver >= 7 {
			r -= 36
		}
	}
	return r
}

func dataCodewords(ver int) int {
	return rawModules(ver)/8 - eccPerBlock[ver]*numBlocks[ver]
}

// Encode returns the module matrix (true = dark) without a quiet zone.
func Encode(text string) ([][]bool, error) {
	data := []byte(text)
	if len(data) > MaxBytes {
		return nil, errors.New("qr: text too long")
	}
	ver := 0
	for v := 1; v <= 10; v++ {
		countBits := 8
		if v >= 10 {
			countBits = 16
		}
		if 4+countBits+8*len(data) <= dataCodewords(v)*8 {
			ver = v
			break
		}
	}
	if ver == 0 {
		return nil, errors.New("qr: text too long")
	}

	// Bit stream.
	var bits []bool
	put := func(val, n int) {
		for i := n - 1; i >= 0; i-- {
			bits = append(bits, (val>>i)&1 == 1)
		}
	}
	put(0x4, 4)
	if ver >= 10 {
		put(len(data), 16)
	} else {
		put(len(data), 8)
	}
	for _, b := range data {
		put(int(b), 8)
	}
	capBits := dataCodewords(ver) * 8
	for n := 0; n < 4 && len(bits) < capBits; n++ {
		bits = append(bits, false)
	}
	for len(bits)%8 != 0 {
		bits = append(bits, false)
	}
	cw := make([]byte, 0, dataCodewords(ver))
	for i := 0; i < len(bits); i += 8 {
		var v byte
		for j := 0; j < 8; j++ {
			v <<= 1
			if bits[i+j] {
				v |= 1
			}
		}
		cw = append(cw, v)
	}
	for pad := byte(0xEC); len(cw) < dataCodewords(ver); pad ^= 0xEC ^ 0x11 {
		cw = append(cw, pad)
	}

	all := interleave(cw, ver)
	size := ver*4 + 17
	m := newMatrix(size)
	m.drawFunctionPatterns(ver)
	m.drawCodewords(all)

	best, bestPen := 0, -1
	for mask := 0; mask < 8; mask++ {
		m.applyMask(mask)
		m.drawFormat(mask)
		if p := m.penalty(); bestPen < 0 || p < bestPen {
			best, bestPen = mask, p
		}
		m.applyMask(mask) // undo
	}
	m.applyMask(best)
	m.drawFormat(best)
	return m.mod, nil
}

// ---- Reed-Solomon over GF(256), polynomial 0x11D ----

func gfMul(x, y byte) byte {
	var z int
	for i := 7; i >= 0; i-- {
		z = (z << 1) ^ ((z >> 7) * 0x11D)
		z ^= ((int(y) >> i) & 1) * int(x)
	}
	return byte(z)
}

func rsGenerator(degree int) []byte {
	res := make([]byte, degree)
	res[degree-1] = 1
	root := byte(1)
	for i := 0; i < degree; i++ {
		for j := range res {
			res[j] = gfMul(res[j], root)
			if j+1 < len(res) {
				res[j] ^= res[j+1]
			}
		}
		root = gfMul(root, 0x02)
	}
	return res
}

func rsRemainder(data, gen []byte) []byte {
	res := make([]byte, len(gen))
	for _, b := range data {
		factor := b ^ res[0]
		copy(res, res[1:])
		res[len(res)-1] = 0
		for i, g := range gen {
			res[i] ^= gfMul(g, factor)
		}
	}
	return res
}

func interleave(data []byte, ver int) []byte {
	nb, eccLen := numBlocks[ver], eccPerBlock[ver]
	raw := rawModules(ver) / 8
	numShort := nb - raw%nb
	shortLen := raw / nb
	gen := rsGenerator(eccLen)
	blocks := make([][]byte, nb)
	k := 0
	for i := 0; i < nb; i++ {
		n := shortLen - eccLen
		if i >= numShort {
			n++
		}
		dat := append([]byte(nil), data[k:k+n]...)
		k += n
		ecc := rsRemainder(dat, gen)
		if i < numShort {
			dat = append(dat, 0)
		}
		blocks[i] = append(dat, ecc...)
	}
	var out []byte
	for i := 0; i < len(blocks[0]); i++ {
		for j, b := range blocks {
			if i != shortLen-eccLen || j >= numShort {
				out = append(out, b[i])
			}
		}
	}
	return out
}

// ---- matrix ----

type matrix struct {
	size int
	mod  [][]bool
	fn   [][]bool
}

func newMatrix(size int) *matrix {
	m := &matrix{size: size, mod: make([][]bool, size), fn: make([][]bool, size)}
	for i := range m.mod {
		m.mod[i] = make([]bool, size)
		m.fn[i] = make([]bool, size)
	}
	return m
}

func (m *matrix) setFn(x, y int, dark bool) {
	m.mod[y][x] = dark
	m.fn[y][x] = true
}

func abs(a int) int {
	if a < 0 {
		return -a
	}
	return a
}

func (m *matrix) drawFunctionPatterns(ver int) {
	for i := 0; i < m.size; i++ {
		m.setFn(6, i, i%2 == 0)
		m.setFn(i, 6, i%2 == 0)
	}
	m.finder(3, 3)
	m.finder(m.size-4, 3)
	m.finder(3, m.size-4)
	pos := alignPositions(ver)
	n := len(pos)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			if (i == 0 && j == 0) || (i == 0 && j == n-1) || (i == n-1 && j == 0) {
				continue
			}
			m.alignment(pos[i], pos[j])
		}
	}
	m.drawFormat(0)
	if ver >= 7 {
		m.drawVersion(ver)
	}
}

func alignPositions(ver int) []int {
	if ver == 1 {
		return nil
	}
	n := ver/7 + 2
	step := (ver*8 + n*3 + 5) / (n*4 - 4) * 2
	res := make([]int, n)
	res[0] = 6
	for i, p := n-1, ver*4+10; i >= 1; i, p = i-1, p-step {
		res[i] = p
	}
	return res
}

func (m *matrix) finder(cx, cy int) {
	for dy := -4; dy <= 4; dy++ {
		for dx := -4; dx <= 4; dx++ {
			d := max(abs(dx), abs(dy))
			x, y := cx+dx, cy+dy
			if x >= 0 && x < m.size && y >= 0 && y < m.size {
				m.setFn(x, y, d != 2 && d != 4)
			}
		}
	}
}

func (m *matrix) alignment(cx, cy int) {
	for dy := -2; dy <= 2; dy++ {
		for dx := -2; dx <= 2; dx++ {
			m.setFn(cx+dx, cy+dy, max(abs(dx), abs(dy)) != 1)
		}
	}
}

func bit(v, i int) bool { return (v>>i)&1 == 1 }

// drawFormat writes the format bits for level M and the given mask.
func (m *matrix) drawFormat(mask int) {
	data := 0<<3 | mask // level M = 00
	rem := data
	for i := 0; i < 10; i++ {
		rem = (rem << 1) ^ ((rem >> 9) * 0x537)
	}
	bits := (data<<10 | rem) ^ 0x5412
	for i := 0; i <= 5; i++ {
		m.setFn(8, i, bit(bits, i))
	}
	m.setFn(8, 7, bit(bits, 6))
	m.setFn(8, 8, bit(bits, 7))
	m.setFn(7, 8, bit(bits, 8))
	for i := 9; i < 15; i++ {
		m.setFn(14-i, 8, bit(bits, i))
	}
	for i := 0; i < 8; i++ {
		m.setFn(m.size-1-i, 8, bit(bits, i))
	}
	for i := 8; i < 15; i++ {
		m.setFn(8, m.size-15+i, bit(bits, i))
	}
	m.setFn(8, m.size-8, true)
}

func (m *matrix) drawVersion(ver int) {
	rem := ver
	for i := 0; i < 12; i++ {
		rem = (rem << 1) ^ ((rem >> 11) * 0x1F25)
	}
	bits := ver<<12 | rem
	for i := 0; i < 18; i++ {
		b := bit(bits, i)
		a, c := m.size-11+i%3, i/3
		m.setFn(a, c, b)
		m.setFn(c, a, b)
	}
}

func (m *matrix) drawCodewords(data []byte) {
	i := 0
	for right := m.size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := 0; vert < m.size; vert++ {
			for j := 0; j < 2; j++ {
				x := right - j
				up := (right+1)&2 == 0
				y := vert
				if up {
					y = m.size - 1 - vert
				}
				if !m.fn[y][x] && i < len(data)*8 {
					m.mod[y][x] = bit(int(data[i>>3]), 7-(i&7))
					i++
				}
			}
		}
	}
}

func (m *matrix) applyMask(mask int) {
	for y := 0; y < m.size; y++ {
		for x := 0; x < m.size; x++ {
			var inv bool
			switch mask {
			case 0:
				inv = (x+y)%2 == 0
			case 1:
				inv = y%2 == 0
			case 2:
				inv = x%3 == 0
			case 3:
				inv = (x+y)%3 == 0
			case 4:
				inv = (x/3+y/2)%2 == 0
			case 5:
				inv = x*y%2+x*y%3 == 0
			case 6:
				inv = (x*y%2+x*y%3)%2 == 0
			case 7:
				inv = ((x+y)%2+x*y%3)%2 == 0
			}
			if inv && !m.fn[y][x] {
				m.mod[y][x] = !m.mod[y][x]
			}
		}
	}
}

// penalty scores the pattern; lower is better. Any mask is decodable, this
// only picks the one that scans most reliably.
func (m *matrix) penalty() int {
	score := 0
	n := m.size
	line := func(get func(i int) bool) {
		run := 1
		for i := 1; i < n; i++ {
			if get(i) == get(i-1) {
				run++
				if run == 5 {
					score += 3
				} else if run > 5 {
					score++
				}
			} else {
				run = 1
			}
		}
	}
	for a := 0; a < n; a++ {
		a := a
		line(func(i int) bool { return m.mod[a][i] })
		line(func(i int) bool { return m.mod[i][a] })
	}
	for y := 0; y < n-1; y++ {
		for x := 0; x < n-1; x++ {
			c := m.mod[y][x]
			if c == m.mod[y][x+1] && c == m.mod[y+1][x] && c == m.mod[y+1][x+1] {
				score += 3
			}
		}
	}
	dark := 0
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if m.mod[y][x] {
				dark++
			}
		}
	}
	total := n * n
	k := (abs(dark*20-total*10) + total - 1) / total
	score += (k - 1) * 10
	return score
}

// Rows renders the matrix as strings of 1 and 0, one per row.
func Rows(mod [][]bool) []string {
	out := make([]string, len(mod))
	for y, row := range mod {
		var b strings.Builder
		for _, d := range row {
			if d {
				b.WriteByte('1')
			} else {
				b.WriteByte('0')
			}
		}
		out[y] = b.String()
	}
	return out
}
