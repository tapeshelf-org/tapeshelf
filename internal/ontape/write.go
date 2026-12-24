package ontape

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Backups is what a write needs of backup.Backups. The tests of the write job have a faster one.
type Backups interface {
	Export(ctx context.Context, w io.Writer) error
	StartAfterTape()
}

// Writer describes tapes.
type Writer struct {
	Catalog *catalog.Catalog
	Backups Backups // for the copy of the catalog
	// TempDir is where the manifest is collected, because reading the catalog is slower
	// than the tape. It needs less room there than Backups.Export, which comes before.
	TempDir string
	// Program is the name and the version of this program.
	Program string
	// Keep returns what the user wants to know about files. The manifest has nothing else,
	// also if the catalog still has it. nil means nothing.
	Keep func(context.Context) (filemeta.Keep, error)
	// Photos is for tapes with photos. nil means that they get nothing that others do not.
	Photos *Photos
	// Summaries is for tapes of a collection with an exporter. nil means that there are none.
	Summaries *Summaries
}

// Write describes a tape with what the catalog says now, in place of what is there. The
// catalog must have all files of the tape by then, with the positions that they have after
// a Sync. It syncs the volume at the end.
//
// The new description counts as soon as that sync has succeeded. When it has failed, or
// after a power cut, the old one or the new one is there, and whole. Whatever the result
// is, it never touches a file outside its folder.
func (w *Writer) Write(ctx context.Context, v tape.Volume, t library.Tape, c Collection) (Info, error) {
	return w.writeAll(ctx, v, t, c, ChainState{}, t.Condition == library.Standby, nil)
}

// ChainState is what the catalog does not know about the chain of a tape for snapshots; see Chain.
type ChainState struct {
	MayTake    int
	Unfinished bool
}

// WriteInChain is Write for a tape of a collection of snapshots.
func (w *Writer) WriteInChain(ctx context.Context, v tape.Volume, t library.Tape, c Collection, state ChainState) (Info, error) {
	return w.writeAll(ctx, v, t, c, state, false, nil)
}

func (w *Writer) writeAll(ctx context.Context, v tape.Volume, t library.Tape, c Collection, state ChainState, incomplete bool, old Manifests) (Info, error) {
	if uuid := v.Info().UUID; uuid != t.UUID || uuid == "" {
		return Info{}, fmt.Errorf("%w: the volume %s is not that of %s", tape.ErrWrongTape, uuid, t.ID)
	}
	before, err := tidy(ctx, v)
	if err != nil {
		return Info{}, err
	}
	if before != nil && before.VolumeUUID != t.UUID {
		before = nil
	}
	info := Info{
		Format: format, FormatVersion: FormatVersion, WrittenBy: w.Program, WrittenAt: time.Now().UTC().Truncate(time.Second),
		Tape: t.ID, Barcode: t.Barcode, Generation: t.Generation, VolumeUUID: t.UUID, VolumeName: t.Name,
		FormattedAt: t.FormattedAt.UTC(), Collection: c, Volume: t.Volume, FirstVolume: t.FirstVolume, Copy: t.Copy, Full: t.Full, Incomplete: incomplete,
	}
	chain, err := w.Catalog.ChainUpTo(ctx, t.Row)
	if err != nil {
		return Info{}, err
	}
	if len(chain) > 0 {
		info.Chain = &Chain{Tape: len(chain), MayTake: state.MayTake, Unfinished: state.Unfinished}
		for _, one := range chain {
			info.Chain.Tapes = append(info.Chain.Tapes, ChainTape{Tape: one.ID, Barcode: one.Barcode, Volume: one.Volume, VolumeUUID: one.UUID})
		}
	}
	photos, err := w.newPhotos(v, c, before)
	if err != nil {
		return Info{}, err
	}
	defer photos.close()
	facts, err := w.write(ctx, v, t.Row, chain, &info, before, photos, old)
	if err != nil {
		if errors.Is(err, tape.ErrNoSpace) {
			// A volume with a spool tells once more that it has dropped files, at the next Sync or
			// at the Unmount, and refuses removals until then. Those files are of this set, which
			// the error says already.
			if synced := v.Sync(); !errors.Is(synced, tape.ErrNoSpace) {
				err = errors.Join(err, synced)
			}
		}
		// The space is lost, but the names would be in the way of nobody else either.
		return Info{}, errors.Join(err, removeUnfinished(ctx, v))
	}
	// A tape that is full since the last file can refuse new names. But the set is whole, so
	// Open finds it under the first ones, and whatever part of it has the others.
	err = finish(ctx, v, info.Files)
	if err != nil && !errors.Is(err, tape.ErrNoSpace) {
		return Info{}, err
	}
	full := err != nil
	if !full {
		if info, full, err = w.addSummary(ctx, v, t, before, info, facts); err != nil {
			return Info{}, err
		}
	}
	if photos != nil && !full {
		if info, err = photos.write(ctx, info, facts); err != nil {
			return Info{}, err
		}
		if err := photos.removeUnlisted(info.Files); err != nil && !errors.Is(err, tape.ErrNoSpace) {
			return Info{}, err
		}
	}
	if err := v.Sync(); err != nil {
		return info, err
	}
	var has *catalog.TapeSummary
	if info.Summary != nil {
		has = &catalog.TapeSummary{GeneratedAt: info.Summary.GeneratedAt, Entries: info.Summary.Entries}
	}
	return info, w.Catalog.SetTapeSummary(ctx, t.Row, has)
}

// write writes everything that every tape has and the manifests of old tapes, and lists the files with
// photos and those of the summary and of other old tapes that are there already.
func (w *Writer) write(ctx context.Context, v tape.Volume, row int64, chain []catalog.ChainTape, info *Info, before *Folder, photos *photoWork, old Manifests) (*facts, error) {
	add := func(name string, write func(io.Writer) error) error {
		f, err := create(ctx, v, name, info.WrittenAt, write)
		info.Files = append(info.Files, f)
		return err
	}
	keep := filemeta.Keep{}
	if w.Keep != nil {
		var err error
		if keep, err = w.Keep(ctx); err != nil {
			return nil, err
		}
	}
	if !keep.Attributes {
		// They were deleted when they were switched off. But a scan can have been at work in
		// that very moment, and a tape cannot be cleaned later.
		if err := w.Catalog.ForgetAttributes(ctx); err != nil {
			return nil, err
		}
	}
	snapshots, err := w.Catalog.SnapshotsOnTape(ctx, row)
	if err != nil {
		return nil, err
	}
	for i, s := range snapshots {
		// Whoever has nothing but the tapes of this chain wants to know what is on them, and not on others.
		s.Files, s.LeftOut = s.Files-s.Lacks, s.LeftOut+s.Lacks
		info.Snapshots = append(info.Snapshots, Snapshot{
			Number: i + 1, TakenAt: s.TakenAt.UTC(), Full: s.Full, Files: s.Files, Bytes: s.Bytes, New: s.New, Changed: s.Changed, Deleted: s.Deleted, LeftOut: s.LeftOut,
		})
	}
	if err := add(catalogFile, func(out io.Writer) error { return w.Backups.Export(ctx, out) }); err != nil {
		return nil, err
	}
	temp, err := tempFile(w.TempDir)
	if err != nil {
		return nil, err
	}
	defer temp.Close()
	facts, err := w.manifest(ctx, v, row, chain, keep, temp, photos)
	if err != nil {
		return nil, err
	}
	if _, err := temp.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	if err := add(manifestFile, func(out io.Writer) error { _, err := io.Copy(out, temp); return err }); err != nil {
		return nil, err
	}
	info.ManifestLines, info.Content = facts.lines, facts.Content
	for i := range info.Snapshots {
		s := &info.Snapshots[i]
		s.FilesHere = s.Files
		for _, one := range chain {
			if n := facts.earlier[i+1][one.ID]; n > 0 {
				s.Needs, s.FilesHere = append(s.Needs, one.ID), s.FilesHere-n
			}
		}
		if s.FilesHere < 0 {
			return nil, fmt.Errorf("the tapes before %s have more files of its snapshot %d than there are", info.Tape, s.Number)
		}
	}
	if photos != nil && slices.Contains(namesOf(photos.carry), pageFile) {
		info.Photos = photos.before.Photos
	}
	if photos != nil {
		info.Files = append(info.Files, photos.carry...)
	}
	if there := before.carried(ofSummary); len(there) > 0 {
		info.Summary = before.Summary
		info.Files = append(info.Files, there...)
	}
	if err := addHistory(ctx, v, info, old); err != nil {
		return nil, err
	}
	for _, f := range before.carried(ofHistory) {
		if !slices.Contains(namesOf(info.Files), f.Name) {
			info.Files = append(info.Files, f)
		}
	}
	return facts, w.describe(ctx, v, info, facts)
}

// describe writes what depends on all other files: the README and tape.json, which is the
// last one.
func (w *Writer) describe(ctx context.Context, v tape.Volume, info *Info, facts *facts) error {
	f, err := create(ctx, v, readmeFile, info.WrittenAt, func(out io.Writer) error { return readme.Execute(out, newGuide(info, facts)) })
	if err != nil {
		return err
	}
	info.Files = append(info.Files, f)
	_, err = create(ctx, v, infoFile, info.WrittenAt, func(out io.Writer) error {
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		e.SetEscapeHTML(false)
		return e.Encode(info)
	})
	return err
}

// create writes a file under its first name.
func create(ctx context.Context, v tape.Volume, name string, at time.Time, write func(io.Writer) error) (File, error) {
	return createAs(ctx, v, name, first(name), at, write)
}

// first returns the name that a file has until the whole set is written. Below the folder of a
// summary, the folder gets the ending: the files there can be those of somebody else, with
// names such as "a" and "a.new".
func first(name string) string {
	if rest, ok := strings.CutPrefix(name, summaryFolder); ok {
		return firstSummaryFolder + rest
	}
	return name + unfinished
}

var firstSummaryFolder = strings.TrimSuffix(summaryFolder, "/") + unfinished + "/"

// createAs writes a file that has another name on the tape than in the list.
func createAs(ctx context.Context, v tape.Volume, name, as string, at time.Time, write func(io.Writer) error) (File, error) {
	out, err := v.Create(ctx, folder+as, at)
	if err != nil {
		return File{}, err
	}
	f, err := hashed(name, out, write)
	if err != nil {
		out.Abort()
		return File{}, err
	}
	return f, out.Close()
}

// hashed passes on what write writes, and returns what tape.json says about it.
func hashed(name string, out io.Writer, write func(io.Writer) error) (File, error) {
	sum := sha256.New()
	count := &counter{w: io.MultiWriter(out, sum)}
	err := write(count)
	return File{Name: name, Size: count.n, SHA256: Hash(sum.Sum(nil))}, err
}

type counter struct {
	w io.Writer
	n int64
}

func (c *counter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// finish gives the files of a whole set their names. tape.json is the last one: as long as
// it has its first name, Open looks for all others under both.
//
// Files of a summary that are not in the set go first, because one of them can have the name of
// a folder in the new page, or the other way round.
func finish(ctx context.Context, v tape.Volume, files []File) error {
	names := namesOf(files)
	old, err := inFolder(ctx, v, summaryFolder)
	if err != nil {
		return err
	}
	for _, name := range old {
		if !slices.Contains(names, name) {
			if err := v.Remove(folder + name); err != nil {
				return err
			}
		}
	}
	for _, name := range append(names, infoFile) {
		if err := v.Rename(folder+first(name), folder+name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// inFolder returns the files below a folder in _tapeshelf.
func inFolder(ctx context.Context, v tape.Volume, dir string) (names []string, err error) {
	all, err := v.List(ctx)
	for _, f := range all {
		if strings.HasPrefix(f.Path, folder+dir) {
			names = append(names, strings.TrimPrefix(f.Path, folder))
		}
	}
	return names, err
}

func namesOf(files []File) (names []string) {
	for _, f := range files {
		names = append(names, f.Name)
	}
	return names
}

// tidy completes or removes what an interrupted Write has left. It returns what the tape says
// about itself after that, or nil if that is nothing or cannot be read.
func tidy(ctx context.Context, v tape.Volume) (*Folder, error) {
	f, err := Open(ctx, v)
	if errors.Is(err, ErrNewer) || final(ctx, err) {
		return nil, err
	}
	if f != nil && f.name != infoFile && f.whole() {
		// The old set can be gone in part, so this one must not be removed.
		if err := finish(ctx, v, f.Files); err != nil {
			return nil, err
		}
	} else if err := removeUnfinished(ctx, v); err != nil { // also if nothing is readable: the tape gets a new set
		return nil, err
	}
	if f != nil && f.name != infoFile {
		f, err = Open(ctx, v) // the files have other names now
	}
	if err != nil && (final(ctx, err) || !errors.Is(err, ErrNone) && !errors.Is(err, ErrDamaged)) {
		return nil, err
	}
	return f, nil
}

func removeUnfinished(ctx context.Context, v tape.Volume) error {
	names, all := inFolder(context.WithoutCancel(ctx), v, firstSummaryFolder)
	manifests, err := unfinishedHistory(context.WithoutCancel(ctx), v)
	names, all = append(names, manifests...), errors.Join(all, err)
	for _, name := range []string{infoFile, readmeFile, pageFile, previewsFile, entriesFile, manifestFile, catalogFile} {
		names = append(names, first(name))
	}
	for _, name := range names {
		if err := v.Remove(folder + name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			all = errors.Join(all, err)
		}
	}
	return all
}

// tempFile returns a file that has no name any more, so nothing is left behind when the
// process ends.
func tempFile(dir string) (*os.File, error) {
	f, err := os.CreateTemp(dir, "manifest-*.tmp")
	if err != nil {
		return nil, err
	}
	if err := os.Remove(f.Name()); err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return f, nil
}

// facts are what the README needs to know about the manifest.
type facts struct {
	Content
	lines int64
	items []string // the first ones
	more  bool     // than these

	// The first lines that can serve as an example, or nil.
	whole, packed, part *Line
	// What the tape has at least one of.
	copies, outdated, escaped, unknown, versions, owners, attributes bool

	// How many files of each snapshot on the tape are on each earlier tape of its chain, by the number of that.
	earlier map[int]map[string]int64

	// The last part: its file, and where it ends there.
	partOf Hash
	end    int64
}

// maxItems is how many the README lists.
const maxItems = 20

func (f *facts) add(l *Line) {
	f.lines++
	switch l.Kind {
	case Unknown:
		f.unknown = true
		return
	case Earlier:
		for _, r := range l.Snapshots {
			for n := r.First; n <= r.Last; n++ {
				if f.earlier[n] == nil {
					f.earlier[n] = map[string]int64{}
				}
				f.earlier[n][l.Tape]++
			}
		}
		f.escaped = f.escaped || l.escaped()
		return
	case Same:
		f.copies = true
	default:
		f.Bytes += l.Length
		if l.Kind != Part || l.SHA256 != f.partOf || l.PartOffset != f.end {
			f.Files++ // and not one more piece of the same file
		}
		if l.Kind == Part {
			f.partOf, f.end = l.SHA256, l.PartOffset+l.Length
		}
	}
	f.outdated = f.outdated || l.Outdated
	escaped := l.escaped()
	f.escaped = f.escaped || escaped
	f.versions = f.versions || Original(l.Name) != l.Name
	f.owners = f.owners || l.Owner != nil
	f.attributes = f.attributes || len(l.Attributes.List) > 0
	if l.Item != "" && !f.more && !slices.Contains(f.items, l.Item) {
		if f.more = len(f.items) == maxItems; !f.more {
			f.items = append(f.items, l.Item)
		}
	}
	example := map[Kind]**Line{Whole: &f.whole, Packed: &f.packed, Part: &f.part}[l.Kind]
	if example != nil && *example == nil && !escaped && !l.Outdated && l.Length > 0 {
		*example = new(*l)
	}
}

// manifest writes the manifest of a tape to out. The names are from the volume, because the
// catalog has only positions. What only the tapes before it in its chain have comes last.
func (w *Writer) manifest(ctx context.Context, v tape.Volume, row int64, chain []catalog.ChainTape, keep filemeta.Keep, out io.Writer, photos *photoWork) (*facts, error) {
	files, err := v.List(ctx)
	if err != nil {
		return nil, err
	}
	z, err := zstd.NewWriter(out, zstd.WithEncoderConcurrency(1))
	if err != nil {
		return nil, err
	}
	defer z.Close() // a second time is no error
	found, buffer := &facts{earlier: map[int]map[string]int64{}}, appendHeader(nil)
	put := func(l Line) error {
		found.add(&l)
		buffer = l.appendTo(buffer)
		_, err := z.Write(buffer)
		buffer = buffer[:0]
		return err
	}
	photos.see(files)
	at := newPlaces(files)
	err = w.Catalog.TapePaths(ctx, row, func(p catalog.TapePath) error {
		skipped, f, err := at.next(p)
		for _, s := range skipped {
			err = errors.Join(err, put(unknownLine(s)))
		}
		if err != nil {
			return err
		}
		line := lineOf(p, f, keep)
		return errors.Join(put(line), photos.note(ctx, p, &line))
	})
	for _, f := range at.rest() {
		err = errors.Join(err, put(unknownLine(f)))
	}
	if err == nil {
		err = w.Catalog.EarlierPaths(ctx, row, chain, func(p catalog.EarlierPath) error {
			l := p.Location
			line := lineOf(p.TapePath, tape.File{Path: p.Name, Position: tape.Position{Partition: l.Partition, Block: l.Block}}, keep)
			line.Kind, line.Tape = Earlier, p.From.ID
			return put(line)
		})
	}
	if err == nil && len(buffer) > 0 { // nothing is on the tape yet
		_, err = z.Write(buffer)
	}
	return found, errors.Join(err, z.Close())
}

func lineOf(p catalog.TapePath, f tape.File, keep filemeta.Keep) Line {
	version := p.Version()
	l := Line{
		Kind: Whole, Partition: f.Position.Partition, Block: f.Position.Block,
		Offset: p.Location.Offset, Length: p.Location.Size, Size: version.Size, PartOffset: p.Location.PartOffset,
		Modified: version.ModTime, WrittenAt: p.Location.WrittenAt, Version: p.N, Outdated: p.Outdated,
		Name: f.Path, Path: p.File.Path, WrittenAs: p.WrittenAs, Item: p.Item, Snapshots: p.Snapshots,
	}
	if version.SHA256 != nil {
		l.SHA256 = Hash(*version.SHA256)
	}
	if keep.Owner {
		l.Owner = version.Owner
	}
	if keep.Attributes {
		l.Attributes = version.Attributes
	}
	if p.Location.PartSHA256 != nil {
		l.PartSHA256 = Hash(*p.Location.PartSHA256)
	}
	if p.Location.VerifiedAt != nil {
		l.VerifiedAt = *p.Location.VerifiedAt
	}
	switch {
	case p.WrittenAs != "":
		l.Kind = Same
	case p.Location.Pack != 0:
		l.Kind = Packed
	case l.Length != l.Size:
		l.Kind = Part
	}
	return l
}

func unknownLine(f tape.File) Line {
	return Line{
		Kind: Unknown, Partition: f.Position.Partition, Block: f.Position.Block,
		Length: f.Size, Size: f.Size, Modified: f.ModTime, Name: f.Path, Path: f.Path,
	}
}

// places finds the files of a volume by their places, in the order in which the catalog
// has them: first the empty files, which have no place, and then the others from the
// beginning of the tape to its end.
type places struct {
	empty map[string][]tape.File // by Original
	known map[string]bool        // of these, those that the catalog has
	files []tape.File            // the others, from the current one on
	last  tape.File              // the one before files
}

func newPlaces(files []tape.File) *places {
	p := &places{empty: map[string][]tape.File{}, known: map[string]bool{}}
	for _, f := range files {
		switch {
		case Own(f.Path):
		case f.Size == 0:
			p.empty[Original(f.Path)] = append(p.empty[Original(f.Path)], f)
		default:
			p.files = append(p.files, f)
		}
	}
	slices.SortStableFunc(p.files, func(a, b tape.File) int { return comparePlaces(a.Position, b.Position) })
	return p
}

func comparePlaces(a, b tape.Position) int {
	return cmp.Or(cmp.Compare(a.Partition, b.Partition), cmp.Compare(a.Block, b.Block))
}

// next returns the file in which the catalog has p, and those before it of which the
// catalog knows nothing.
func (s *places) next(p catalog.TapePath) (skipped []tape.File, f tape.File, err error) {
	l := p.Location
	written := cmp.Or(p.WrittenAs, p.File.Path)
	if l.Pack == 0 && l.Size == 0 {
		// All of them are the same, so it does not matter which version this one is. The
		// duplicates of a file come after it, so it is still there for them.
		if files := s.empty[written]; len(files) > 0 {
			s.known[written] = true
			return nil, files[0], nil
		}
		return nil, f, fmt.Errorf("the tape does not have the empty file %q", written)
	}
	at := tape.Position{Partition: l.Partition, Block: l.Block}
	if s.last.Position == at && s.last.Path != "" {
		return nil, s.last, nil // the next file of a pack, or a duplicate
	}
	for len(s.files) > 0 && comparePlaces(s.files[0].Position, at) < 0 {
		skipped, s.files = append(skipped, s.files[0]), s.files[1:]
	}
	if len(s.files) == 0 || s.files[0].Position != at {
		return skipped, f, fmt.Errorf("the tape has no file at block %d of partition %s, where %q should be", l.Block, l.Partition, written)
	}
	s.last, s.files = s.files[0], s.files[1:]
	if l.Pack == 0 && s.last.Size != l.Size {
		return skipped, f, fmt.Errorf("%q has %d bytes on the tape, and not %d", s.last.Path, s.last.Size, l.Size)
	}
	return skipped, s.last, nil
}

// rest returns what the catalog has not asked for.
func (s *places) rest() []tape.File {
	files := s.files
	for _, path := range slices.Sorted(maps.Keys(s.empty)) {
		if !s.known[path] {
			files = append(files, s.empty[path]...)
		}
	}
	return files
}
