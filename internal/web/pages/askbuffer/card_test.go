package askbuffer

import (
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/buffer"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

// news is what a.BufferNews returns for some jobs, the newest first.
func news(folder storage.OwnFolder, records ...buffer.Record) app.Buffer {
	folder.Path = "/staging"
	now := buffer.Now{At: golden.Now, Generation: 5, Size: 100e9, StageBelow: 47e6, Folder: folder, Mounts: []storage.Mount{
		{Path: "/storage/movies", Kind: storage.Network, Disk: "server nas"}, {Path: "/storage/tv", Kind: storage.Local, Disk: "device sdb"},
		// Nobody has written from here, so it is not for the card.
		{Path: "/storage/cloud", Speed: storage.Speed{State: storage.Measured, BytesPerSecond: 18e6}},
	}}
	return app.Buffer{Folder: folder, StageBelow: now.StageBelow, Sources: buffer.News(buffer.Advise(records, now), now.At)}
}

func record(job int64, source string, f pipeline.Flow) buffer.Record {
	f.Bytes, f.Largest, f.Took, f.Read, f.ReadTime = 300e9, 40e9, 3*time.Hour, 300e9, 10_000*time.Second
	return buffer.Record{Job: job, Source: source, At: golden.Now.Add(time.Duration(job) * time.Minute), Tape: buffer.TapeFor(5), Disk: "device sdb", Flow: f}
}

func TestCard(t *testing.T) {
	missing := storage.OwnFolder{State: storage.Missing}
	there := storage.OwnFolder{State: storage.Available, Kind: storage.Local, FreeBytes: 900e9, Disk: "device sdb"}
	direct := pipeline.Flow{Stops: 220, Refused: 300e9, Obstacle: pipeline.NoFolder}
	same := pipeline.Flow{Stops: 220, Refused: 300e9, Obstacle: pipeline.SameDisk}
	for name, n := range map[string]app.Buffer{
		"nothing":   news(missing),
		"two":       news(missing, record(8, "/storage/tv", direct), record(7, "/storage/movies", direct)),
		"same-disk": news(there, record(8, "/storage/tv", same)),
		"works":     news(there, record(8, "/storage/movies", pipeline.Flow{Staged: 300e9, Refills: 2}), record(7, "/storage/movies", direct)),
	} {
		golden.Check(t, name, Card(NewCard("jobs-buffer", n)))
	}
}

// After the job, somebody has mounted a folder on the disk of the files. The page must not say any
// more that there is none.
func TestTheReasonIsThatOfNow(t *testing.T) {
	there := storage.OwnFolder{State: storage.Available, Kind: storage.Local, FreeBytes: 900e9, Disk: "device sdb"}
	b := news(there, record(8, "/storage/tv", pipeline.Flow{Stops: 220, Refused: 300e9, Obstacle: pipeline.NoFolder}))
	if got := NewStory(b.Sources[0], "/staging", 47e6).Reason; !strings.Contains(got, "is on the same disk as the files") {
		t.Error(got)
	}
}

// Every question has the numbers of the user, in the order in which they are needed, and does
// not hide that a job takes longer.
func TestStory(t *testing.T) {
	b := news(storage.OwnFolder{State: storage.Missing}, record(7, "/storage/movies", pipeline.Flow{Stops: 220, Refused: 300e9, Obstacle: pipeline.NoFolder}))
	s := NewCard("x", b).Asks[0].Story
	all := strings.Join([]string{s.Stops, s.Why, s.Wears, s.With, s.Change, s.Takes}, "\n")
	for _, want := range []string{
		"In job #7, the tape has stopped 220 times in 3 h", "come at 30 MB/s and the drive needs at least 47 MB/s", copy.BufferStops, copy.BufferWith,
		"A full LTO-5 tape would stop about 14 times, not 1,100.", "It would take longer: about 18 h, not about 15 h",
	} {
		before, after, found := strings.Cut(all, want)
		if !found {
			t.Fatalf("%q is missing or comes too early in what is left:\n%s", want, before)
		}
		all = after
	}
}
