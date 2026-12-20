package worktape

import (
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// The spool is the buffer, so the pipeline has a small one, and never collects files on the disk of
// the server.
func TestOptions(t *testing.T) {
	s := &Spool{}
	for _, tt := range []struct{ buffer, want int64 }{{4e9, 64e6}, {64e6, 64e6}, {1e6, 1e6}} {
		o := s.Options(pipeline.Options{Buffer: tt.buffer, StageBelow: 1e8, Staging: "/staging", StallAfter: time.Minute})
		if o.Buffer != tt.want || o.StageBelow != 0 || o.Staging != "" || o.StallAfter != time.Minute {
			t.Errorf("with a buffer of %d, the options are %+v", tt.buffer, o)
		}
	}
}

// The progress is that of the tape, and a file counts when the tape has all of it.
func TestGotten(t *testing.T) {
	s := &Spool{}
	s.From(job.Amount{Bytes: 500, Files: 5})
	done := job.Amount{Bytes: 500, Files: 5}
	hand := func(bytes int64) { done.Bytes += bytes; done.Files++; s.Handed(done) }
	want := func(what string, waiting, inHand int64, bytes, files, more int64) {
		t.Helper()
		if got, next := s.gotten(tape.SpoolState{Room: 1000, Waiting: waiting}, done, inHand); got != (job.Amount{Bytes: bytes, Files: files}) || next != more {
			t.Errorf("%s: the tape has %+v and %d, want %d, %d and %d", what, got, next, bytes, files, more)
		}
	}
	hand(100)
	hand(200)
	want("nothing moved", 300, 0, 500, 5, 0)
	want("a file and a half", 100, 400, 700, 6, 0)
	want("the spool says less for a moment", 250, 0, 700, 6, 0)
	hand(0)
	want("everything", 0, 0, 800, 8, 0)
	want("a file that is larger than the spool", 0, 3000, 800, 8, 2000)
}
