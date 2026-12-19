package catalog

import "testing"

func TestTapeStatusOfEveryCombination(t *testing.T) {
	for _, tt := range []struct {
		onNAS  bool
		copies int
		queued bool
		want   TapeStatus
	}{
		{true, 0, false, Waiting},
		{true, 0, true, Queued},
		{true, 1, false, OnTape},
		{true, 1, true, OnTape}, // a second copy is queued
		{true, 2, false, OnTape},
		{true, 2, true, OnTape},
		{false, 0, false, Lost},
		{false, 0, true, Lost}, // the job will not find it
		{false, 1, false, OnlyCopy},
		{false, 1, true, OnlyCopy},
		{false, 2, false, OnTape},
		{false, 2, true, OnTape},
		{false, 3, false, OnTape},
	} {
		facts := Facts{OnNAS: tt.onNAS, Copies: tt.copies, Queued: tt.queued}
		if got := facts.TapeStatus(); got != tt.want {
			t.Errorf("%+v = %s, want %s", facts, got, tt.want)
		}
	}
}

func TestCopies(t *testing.T) {
	whole := func(tape int64, readable bool) Location { return Location{Tape: tape, Size: 100, Readable: readable} }
	part := func(tape, offset, size int64) Location {
		return Location{Tape: tape, PartOffset: offset, Size: size, Readable: true}
	}
	for name, tt := range map[string]struct {
		size      int64
		locations []Location
		want      int
	}{
		"nothing":                     {100, nil, 0},
		"one tape":                    {100, []Location{whole(1, true)}, 1},
		"not readable":                {100, []Location{whole(1, false)}, 0},
		"one of two is readable":      {100, []Location{whole(1, false), whole(2, true)}, 1},
		"two tapes":                   {100, []Location{whole(1, true), whole(2, true)}, 2},
		"twice on one tape":           {100, []Location{whole(1, true), whole(1, true)}, 1},
		"an empty file":               {0, []Location{{Tape: 1, Readable: true}}, 1},
		"an empty file nowhere":       {0, nil, 0},
		"split over two tapes":        {100, []Location{part(1, 0, 60), part(2, 60, 40)}, 1},
		"the end is missing":          {100, []Location{part(1, 0, 60)}, 0},
		"the start is missing":        {100, []Location{part(2, 60, 40)}, 0},
		"a gap":                       {100, []Location{part(1, 0, 30), part(2, 60, 40)}, 0},
		"two copies of both parts":    {100, []Location{part(1, 0, 60), part(2, 60, 40), part(3, 0, 60), part(4, 60, 40)}, 2},
		"two copies of one part":      {100, []Location{part(1, 0, 60), part(2, 60, 40), part(3, 0, 60)}, 1},
		"copies split at other bytes": {100, []Location{part(1, 0, 60), part(2, 60, 40), part(3, 0, 50), part(4, 50, 50)}, 2},
		"parts that overlap":          {100, []Location{part(1, 0, 60), part(2, 40, 60)}, 1},
		"a whole and a split copy":    {100, []Location{whole(1, true), part(2, 0, 60), part(3, 60, 40)}, 2},
	} {
		if got := Copies(tt.size, tt.locations); got != tt.want {
			t.Errorf("%s: %d copies, want %d", name, got, tt.want)
		}
	}
}

func TestNextVersion(t *testing.T) {
	// The content 0 is not known.
	v := func(n, size, mtime, content int64) version { return version{n, size, mtime, content} }
	none := history{}
	onTape := history{onTape: true}
	for name, tt := range map[string]struct {
		current, seen version
		history       history
		want          version
		change        change
	}{
		"nothing happened":              {v(1, 10, 5, 7), v(0, 10, 5, 0), none, v(1, 10, 5, 7), unchanged},
		"read again":                    {v(1, 10, 5, 7), v(0, 10, 5, 7), none, v(1, 10, 5, 7), unchanged},
		"read for the first time":       {v(1, 10, 5, 0), v(0, 10, 5, 7), none, v(1, 10, 5, 7), unchanged},
		"only another time":             {v(1, 10, 5, 7), v(0, 10, 6, 7), onTape, v(1, 10, 6, 7), unchanged},
		"another time, not read":        {v(1, 10, 5, 7), v(0, 10, 6, 0), onTape, v(2, 10, 6, 0), changed},
		"another size, on tape":         {v(1, 10, 5, 7), v(0, 11, 6, 0), onTape, v(2, 11, 6, 0), changed},
		"another size, not on tape":     {v(1, 10, 5, 7), v(0, 11, 6, 0), none, v(1, 11, 6, 0), changed},
		"another hash, on tape":         {v(1, 10, 5, 7), v(0, 11, 6, 8), onTape, v(2, 11, 6, 8), changed},
		"another hash, not on tape":     {v(1, 10, 5, 7), v(0, 11, 6, 8), none, v(1, 11, 6, 8), changed},
		"another hash, same time":       {v(1, 10, 5, 7), v(0, 10, 5, 8), onTape, v(2, 10, 5, 8), changed},
		"never read, changed":           {v(1, 10, 5, 0), v(0, 11, 6, 0), none, v(1, 11, 6, 0), changed},
		"back to the version before":    {v(2, 11, 6, 8), v(0, 10, 7, 7), history{before: v(1, 10, 5, 7)}, v(1, 10, 7, 7), changed},
		"back, but a tape has both":     {v(2, 11, 6, 8), v(0, 10, 7, 7), history{true, v(1, 10, 5, 7)}, v(3, 10, 7, 7), changed},
		"it was only touched after all": {v(2, 10, 6, 0), v(0, 10, 6, 7), history{before: v(1, 10, 5, 7)}, v(1, 10, 6, 7), unchanged},
		"changed again before a write":  {v(2, 11, 6, 8), v(0, 12, 7, 9), history{before: v(1, 10, 5, 7)}, v(2, 12, 7, 9), changed},
	} {
		t.Run(name, func(t *testing.T) {
			got, change := tt.current.next(tt.seen, tt.history)
			if got != tt.want || change != tt.change {
				t.Errorf("next = %+v, %v, want %+v, %v", got, change, tt.want, tt.change)
			}
			if !tt.current.needsHistory(tt.seen) {
				if got, _ := tt.current.next(tt.seen, history{true, v(1, 1, 1, tt.seen.content)}); got != tt.want {
					t.Errorf("next depends on the history, but needsHistory says no")
				}
			}
		})
	}
}
