package tape

import (
	"strings"
	"testing"
)

const needsLTFS = "tapeshelf keeps everything in LTFS, which needs LTO-5 or newer."

// TestRefusal has every drive with every tape. The rows are the drives, the columns the
// tapes of LTO-1 to LTO-11: "w" is written, "r" only read, "." cannot be used, and "-" is
// older than LTFS.
func TestRefusal(t *testing.T) {
	for drive, want := range map[Generation]string{
		5:  "----w......",
		6:  "----ww.....",
		7:  "----rww....",
		8:  "----..ww...",
		9:  "----...ww..",
		10: "----.....w.",
	} {
		info := DriveInfo{Vendor: "IBM", Generation: drive}
		for i, kind := range want {
			its := Generation(i + 1)
			got := Refusal(info, &Tape{Generation: its})
			sentence := map[rune]string{
				'w': "",
				'r': "This is an " + its.Printed() + " tape. The " + drive.Printed() + " drive can read it, but not write to it.",
				'.': "This is an " + its.Printed() + " tape, which the " + drive.Printed() + " drive cannot use. It writes ",
				'-': "This is an " + its.Printed() + " tape. " + needsLTFS,
			}[kind]
			if kind == '.' {
				if !strings.HasPrefix(got, sentence) || !strings.HasSuffix(got, drive.Printed()+" tapes.") {
					t.Errorf("%s in %s: %q, want %q", its, drive, got, sentence)
				}
			} else if got != sentence {
				t.Errorf("%s in %s: %q, want %q", its, drive, got, sentence)
			}
			if (got == "") != drive.Writes(its) || (kind == 'r') != (drive.Reads(its) && !drive.Writes(its)) {
				t.Errorf("%s in %s: Reads and Writes say something else than %q", its, drive, got)
			}
		}
		for _, what := range []*Tape{{}, {Generation: drive, Variant: VariantWORM}, {Generation: drive, Variant: VariantM8}, {Variant: VariantM8}} {
			if Refusal(info, what) == "" {
				t.Errorf("%s writes to %+v", drive, what)
			}
		}
	}
	if got := Refusal(DriveInfo{Generation: 9}, &Tape{Generation: 7}); !strings.HasSuffix(got, "It writes LTO-8 and LTO-9 tapes.") {
		t.Error(got)
	}
}

func TestRefusedDrives(t *testing.T) {
	for _, tt := range []struct {
		drive DriveInfo
		want  string
	}{
		{DriveInfo{Vendor: "HP"}, "This is no LTO drive that tapeshelf knows. " + needsLTFS},
		{DriveInfo{Vendor: "HP", Generation: 4}, "This is an LTO-4 drive. " + needsLTFS},
		{DriveInfo{Vendor: "HP", Generation: 1}, "This is an LTO-1 drive. " + needsLTFS},
		{DriveInfo{Vendor: "HP", Generation: 5}, ""},
		{DriveInfo{Vendor: "QUANTUM", Generation: 9}, ""},
		{DriveInfo{Vendor: "IBM", Generation: 10}, ""},
		{DriveInfo{Vendor: "tapeshelf", Generation: 10, Simulated: true}, ""},
		{DriveInfo{Vendor: "HPE", Generation: 10}, "This is an LTO-10 drive of HPE. LTFS can use LTO-10 drives only if they are from IBM, so tapeshelf cannot use it either."},
		{DriveInfo{Vendor: "IBM", Generation: 11}, "This is an LTO-11 drive, which is newer than this version of tapeshelf."},
	} {
		if got := Refusal(tt.drive, nil); got != tt.want {
			t.Errorf("%+v: %q, want %q", tt.drive, got, tt.want)
		}
		// Nothing is ever written in a drive that is refused, whatever is in it.
		if got := Refusal(tt.drive, &Tape{Generation: tt.drive.Generation}); got != tt.want {
			t.Errorf("%+v with a tape: %q, want %q", tt.drive, got, tt.want)
		}
	}
}

// TestWhatAGenerationIs has the numbers that other code relies on.
func TestWhatAGenerationIs(t *testing.T) {
	for _, g := range Generations {
		_, speed := g.Native()
		if slowest := g.Slowest(); slowest <= 0 || slowest > speed {
			t.Errorf("%s: the slowest speed is %d, the highest %d", g, slowest, speed)
		}
		usual, longest := g.Calibration()
		if (usual > 0) != (g == 9) || usual > longest {
			t.Errorf("%s is calibrated for %v, at most %v", g, usual, longest)
		}
		if id := MediaID(g, Ordinary); (FormatOptions{"x", "T00003" + id}).Validate() != nil {
			t.Errorf("%s: a barcode with %q is not valid", g, id)
		}
	}
	for id, tt := range map[string]Tape{
		"L9": {Generation: 9}, "M8": {Generation: 8, Variant: VariantM8}, "LA": {Generation: 10}, "PA": {Generation: 10, Variant: VariantP}, "": {Generation: 4},
	} {
		if got := tt.MediaID(); got != id {
			t.Errorf("%+v has the media ID %q, want %q", tt, got, id)
		}
	}
	if Generation(0).Slowest() != 0 {
		t.Error("an unknown generation has a speed")
	}
}
