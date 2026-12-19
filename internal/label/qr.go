package label

import (
	"fmt"
	"image/color"
	"math"

	"github.com/boombuler/barcode/qr"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
)

const (
	// minModule is the smallest module that phones read reliably, in dots:
	// 0.25 mm.
	minModule = 6
)

// qrMatrix has the dark modules of a QR code by row and column.
type qrMatrix [][]bool

func encodeQR(text string) (qrMatrix, error) {
	// Level M can restore 15 % of the code.
	code, err := qr.Encode(text, qr.M, qr.Auto)
	if err != nil {
		return nil, err
	}
	n := code.Bounds().Dx()
	m := make(qrMatrix, n)
	for y := range m {
		m[y] = make([]bool, n)
		for x := range m[y] {
			m[y][x] = color.GrayModel.Convert(code.At(x, y)).(color.Gray).Y < 128
		}
	}
	return m, nil
}

// qrDrawing is a QR code in which a module is a whole number of dots wide.
type qrDrawing struct {
	matrix qrMatrix
	module float64 // in millimetres
}

// size is the width of the dark part. ISO/IEC 18004 asks for a light frame of
// four modules around it, for which the caller leaves room.
func (d qrDrawing) size() float64 { return float64(len(d.matrix)) * d.module }

// qrCode returns a code that is at most size wide, with modules of at most module.
func qrCode(text string, size, module float64) (qrDrawing, error) {
	m, err := encodeQR(text)
	dots := 0.0
	if err == nil {
		dots = math.Floor(min(size/float64(len(m)), module) / dot)
	}
	if dots < minModule {
		return qrDrawing{}, &fault.Error{
			Code:    fault.BadRequest,
			Message: fmt.Sprintf("The address of tapeshelf is too long for a QR code of %.0f mm. Use larger case labels or a shorter address.", size),
			Cause:   err,
		}
	}
	return qrDrawing{m, dots * dot}, nil
}

// at returns the dark modules of a code that starts at x and y. They are joined
// to rows and to columns, which overlap. So there is no seam between two dark
// modules where a viewer could let the paper shine through.
func (d qrDrawing) at(x, y float64) Area {
	x, y = math.Round(x/dot)*dot, math.Round(y/dot)*dot
	n := len(d.matrix)
	var area Area
	for i := range n {
		for from, to := range runs(n, func(j int) bool { return d.matrix[i][j] }) {
			area = append(area, Rect{x + float64(from)*d.module, y + float64(i)*d.module, float64(to-from) * d.module, d.module})
		}
		for from, to := range runs(n, func(j int) bool { return d.matrix[j][i] }) {
			if to-from > 1 {
				area = append(area, Rect{x + float64(i)*d.module, y + float64(from)*d.module, d.module, float64(to-from) * d.module})
			}
		}
	}
	return area
}

// runs yields the start and the end of every run of dark modules in a row of n.
func runs(n int, dark func(int) bool) func(yield func(from, to int) bool) {
	return func(yield func(from, to int) bool) {
		for from := 0; from < n; from++ {
			to := from
			for to < n && dark(to) {
				to++
			}
			if to > from && !yield(from, to) {
				return
			}
			from = to
		}
	}
}
