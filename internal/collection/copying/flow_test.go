package copying

import (
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/buffer"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
)

// A copy comes from the staging folder, so that is the source whose speed counts. It has the
// whole tape, and nothing goes through the folder a second time.
func TestHowSteadilyACopyWasWritten(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.original()
		id, err := r.queue(Request{Tape: number, Copy: 2})
		r.must(err)
		if j := r.serve(id, tp, nil); j.State != job.Done {
			t.Fatal(r.says(id))
		}
		records, err := r.flows.OfJob(t.Context(), id)
		r.must(err)
		if len(records) != 1 {
			t.Fatalf("%+v", records)
		}
		var size int64
		for _, f := range r.recorded("T101") {
			size += f.Size
		}
		f := records[0]
		if f.Source != r.staging || f.Bytes != size || f.Stops != 0 || f.Staged+f.Refused != 0 || f.Tape != (buffer.Tape{Generation: 5, Capacity: capacity}) || f.Disk != "device sdb" {
			t.Errorf("%+v, want %d bytes", f, size)
		}
	})
}
