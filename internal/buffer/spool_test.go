package buffer

import (
	"testing"
	"time"
)

func TestTheSlowestPartOfTheWay(t *testing.T) {
	t.Parallel()
	const mb, gb = 1e6, 1e9
	// The example of design/screens/DrivesAgent.html: the network brings 62 MB/s to a spool of
	// 200 GB on a disk that is fast enough.
	usual := Way{Generation: 5, Spool: 200 * gb, Arrive: 62 * mb, Network: 64 * mb, Alone: 231 * mb, Both: 182 * mb}
	for _, c := range []struct {
		name   string
		way    func(w *Way)
		ok     bool
		want   SpoolAdvice
		within time.Duration // of Full.Time, which is rounded to seconds
	}{
		{"the network", func(*Way) {}, true, SpoolAdvice{Slowest: PartNetwork, Speed: 62 * mb, Full: Estimate{Stops: 4, Time: 6*time.Hour + 43*time.Minute + 14*time.Second}}, 0},
		{"the NAS, which is slower than the network", func(w *Way) { w.Network = 110 * mb }, true,
			SpoolAdvice{Slowest: PartSource, Speed: 62 * mb, Full: Estimate{Stops: 4, Time: 6*time.Hour + 43*time.Minute + 14*time.Second}}, 0},
		{"the drive, when everything else is faster", func(w *Way) { w.Arrive, w.Network = 160*mb, 170*mb }, true,
			SpoolAdvice{Slowest: PartDrive, Speed: 140 * mb, Full: Estimate{Time: 2*time.Hour + 58*time.Minute + 34*time.Second}}, 0},
		{"the disk while files arrive", func(w *Way) { w.Arrive, w.Network, w.Both = 160*mb, 170*mb, 100*mb }, true,
			SpoolAdvice{Slowest: PartDisk, Speed: 100 * mb, Full: Estimate{Time: 4*time.Hour + 10*time.Minute}}, 0},
		{"a disk that takes turns, with a spool that is too small for LTO-9", func(w *Way) {
			w.Generation, w.Arrive, w.Network, w.Both, w.Turns, w.Spool = 9, 110*mb, 112*mb, 0, true, 100*gb
		}, true, SpoolAdvice{
			Slowest: PartNetwork, Speed: 110 * mb,
			Full: Estimate{Stops: 179, Time: 67*time.Hour + 6*time.Minute}, Size: 200 * gb,
			With: Estimate{Stops: 89, Time: 67*time.Hour + 6*time.Minute},
		}, time.Minute},
		{"a disk that is too slow even alone", func(w *Way) { w.Alone, w.Both = 40*mb, 30*mb }, true,
			SpoolAdvice{Slowest: PartDisk, Speed: 30 * mb, Useless: true, Full: Estimate{Stops: 872, Time: 10*time.Hour + 25*time.Minute}}, time.Minute},
		{"without files that have come", func(w *Way) { w.Arrive = 0 }, false, SpoolAdvice{}, 0},
		{"without the network", func(w *Way) { w.Network = 0 }, false, SpoolAdvice{}, 0},
		{"without the disk", func(w *Way) { w.Alone, w.Both = 0, 0 }, false, SpoolAdvice{}, 0},
		{"without the generation", func(w *Way) { w.Generation = 0 }, false, SpoolAdvice{}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := usual
			c.way(&w)
			got, ok := w.Advise()
			if ok != c.ok {
				t.Fatalf("ok is %v", ok)
			}
			if d := got.Full.Time - c.want.Full.Time; d > c.within || -d > c.within {
				t.Errorf("a full tape takes %v, want %v", got.Full.Time, c.want.Full.Time)
			}
			if d := got.With.Time - c.want.With.Time; d > c.within || -d > c.within {
				t.Errorf("with the proposal, a full tape takes %v, want %v", got.With.Time, c.want.With.Time)
			}
			got.Full.Time, got.With.Time, c.want.Full.Time, c.want.With.Time = 0, 0, 0, 0
			got.From, got.To = 0, 0 // TestTheDriveOfTheWay
			if got != c.want {
				t.Errorf("got %+v\nwant %+v", got, c.want)
			}
		})
	}
}

// The advice has the speeds of the drive, so a page needs no other calculation.
func TestTheDriveOfTheWay(t *testing.T) {
	t.Parallel()
	a, ok := Way{Generation: 5, Spool: 200e9, Arrive: 62e6, Network: 64e6, Alone: 231e6, Both: 182e6}.Advise()
	if !ok || a.From != 47e6 || a.To != 140e6 {
		t.Errorf("%+v", a)
	}
}
