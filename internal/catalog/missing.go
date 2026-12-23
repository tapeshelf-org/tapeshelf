package catalog

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// This file is for the rebuild of a volume. The table missing_files has what the job still needs,
// and what the new tape lacks in the end. Each file there is known by the entry that an older tape
// of the volume has.

// MissingState says what a job has of a missing file.
type MissingState int64

const (
	MissingWanted MissingState = iota // nothing
	MissingLoose                      // it waits in the staging folder for the others of its pack
	MissingFound                      // it is in the staging folder as it goes on the new tape
)

// Missing is a file that the volume should have.
type Missing struct {
	Unreadable       // Others is only for the user; see Places
	MissingAt        // which one it is
	Own        bool  // the entry is on the tape itself, and not on an older one
	Failed     bool  // a check could not read the entry
	Pack       int64 // the pack of the entry, or 0
	PartSHA256 *SHA256
	Recorded   Recorded // the entry
	// Places are all entries that have the content.
	Places []Location
	// NAS are the paths below the storage folder at which the last scan has seen it.
	NAS []string
	// These are for a pack, as Version has them. ModTime is zero if nobody knows it.
	ModTime    time.Time
	Owner      *filemeta.Owner
	Attributes filemeta.Attributes
}

// MissingAt is the position in the list.
type MissingAt struct {
	Entry  int64 // the number of the file on a tape, as returned by RecordWritten
	Offset int64 // in the pack
}

// pathsAtMost is how many paths on the NAS Missing has. Thousands of files can be the same.
const pathsAtMost = 5

// ListMissing returns the next files that a tape lacks and that are in a state.
func (c *Catalog) ListMissing(ctx context.Context, tape int64, state MissingState, after MissingAt, limit int) (files []Missing, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		rows, err := q.ListMissingFiles(ctx, gen.ListMissingFilesParams{Tape: tape, File: after.Entry, Offset: after.Offset, State: int64(state), Own: 1, Count: int64(limit)})
		if err != nil || len(rows) == 0 {
			return err
		}
		entries := make([]lostEntry, len(rows))
		ids, contentIDs := make([]int64, len(rows)), make([]int64, len(rows))
		for i, r := range rows {
			entries[i] = lostEntry{r.TapeFile, r.Offset, r.MemberFile, r.MemberContent}
			ids[i], contentIDs[i] = entries[i].fileID(), entries[i].contentOf()
		}
		elsewhere, contents, err := elsewhereOf(ctx, q, entries)
		if err != nil {
			return err
		}
		nas := map[int64][]int64{}
		wanted := distinct(contentIDs)
		nullable := make([]*int64, len(wanted))
		for i := range wanted {
			nullable[i] = &wanted[i]
		}
		same, err := q.ListFilesOnNASWithContents(ctx, nullable)
		if err != nil {
			return err
		}
		for _, f := range same {
			if content := value(f.ContentID); len(nas[content]) < pathsAtMost {
				nas[content] = append(nas[content], f.ID)
			}
		}
		paths, err := filePaths(ctx, q, slices.Concat(slices.Collect(maps.Values(nas))...))
		if err != nil {
			return err
		}
		known, err := In(ctx, q).FilesByID(ids)
		if err != nil {
			return err
		}
		versions := map[int64][]Version{}
		for _, f := range known {
			versions[f.ID] = f.Versions
		}
		files = make([]Missing, len(rows))
		for i, r := range rows {
			m := Missing{
				Unreadable: elsewhere[i], MissingAt: MissingAt{r.TapeFile.ID, r.Offset}, Own: r.Own != 0, Failed: r.Unreadable != 0,
				Pack: value(r.TapeFile.PackID), PartSHA256: hashOf(r.TapeFile.PartSha256), Recorded: toRecorded(r.TapeFile), Places: contents[contentIDs[i]].locations,
			}
			for _, id := range nas[contentIDs[i]] {
				m.NAS = append(m.NAS, paths[id])
			}
			for _, v := range versions[ids[i]] {
				if v.SHA256 != nil && *v.SHA256 == m.SHA256 {
					m.ModTime, m.Owner, m.Attributes = v.ModTime, v.Owner, v.Attributes
				}
			}
			files[i] = m
		}
		return nil
	})
	return files, err
}

// MissingFiles returns what a tape lacks for good, in pages, with every other place where each file
// is now.
func (c *Catalog) MissingFiles(ctx context.Context, tape int64, page paging.Request) (result paging.Page[Unreadable], err error) {
	var from MissingAt
	if err := page.After(&from); err != nil {
		return result, err
	}
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		rows, err := q.ListMissingFiles(ctx, gen.ListMissingFilesParams{Tape: tape, File: from.Entry, Offset: from.Offset, State: -1, Count: int64(page.Limit + 1)})
		if err != nil {
			return err
		}
		cut := paging.Cut(rows, page.Limit, func(r gen.ListMissingFilesRow) any { return MissingAt{r.TapeFile.ID, r.Offset} })
		entries := make([]lostEntry, len(cut.Items))
		for i, r := range cut.Items {
			entries[i] = lostEntry{r.TapeFile, r.Offset, r.MemberFile, r.MemberContent}
		}
		result.Next = cut.Next
		result.Items, _, err = elsewhereOf(ctx, q, entries)
		return err
	})
	return result, err
}

// SumMissing returns how much a tape lacks that is in a state.
func (c *Catalog) SumMissing(ctx context.Context, tape int64, state MissingState) (Amount, error) {
	return In(ctx, c.store.Read()).SumMissing(tape, state)
}

// SumMissing is that of Catalog.
func (t Tx) SumMissing(tape int64, state MissingState) (Amount, error) {
	sum, err := t.q.SumMissingFiles(t.ctx, gen.SumMissingFilesParams{Tape: tape, State: int64(state)})
	return Amount{Files: sum.Files, Bytes: sum.Bytes}, err
}

// Miss puts an entry of a tape on the list of what is missing there, with every file in it.
func (t Tx) Miss(entry int64) error { return t.q.AddMissingEntry(t.ctx, entry) }

// HasMissing says what a job has of a missing file.
func (t Tx) HasMissing(tape int64, at MissingAt, state MissingState) error {
	return t.q.SetMissingState(t.ctx, gen.SetMissingStateParams{State: int64(state), TapeID: tape, TapeFile: at.Entry, Offset: at.Offset})
}

// HasMissingPack says that a job has everything of a pack that was in one of some states.
func (t Tx) HasMissingPack(tape, entry int64, before ...MissingState) error {
	states := make([]int64, len(before))
	for i, s := range before {
		states[i] = int64(s)
	}
	return t.q.ChangeMissingState(t.ctx, gen.ChangeMissingStateParams{State: int64(MissingFound), Tape: tape, File: entry, Before: states})
}

// OfPack returns how many files of a pack a tape lacks, and how many of these the job has not found.
func (t Tx) OfPack(tape, entry int64) (files, wanted int64, err error) {
	n, err := t.q.CountMissingInPack(t.ctx, gen.CountMissingInPackParams{TapeID: tape, TapeFile: entry})
	return n.Files, n.Wanted, err
}

// ResetMissing forgets what a job had of the files that a tape lacks. With own, it also forgets
// what the job has put on the list.
func (t Tx) ResetMissing(tape int64, own bool) error {
	if own {
		if err := t.q.DeleteOwnMissingFiles(t.ctx, tape); err != nil {
			return err
		}
	}
	return t.q.ResetMissingFiles(t.ctx, tape)
}

// FoundMissing removes what a tape has now from its list.
func (t Tx) FoundMissing(tape int64) error { return t.q.DeleteFoundMissingFiles(t.ctx, tape) }

// MissingIsThere removes what was found and read back on the tape since. It is for a job that has
// ended before it was done.
func (t Tx) MissingIsThere(tape int64) error { return t.q.DeleteMissingThatIsThere(t.ctx, tape) }

// MissingOnTapes returns how many of the files that nobody has found yet are on each tape, also on
// those that do not count. What the last check of a tape could not read is not on it.
func (t Tx) MissingOnTapes(tape int64) (map[int64]int64, error) {
	rows, err := t.q.CountMissingOnTapes(t.ctx, tape)
	counts := map[int64]int64{}
	for _, r := range rows {
		counts[r.TapeID] = r.Files
	}
	return counts, err
}

// Wanted says which files LeftUnreadable looks for, and where. All are numbers of tapes in the table.
type Wanted struct {
	On     []int64 // what is on these tapes, or known to be missing there
	Beside []int64 // what these have besides
	Unread []int64 // whose unreadable files count
	// Sources are the tapes from which a job would take a file, except for what the last check could not
	// read there. Of the tape Partly, only what that check has read counts. It is 0 for none.
	Sources []int64
	Partly  int64
}

// LeftUnreadable returns how many files are left only where the last check could not read them, by the tape
// that has them there: neither the NAS nor a source has them. It looks only at what is known to be unreadable,
// so it is quick for a large catalog.
func (t Tx) LeftUnreadable(w Wanted) (map[int64]int64, error) {
	if len(w.Unread) == 0 {
		return nil, nil
	}
	p := gen.CountLeftUnreadableParams{Partly: w.Partly}
	for to, rows := range map[*string][]int64{&p.Wanted: w.On, &p.Beside: w.Beside, &p.Unread: w.Unread, &p.Sources: w.Sources} {
		list, err := json.Marshal(slices.Concat([]int64{}, rows))
		if err != nil {
			return nil, err
		}
		*to = string(list)
	}
	rows, err := t.q.CountLeftUnreadable(t.ctx, p)
	counts := map[int64]int64{}
	for _, r := range rows {
		counts[r.TapeID] = r.Files
	}
	return counts, err
}

// TapesWithUnreadable returns the tapes with a file that the last check could not read.
func (t Tx) TapesWithUnreadable() ([]int64, error) { return t.q.ListTapesWithUnreadable(t.ctx) }

// MoveMissing says that another tape has taken the place of one, and lacks what that one lacked and
// the job has not found.
func (t Tx) MoveMissing(tape, by int64) error {
	if err := t.FoundMissing(tape); err != nil {
		return err
	}
	return t.q.MoveMissingFiles(t.ctx, gen.MoveMissingFilesParams{By: by, Tape: tape})
}

// MovedMissing ends the list for a tape whose files a job has brought to another one, which will take
// its place later. What nobody had, the new tape lacks. The old one still lacks what it did before.
func (t Tx) MovedMissing(tape, to int64) error {
	if err := t.q.AddMissingToMoved(t.ctx, gen.AddMissingToMovedParams{By: to, Tape: tape}); err != nil {
		return err
	}
	return t.ResetMissing(tape, true)
}

// MissUnlessOn puts everything on the list of what a tape lacks whose content another tape does not
// have, read back or not.
func (t Tx) MissUnlessOn(tape, other int64) error {
	return t.q.AddMissingUnlessOn(t.ctx, gen.AddMissingUnlessOnParams{Tape: tape, Other: other})
}

// NotMoved returns how many contents a tape has that another one should have and does not: they were
// not read back there, and it is not known to lack them. Those that the first tape lacks itself count
// too.
func (t Tx) NotMoved(tape, other int64) (int64, error) {
	files, _, err := t.WhichNotMoved(tape, other, 0)
	return files, err
}

// WhichNotMoved is NotMoved with the paths of some of these files, at most so many.
func (t Tx) WhichNotMoved(tape, other int64, atMost int) (files int64, paths []string, err error) {
	return t.whichNot(gen.ListNotMovedParams{Tape: tape, Other: other}, atMost)
}

// WhichNotMade is WhichNotMoved for a tape that a job makes in place of another one, or as a copy of it. What
// the job has found nowhere is still on the list of that one, and does not count here.
func (t Tx) WhichNotMade(tape, made int64, atMost int) (files int64, paths []string, err error) {
	return t.whichNot(gen.ListNotMovedParams{Tape: tape, Other: made, Nobody: tape}, atMost)
}

func (t Tx) whichNot(of gen.ListNotMovedParams, atMost int) (files int64, paths []string, err error) {
	of.Count = int64(max(atMost, 1))
	rows, err := t.q.ListNotMoved(t.ctx, of)
	if err != nil || len(rows) == 0 {
		return 0, nil, err
	}
	files = rows[0].Files
	var ids []int64
	for _, r := range rows[:min(atMost, len(rows))] {
		id, err := t.q.FindFileWithContent(t.ctx, r.Content)
		if err != nil {
			return files, nil, err
		}
		ids = append(ids, value(id))
	}
	names, err := filePaths(t.ctx, t.q, ids)
	return files, slices.Sorted(maps.Values(names)), err
}

// MissOfOlder puts everything on the list of what a tape lacks that an older one has, or is known to lack,
// and that the catalog does not know on the tape. ResetMissing takes it away again.
func (t Tx) MissOfOlder(tape, older int64) error {
	return t.q.AddMissingOfOlder(t.ctx, gen.AddMissingOfOlderParams{Tape: tape, Older: older})
}

// OnOlder returns how much some older tapes have that the catalog neither has on a tape nor on the list
// of what it lacks. What several of them have counts once.
func (t Tx) OnOlder(tape int64, older []int64) (Amount, error) {
	if len(older) == 0 {
		return Amount{}, nil
	}
	list, err := json.Marshal(older)
	if err != nil {
		return Amount{}, err
	}
	sum, err := t.q.SumOnOlder(t.ctx, gen.SumOnOlderParams{Older: string(list), Tape: tape})
	return Amount{Files: sum.Files, Bytes: sum.Bytes}, err
}

// Beside is what some tapes have and another one does not have.
type Beside struct {
	Tapes  []int64 // all that have it, also those that do not count
	Listed bool    // the catalog knows that the other one lacks it for good; not what a job still looks for
	Amount
}

// OnlyBeside returns what the catalog knows on some tapes and not on another one, also if it knows that this
// one lacks it, by the tapes that have it. It looks at every file of these tapes, so never call it for a page
// without keeping the answer.
func (t Tx) OnlyBeside(tape int64, others []int64) ([]Beside, error) {
	list, err := json.Marshal(others)
	if err != nil {
		return nil, err
	}
	rows, err := t.q.SumOnlyBeside(t.ctx, gen.SumOnlyBesideParams{Others: string(list), Tape: tape})
	if err != nil {
		return nil, err
	}
	all := make([]Beside, len(rows))
	for i, r := range rows {
		all[i].Listed, all[i].Amount = r.Listed != 0, Amount{Files: r.Files, Bytes: r.Bytes}
		if err := json.Unmarshal([]byte("["+r.Tapes+"]"), &all[i].Tapes); err != nil {
			return nil, err
		}
	}
	return all, nil
}

// OnlyThere returns how many contents are on a tape and were not read back on another one, also if that
// one is known to lack them.
func (t Tx) OnlyThere(tape, other int64) (int64, error) {
	return t.q.CountOnlyThere(t.ctx, gen.CountOnlyThereParams{Tape: tape, Other: other})
}

// DropMissing forgets everything that a tape lacks, because nobody completes it any more.
func (t Tx) DropMissing(tape int64) error { return t.q.DeleteMissingFiles(t.ctx, tape) }

// CopyMissing says that a copy of a tape lacks the same.
func (t Tx) CopyMissing(tape, copy int64) error {
	return t.q.CopyMissingFiles(t.ctx, gen.CopyMissingFilesParams{Copy: copy, Tape: tape})
}

// CountMissing returns how many files each tape lacks for good. A tape that lacks none is not there.
func (t Tx) CountMissing() (map[int64]int64, error) {
	rows, err := t.q.CountMissingFiles(t.ctx)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	counts := map[int64]int64{}
	for _, r := range rows {
		counts[r.TapeID] = r.Files
	}
	return counts, nil
}

// CountOnTape returns how many files a tape has, also those that nobody has read back, and how many
// were. A file in a pack counts for itself.
func (t Tx) CountOnTape(tape int64) (files, verified int64, err error) {
	n, err := t.q.CountFilesOnTape(t.ctx, tape)
	return n.Files, n.Verified, err
}

// PackItem returns the path of the item that a pack belongs to, or a fault.NotFound.
func (c *Catalog) PackItem(ctx context.Context, pack int64) (string, error) {
	p, err := c.store.Read().GetPack(ctx, pack)
	if err != nil {
		return "", unlessMissing(err, "There is no such pack.")
	}
	item, err := c.Item(ctx, p.ItemID)
	return item.Path, err
}
