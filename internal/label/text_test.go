package label

import (
	"slices"
	"strings"
	"testing"
)

func TestClean(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"Zażółć gęślą jaźń":             "Zażółć gęślą jaźń",
		"Zaz\u0307o\u0301\u0142c\u0301": "Zażółć", // as a Mac stores it
		"Привет, Ελλάδα, Straße":        "Привет, Ελλάδα, Straße",
		"写真 2024":                       "□□ 2024",
		"Games 🎮":                       "Games □",
		"👨‍👩‍👧 family":                  "□□□ family", // the joiners between them are invisible
		"❤️":                            "❤",          // Inter has this one
		"a\tb\n  c\u00a0d ":             "a b c d",
		"x\x00\x1b\u200b\u202ey":        "xy",
		"bad \xff byte":                 "bad □ byte",
		"":                              "",
	} {
		if got := Regular.clean(in); got != want {
			t.Errorf("%q becomes %q, want %q", in, got, want)
		}
		if got := Bold.clean(in); got != want {
			t.Errorf("in bold, %q becomes %q, want %q", in, got, want)
		}
	}
}

// Every character of JetBrains Mono is 0.6 times as wide as its size.
func TestWidth(t *testing.T) {
	t.Parallel()
	if got := Mono.width("T007", 10); !near(got, 24) {
		t.Errorf("T007 is %v mm wide, want 24", got)
	}
	if a, b := Regular.width("Wide", 10), Bold.width("Wide", 10); a >= b || a < 15 || b > 30 {
		t.Errorf("widths of regular and bold text: %v and %v", a, b)
	}
}

func TestFit(t *testing.T) {
	t.Parallel()
	text := "Family archive"
	full := Bold.width(text, 4)
	tests := []struct {
		name  string
		width float64
		size  float64
		want  string
	}{
		{"enough room", full + 1, 4, text},
		{"exactly", full, 4, text},
		{"smaller", full * 0.8, 3.2, text},
		{"as small as allowed", full * 0.75, 3, text},
		{"cut", Bold.width("Family ar…", 3) + 0.1, 3, "Family ar…"},
		{"no dot or space before the ellipsis", Bold.width("Family…", 3) + 0.1, 3, "Family…"},
	}
	for _, test := range tests {
		f := fit(Bold, 4, test.width, text)
		if !near(f.size, test.size) || f.text != test.want || f.width() > test.width+1e-6 {
			t.Errorf("%s: %q at %.2f mm, %.2f of %.2f mm wide; want %q at %.2f mm", test.name, f.text, f.size, f.width(), test.width, test.want, test.size)
		}
	}
	if f := fitWhole(Mono, 10, 6, "T007"); f.text != "T007" || !near(f.width(), 6) {
		t.Errorf("a number becomes %q, %v mm wide", f.text, f.width())
	}
}

func TestWrap(t *testing.T) {
	t.Parallel()
	width := Regular.width("one two three", 3) + 0.01
	for _, test := range []struct {
		text string
		n    int
		want []string
	}{
		{"", 3, nil},
		{"one two", 3, []string{"one two"}},
		{"one two three four five", 3, []string{"one two three", "four five"}},
		{"one two three four five", 1, []string{"one two thr…"}},
		{"one two three", 0, nil},
		{"one two · three four", 3, []string{"one two", "three four"}},
		{"one two thre · four", 3, []string{"one two thre", "four"}},
		{"one " + strings.Repeat("m", 30), 3, []string{"one", "mmmmmm…"}},
	} {
		var got []string
		for _, f := range wrap(Regular, 3, width, test.n, test.text) {
			if f.width() > width {
				t.Errorf("%q is too wide", f.text)
			}
			got = append(got, f.text)
		}
		if !slices.Equal(got, test.want) {
			t.Errorf("%q in %d lines: %q, want %q", test.text, test.n, got, test.want)
		}
	}
}
