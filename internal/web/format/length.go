package format

import (
	"math"
	"strconv"
	"strings"
)

// Millimetres writes a length as somebody may have typed it, with all its digits:
// "70 mm", "16.9 mm". ParseMillimetres reads it.
func Millimetres(mm float64) string { return digits(mm) + " mm" }

// Shift writes how far something moves, with its sign: "+0.3 mm", "−0.5 mm", "0 mm".
func Shift(mm float64) string {
	if mm > 0 {
		return "+" + Millimetres(mm)
	}
	return Millimetres(mm)
}

// Size writes a width and a height: "70 × 16.9 mm".
func Size(width, height float64) string { return digits(width) + " × " + Millimetres(height) }

func digits(mm float64) string {
	return strings.Replace(strconv.FormatFloat(mm+0, 'f', -1, 64), "-", "−", 1) // +0 turns -0 into 0
}

// ParseMillimetres reads a length as people type it: "16.9", "16,9 mm", "+0.3mm",
// "−0.5 mm". It returns false for anything else, also for a number without a meaning
// as a length, such as "inf".
func ParseMillimetres(text string) (float64, bool) {
	text = strings.ToLower(strings.TrimSpace(text))
	text = strings.TrimSpace(strings.TrimSuffix(text, "mm"))
	text = strings.NewReplacer("−", "-", "–", "-", ",", ".").Replace(text)
	if strings.Trim(text, "+-.0123456789") != "" {
		return 0, false
	}
	mm, err := strconv.ParseFloat(text, 64)
	return mm, err == nil && !math.IsInf(mm, 0)
}
