package buffer

import (
	"fmt"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// The examples of the Model, for a full tape of each generation: the share of a network of one
// gigabit, and two slower ones. The speeds and sizes are in MB/s and GB.
func TestModel(t *testing.T) {
	hours := func(d time.Duration) string { return fmt.Sprintf("%.1f h", d.Hours()) }
	for _, tt := range []struct {
		g              tape.Generation
		source         int64
		direct         string // how often the tape stops, and how long it takes
		size           int64  // that is proposed
		through        string
		disk           int64 // another disk for the buffer, if not 0
		throughASlower string
	}{
		{5, 110, "0, 3.8 h", 100, "14, 6.8 h", 0, ""},
		{5, 47, "0, 8.9 h", 100, "14, 11.8 h", 0, ""},
		{5, 38, "1122, 11.0 h", 100, "14, 13.9 h", 46, "138, 20.0 h"},
		{5, 5, "5236, 83.3 h", 100, "14, 86.3 h", 0, ""},
		{6, 110, "0, 6.3 h", 100, "24, 10.7 h", 0, ""},
		{6, 38, "1446, 18.3 h", 100, "24, 22.6 h", 0, ""},
		{7, 110, "0, 15.2 h", 100, "59, 20.7 h", 0, ""},
		{7, 90, "705, 18.5 h", 100, "59, 24.1 h", 0, ""},
		{8, 110, "214, 30.3 h", 150, "79, 41.4 h", 100, "1364, 63.6 h"},
		{9, 110, "6813, 45.5 h", 200, "89, 62.1 h", 0, ""},
		{10, 110, "9629, 75.8 h", 300, "99, 96.6 h", 0, ""},
	} {
		on := TapeFor(tt.g)
		m := ModelOf(on, tt.source*1e6)
		size := SizeFor(on)
		direct, through := m.Direct(), m.Through(size, 0)
		got := [3]string{
			fmt.Sprintf("%d, %s", direct.Stops, hours(direct.Time)),
			fmt.Sprintf("%d, %s", through.Stops, hours(through.Time)),
		}
		if tt.disk > 0 {
			slower := m.Through(size, tt.disk*1e6)
			got[2] = fmt.Sprintf("%d, %s", slower.Stops, hours(slower.Time))
		}
		if want := [3]string{tt.direct, tt.through, tt.throughASlower}; got != want || size != tt.size*1e9 {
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

// A file never goes through the buffer in part.
func TestRoom(t *testing.T) {
	if a, b := RoomFor(100e9, 40e9), RoomFor(100e9, 400e9); a != 101e9 || b != 401e9 {
		t.Errorf("%d and %d", a, b)
	}
}
