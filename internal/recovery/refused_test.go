package recovery

import (
	"fmt"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/archiving"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// goesOn ends the setup, so that the instance writes tapes of its own.
func (r *rig) goesOn() {
	r.Helper()
	r.must(r.setup.End(r.Context()))
	r.drive.mu.Lock()
	r.drive.reading = false
	r.drive.mu.Unlock()
}

// refuses reads a tape that is not added, and checks that the job and the page say the same.
func (r *rig) refuses(t *fake.Tape, why string) {
	r.Helper()
	before := r.onTapes()
	r.says(r.read(t), why)
	r.found(FoundOther)
	if f, err := r.recovery.FoundIn(r.recovery.Drives()[0].Loaded); err != nil || f == nil || f.Why != why || f.Another {
		r.Errorf("the page gets %+v, %v", f, err)
	}
	if after := r.onTapes(); after != before {
		r.Errorf("the catalog has\n%s\nand had\n%s", after, before)
	}
}

// adds checks what the page says about a tape that was read after the setup: whether something on it was new, and
// what is missing. The files are those that the catalog has of the tape now.
func (r *rig) adds(number string, isNew bool, why string) {
	r.Helper()
	t, err := r.library.Tape(r.Context(), number)
	r.must(err)
	on, err := r.store.Read().SumOnTape(r.Context(), t.Row)
	r.must(err)
	want := catalog.Amount{}
	if isNew {
		want = catalog.Amount{Files: on.Files, Bytes: on.Bytes}
	}
	f, err := r.recovery.FoundIn(r.recovery.Drives()[0].Loaded)
	if err != nil || f == nil || f.Kind != FoundRead || f.Tape != number || f.Added != want || f.Why != why || on.Files == 0 {
		r.Errorf("the page gets %+v, %v, want %s with %+v new and %q", f, err, number, want, why)
	}
}

const (
	nothingSays = "Nothing says whether this tape belongs to this library, because its copy of the catalog cannot be read, and the catalog here does not know the tape. Its files were not added."
	byHand      = " They can be read without tapeshelf: /_tapeshelf/README.txt on the tape says how."
	ofBooks     = "belongs to another tape here, books Vol. 1"
)

// An older tape brought the catalog back, and a new tape got the number of one that it does not know.
func TestTheNumberIsTaken(t *testing.T) {
	with(t, func(r *rig) {
		games, docs, music := r.three()
		r.lose()
		r.read(games)
		r.goesOn()
		r.put(things("books"))
		newer := r.blank()
		r.archive("books", newer) // T002
		r.refuses(docs, "This tape is of this library, but the number T002 "+ofBooks+". Its files were not added."+byHand)

		// With its list alone, nothing says that it is of this library.
		r.must(docs.Corrupt(copied, 100))
		r.refuses(docs, "The number T002 "+ofBooks+", and nothing says whether this tape is of this library. Its files were not added."+byHand)
		r.says(r.read(music), "with a warning: false")

		// The same before the end of the setup.
		r.lose()
		r.read(newer)
		r.refuses(docs, "The number T002 "+ofBooks+", and nothing says whether this tape is of this library. Its files were not added."+byHand)
		r.must(docs.ClearFaults())
		r.refuses(docs, "This tape is of this library, but the number T002 "+ofBooks+". Its files were not added."+byHand)
	})
}

// Nothing speaks for a tape that has only its list of files. After the setup, no other tape can change that. Before
// its end, one can whose catalog knows it, as the job says.
func TestOnlyItsList(t *testing.T) {
	with(t, func(r *rig) {
		games, docs, music := r.three()
		r.put(things("films"))
		films := r.blank()
		r.archive("films", films)
		r.must(music.Corrupt(copied, 100))
		r.lose()
		r.read(games)
		r.goesOn()
		r.refuses(music, nothingSays+byHand)
		r.says(r.read(docs), "with a warning: false")
		r.adds("T002", true, "")
		r.says(r.read(docs), "with a warning: false")
		r.adds("T002", false, "")
		r.must(r.library.Change(r.Context(), func(t *library.Tx) error { return t.Lose("T002") }))
		r.read(docs)
		r.adds("T002", false, "")
		r.refuses(music, nothingSays+byHand)

		// Once more: a catalog that is newer and knows neither tape.
		r.lose()
		r.read(games)
		r.goesOn()
		r.put(things("books"))
		newer := r.blank()
		r.archive("books", newer) // T002
		r.lose()
		r.read(newer)
		r.refuses(music, nothingSays+" If it is yours, read another tape first that was written after it, and then this one again.")
		r.read(films)
		r.says(r.read(music), "The description of T003 is damaged") // its copy is
		r.has(true, "T001 wanted, T002 source, T003 read, T004 read")
	})
}

// A job waits for a blank tape and has chosen a number for it that is the one of a newer tape. The refusal says which
// job that is. When it is cancelled, the tape is added.
func TestAJobKeepsTheNumber(t *testing.T) {
	with(t, func(r *rig) {
		games, docs, _ := r.three()
		r.lose()
		r.read(games)
		r.goesOn()
		r.put(things("books"))
		r.insert(nil)
		j, err := r.engine.Queue(r.Context(), archiving.Spec("books", false))
		r.must(err)
		r.until(j.ID, job.Waiting)
		r.insert(docs)
		r.wait(10 * time.Second)
		_, err = r.engine.Skip(r.Context(), j.ID)
		r.must(err)
		r.refuses(docs, fmt.Sprintf("This tape is of this library, but job #%d keeps the number T002 for a new tape. Its files were not added. Cancel that job, read this tape again, and then start the job again: its tape gets another number.", j.ID))
		_, err = r.engine.Cancel(r.Context(), j.ID)
		r.must(err)
		r.says(r.read(docs), "with a warning: false")
		r.adds("T002", true, "")
	})
}

func TestRefusals(t *testing.T) {
	t.Parallel()
	one := &collected{Info: ontape.Info{Tape: "T002", VolumeUUID: "two"}}
	copied := &collected{Info: one.Info, Library: "x"}
	taken := []library.Tape{{ID: "T001", UUID: "one", Name: "A Vol. 1"}, {ID: "T002", UUID: "other"}}
	free := []library.Tape{{ID: "T001", UUID: "one"}, {ID: "T002", UUID: "two"}}
	for name, tt := range map[string]struct {
		c     *collected
		is    bond
		tapes []library.Tape
		inUse bool
		want  refusal
	}{
		"another library, with the same number": {copied, theirs, taken, true, refusal{otherLibrary, true}},
		"taken by a tape without a name":        {copied, ours, taken, true, refusal{why: "This tape is of this library, but the number T002 belongs to another tape here. Its files were not added." + byHand}},
		"a copy that proves nothing":            {copied, unclear, free, true, refusal{why: noEvidence}},
		"only its list":                         {one, theirs, free, true, refusal{why: nothingSays + byHand}},
		"only its list, before the end":         {one, theirs, free, false, refusal{why: nothingSays + " If it is yours, read another tape first that was written after it, and then this one again."}},
		"ours, with another volume":             {one, ours, free, true, refusal{why: "What this tape says about itself does not fit to what the catalog knows about T002 or its volume. Its files were not added." + byHand}},
	} {
		if got := refusalOf(tt.c, tt.is, tt.tapes, tt.inUse); got != tt.want {
			t.Errorf("%s: %+v, want %+v", name, got, tt.want)
		}
	}
}
