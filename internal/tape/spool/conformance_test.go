package spool

import (
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/tapetest"
)

// A caller that knows nothing of the spool finds an ordinary volume, also if the spool is so small
// that files pass through it, and if there is none.
func TestConformance(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		size int64
	}{{"a large spool", 3e6}, {"a small spool", 20e3}, {"a spool without room", 100}} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tapetest.Run(t, func(t *testing.T) tapetest.Bench {
				s, err := fake.Open(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				d, err := s.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: fake.Instant})
				if err != nil {
					t.Fatal(err)
				}
				blank, err := s.AddTape(fake.TapeOptions{Generation: 5})
				if err != nil {
					t.Fatal(err)
				}
				if err := d.Insert(blank); err != nil {
					t.Fatal(err)
				}
				return tapetest.Bench{
					Drive:    New(d, Options{Dir: t.TempDir(), Size: tt.size, Least: 1000}),
					CutPower: func(*testing.T) { d.PowerOff(); d.PowerOn() },
					LoseEnd:  func(*testing.T) { d.LoseEnd(); d.PowerOff(); d.PowerOn() },
					FillTape: true,
				}
			})
		})
	}
}

var _ tape.Drive = (*Drive)(nil)
