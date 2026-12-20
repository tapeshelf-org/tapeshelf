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
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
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
}

// Write describes a tape with what the catalog says now, in place of what is there. The
// catalog must have all files of the tape by then, with the positions that they have after
// a Sync. It syncs the volume at the end.
//
// The new description counts as soon as that sync has succeeded. When it has failed, or
// after a power cut, the old one or the new one is there, and whole. Whatever the result
// is, it never touches a file outside its folder.
func (w *Writer) Write(ctx context.Context, v tape.Volume, t library.Tape, c Collection) (Info, error) {
	if uuid := v.Info().UUID; uuid != t.UUID || uuid == "" {
		return Info{}, fmt.Errorf("%w: the volume %s is not that of %s", tape.ErrWrongTape, uuid, t.ID)
	}
	if err := tidy(ctx, v); err != nil {
		return Info{}, err
	}
	info := Info{
		Format: format, FormatVersion: FormatVersion, WrittenBy: w.Program, WrittenAt: time.Now().UTC().Truncate(time.Second),
		Tape: t.ID, Barcode: t.Barcode, Generation: t.Generation, VolumeUUID: t.UUID, VolumeName: t.Name,
		FormattedAt: t.FormattedAt.UTC(), Collection: c, Volume: t.Volume, Copy: t.Copy, Full: t.Full,
	}
	photos, err := w.newPhotos(ctx, v, t, c)
	if err != nil {
		return Info{}, err
	}
	defer photos.close()
	facts, err := w.write(ctx, v, t.Row, &info, photos)
	if err != nil {
		// The space is lost, but the names would be in the way of nobody else either.
		return Info{}, errors.Join(err, removeUnfinished(v))
	}
	// A tape that is full since the last file can refuse new names. But the set is whole, so
	// Open finds it under the first ones, and whatever part of it has the others.
	err = finish(v, info.Files)
	if err != nil && !errors.Is(err, tape.ErrNoSpace) {
		return Info{}, err
	}
	if photos != nil && err == nil {
		if info, err = photos.write(ctx, info, facts); err != nil {
			return Info{}, err
		}
		if err := photos.removeUnlisted(info.Files); err != nil && !errors.Is(err, tape.ErrNoSpace) {
			return Info{}, err
		}
	}
	return info, v.Sync()
}

// write writes everything that every tape has, and lists the files with photos that are there
// already.
func (w *Writer) write(ctx context.Context, v tape.Volume, row int64, info *Info, photos *photoWork) (*facts, error) {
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
	if err := add(catalogFile, func(out io.Writer) error { return w.Backups.Export(ctx, out) }); err != nil {
		return nil, err
	}
	temp, err := tempFile(w.TempDir)
	if err != nil {
		return nil, err
	}
	defer temp.Close()
	facts, err := w.manifest(ctx, v, row, keep, temp, photos)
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
	if photos != nil && slices.Contains(namesOf(photos.carry), pageFile) {
		info.Photos = photos.before.Photos
	}
	if photos != nil {
		info.Files = append(info.Files, photos.carry...)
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
	return createAs(ctx, v, name, unfinished, at, write)
}

// createAs writes a file whose name on the tape has an ending that is not in the list.
func createAs(ctx context.Context, v tape.Volume, name, ending string, at time.Time, write func(io.Writer) error) (File, error) {
	out, err := v.Create(ctx, folder+name+ending, at)
	if err != nil {
		return File{}, err
	}
	sum := sha256.New()
	count := &counter{w: io.MultiWriter(out, sum)}
	if err := write(count); err != nil {
		out.Abort()
		return File{}, err
	}
	return File{Name: name, Size: count.n, SHA256: Hash(sum.Sum(nil))}, out.Close()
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
func finish(v tape.Volume, files []File) error {
	for _, name := range append(namesOf(files), infoFile) {
		if err := v.Rename(folder+name+unfinished, folder+name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func namesOf(files []File) (names []string) {
	for _, f := range files {
		names = append(names, f.Name)
	}
	return names
}

// tidy completes or removes what an interrupted Write has left.
func tidy(ctx context.Context, v tape.Volume) error {
	f, err := Open(ctx, v)
	switch {
	case errors.Is(err, ErrNewer) || final(ctx, err):
		return err
	case f != nil && f.name != infoFile && f.whole():
		// The old set can be gone in part, so this one must not be removed.
		return finish(v, f.Files)
	}
	return removeUnfinished(v) // also if the tape has nothing readable: it gets a new one
}

func removeUnfinished(v tape.Volume) error {
	var all error
	for _, name := range []string{infoFile, readmeFile, pageFile, previewsFile, manifestFile, catalogFile} {
		if err := v.Remove(folder + name + unfinished); err != nil && !errors.Is(err, fs.ErrNotExist) {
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
// catalog has only positions.
func (w *Writer) manifest(ctx context.Context, v tape.Volume, row int64, keep filemeta.Keep, out io.Writer, photos *photoWork) (*facts, error) {
	files, err := v.List(ctx)
	if err != nil {
		return nil, err
	}
	z, err := zstd.NewWriter(out, zstd.WithEncoderConcurrency(1))
	if err != nil {
		return nil, err
	}
	defer z.Close() // a second time is no error
	found, buffer := &facts{}, appendHeader(nil)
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
		Name: f.Path, Path: p.File.Path, WrittenAs: p.WrittenAs, Item: p.Item,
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
