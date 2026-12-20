package spool

import (
	"context"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// A drive keeps its spool from one look to the next, as the registry needs it.
func TestAround(t *testing.T) {
	t.Parallel()
	shelf, err := fake.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var connected []tape.Drive
	for _, serial := range []string{"HU1", "HU2"} {
		d, err := shelf.AddDrive(fake.DriveOptions{Serial: serial, Generation: 5})
		if err != nil {
			t.Fatal(err)
		}
		connected = append(connected, d)
	}
	find := Around(func(context.Context) ([]tape.Drive, error) { return connected, nil }, Options{Dir: t.TempDir()})
	first, err := find(t.Context())
	if err != nil || len(first) != 2 {
		t.Fatalf("%v, %v", first, err)
	}
	for _, d := range first {
		if _, ok := d.(*Drive); !ok {
			t.Errorf("%T has no spool", d)
		}
	}
	connected = connected[1:]
	again, err := find(t.Context())
	if err != nil || len(again) != 1 || again[0] != first[1] {
		t.Errorf("after the first drive was gone: %v, %v", again, err)
	}
	connected = append(connected, first[0].(*Drive).Drive)
	if back, err := find(t.Context()); err != nil || len(back) != 2 || back[1] == first[0] {
		t.Errorf("a drive that comes back gets a new spool: %v, %v", back, err)
	}
}
