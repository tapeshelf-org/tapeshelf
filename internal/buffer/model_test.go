package buffer

import (
	"fmt"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// The examples of the Model, for a full tape of each generation: the share of a network of one
// gigabit, and two slower ones. The speeds and sizes are in MB/s and GB.
func TestModel(t *testing.T) {
	hours := func(e Estimate) string { return fmt.Sprintf("%d, %.1f h", e.Stops, e.Time.Hours()) }
	for _, tt := range []struct {
		g       tape.Generation
		source  int64
		direct  string // how often the tape stops, and how long it takes
		size    int64  // that is proposed
		through string
		slower  string // through a disk that gives only as much as the drive needs
	}{
		{5, 110, "0, 3.8 h", 100, "3, 3.8 h", "0, 8.9 h"},
		{5, 47, "0, 8.9 h", 100, "9, 8.9 h", "0, 8.9 h"},
		{5, 38, "1122, 11.0 h", 100, "10, 11.0 h", "2, 11.0 h"},
		{5, 5, "5236, 83.3 h", 100, "14, 83.3 h", "13, 83.3 h"},
		{6, 110, "0, 6.3 h", 100, "7, 6.3 h", "0, 12.9 h"},
		{6, 38, "1446, 18.3 h", 100, "19, 18.3 h", "7, 18.3 h"},
		{7, 110, "0, 15.2 h", 100, "37, 15.2 h", "0, 16.3 h"},
		{7, 90, "705, 18.5 h", 100, "41, 18.5 h", "7, 18.5 h"},
		{8, 110, "214, 30.3 h", 150, "50, 30.3 h", "1, 30.3 h"},
		{9, 110, "6813, 45.5 h", 200, "56, 45.5 h", "34, 45.5 h"},
		{10, 110, "9629, 75.8 h", 300, "72, 75.8 h", "32, 75.8 h"},
	} {
		on := TapeFor(tt.g)
		m := ModelOf(on, tt.source*1e6)
		size := SizeFor(on)
		got := [3]string{hours(m.Direct()), hours(m.Through(size, 0)), hours(m.Through(size, m.Slowest))}
		if want := [3]string{tt.direct, tt.through, tt.slower}; got != want || size != tt.size*1e9 {
			t.Errorf("%s from %d MB/s with %d GB: %q, want %q with %d GB", tt.g.Printed(), tt.source, size/1e9, got, want, tt.size)
		}
	}
}

// Without a speed, nothing is known but the stops for each filled buffer.
func TestModelWithoutASpeed(t *testing.T) {
	m := ModelOf(TapeFor(5), 0)
	if m.Direct() != (Estimate{}) || m.Through(100e9, 0) != (Estimate{Stops: 14}) {
		t.Errorf("%+v, %+v", m.Direct(), m.Through(100e9, 0))
	}
}

func TestRoom(t *testing.T) {
	if room := RoomFor(100e9); room != 101e9 {
		t.Errorf("%d", room)
	}
}
