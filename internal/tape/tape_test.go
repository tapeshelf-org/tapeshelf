package tape

import (
	"errors"
	"strings"
	"testing"
)

func TestGenerationCompatibility(t *testing.T) {
	// The columns are tapes from LTO-4 to LTO-10: w can be written, r only read.
	for drive, want := range map[Generation]string{
		5:  ".w.....",
		6:  ".ww....",
		7:  ".rww...",
		8:  "...ww..",
		9:  "....ww.",
		10: "......w",
	} {
		var got strings.Builder
		for tape := Generation(4); tape <= 10; tape++ {
			switch {
			case drive.Writes(tape) && drive.Reads(tape):
				got.WriteByte('w')
			case drive.Writes(tape):
				got.WriteByte('?')
			case drive.Reads(tape):
				got.WriteByte('r')
			default:
				got.WriteByte('.')
			}
		}
		if got.String() != want {
			t.Errorf("%s drive: %s, want %s", drive, got.String(), want)
		}
	}
	if Generation(0).Reads(0) || Generation(5).Reads(0) {
		t.Error("a tape of unknown generation is readable")
	}
}

func TestGenerations(t *testing.T) {
	if len(Generations) != len(native) {
		t.Errorf("Generations has %d entries, and native %d", len(Generations), len(native))
	}
	for i, g := range Generations {
		capacity, speed := g.Native()
		if capacity == 0 || speed == 0 || !g.Writes(g) || g != Generations[0]+Generation(i) {
			t.Errorf("%s is not the next generation that a drive can write, or its size is not known", g)
		}
	}
}

func TestGenerationString(t *testing.T) {
	if got := Generation(5).String() + " " + Generation(0).String(); got != "lto5 unknown" {
		t.Errorf("got %q", got)
	}
}

func TestFormatOptionsValidate(t *testing.T) {
	for _, ok := range []FormatOptions{{"Photos Vol. 1", "T00003L5"}, {"Zdjęcia", "AB1234M8"}} {
		if err := ok.Validate(); err != nil {
			t.Errorf("%+v: %v", ok, err)
		}
	}
	for _, bad := range []FormatOptions{
		{"", "T00003L5"}, {"a\tb", "T00003L5"}, {"\xff", "T00003L5"}, {"Audio/Video Vol. 1", "T00003L5"}, {"e\u0301", "T00003L5"}, {" x", "T00003L5"},
		{"x", ""}, {"x", "T003"}, {"x", "T003L5"}, {"x", "t00003L5"}, {"x", "T00003L4"}, {"x", "T00003L5\n"},
	} {
		if bad.Validate() == nil {
			t.Errorf("%+v is accepted", bad)
		}
	}
}

func TestFitVolumeName(t *testing.T) {
	for _, tt := range []struct{ text, want string }{
		{"PS5 Vol. 1", "PS5 Vol. 1"},
		{"Audio/Video Vol. 1", "Audio-Video Vol. 1"},
		{"cafe\u0301 \t1\xff", "caf\u00e9 1"},
		{strings.Repeat("ż", 200), strings.Repeat("ż", 127)},
		{"\n ", ""},
	} {
		got := FitVolumeName(tt.text)
		if got != tt.want {
			t.Errorf("FitVolumeName(%q) = %q, want %q", tt.text, got, tt.want)
		}
		if err := (FormatOptions{got, "T00003L5"}).Validate(); (err == nil) != (got != "") {
			t.Errorf("%q: %v", got, err)
		}
	}
}

func TestFitLabel(t *testing.T) {
	for _, tt := range []struct{ text, want string }{
		{"", ""},
		{strings.Repeat("a", 160), strings.Repeat("a", 160)},
		{strings.Repeat("a", 161), strings.Repeat("a", 160)},
		{"a" + strings.Repeat("ż", 80), "a" + strings.Repeat("ż", 79)},
	} {
		if got := FitLabel(tt.text); got != tt.want {
			t.Errorf("FitLabel(%q) = %q, want %q", tt.text, got, tt.want)
		}
	}
}

func TestValidatePath(t *testing.T) {
	for _, ok := range []string{"a", "_tapeshelf/README.txt", "a b/ż", ".hidden", "...", strings.Repeat("x", 255),
		"caf\u00e9/写真/📼", "\ue000", // the last one is for private use
	} {
		if err := ValidatePath(ok); err != nil {
			t.Error(err)
		}
	}
	for _, bad := range []string{"", ".", "..", "/a", "a/", "a//b", "a/./b", "a/../b", "\xff", "a\tb", "a\x7f", "d/" + strings.Repeat("x", 256),
		strings.Repeat("d/", 1900) + "x",
		// LTFS would give these back with other bytes: a decomposed letter as macOS
		// writes it, the Angstrom sign, and characters that Unicode has not assigned.
		"cafe\u0301", "\u212b", "a\u0378", "\ufffe",
	} {
		if err := ValidatePath(bad); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("%q: %v, want ErrInvalidPath", bad, err)
		}
	}
}

func TestNeedsCleaning(t *testing.T) {
	for _, tt := range []struct {
		alerts []Alert
		want   bool
	}{
		{nil, false},
		{[]Alert{AlertReadFailure, AlertWriteFailure, AlertCleaningExpired}, false},
		{[]Alert{AlertReadFailure, AlertCleanNow}, true},
		{[]Alert{AlertCleanPeriodic}, true},
	} {
		if got := (Status{Alerts: tt.alerts}).NeedsCleaning(); got != tt.want {
			t.Errorf("alerts %v: %v, want %v", tt.alerts, got, tt.want)
		}
	}
}

func TestUnfit(t *testing.T) {
	blank := Tape{Cartridge: "C1", Label: "T001L5", Generation: 5, Content: ContentBlank}
	for want, change := range map[string]func(*Tape){
		"":                      func(*Tape) {},
		"chip in the cartridge": func(t *Tape) { t.Cartridge = "" },
		"which generation":      func(t *Tape) { t.Generation = 0 },
		"drive cannot use":      func(t *Tape) { t.Generation = 6 },
		"LTO-5 or newer":        func(t *Tape) { t.Generation, t.Cartridge = 4, "" }, // more than that the chip is unread
		"WORM":                  func(t *Tape) { t.Variant = VariantWORM },
		"may hold data":         func(t *Tape) { t.Content = ContentUnknown },
		"“T001L5” is not blank": func(t *Tape) { t.Content = ContentVolume },
		"write-protected":       func(t *Tape) { t.WriteProtected = true },
	} {
		tp := blank
		change(&tp)
		if got := Unfit(&tp, DriveInfo{Generation: 5}); (got == "") != (want == "") || !strings.Contains(got, want) {
			t.Errorf("Unfit = %q, want %q", got, want)
		}
	}
}

// Who repairs a tape after ErrNeedsRepair must not do it after ErrNoEnd.
func TestNoEndIsNoRepair(t *testing.T) {
	if errors.Is(ErrNoEnd, ErrNeedsRepair) || errors.Is(ErrNeedsRepair, ErrNoEnd) {
		t.Error("ErrNoEnd and ErrNeedsRepair are the same for errors.Is")
	}
	if (Tape{}).End != EndUnknown {
		t.Error("a tape of which nothing is said has an end")
	}
}
