package catalog

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// Elsewhere says where else the files on a tape exist. It does not matter whether the
// tape itself counts. A part of a file that is larger than a tape is a file here, and so
// is each version of a file.
type Elsewhere struct {
	Files Amount // on the tape
	// Each file is in one of these, in this order. The NAS has a file if it had the same
	// content at the last scan, at whatever path.
	OnNAS, OnTapes, Nowhere Amount
	// NotSeen are those of OnNAS that no scan has seen since the catalog came back from the tapes, so nobody
	// knows whether they are there; see Source.Unseen. Another tape can have them too.
	NotSeen Amount
	// Tapes are the other tapes that count, with the files in OnTapes. If several have
	// the same file, it is here for the one that was made first.
	Tapes []FolderOnTape
	// Folders are those of the files in Nowhere, the one with the most files first.
	Folders []ElsewhereFolder
	// Reading is what the tape itself still has, or nil if nobody knows.
	Reading *Reading
}

// Reading says what a check has found on a tape, also one that has not reached the end.
type Reading struct {
	// At is when the check began, so every file was read then or later.
	At time.Time
	// Percent is how far along the tape the first file is that cannot be read, or 100 if there
	// is none.
	Percent int
	// Each file on the tape is in one of these. Readable has only what was read and had the
	// right content. NotRead is what the check has not reached, and what was never read back.
	Readable, Unreadable, NotRead Amount
	// Each file that is not in Readable is in one of these, in this order, as for Elsewhere.
	// Nothing else has those in OnlyHere and Nowhere: OnlyHere was not read, so the tape can
	// still have it, and Nowhere cannot be read.
	OnNAS, OnTapes, OnlyHere, Nowhere Amount
	Tapes                             []FolderOnTape // those in OnTapes, as for Elsewhere
}

// The values of here in SumElsewhere.
const (
	hereRight = iota
	hereWrong
	hereUnread
)

// onNAS is found in SumElsewhere for a file that the NAS has.
const onNAS = -1

func (r *Reading) add(here, found int64, n Amount) {
	switch here {
	case hereRight:
		r.Readable.Add(n)
		return
	case hereWrong:
		r.Unreadable.Add(n)
	default:
		r.NotRead.Add(n)
	}
	switch {
	case found == onNAS:
		r.OnNAS.Add(n)
	case found > 0:
		r.OnTapes.Add(n)
		r.Tapes = addOnTape(r.Tapes, found, n)
	case here == hereWrong:
		r.Nowhere.Add(n)
	default:
		r.OnlyHere.Add(n)
	}
}

// addOnTape adds files on a tape to a list. Those of one tape must follow each other.
func addOnTape(all []FolderOnTape, tape int64, n Amount) []FolderOnTape {
	if len(all) == 0 || all[len(all)-1].Tape != tape {
		all = append(all, FolderOnTape{Tape: tape})
	}
	all[len(all)-1].Amount.Add(n)
	return all
}

func (a Amount) minus(b Amount) Amount { return Amount{a.Files - b.Files, a.Bytes - b.Bytes} }

// reading returns the Reading of a tape without the files, or nil.
func (t Tx) reading(tape int64) (*Reading, error) {
	row, err := t.q.GetTapeReading(t.ctx, tape)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sum, err := t.q.SumBeforeUnreadable(t.ctx, tape)
	if err != nil {
		return nil, err
	}
	r := &Reading{At: time.Unix(row.BeganAt, 0), Percent: 100}
	if sum.Bytes > 0 {
		r.Percent = int(float64(sum.Front) / float64(sum.Bytes) * 100)
	}
	return r, nil
}

// ReadUpTo stores that a check which began at a moment has compared everything up to a file on
// a tape. What it could not read must be stored with Checked, at the latest in the same
// transaction. An older check that has come further counts for what is behind, so it stays.
func (t Tx) ReadUpTo(tape int64, file Recorded, began time.Time) error {
	return t.q.SetTapeReading(t.ctx, gen.SetTapeReadingParams{
		TapeID: tape, BeganAt: began.Unix(), Partition: file.Partition, StartBlock: file.Block, TapeFile: file.ID,
	})
}

// WasRead says whether what checks have read of a tape still holds. See ForgetReading.
func (c *Catalog) WasRead(ctx context.Context, tape int64) (bool, error) {
	_, err := c.store.Read().GetTapeReading(ctx, tape)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// Began is a reading without its files.
type Began struct {
	At time.Time // when the check began
	// Unreadable says that a file in front of the place up to which it has read cannot be read.
	Unreadable bool
}

// Readings returns what the reading of each tape that has one says, by the row of the tape. It
// is quick, because a tape has one reading at most; see Reading for one with its files.
func (t Tx) Readings() (map[int64]Began, error) {
	rows, err := t.q.ListTapeReadings(t.ctx)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	all := make(map[int64]Began, len(rows))
	for _, r := range rows {
		all[r.TapeID] = Began{At: time.Unix(r.BeganAt, 0), Unreadable: r.Unreadable != 0}
	}
	return all, nil
}

// ForgetReading says that something has happened to a tape since it was read, so that nobody
// knows any more what can be read. The list of what could not be read stays.
func (t Tx) ForgetReading(tape int64) error { return t.q.DeleteTapeReading(t.ctx, tape) }

// ElsewhereFolder is a folder of the NAS, in which files were when they were written.
type ElsewhereFolder struct {
	Path string // below the storage folder
	Amount
}

// Elsewhere looks for the files of a tape on the NAS and on the other tapes.
func (t Tx) Elsewhere(tape int64) (e Elsewhere, err error) {
	if e.Reading, err = t.reading(tape); err != nil {
		return e, err
	}
	all, err := t.q.SumOnTape(t.ctx, tape)
	if err != nil {
		return e, err
	}
	e.Files = Amount{all.Files, all.Bytes}
	// What is under its own path on the NAS is not in the rows, so it is what they leave.
	wrong, unread := Amount{all.WrongFiles, all.WrongBytes}, Amount{all.UnreadFiles, all.UnreadBytes}
	right := e.Files.minus(wrong).minus(unread)
	rows, err := t.q.SumElsewhere(t.ctx, tape)
	if err != nil {
		return e, err
	}
	var dirs []int64
	for _, r := range rows { // by tape, and then by folder
		n := Amount{r.Files, r.Bytes}
		switch r.Here {
		case hereRight:
			right = right.minus(n)
		case hereWrong:
			wrong = wrong.minus(n)
		default:
			unread = unread.minus(n)
		}
		if e.Reading != nil {
			e.Reading.add(r.Here, r.Found, n)
		}
		switch r.Found {
		case onNAS:
			e.OnNAS.Add(n)
		case 0:
			e.Nowhere.Add(n)
			if len(dirs) == 0 || dirs[len(dirs)-1] != r.OnlyIn {
				dirs = append(dirs, r.OnlyIn)
				e.Folders = append(e.Folders, ElsewhereFolder{})
			}
			e.Folders[len(e.Folders)-1].Amount.Add(n)
		default:
			e.OnTapes.Add(n)
			e.Tapes = addOnTape(e.Tapes, r.Found, n)
		}
	}
	e.OnNAS.Add(right)
	e.OnNAS.Add(wrong)
	e.OnNAS.Add(unread)
	if e.Reading != nil {
		e.Reading.add(hereRight, onNAS, right)
		e.Reading.add(hereWrong, onNAS, wrong)
		e.Reading.add(hereUnread, onNAS, unread)
	}
	if e.OnNAS.Files > 0 {
		if e.NotSeen, err = t.notSeen(tape); err != nil {
			return e, err
		}
	}
	paths, err := folderPaths(t.ctx, t.q, dirs)
	if err != nil {
		return e, err
	}
	for i, dir := range dirs {
		e.Folders[i].Path = paths[dir]
	}
	slices.SortFunc(e.Folders, func(a, b ElsewhereFolder) int {
		return cmp.Or(cmp.Compare(b.Files, a.Files), cmp.Compare(a.Path, b.Path))
	})
	return e, nil
}

// notSeen returns Elsewhere.NotSeen. It looks at no files if a scan has seen every folder.
func (t Tx) notSeen(tape int64) (Amount, error) {
	sources, err := t.Sources()
	if err != nil {
		return Amount{}, err
	}
	seen, unseen := []int64{}, []int64{}
	for _, s := range sources {
		dir, err := findDir(t.ctx, t.q, s.Collection, s.Path)
		switch {
		case errors.Is(err, sql.ErrNoRows): // it never had a file
		case err != nil:
			return Amount{}, err
		case s.Unseen:
			unseen = append(unseen, dir.ID)
		default:
			seen = append(seen, dir.ID)
		}
	}
	if len(unseen) == 0 {
		return Amount{}, nil
	}
	folders, err := json.Marshal(unseen)
	if err != nil {
		return Amount{}, err
	}
	others, err := json.Marshal(seen)
	if err != nil {
		return Amount{}, err
	}
	sum, err := t.q.SumNotSeen(t.ctx, gen.SumNotSeenParams{Unseen: string(folders), Seen: string(others), Tape: tape})
	return Amount{sum.Files, sum.Bytes}, err
}

// NowhereBut returns how many files Elsewhere.Nowhere has without those that some other tapes have too, although
// these do not count yet.
func (t Tx) NowhereBut(tape int64, others []int64) (int64, error) {
	list, err := json.Marshal(slices.Concat([]int64{}, others))
	if err != nil {
		return 0, err
	}
	return t.q.CountNowhereBut(t.ctx, gen.CountNowhereButParams{Tape: tape, Others: string(list)})
}

// Doubts are what the last scan could not say about the NAS. Package scan finds them out; see scan.DoubtsOf.
type Doubts struct {
	// Everything means that no file counts as on the NAS.
	Everything bool
	// Paths are those of files and folders, below the storage folder, of which nobody knows what is there now.
	Paths []string
}

// OnlyOn is how much exists on one tape and nowhere else for certain.
type OnlyOn struct {
	Amount
	// Elsewhere is how many of these files are only here because of a doubt: the NAS or another tape should have them.
	Elsewhere int64
}

// OnlyOn counts the files that count on a tape and of which neither the NAS nor another tape has the content for
// certain. It is Elsewhere.Nowhere, but every doubt counts as "nowhere else": besides d, a folder of the collection
// that no scan has seen, see Source.Unseen, and another tape that must be checked itself.
func (t Tx) OnlyOn(tape int64, d Doubts) (OnlyOn, error) {
	collection, err := t.q.GetCollectionOfTape(t.ctx, tape)
	if errors.Is(err, sql.ErrNoRows) {
		return OnlyOn{}, nil // no volume, so no files
	}
	if err != nil {
		return OnlyOn{}, err
	}
	sources, err := t.Sources()
	if err != nil {
		return OnlyOn{}, err
	}
	// seen are folders that the last scan could look into, and that can be inside one that no scan has seen.
	unsure, seen, files := []int64{}, []int64{}, []int64{}
	paths := d.Paths
	if d.Everything {
		paths = []string{""}
	}
	for _, s := range sources {
		if s.Collection != collection || d.Everything {
			continue
		}
		if s.Unseen {
			paths = append(slices.Clip(paths), s.Path)
			continue
		}
		if slices.ContainsFunc(d.Paths, func(p string) bool { return p == "" || strings.HasPrefix(s.Path+"/", p+"/") }) {
			continue
		}
		dir, err := findDir(t.ctx, t.q, collection, s.Path)
		if err == nil {
			seen = append(seen, dir.ID)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return OnlyOn{}, err
		}
	}
	for _, path := range paths {
		dir, err := findDir(t.ctx, t.q, collection, path)
		if err == nil {
			unsure = append(unsure, dir.ID)
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return OnlyOn{}, err
		}
		// The catalog has no such folder, so it is a file, or nothing of this collection.
		folder, name := split(path)
		if dir, err = findDir(t.ctx, t.q, collection, folder); err == nil {
			var f gen.File
			if f, err = t.q.FindFile(t.ctx, gen.FindFileParams{DirID: dir.ID, Name: name}); err == nil {
				files = append(files, f.ID)
			}
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return OnlyOn{}, err
		}
	}
	p := gen.SumOnlyOnParams{Tape: tape}
	for list, ids := range map[*string][]int64{&p.Unsure: unsure, &p.Seen: seen, &p.UnsureFiles: files} {
		text, err := json.Marshal(ids)
		if err != nil {
			return OnlyOn{}, err
		}
		*list = string(text)
	}
	sum, err := t.q.SumOnlyOn(t.ctx, p)
	return OnlyOn{Amount{sum.Files, sum.Bytes}, sum.Elsewhere}, err
}

// OnlyOn is Tx.OnlyOn in a transaction of its own.
func (c *Catalog) OnlyOn(ctx context.Context, tape int64, d Doubts) (only OnlyOn, err error) {
	err = c.store.ReadTx(ctx, func(q *gen.Queries) (err error) {
		only, err = In(ctx, q).OnlyOn(tape, d)
		return err
	})
	return only, err
}

// NowhereElse is a file of Elsewhere.Nowhere.
type NowhereElse struct {
	Path string // below the storage folder, as it was when the file was written
	Size int64
}

// FileVersion is a version of a file, by their numbers.
type FileVersion struct{ File, Version int64 }

// VersionsNowhereElse returns the files that only this tape has as somebody selects them for a restore, or none
// if it does not know one of them.
func (t Tx) VersionsNowhereElse(tape int64) ([]FileVersion, error) {
	rows, err := t.q.ListNowhereElse(t.ctx, tape)
	if err != nil {
		return nil, err
	}
	var all []FileVersion
	for _, r := range rows {
		versions, err := t.q.ListVersionsOfContent(t.ctx, &r.ContentID)
		if err != nil || len(versions) == 0 {
			return nil, err
		}
		// The file under which it was written is better than another one with the same content, and then the newest.
		other := func(v gen.ListVersionsOfContentRow) int {
			if v.FileID == r.FileID {
				return 0
			}
			return 1
		}
		found := slices.MinFunc(versions, func(a, b gen.ListVersionsOfContentRow) int {
			return cmp.Or(cmp.Compare(other(a), other(b)), cmp.Compare(a.Past, b.Past), cmp.Compare(b.N, a.N))
		})
		// The parts of a large file are rows of their own, and so are two places of a file that has moved.
		if one := (FileVersion{found.FileID, found.N}); !slices.Contains(all, one) {
			all = append(all, one)
		}
	}
	return all, nil
}

// NowhereElse returns the files that only this tape has, by their path.
func (t Tx) NowhereElse(tape int64) ([]NowhereElse, error) {
	rows, err := t.q.ListNowhereElse(t.ctx, tape)
	if err != nil {
		return nil, err
	}
	files := make([]NowhereElse, 0, len(rows))
	for part := range slices.Chunk(rows, 1000) {
		ids := make([]int64, len(part))
		for i, r := range part {
			ids[i] = r.FileID
		}
		paths, err := filePaths(t.ctx, t.q, ids)
		if err != nil {
			return nil, err
		}
		for _, r := range part {
			files = append(files, NowhereElse{paths[r.FileID], r.Length})
		}
	}
	slices.SortFunc(files, func(a, b NowhereElse) int { return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Size, b.Size)) })
	return files, nil
}
