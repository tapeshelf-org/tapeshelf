package catalog

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// This file has the snapshots of the collections that freeze their folders again and again. A
// snapshot is a list of files with their contents, and all of these contents are on the tapes that
// it needs. The list is frozen by Freeze, once, from what the last scan has found. So a file is
// deleted in a snapshot if the scan says so, and nothing else decides that.
//
// The tables have for each snapshot only what is not as in the one before. A chain is a full copy
// with the snapshots that build on it, on one or more tapes that were written one after the other;
// see Chain. One tape has a snapshot: the last one that was written for it. SnapshotNeeds says from
// which tapes of the chain its files are read. So what a tape gets for a snapshot, and what is missing
// there, always follows from its whole chain, and never from the tape alone.
//
// A collection that keeps two or three copies has chains of its own for each, on tapes of their
// own. Those of copy 1 decide what a snapshot has and when it counts. The others get the same list
// of files later, see PutSnapshotCopy. What has changed on the NAS before that, they lack: nobody
// can read it any more as it was. SnapshotTape.Lacks says how much that is.

// Snapshot is the folders of a collection at one time.
type Snapshot struct {
	ID      int64
	Volume  int // the number of the one that has it. It can need more tapes, see SnapshotNeeds
	TakenAt time.Time
	Full    bool  // everything was written for it
	Bytes   int64 // that were written
	Files   int64 // in the folders at that time, without those that were left out
	// New, Changed and Deleted compare it with the snapshot before, also if it is a full copy.
	New, Changed, Deleted int64
	// LeftOut are the files that were there, but could not be read as they were.
	LeftOut int64
	// Copies is how many copies the collection kept when the snapshot was taken.
	Copies int
	// Tapes are those that have the snapshot, also those that do not count any more. The one of the
	// first chain is always among them. Only Tx.Snapshots sets it.
	Tapes []SnapshotTape
	// Lacks is SnapshotTape.Lacks of the tape that SnapshotsOnTape was asked for.
	Lacks int64
}

// SnapshotTape is a tape with a snapshot.
type SnapshotTape struct {
	Tape  int64 // by its number in the catalog
	Full  bool  // everything was written for it there
	Bytes int64 // that were written
	// Lacks is how many files of the snapshot are on no tape of this chain. It is 0 in the first one.
	Lacks int64
	// Needs are the tapes of the chain that have files of the snapshot, the earliest first and the tape itself among
	// them. It is empty if nothing says it, and nobody may take that for a snapshot that needs no other tape. Only
	// Tx.Snapshots sets it.
	Needs []int64
	// FilesFrom is how many files of the snapshot are read from each of Needs.
	FilesFrom []int64
}

// The states of a file in a snapshot, as in the table. 1 is a deleted one.
const (
	inSnapshot        = 0 // it is there
	leftOutOfSnapshot = 2 // it was there, but could not be read as it was
)

// Freeze begins a snapshot of a collection with what its folders have now, and returns its
// number. It only counts after SnapshotDone.
func (t Tx) Freeze(slug string, job int64, at time.Time) (int64, error) {
	s, err := t.q.AddSnapshot(t.ctx, gen.AddSnapshotParams{Slug: slug, Job: &job, TakenAt: at.Unix()})
	if err != nil {
		return 0, unlessMissing(err, "There is no such collection.")
	}
	return s.ID, t.q.FreezeFiles(t.ctx, gen.FreezeFilesParams{Snapshot: s.ID, Collection: s.CollectionID})
}

// SnapshotItem is what has to be written of an item for a snapshot.
type SnapshotItem struct {
	ID     int64
	Single bool // the item is one file
	Amount
}

// SnapshotItems returns what has to be written to a tape for a snapshot, by the age of the items:
// what neither the tape nor an earlier one of its chain has. The tape is the last one of its chain, or
// 0 for a new one that begins a chain and gets everything. What the tape has and nobody has read back
// yet counts as there. If job is not 0, only what that one has written counts.
func (t Tx) SnapshotItems(snapshot, tape, job int64) ([]SnapshotItem, error) {
	return t.snapshotItems(gen.ListSnapshotItemsParams{Snapshot: snapshot, Chain: tape, Tape: tape, Job: job})
}

// SnapshotItemsAfter is SnapshotItems for a new tape that goes on with the chain of the tape last. What
// was never read back there does not count, because nobody comes back to that tape.
func (t Tx) SnapshotItemsAfter(snapshot, last, job int64) ([]SnapshotItem, error) {
	return t.snapshotItems(gen.ListSnapshotItemsParams{Snapshot: snapshot, Chain: last, Job: job})
}

func (t Tx) snapshotItems(p gen.ListSnapshotItemsParams) ([]SnapshotItem, error) {
	rows, err := t.q.ListSnapshotItems(t.ctx, p)
	items := make([]SnapshotItem, len(rows))
	for i, r := range rows {
		items[i] = SnapshotItem{ID: r.Item, Single: r.Single, Amount: Amount{Files: r.Files, Bytes: r.Bytes}}
	}
	return items, err
}

// InSnapshot returns those of some files that are in a snapshot with the version that they have
// now. The others were deleted or changed since, or the snapshot never had them.
func (c *Catalog) InSnapshot(ctx context.Context, snapshot int64, files []File) (map[int64]bool, error) {
	ids := make([]int64, len(files))
	for i, f := range files {
		ids[i] = f.ID
	}
	rows, err := c.store.Read().ListSnapshotFiles(ctx, gen.ListSnapshotFilesParams{Snapshot: snapshot, Files: ids})
	if err != nil {
		return nil, err
	}
	had := map[int64]gen.ListSnapshotFilesRow{}
	for _, r := range rows {
		had[r.FileID] = r
	}
	in := map[int64]bool{}
	for _, f := range files {
		r, ok := had[f.ID]
		switch hash := hashOf(r.Sha256); {
		case !ok || r.State != inSnapshot || f.NAS != Present:
		case hash != nil:
			in[f.ID] = f.SHA256 != nil && *f.SHA256 == *hash
		default: // nobody had read it
			in[f.ID] = f.Size == r.Size && f.ModTime.UnixNano() == r.Mtime
		}
	}
	return in, nil
}

// WrittenForSnapshot says that these files were written as the snapshot has them. Call it in
// the transaction of RecordWritten. Only now everybody knows the content of a file that no scan
// has read, and that a file has kept its size and its time with another content.
func (t Tx) WrittenForSnapshot(snapshot int64, written []Written) error {
	var all []WrittenContent
	for _, w := range written {
		if w.Content != nil {
			all = append(all, *w.Content)
		} else if w.Pack != nil {
			for _, m := range w.Pack.Members {
				all = append(all, m.WrittenContent)
			}
		}
	}
	for part := range slices.Chunk(all, atOnce) {
		ids := make([]int64, len(part))
		for i, w := range part {
			ids[i] = w.File
		}
		rows, err := t.q.ListSnapshotFiles(t.ctx, gen.ListSnapshotFilesParams{Snapshot: snapshot, Files: ids})
		if err != nil {
			return err
		}
		known := map[int64]SHA256{}
		for _, r := range rows {
			if hash := hashOf(r.Sha256); hash != nil && r.State == inSnapshot {
				known[r.FileID] = *hash
			}
		}
		for _, w := range part {
			if known[w.File] == w.SHA256 {
				continue
			}
			f, err := t.q.GetFile(t.ctx, w.File)
			if err != nil {
				return unlessMissing(err, errNoSuchFile.Message)
			}
			content, err := contentID(t.ctx, t.q, f.CollectionID, w.SHA256, w.Size)
			if err != nil {
				return err
			}
			err = t.q.SetSnapshotContent(t.ctx, gen.SetSnapshotContentParams{
				FileID: w.File, SnapshotID: snapshot, ContentID: &content, Size: w.Size, Mtime: w.ModTime.UnixNano(),
			})
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// ChangedInSnapshot returns up to limit files of a snapshot that the chain of a tape lacks, because a scan has found since
// the freeze that they are not on the NAS any more as they were. So no job has tried to read them. NAS says
// what became of each. Ask before PutSnapshotOnTape, which leaves them out.
func (c *Catalog) ChangedInSnapshot(ctx context.Context, snapshot, tape int64, limit int) (files []File, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		ids, err := q.ListLackingAndChanged(ctx, gen.ListLackingAndChangedParams{Snapshot: snapshot, Tape: tape, Count: int64(limit)})
		if err != nil || len(ids) == 0 {
			return err
		}
		files, err = In(ctx, q).FilesByID(ids)
		return err
	})
	return files, err
}

// PutSnapshotOnTape completes a snapshot: everything that it needs is on the chain of a tape and was
// read back. Files that no tape of the chain has are left out of it. The tape has to be the last one of
// its chain. bytes is what was written for the snapshot, and full means that this is everything. From
// now on the tape describes the snapshot, but it only counts after SnapshotDone.
func (t Tx) PutSnapshotOnTape(snapshot, tape, bytes int64, full bool) (Snapshot, error) {
	chain, err := t.chainUpTo(tape)
	if err != nil {
		return Snapshot{}, err
	}
	if err := t.q.LeaveOutOfSnapshot(t.ctx, gen.LeaveOutOfSnapshotParams{Snapshot: snapshot, Tape: tape}); err != nil {
		return Snapshot{}, err
	}
	if err := t.knowVersions(snapshot); err != nil {
		return Snapshot{}, err
	}
	here, err := t.sumSnapshotFolders(snapshot)
	if err != nil {
		return Snapshot{}, err
	}
	p := gen.PutSnapshotOnTapeParams{
		ID: snapshot, Tape: tape, Bytes: bytes, Files: here.Files, LeftOut: here.LeftOut, New: here.New, Changed: here.Changed, Deleted: here.Deleted,
	}
	if full {
		p.Full = 1
	}
	if err := t.q.PutSnapshotOnTape(t.ctx, p); err != nil {
		return Snapshot{}, err
	}
	return Snapshot{
		ID: snapshot, Full: full, Bytes: bytes, Files: p.Files, New: p.New, Changed: p.Changed, Deleted: p.Deleted, LeftOut: p.LeftOut,
	}, t.setNeeds(snapshot, chain, Amount{Files: here.Files, Bytes: here.Bytes})
}

// knowVersions makes what a snapshot has of each file known as a version of that file. A scan forgets a
// content that no tape has when it finds another one there. If a duplicate was written after that, the
// chain has the content all the same. Without the version, no tape would say that it belongs to this
// path, and the list of the snapshot would lack a file that nothing counts as left out.
func (t Tx) knowVersions(snapshot int64) error {
	rows, err := t.q.ListUnknownVersions(t.ctx, snapshot)
	if err != nil {
		return err
	}
	for _, r := range rows {
		row, err := t.q.GetFile(t.ctx, r.FileID)
		if err != nil {
			return err
		}
		// It goes before the current one. The owner in the catalog is that of now, and can be another one.
		f := row.File
		if err := t.q.AddPastVersionAlone(t.ctx, gen.AddPastVersionAloneParams{FileID: f.ID, N: f.N, Size: r.Size, Mtime: r.Mtime, ContentID: r.ContentID}); err != nil {
			return err
		}
		f.N++
		if err := setFile(t.ctx, t.q, f); err != nil {
			return err
		}
	}
	return nil
}

// chainUpTo returns the chain of a tape that gets a snapshot. It has to be the last one there, because
// no snapshot may need a tape that was written after its own.
func (t Tx) chainUpTo(tape int64) ([]gen.ListChainOfTapeRow, error) {
	chain, err := t.q.ListChainOfTape(t.ctx, tape)
	if err != nil {
		return nil, err
	}
	if len(chain) == 0 {
		return []gen.ListChainOfTapeRow{{ID: tape, Chain: tape}}, nil
	}
	if chain[len(chain)-1].ID != tape {
		return nil, fmt.Errorf("catalog: the tape %d gets no snapshot, because its chain has gone on on the tape %d", tape, chain[len(chain)-1].ID)
	}
	return chain, nil
}

// setNeeds notes from which tapes of its chain the files of a snapshot are read that is on the last one.
// has is what the chain has of it, which is all there is to say about a chain of one tape.
func (t Tx) setNeeds(snapshot int64, chain []gen.ListChainOfTapeRow, has Amount) error {
	tape := chain[len(chain)-1]
	if len(chain) == 1 {
		return t.q.SetSnapshotNeed(t.ctx, gen.SetSnapshotNeedParams{SnapshotID: snapshot, TapeID: tape.ID, Needs: tape.ID, Files: has.Files, Bytes: has.Bytes})
	}
	rows, err := t.q.SumSnapshotOnChain(t.ctx, gen.SumSnapshotOnChainParams{Chain: &tape.Chain, Snapshot: snapshot})
	if err != nil {
		return err
	}
	// A tape that was needed before may not be any more.
	if err := t.q.DeleteSnapshotNeedsOnTape(t.ctx, gen.DeleteSnapshotNeedsOnTapeParams{SnapshotID: snapshot, TapeID: tape.ID}); err != nil {
		return err
	}
	for _, on := range chain {
		p := gen.SetSnapshotNeedParams{SnapshotID: snapshot, TapeID: tape.ID, Needs: on.ID}
		for _, r := range rows {
			if r.Volume == on.Volume {
				p.Files, p.Bytes = r.Files, r.Bytes
			}
		}
		if p.Files == 0 && on.ID != tape.ID {
			continue
		}
		if err := t.q.SetSnapshotNeed(t.ctx, p); err != nil {
			return err
		}
	}
	return nil
}

// SnapshotDiffers says whether a snapshot has anything that is not as in the one before: a file that is
// new, was changed, moved or deleted, or could not be read then.
func (t Tx) SnapshotDiffers(snapshot int64) (bool, error) {
	return t.q.HasSnapshotChanges(t.ctx, snapshot)
}

// sumSnapshotFolders stores how the folders of a snapshot differ from the snapshot before, and
// returns the sums of all of them.
func (t Tx) sumSnapshotFolders(snapshot int64) (all gen.GetDirAsOfRow, err error) {
	if err := t.q.DeleteSnapshotFolders(t.ctx, snapshot); err != nil {
		return all, err
	}
	rows, err := t.q.SumSnapshotFolders(t.ctx, snapshot)
	if err != nil {
		return all, err
	}
	for _, r := range rows {
		err := t.q.AddSnapshotFolder(t.ctx, gen.AddSnapshotFolderParams{
			DirID: r.DirID, SnapshotID: snapshot, Files: r.Files, Bytes: r.Bytes, New: r.New, NewBytes: r.NewBytes,
			Changed: r.Changed, ChangedBytes: r.ChangedBytes, WasBytes: r.WasBytes, Deleted: r.Deleted, DeletedBytes: r.DeletedBytes, LeftOut: r.LeftOut,
		})
		if err != nil {
			return all, err
		}
	}
	return t.sumSnapshot(snapshot)
}

// sumSnapshot returns the sums of all folders of a snapshot, which are stored.
func (t Tx) sumSnapshot(snapshot int64) (gen.GetDirAsOfRow, error) {
	root, err := t.q.GetRootDirOfSnapshot(t.ctx, snapshot)
	if err != nil {
		return gen.GetDirAsOfRow{}, err
	}
	return t.q.GetDirAsOf(t.ctx, gen.GetDirAsOfParams{Snapshot: snapshot, ChangedIn: snapshot, Dir: root})
}

// SnapshotDone says that the tape describes a snapshot. From now on everybody sees it.
func (t Tx) SnapshotDone(snapshot int64) error { return t.q.FinishSnapshot(t.ctx, snapshot) }

// TakeSnapshotOffTape undoes PutSnapshotOnTape, because the tape could not describe the
// snapshot. It has to be written to another one.
func (t Tx) TakeSnapshotOffTape(snapshot int64) error {
	if err := t.q.DeleteSnapshotNeeds(t.ctx, snapshot); err != nil {
		return err
	}
	if err := t.q.TakeSnapshotOffTape(t.ctx, snapshot); err != nil {
		return err
	}
	if err := t.q.DeleteSnapshotFolders(t.ctx, snapshot); err != nil {
		return err
	}
	return t.q.RetryLeftOut(t.ctx, snapshot)
}

// ForgetSnapshotOf deletes the snapshot that a job has not completed, if there is one.
func (t Tx) ForgetSnapshotOf(job int64) error { return t.q.DeleteUnfinishedSnapshot(t.ctx, &job) }

// PutSnapshotCopy says that the tape of another chain has a snapshot now, as far as the files could
// still be read: everything that it needs was written and read back. The tape is the last one of its
// chain. bytes is what was written for it there. It returns how many files the chain lacks. From now on the tape describes the
// snapshot, but it only counts there after SnapshotCopyDone.
func (t Tx) PutSnapshotCopy(snapshot, tape, job, bytes int64, full bool) (lacks int64, err error) {
	chain, err := t.chainUpTo(tape)
	if err != nil {
		return 0, err
	}
	p := gen.PutSnapshotCopyParams{SnapshotID: snapshot, TapeID: tape, JobID: &job, Bytes: bytes}
	if full {
		p.Full = 1
	}
	if err := t.q.PutSnapshotCopy(t.ctx, p); err != nil {
		return 0, err
	}
	// What was written now can be what an older snapshot lacked.
	ids, err := t.q.ListUncertainCopies(t.ctx, tape)
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		lacking, err := t.q.CountLacking(t.ctx, gen.CountLackingParams{Snapshot: id, Tape: tape})
		if err != nil {
			return 0, err
		}
		if id == snapshot {
			lacks = lacking.Files
		}
		if err := t.q.SetLacking(t.ctx, gen.SetLackingParams{Lacks: lacking.Files, SnapshotID: id, TapeID: tape}); err != nil {
			return 0, err
		}
		all, err := t.sumSnapshot(id)
		if err != nil {
			return 0, err
		}
		if err := t.setNeeds(id, chain, Amount{Files: all.Files - lacking.Files, Bytes: all.Bytes - lacking.Bytes}); err != nil {
			return 0, err
		}
	}
	return lacks, nil
}

// SnapshotCopyDone says that the tape to which a job has written describes the snapshot.
func (t Tx) SnapshotCopyDone(job int64) error { return t.q.FinishSnapshotCopy(t.ctx, &job) }

// ForgetSnapshotCopyOf undoes PutSnapshotCopy for a job that has not come to SnapshotCopyDone.
func (t Tx) ForgetSnapshotCopyOf(job int64) error {
	if err := t.q.DeleteNeedsOfUnfinishedCopy(t.ctx, &job); err != nil {
		return err
	}
	return t.q.DeleteUnfinishedSnapshotCopy(t.ctx, &job)
}

// Chain is a full copy with the snapshots that build on it, by the tapes on which they are.
type Chain struct {
	// Tapes are their numbers in the catalog, in the order in which they were written, also of
	// those that do not count any more or have no complete snapshot. There is always a first one.
	Tapes []int64
}

// ChainOf returns the chain to which a tape belongs.
func (t Tx) ChainOf(tape int64) (Chain, error) {
	rows, err := t.q.ListChainOfTape(t.ctx, tape)
	var c Chain
	for _, r := range rows {
		c.Tapes = append(c.Tapes, r.ID)
	}
	return c, err
}

// ChainTape is a tape of a chain, as another one of it names it.
type ChainTape struct {
	Row         int64  // its number in the catalog
	ID, Barcode string // on its label, such as "T007"
	UUID        string // of the LTFS volume
	Volume      int
}

// ChainUpTo returns the tapes of the chain to which a tape belongs, from the first one up to itself. It is empty
// for a tape that is not for snapshots.
func (t Tx) ChainUpTo(tape int64) ([]ChainTape, error) {
	rows, err := t.q.ListChainUpTo(t.ctx, tape)
	all := make([]ChainTape, len(rows))
	for i, r := range rows {
		all[i] = ChainTape{Row: r.ID, ID: fmt.Sprintf("%s%0*d", r.Prefix, int(r.Digits), r.Number), Barcode: r.Barcode, UUID: r.VolumeUuid, Volume: int(r.Volume)}
	}
	return all, err
}

// ChainUpTo is the method of Tx without a transaction.
func (c *Catalog) ChainUpTo(ctx context.Context, tape int64) ([]ChainTape, error) {
	return In(ctx, c.store.Read()).ChainUpTo(tape)
}

// KnowsNames says whether the catalog has the names of everything on the tapes of a chain. Otherwise a new
// tape could not say where the files are that it does not get.
func (t Tx) KnowsNames(c Chain) (bool, error) {
	if len(c.Tapes) == 0 {
		return true, nil
	}
	lacks, err := t.q.ChainLacksNames(t.ctx, &c.Tapes[0])
	return !lacks, err
}

// BeginChain lets a tape that was to go on with a chain begin one instead. It must have no files yet.
func (t Tx) BeginChain(tape int64) error {
	n, err := t.q.BeginChain(t.ctx, tape)
	if err == nil && n != 1 {
		err = fmt.Errorf("catalog: the tape %d cannot begin a chain, because it has files or is not for snapshots", tape)
	}
	return err
}

// Chains returns the chains of one copy of a collection, the oldest first. A tape that is only
// reserved is in none.
func (t Tx) Chains(collection int64, copy int) ([]Chain, error) {
	rows, err := t.q.ListChains(t.ctx, gen.ListChainsParams{CollectionID: collection, Copy: int64(copy)})
	var all []Chain
	at := map[int64]int{} // by the first tape
	for _, r := range rows {
		i, begun := at[r.Chain]
		if !begun {
			i = len(all)
			at[r.Chain], all = i, append(all, Chain{})
		}
		all[i].Tapes = append(all[i].Tapes, r.ID)
	}
	return all, err
}

// SnapshotNeed is a tape from which files of a snapshot are read, and how many. Each file counts for
// one tape only. The numbers are from the time when the snapshot was put on its tape, so they still
// have files that a later check could not read.
type SnapshotNeed struct {
	Tape int64 // its number in the catalog
	Amount
}

// SnapshotNeeds returns the tapes that a snapshot on a tape needs, the earliest first. The last one is
// that tape itself, also if none of the files are there. All of them are in the same chain. What
// the chain lacks, see SnapshotTape.Lacks, is not in the numbers. It is an error if the catalog does
// not know them, because nobody may take that for a snapshot that needs no tape.
func (t Tx) SnapshotNeeds(snapshot, tape int64) ([]SnapshotNeed, error) {
	rows, err := t.q.ListSnapshotNeeds(t.ctx, gen.ListSnapshotNeedsParams{SnapshotID: snapshot, TapeID: tape})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 || rows[len(rows)-1].Needs != tape {
		return nil, fmt.Errorf("catalog: nothing says which tapes the snapshot %d on the tape %d needs", snapshot, tape)
	}
	needs := make([]SnapshotNeed, len(rows))
	for i, r := range rows {
		needs[i] = SnapshotNeed{Tape: r.Needs, Amount: Amount{Files: r.Files, Bytes: r.Bytes}}
	}
	return needs, nil
}

// SnapshotCopy is one copy of a snapshot, which may not exist.
type SnapshotCopy struct {
	Snapshot int64
	Copy     int
}

// SnapshotHold says why no job is added by itself for a copy of a snapshot.
type SnapshotHold struct {
	Job    int64 // that did not make it. It can be gone
	Failed bool  // otherwise somebody has cancelled it
}

const (
	snapshotHoldFailed    = "failed"
	snapshotHoldCancelled = "cancelled"
)

// SnapshotHolds returns the copies that are made only if somebody asks for them.
func (t Tx) SnapshotHolds() (map[SnapshotCopy]SnapshotHold, error) {
	rows, err := t.q.ListSnapshotHolds(t.ctx)
	holds := make(map[SnapshotCopy]SnapshotHold, len(rows))
	for _, r := range rows {
		holds[SnapshotCopy{r.SnapshotID, int(r.Copy)}] = SnapshotHold{r.Job, r.Reason == snapshotHoldFailed}
	}
	return holds, err
}

// HoldSnapshotCopy remembers that a job has ended without a copy, so that no other one is added by
// itself. nil forgets that.
func (t Tx) HoldSnapshotCopy(c SnapshotCopy, hold *SnapshotHold) error {
	if hold == nil {
		return t.q.DeleteSnapshotHold(t.ctx, gen.DeleteSnapshotHoldParams{SnapshotID: c.Snapshot, Copy: int64(c.Copy)})
	}
	p := gen.SetSnapshotHoldParams{SnapshotID: c.Snapshot, Copy: int64(c.Copy), Job: hold.Job, Reason: snapshotHoldCancelled}
	if hold.Failed {
		p.Reason = snapshotHoldFailed
	}
	return t.q.SetSnapshotHold(t.ctx, p)
}

// Snapshots returns the complete snapshots of a collection, the newest first.
func (t Tx) Snapshots(collection int64) ([]Snapshot, error) {
	rows, err := t.q.ListSnapshots(t.ctx, collection)
	if err != nil {
		return nil, err
	}
	on, err := t.SnapshotTapes(collection)
	if err != nil {
		return nil, err
	}
	needs, err := t.AllNeeds()
	for id, tapes := range on {
		for i := range tapes {
			for _, n := range needs[SnapshotOn{id, tapes[i].Tape}] {
				if n.Files > 0 || n.Tape == tapes[i].Tape {
					tapes[i].Needs, tapes[i].FilesFrom = append(tapes[i].Needs, n.Tape), append(tapes[i].FilesFrom, n.Files)
				}
			}
		}
	}
	all := make([]Snapshot, len(rows))
	for i, r := range rows {
		all[i] = toSnapshot(r.Snapshot)
		all[i].Volume, all[i].Tapes = int(r.Volume), on[r.Snapshot.ID]
	}
	return all, err
}

// SnapshotTapes returns the tapes of each complete snapshot of a collection, or of all collections
// for 0.
func (t Tx) SnapshotTapes(collection int64) (map[int64][]SnapshotTape, error) {
	rows, err := t.q.ListSnapshotTapes(t.ctx, collection)
	on := map[int64][]SnapshotTape{}
	for _, r := range rows {
		on[r.SnapshotID] = append(on[r.SnapshotID], SnapshotTape{Tape: r.TapeID, Full: r.Full == 1, Bytes: r.Bytes, Lacks: r.Lacks})
	}
	return on, err
}

// ChainOf is the method of Tx without a transaction.
func (c *Catalog) ChainOf(ctx context.Context, tape int64) (Chain, error) {
	return In(ctx, c.store.Read()).ChainOf(tape)
}

// SnapshotDiffers is the method of Tx without a transaction.
func (c *Catalog) SnapshotDiffers(ctx context.Context, snapshot int64) (bool, error) {
	return In(ctx, c.store.Read()).SnapshotDiffers(snapshot)
}

func toSnapshot(r gen.Snapshot) Snapshot {
	return Snapshot{
		ID: r.ID, TakenAt: time.Unix(r.TakenAt, 0), Full: r.Full == 1, Bytes: r.Bytes, Files: r.Files,
		New: r.New, Changed: r.Changed, Deleted: r.Deleted, LeftOut: r.LeftOut, Copies: int(r.Copies),
	}
}

// SnapshotsOnTape returns the snapshots that a tape has, the oldest first, without their
// Volume. Full, Bytes and Lacks are those of this tape. It numbers them in this order, from 1 on.
func (t Tx) SnapshotsOnTape(tape int64) ([]Snapshot, error) {
	rows, err := t.q.ListSnapshotsOnTape(t.ctx, tape)
	all := make([]Snapshot, len(rows))
	for i, r := range rows {
		all[i] = toSnapshot(r.Snapshot)
		all[i].Full, all[i].Bytes, all[i].Lacks = r.Full == 1, r.Bytes, r.Lacks
	}
	return all, err
}

// SnapshotsOnTape is the method of Tx without a transaction.
func (c *Catalog) SnapshotsOnTape(ctx context.Context, tape int64) ([]Snapshot, error) {
	return In(ctx, c.store.Read()).SnapshotsOnTape(tape)
}

// markSnapshots sets in which of the snapshots on a tape each path has the version.
func markSnapshots(ctx context.Context, q *gen.Queries, onTape []gen.ListSnapshotsOnTapeRow, paths []TapePath) error {
	if len(onTape) == 0 || len(paths) == 0 {
		return nil
	}
	ids := make([]int64, len(paths))
	for i, p := range paths {
		ids[i] = p.File.ID
	}
	rows, err := q.ListSnapshotChanges(ctx, gen.ListSnapshotChangesParams{Files: distinct(ids), Snapshot: onTape[len(onTape)-1].Snapshot.ID})
	if err != nil {
		return err
	}
	changes := map[int64][]gen.ListSnapshotChangesRow{}
	for _, r := range rows {
		changes[r.FileID] = append(changes[r.FileID], r)
	}
	for i := range paths {
		content := paths[i].Version().SHA256
		var in SnapshotNumbers
		next, has := 0, false
		of := changes[paths[i].File.ID]
		for n, s := range onTape {
			for ; next < len(of) && of[next].SnapshotID <= s.Snapshot.ID; next++ {
				hash := hashOf(of[next].Sha256)
				has = of[next].State == inSnapshot && hash != nil && content != nil && *hash == *content
			}
			if has {
				in = in.with(n + 1)
			}
		}
		paths[i].Snapshots = in
	}
	return nil
}

// SnapshotNumbers are numbers of snapshots on a tape as ranges, the smallest first. A file that
// never changes is in all of them, so there is hardly ever more than one range.
type SnapshotNumbers []SnapshotRange

// SnapshotRange is all numbers from First to Last.
type SnapshotRange struct{ First, Last int }

func (s SnapshotNumbers) with(n int) SnapshotNumbers {
	if last := len(s) - 1; last >= 0 && s[last].Last == n-1 {
		s[last].Last = n
		return s
	}
	return append(s, SnapshotRange{n, n})
}

// Has says whether a number is one of them.
func (s SnapshotNumbers) Has(n int) bool {
	return slices.ContainsFunc(s, func(r SnapshotRange) bool { return r.First <= n && n <= r.Last })
}

// String is such as "1-3 5".
func (s SnapshotNumbers) String() string {
	var b strings.Builder
	for i, r := range s {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(strconv.Itoa(r.First))
		if r.Last > r.First {
			b.WriteString("-" + strconv.Itoa(r.Last))
		}
	}
	return b.String()
}

// ParseSnapshotNumbers reads what String has written.
func ParseSnapshotNumbers(text string) (SnapshotNumbers, error) {
	var all SnapshotNumbers
	if text == "" {
		return nil, nil
	}
	before := 0
	for part := range strings.SplitSeq(text, " ") {
		first, last, isRange := strings.Cut(part, "-")
		if !isRange {
			last = first
		}
		a, errA := strconv.Atoi(first)
		b, errB := strconv.Atoi(last)
		if errA != nil || errB != nil || a <= before || b < a {
			return nil, fmt.Errorf("%q are no numbers of snapshots", text)
		}
		all, before = append(all, SnapshotRange{a, b}), b
	}
	return all, nil
}

// AsOf turns files into what they were in a snapshot. Each one that comes back in had has only
// the version that the snapshot has. leftOut were there, but are not in the snapshot. The
// others were deleted before it, or came later.
//
// The content comes from the snapshot and not from the versions of the file: a file can have
// changed before a tape had its content, and the tape has it all the same, because another file
// has the same.
func (t Tx) AsOf(snapshot int64, files []File) (had, leftOut []File, err error) {
	if len(files) == 0 {
		return nil, nil, nil
	}
	ids := make([]int64, len(files))
	for i, f := range files {
		ids[i] = f.ID
	}
	rows, err := t.q.ListSnapshotFiles(t.ctx, gen.ListSnapshotFilesParams{Snapshot: snapshot, Files: ids})
	if err != nil {
		return nil, nil, err
	}
	known := make(map[int64]gen.ListSnapshotFilesRow, len(rows))
	for _, r := range rows {
		known[r.FileID] = r
	}
	var lacking []int64
	for _, f := range files {
		r, ok := known[f.ID]
		switch {
		case !ok:
			continue
		case r.State == leftOutOfSnapshot:
			leftOut = append(leftOut, f)
			continue
		case r.State != inSnapshot:
			continue
		}
		f.Version, f.NeverHere = Version{Size: r.Size}, false
		if hash := hashOf(r.Sha256); hash != nil {
			// It can have had the same content twice, perhaps with another owner.
			for _, v := range f.Versions {
				if v.SHA256 != nil && *v.SHA256 == *hash && (f.SHA256 == nil || f.ModTime.UnixNano() != r.Mtime) {
					f.Version = v
				}
			}
			if f.SHA256 == nil {
				lacking = append(lacking, *r.ContentID)
			}
		}
		had = append(had, f)
	}
	others, err := loadContents(t.ctx, t.q, lacking)
	if err != nil {
		return nil, nil, err
	}
	for i := range had {
		f, r := &had[i], known[had[i].ID]
		if f.SHA256 == nil && r.ContentID != nil {
			f.Version = others[*r.ContentID].version(0, r.Size, r.Mtime)
		}
		f.ModTime = time.Unix(0, r.Mtime) // the version has the last one that was seen
		f.Versions = []Version{f.Version}
	}
	return had, leftOut, nil
}

// Scope is a folder of a collection with everything below it, or an item. With Of, it is only a
// part of that.
type Scope struct {
	dir, item       int64
	kind, changedIn int64 // in snapshot_differences, or 0
}

// Of returns only those files of a scope that belong to a part of a snapshot.
func (s Scope) Of(p Past) Scope {
	if s.kind = p.Only.kind(); s.kind != 0 {
		s.changedIn = p.changedIn()
	}
	return s
}

// InFolder returns the scope of a folder, "" for the whole collection.
func (t Tx) InFolder(collection int64, folder string) (Scope, error) {
	dir, err := findDir(t.ctx, t.q, collection, folder)
	return Scope{dir: dir.ID}, unlessMissing(err, "There is no such folder in the catalog.")
}

// InItem returns the scope of everything that an item has or ever had.
func (t Tx) InItem(item int64) (Scope, error) {
	r, err := t.q.GetItem(t.ctx, item)
	return Scope{dir: r.DirID, item: item}, unlessMissing(err, "There is no such item.")
}

// SnapshotPart are files of a snapshot, or for RestBelow of now, that are on the same tapes.
type SnapshotPart struct {
	Amount
	// Counts are the tapes, by their numbers in the catalog, that have these files as a copy
	// that counts, and Others those that have them too. Both are empty for what no tape has.
	Counts, Others []int64
}

// SumAsOf returns what a snapshot has in a scope, and how many files that were there are not
// in the snapshot. It looks at each file, so a large collection takes seconds.
func (t Tx) SumAsOf(snapshot int64, in Scope) (parts []SnapshotPart, leftOut int64, err error) {
	rows, err := t.q.SumSnapshotBelow(t.ctx, gen.SumSnapshotBelowParams{Snapshot: snapshot, Dir: in.dir, Item: in.item, Kind: in.kind, ChangedIn: in.changedIn})
	if err != nil {
		return nil, 0, err
	}
	for _, r := range rows {
		if r.State == leftOutOfSnapshot {
			leftOut += r.Files
			continue
		}
		part, err := partOn(Amount{Files: r.Files, Bytes: r.Bytes}, r.Tapes)
		if err != nil {
			return nil, 0, err
		}
		parts = append(parts, part)
	}
	return parts, leftOut, nil
}

// partOn reads the list of tapes of SumSnapshotBelow and SumRestBelow.
func partOn(n Amount, tapes string) (SnapshotPart, error) {
	part := SnapshotPart{Amount: n}
	for text := range strings.FieldsSeq(tapes) {
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return part, err
		}
		if tape := n / 2; n%2 == 1 {
			part.Counts = append(part.Counts, tape)
		} else {
			part.Others = append(part.Others, tape)
		}
	}
	return part, nil
}

// RestBelow returns what no tape that counts has in a scope, although other tapes have it, by these tapes. The
// files in split are in parts, and several tapes together can have them, so the caller has to look at each. It
// goes through all files, so a large collection takes seconds.
func (t Tx) RestBelow(in Scope) (parts []SnapshotPart, split []int64, err error) {
	rows, err := t.q.SumRestBelow(t.ctx, gen.SumRestBelowParams{Dir: in.dir, Item: in.item})
	if err != nil {
		return nil, nil, err
	}
	for _, r := range rows {
		if r.Split != 0 {
			split = append(split, r.Split)
			continue
		}
		part, err := partOn(Amount{Files: r.Files, Bytes: r.Bytes}, r.Tapes)
		if err != nil {
			return nil, nil, err
		}
		parts = append(parts, part)
	}
	return parts, split, nil
}

// LeftOutAsOf returns the paths of the first files in a scope that were left out of a snapshot.
func (t Tx) LeftOutAsOf(snapshot int64, in Scope, limit int) ([]string, error) {
	ids, err := t.q.ListLeftOutBelow(t.ctx, gen.ListLeftOutBelowParams{Snapshot: snapshot, Dir: in.dir, Item: in.item, Kind: in.kind, ChangedIn: in.changedIn, Count: int64(limit)})
	if err != nil {
		return nil, err
	}
	paths, err := t.Paths(ids)
	return slices.Sorted(maps.Values(paths)), err
}
