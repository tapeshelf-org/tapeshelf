package library

import (
	"cmp"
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

// speakers returns the tapes with whose files the volumes count, so that nothing counts twice. For snapshots,
// that is the first copy of each volume that counts. All other tapes are ordered: those with more volumes come
// before those with some of them, and what an old tape has comes after what the newer one has, as long as that
// counts. So an old tape speaks only if no newer one that counts has its volumes. A further copy that nobody
// has finished speaks only if there is nothing else. Call prepare first.
func (t *Tx) speakers() (all []*gen.Tape) {
	for _, v := range t.volumes {
		for n := int64(1); n <= MaxCopies && t.isChain(v); n++ {
			if row := t.current(v.ID, n); row != nil {
				all = append(all, row)
				break
			}
		}
	}
	var others []*gen.Tape
	for _, row := range t.tapes {
		if row.VolumeUuid != nil && row.VolumeID != nil && counted(row) && !t.isChain(t.volume(row.VolumeID)) {
			others = append(others, row)
		}
	}
	rank := func(row *gen.Tape) (n int) {
		first, last := t.span(row)
		if row.WrittenAt == nil || row.Copy > 1 && !t.complete(row) {
			n = 1 << 20
		}
		return n - int(last-first)
	}
	old := func(row *gen.Tape) int {
		if row.PartOf != nil {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(others, func(a, b *gen.Tape) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(old(a), old(b)), cmp.Compare(a.Copy, b.Copy), byAge(b, a))
	})
	type volumes struct{ collection, first, last int64 }
	var spoken []volumes
	for _, row := range others {
		on := volumes{collection: t.volume(row.VolumeID).CollectionID}
		on.first, on.last = t.span(row)
		// Two tapes never have only some volumes in common; see contains.
		if !slices.ContainsFunc(spoken, func(by volumes) bool {
			return by.collection == on.collection && by.first <= on.last && on.first <= by.last
		}) {
			all, spoken = append(all, row), append(spoken, on)
		}
	}
	return all
}

// left returns the old tape that speaks for a volume because no newer tape that counts has it, or nil.
func (t *Tx) left(volume int64) *gen.Tape {
	is := func(row *gen.Tape) bool {
		return row.PartOf != nil && row.VolumeID != nil && *row.VolumeID == volume && counted(row)
	}
	if !slices.ContainsFunc(t.tapes, is) {
		return nil
	}
	speakers := t.speakers()
	if i := slices.IndexFunc(speakers, is); i >= 0 {
		return speakers[i]
	}
	return nil
}

// oldBeside returns the old tapes that count and have only volumes that another one has too, whatever they
// are copies of.
func (t *Tx) oldBeside(first *gen.Tape) (all []*gen.Tape) {
	for _, row := range t.tapes {
		if row.PartOf != nil && t.isBeside(first, row) {
			all = append(all, row)
		}
	}
	return all
}

// onlyBeside returns what other tapes of the same volumes have and the one that speaks for them lacks. Call
// prepare first.
func (t *Tx) onlyBeside(first *gen.Tape) ([]catalog.Beside, error) {
	if t.isChain(t.volume(first.VolumeID)) {
		return nil, nil // each of its tapes has files of its own, and the newest snapshot counts
	}
	files, err := t.filesOnTapes()
	if err != nil {
		return nil, err
	}
	var others []int64
	for _, row := range t.tapes {
		// An ordinary copy can have more only if the first one is known to lack something, or after a recovery
		// of the catalog. Then it usually has more files, and nobody looks at each of them to find out.
		if t.isBeside(first, row) && (row.PartOf != nil || !equal(first, row) || t.lacks[first.ID] > 0 || t.complete(row) && files[row.ID] > files[first.ID]) {
			others = append(others, row.ID)
		}
	}
	return t.compared(first, others)
}

// filesOnTapes returns how many files are on each tape. It asks once, so it is only for what changes nothing.
func (t *Tx) filesOnTapes() (files map[int64]int64, err error) {
	if t.files == nil {
		t.files, err = catalog.In(t.ctx, t.q).FilesOnTapes()
	}
	return t.files, err
}

// compared returns what others have and a tape lacks, from the last time if that is still good.
func (t *Tx) compared(with *gen.Tape, others []int64) ([]catalog.Beside, error) {
	if len(others) == 0 {
		return nil, nil
	}
	files, err := t.filesOnTapes()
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
	return in && row != first && counted(row)
}

// countsBeside says whether something that a speaker lacks counts with its volume. If another speaker has it,
// it counts there. If it is only on old tapes of several volumes, it counts for the oldest one.
func (t *Tx) countsBeside(first *gen.Tape, b catalog.Beside, speakers []*gen.Tape) bool {
	those := t.those(b.Tapes) // by number, so the oldest one comes first
	if slices.ContainsFunc(those, func(row *gen.Tape) bool { return slices.Contains(speakers, row) }) {
		return false
	}
	i := slices.IndexFunc(those, func(row *gen.Tape) bool {
		return slices.ContainsFunc(speakers, func(by *gen.Tape) bool { return !t.isChain(t.volume(by.VolumeID)) && t.isBeside(by, row) })
	})
	return i >= 0 && t.isBeside(first, those[i])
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
