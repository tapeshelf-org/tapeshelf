package worktape

import (
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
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

// What the user sees of the spool comes from its own numbers. A program on the other computer that does
// not know yet when the tape starts, says nothing, and then nobody else makes that up.
func TestBuffer(t *testing.T) {
	const gb = int64(1e9)
	sent := func(bytes, more, rest int64) *Spool {
		return &Spool{sent: job.Amount{Bytes: bytes * gb}, more: more * gb, rest: rest * gb}
	}
	for _, tt := range []struct {
		name   string
		s      *Spool
		state  tape.SpoolState
		onTape int64
		want   job.Buffer
	}{
		{"collecting", sent(20, 8, 2), tape.SpoolState{Waiting: 20 * gb, Room: 200 * gb, Starts: 53 * gb}, 0,
			job.Buffer{Arrived: 28 * gb, Waiting: 28 * gb, Room: 200 * gb, Starts: 53 * gb}},
		{"a large file has to be complete", sent(20, 8, 60), tape.SpoolState{Waiting: 20 * gb, Room: 200 * gb, Starts: 53 * gb}, 0,
			job.Buffer{Arrived: 28 * gb, Waiting: 28 * gb, Room: 200 * gb, Starts: 88 * gb}},
		{"or the spool is full", sent(20, 8, 600), tape.SpoolState{Waiting: 20 * gb, Room: 200 * gb, Starts: 200 * gb}, 0,
			job.Buffer{Arrived: 28 * gb, Waiting: 28 * gb, Room: 200 * gb, Starts: 200 * gb}},
		{"an older program there", sent(20, 8, 2), tape.SpoolState{Waiting: 20 * gb, Room: 200 * gb}, 0,
			job.Buffer{Arrived: 28 * gb, Waiting: 28 * gb, Room: 200 * gb}},
		{"the tape runs", sent(72, 0, 0), tape.SpoolState{Waiting: 30 * gb, Room: 200 * gb, Writing: true, Stops: 2}, 42 * gb,
			job.Buffer{Arrived: 72 * gb, Waiting: 30 * gb, Room: 200 * gb, Runs: true, Stops: 2}},
	} {
		if got := tt.s.buffer(tt.state, tt.onTape); *got != tt.want {
			t.Errorf("%s: %+v, want %+v", tt.name, *got, tt.want)
		}
	}
}
