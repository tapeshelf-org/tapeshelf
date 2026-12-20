package label

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
)

// decodeQR reads a QR code of level M in byte mode, versions 1 to 6. It follows
// ISO/IEC 18004 and shares nothing with the encoder. It corrects no errors: the
// matrix has none, and a wrong one gives a wrong text.
func decodeQR(m qrMatrix) (string, error) {
	n := len(m)
	version := (n - 17) / 4
	if n != 17+4*version || version < 1 || version > 6 {
		return "", fmt.Errorf("%d modules", n)
	}
	// Codewords of data in each block, and the number of blocks, for level M.
	perBlock, blocks := []int{16, 28, 44, 32, 43, 27}[version-1], []int{1, 1, 1, 2, 2, 4}[version-1]

	// The format is next to the upper left finder pattern, the highest bit first.
	format := 0
	for i := range 15 {
		x, y := i, 8
		switch {
		case i == 6:
			x = 7
		case i == 7:
			x = 8
		case i == 8:
			x, y = 8, 7
		case i > 8:
			x, y = 8, 14-i
		}
		format <<= 1
		if m[y][x] {
			format |= 1
		}
	}
	format ^= 0x5412
	if level := format >> 13; level != 0 {
		return "", fmt.Errorf("the error correction level is %d, not M", level)
	}
	masks := []func(y, x int) bool{
		func(y, x int) bool { return (y+x)%2 == 0 },
		func(y, _ int) bool { return y%2 == 0 },
		func(_, x int) bool { return x%3 == 0 },
		func(y, x int) bool { return (y+x)%3 == 0 },
		func(y, x int) bool { return (y/2+x/3)%2 == 0 },
		func(y, x int) bool { return y*x%2+y*x%3 == 0 },
		func(y, x int) bool { return (y*x%2+y*x%3)%2 == 0 },
		func(y, x int) bool { return ((y+x)%2+y*x%3)%2 == 0 },
	}
	mask := masks[format>>10&7]
	reserved := func(y, x int) bool {
		if y == 6 || x == 6 || (y < 9 && x < 9) || (y < 9 && x >= n-8) || (y >= n-8 && x < 9) {
			return true
		}
		center := n - 7 // of the only alignment pattern
		return version > 1 && y >= center-2 && y <= center+2 && x >= center-2 && x <= center+2
	}

	var words []byte
	bit, word := 0, byte(0)
	up := true
	for right := n - 1; right > 0; right -= 2 {
		if right == 6 {
			right--
		}
		for i := range n {
			y := i
			if up {
				y = n - 1 - i
			}
			for _, x := range []int{right, right - 1} {
				if reserved(y, x) {
					continue
				}
				word <<= 1
				if m[y][x] != mask(y, x) {
					word |= 1
				}
				if bit++; bit%8 == 0 {
					words, word = append(words, word), 0
				}
			}
		}
		up = !up
	}

	// The blocks take turns, one codeword each.
	var data strings.Builder
	for b := range blocks {
		for i := range perBlock {
			fmt.Fprintf(&data, "%08b", words[i*blocks+b])
		}
	}
	bits := data.String()
	next := func(count int) (v int) {
		for _, c := range bits[:count] {
			v = v<<1 | int(c-'0')
		}
		bits = bits[count:]
		return v
	}
	if mode := next(4); mode != 4 {
		return "", fmt.Errorf("mode %d is not the one for bytes", mode)
	}
	length := next(8)
	if 8*length > len(bits) {
		return "", errors.New("the length is wrong")
	}
	var text []byte
	for range length {
		text = append(text, byte(next(8)))
	}
	return string(text), nil
}

// scan turns the rectangles of a code into a matrix, as a camera does: it looks at
// the middle of each module.
func scan(area Area) qrMatrix {
	whole := bounds(area)
	module := whole.W
	for _, r := range area {
		module = min(module, r.W)
	}
	n := int(math.Round(whole.W / module))
	m := make(qrMatrix, n)
	for y := range m {
		m[y] = make([]bool, n)
		for x := range m[y] {
			px, py := whole.X+(float64(x)+0.5)*module, whole.Y+(float64(y)+0.5)*module
			for _, r := range area {
				if px > r.X && px < r.right() && py > r.Y && py < r.bottom() {
					m[y][x] = true
				}
			}
		}
	}
	return m
}

func TestQRRoundTrip(t *testing.T) {
	t.Parallel()
	// From 12 to 90 characters, for versions 1 to 6.
	for _, host := range []string{"a", "nas.example", "tapes.home.example.org", strings.Repeat("long-", 8) + "name.example.org", strings.Repeat("long-", 13) + "example.org"} {
		label := retro
		label.URL = "http://" + host + "/T007"
		s := sheets(t, Default(Case), label)[0]
		code := s.Shapes[len(s.Shapes)-1]
		for _, shape := range s.Shapes { // the code is the area that is as high as wide
			if b := bounds(shape); near(b.W, b.H) {
				code = shape
			}
		}
		area, _ := code.(Area)
		got, err := decodeQR(scan(area))
		if err != nil || got != label.URL {
			t.Errorf("%s is read as %q (%v)", label.URL, got, err)
		}

		// The light frame is four modules wide, on the label and free of text.
		b := bounds(area)
		frame := 4 * b.W / float64(len(scan(area)))
		quiet := b.inset(-frame, -frame)
		if !contains(s.Cells[0].Box, quiet) {
			t.Errorf("the frame %v of the code is not on the label %v", quiet, s.Cells[0].Box)
		}
		for _, shape := range s.Shapes {
			if o := bounds(shape).within(quiet); bounds(shape) != b && o.W > 0.03 && o.H > 0.03 {
				t.Errorf("%v is in the frame of the code", shape)
			}
		}
	}
}

// No line between two dark modules may be left uncovered, or a viewer shows it as
// a light seam.
func TestQRHasNoSeams(t *testing.T) {
	t.Parallel()
	d, err := qrCode(retro.URL, 22, 1)
	if err != nil {
		t.Fatal(err)
	}
	area := d.at(0, 0)
	covered := func(x, y float64) bool {
		for _, r := range area {
			if x > r.X+1e-9 && x < r.right()-1e-9 && y > r.Y+1e-9 && y < r.bottom()-1e-9 {
				return true
			}
		}
		return false
	}
	for y := range d.matrix {
		for x := range d.matrix {
			at := func(dx, dy float64) bool { return covered((float64(x)+dx)*d.module, (float64(y)+dy)*d.module) }
			dark := d.matrix[y][x]
			if at(0.5, 0.5) != dark {
				t.Fatalf("module %d, %d is wrong", x, y)
			}
			if dark && x+1 < len(d.matrix) && d.matrix[y][x+1] && !at(1, 0.5) {
				t.Fatalf("there is a seam to the right of %d, %d", x, y)
			}
			if dark && y+1 < len(d.matrix) && d.matrix[y+1][x] && !at(0.5, 1) {
				t.Fatalf("there is a seam below %d, %d", x, y)
			}
		}
	}
}
