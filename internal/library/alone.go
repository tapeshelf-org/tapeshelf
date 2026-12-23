package library

import (
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// This file finds the files that an old tape has and the first copy of its volume lacks: after a recovery of
// the catalog, or if somebody has kept a replaced tape. The other copies of a volume are made from the first
// one, so a file that this one lacks is on none of them either, unless the catalog knows more.
//
// Finding them means to look at every file of the old tapes, which takes a second or more for some hundred
// thousand. Overview asks after every event, and the migration plan for the same, so the answer is kept until something changes on these tapes.

// alone has the last answers, by the tapes that were compared.
type alone struct {
	mu   sync.Mutex
	kept map[string]keptAnswer
}

type keptAnswer struct {
	question
	at     time.Time
	took   time.Duration
	beside []catalog.Beside
}

// question has everything on which an answer depends, besides the tapes that are compared. An answer also has
// the tapes that do not count, so it does not matter for it which ones do.
type question struct {
	files     string // how many are on the tapes that are compared, and how many each lacks
	elsewhere string // and on all tapes. It matters only for who else has what was found
}

// good says whether an answer is still right, or nearly. While a job writes, what is on its tape changes all
// the time. An answer that took long is not looked for again each time then.
func (k keptAnswer) good(q question) bool {
	return k.files == q.files && (len(k.beside) == 0 || k.elsewhere == q.elsewhere) || k.took > 200*time.Millisecond && time.Since(k.at) < 50*k.took
}

// onlyBeside returns what other tapes of the same volumes have and their first copy lacks. Call prepare first.
func (t *Tx) onlyBeside(first *gen.Tape) ([]catalog.Beside, error) {
	if t.isChain(t.volume(first.VolumeID)) {
		return nil, nil // each of its tapes has files of its own, and the newest snapshot counts
	}
	var others []int64
	for _, row := range t.tapes {
		// An ordinary copy can have more only if the first one is known to lack something.
		if t.isBeside(first, row) && (row.PartOf != nil || t.lacks[first.ID] > 0) {
			others = append(others, row.ID)
		}
	}
	return t.compared(first, others)
}

// compared returns what others have and a tape lacks, from the last time if that is still good.
func (t *Tx) compared(with *gen.Tape, others []int64) ([]catalog.Beside, error) {
	if len(others) == 0 {
		return nil, nil
	}
	files, err := catalog.In(t.ctx, t.q).FilesOnTapes()
	if err != nil {
		return nil, err
	}
	var q question
	for _, row := range t.tapes {
		if row.VolumeUuid == nil {
			continue
		}
		q.elsewhere += fmt.Sprint(" ", files[row.ID])
		if row == with || slices.Contains(others, row.ID) {
			q.files += fmt.Sprint(" ", files[row.ID], "-", t.lacks[row.ID])
		}
	}
	look := func() ([]catalog.Beside, error) { return catalog.In(t.ctx, t.q).OnlyBeside(with.ID, others) }
	if t.alone == nil {
		return look()
	}
	// Several pages ask at once, so the first one looks and the others wait.
	t.alone.mu.Lock()
	defer t.alone.mu.Unlock()
	which := fmt.Sprint(with.ID, others)
	if kept, ok := t.alone.kept[which]; ok && kept.good(q) {
		return kept.beside, nil
	}
	began := time.Now()
	beside, err := look()
	if err != nil {
		return nil, err
	}
	if t.alone.kept == nil {
		t.alone.kept = map[string]keptAnswer{}
	}
	t.alone.kept[which] = keptAnswer{q, time.Now(), time.Since(began), beside}
	return beside, nil
}

// isBeside says whether another tape that counts has only volumes that the first copy has too.
func (t *Tx) isBeside(first, row *gen.Tape) bool {
	in, _ := t.contains(first, row)
	return in && row != first && Condition(row.Condition) == OK
}

// countsBeside says whether something that the first copy lacks counts with its volume. If it is on the first
// copy of another volume too, it counts there. If it is only on old tapes of several volumes, it counts for
// the oldest one. speaks has all first copies.
func (t *Tx) countsBeside(first *gen.Tape, b catalog.Beside, speaks map[int64]bool) bool {
	for _, row := range t.those(b.Tapes) { // by number, so the oldest one comes first
		if speaks[row.ID] {
			return false
		}
	}
	i := slices.IndexFunc(t.those(b.Tapes), func(row *gen.Tape) bool { return Condition(row.Condition) == OK })
	return i >= 0 && t.isBeside(first, t.those(b.Tapes)[i])
}

// besideOn returns how much a tape has that the first copy lacks.
func besideOn(row *gen.Tape, beside []catalog.Beside) (bytes int64) {
	for _, b := range beside {
		if slices.Contains(b.Tapes, row.ID) {
			bytes += b.Bytes
		}
	}
	return bytes
}
