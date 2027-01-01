package fake

import (
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/tapetest"
)

func TestConformance(t *testing.T) {
	for _, tt := range []struct {
		name   string
		silent bool
	}{{"a drive that says whether the end is there", false}, {"a drive that cannot say it", true}} {
		t.Run(tt.name, func(t *testing.T) {
			tapetest.Run(t, func(t *testing.T) tapetest.Bench {
				s, err := Open(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				d, err := s.AddDrive(DriveOptions{Serial: "HU1", Generation: 5, Speed: Instant, EndUnknown: tt.silent})
				if err != nil {
					t.Fatal(err)
				}
				blank, err := s.AddTape(TapeOptions{Generation: 5})
				if err != nil {
					t.Fatal(err)
				}
				if err := d.Insert(blank); err != nil {
					t.Fatal(err)
				}
				cut := func(*testing.T) {
					d.PowerOff()
					d.PowerOn()
				}
				b := tapetest.Bench{Drive: d, CutPower: cut, FillTape: true}
				if !tt.silent { // TestNoEndInADriveThatCannotSayIt has the other one
					b.LoseEnd = func(t *testing.T) {
						d.LoseEnd()
						cut(t)
					}
				}
				return b
			})
		})
	}
}

var _ tape.Volume = (*volume)(nil)
