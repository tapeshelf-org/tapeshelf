// Package ontape is the format of the tapes: the names that files get on a tape, and the
// folder _tapeshelf in which every tape describes itself. docs/tape-format.md is the
// specification. It is a promise: a tape must be readable in decades, also by somebody who
// has only standard tools. So never change what it says about a version of the format.
//
//	tape.json         whose tape this is, the version of the format, and the other files
//	README.txt        how to get the files back without tapeshelf, for this very tape
//	manifest.csv.zst  a line for each file
//	catalog.db.zst    the whole catalog, from backup.Export
//
// Some tapes have more, see photos.go, summary.go and history.go.
//
// # Writing
//
// Writer.Write makes all four afresh from the catalog. Nothing is there twice and nothing
// is missing at any moment: the new files are written under names that end in ".new", with
// tape.json as the last one, and then they take the place of the old ones, again with
// tape.json as the last one. So if the index of the tape is from a moment before the new
// tape.json was complete, the old set is whole; and if it is from a later one, the new set
// is, with some of its files still under their first names. Open finds the right one, and
// the next Write finishes or removes what was left.
//
// # Reading
//
// A tape is foreign input, because anybody can have written it. Open and the methods of
// Folder read no more than they have to, hold no more than one line in memory, refuse
// paths that lead out of a folder, and compare everything with its hash.
package ontape

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/summary"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// FormatVersion is the version that Write writes. It goes up only when a reader of the
// older version would understand something wrong; docs/tape-format.md says what else can
// be added without that.
const FormatVersion = 1

// format is in every tape.json, to tell it from that of another program.
const format = "tapeshelf"

// Folder names. A copy of a tape must not copy what Own says is of the tape itself.
const (
	folder = pack.OwnFolder + "/"

	infoFile     = "tape.json"
	readmeFile   = "README.txt"
	manifestFile = "manifest.csv.zst"
	catalogFile  = "catalog.db.zst"

	// unfinished is the end of a name until the whole set is written.
	unfinished = ".new"
)

var (
	// ErrNone means that the tape has no description: tapeshelf has not written it, or was
	// interrupted before it had described it for the first time.
	ErrNone = errors.New("the tape does not describe itself")
	// ErrNewer means that a newer version of tapeshelf has written the tape. The error is a
	// *fault.Error for the user.
	ErrNewer = errors.New("the format of the tape is newer")
	// ErrDamaged means that something in the folder is not what was written there. The rest
	// may be fine. It can be together with tape.ErrMedia.
	ErrDamaged = errors.New("the description of the tape is damaged")
)

// Info is tape.json. A program that finds more fields than these ignores them.
type Info struct {
	Format        string    `json:"format"`
	FormatVersion int       `json:"format_version"`
	WrittenBy     string    `json:"written_by"` // name and version of the program
	WrittenAt     time.Time `json:"written_at"`

	Tape        string          `json:"tape"` // its number, such as "T007"
	Barcode     string          `json:"barcode"`
	Generation  tape.Generation `json:"generation"`
	VolumeUUID  string          `json:"volume_uuid"` // of the LTFS volume
	VolumeName  string          `json:"volume_name"`
	FormattedAt time.Time       `json:"formatted_at"`
	Collection  Collection      `json:"collection"`
	Volume      int             `json:"volume"`
	// FirstVolume is set on a tape that has several volumes, from this one to Volume.
	FirstVolume int  `json:"first_volume,omitempty"`
	Copy        int  `json:"copy"`
	Full        bool `json:"full"` // nothing more was going to be added
	// Incomplete means that the files of older tapes were still moving to this one, so that it has
	// not taken their place.
	Incomplete bool `json:"incomplete,omitempty"`

	Content       Content `json:"content"`
	ManifestLines int64   `json:"manifest_lines"` // without the header
	// Photos is nil on a tape without the previews and the page of them.
	Photos *PhotoCount `json:"photos,omitempty"`
	// Summary is nil on a tape without one.
	Summary *SummaryInfo `json:"summary,omitempty"`
	// Snapshots are those of a collection of snapshots, the oldest first.
	Snapshots []Snapshot `json:"snapshots,omitempty"`
	// Chain is nil on a tape that is not for snapshots.
	Chain *Chain `json:"chain,omitempty"`
	Files []File `json:"files"` // of the folder, except for tape.json
}

// OwnBytes returns how many bytes the files of the folder have, without the little of tape.json.
func (i *Info) OwnBytes() (sum int64) {
	for _, f := range i.Files {
		sum += f.Size
	}
	return sum
}

// Collection is the collection on a tape.
type Collection struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// Content is what is on the tape besides this folder.
type Content struct {
	Files int64 `json:"files"` // in packs or not; what is here of a file that goes on on other tapes counts as one
	Bytes int64 `json:"bytes"` // of these files
}

// Chain says which tapes belong together because the snapshots on one build on what the ones before it have.
type Chain struct {
	Tape int `json:"tape"` // its place, from 1 on
	// Tapes are those up to this one, which is the last of them. No tape can name the ones after it.
	Tapes []ChainTape `json:"tapes"`
	// MayTake is how many tapes the chain could have when this was written. Nothing says that they exist.
	MayTake int `json:"may_take,omitempty"`
	// Unfinished means that the tape was full while a snapshot was written to it. The next tape of the
	// chain has that snapshot, if there is one, and needs files of this one for it.
	Unfinished bool `json:"unfinished,omitempty"`
}

// ChainTape is a tape in a chain.
type ChainTape struct {
	Tape       string `json:"tape"` // its number, such as "T007"
	Barcode    string `json:"barcode"`
	Volume     int    `json:"volume"`
	VolumeUUID string `json:"volume_uuid"`
}

// before returns the tapes of the chain before this one.
func (c *Chain) before() []ChainTape {
	if c == nil {
		return nil
	}
	return c.Tapes[:len(c.Tapes)-1]
}

// names says whether one of the tapes before this one has a number.
func (c *Chain) names(tape string) bool {
	return slices.ContainsFunc(c.before(), func(t ChainTape) bool { return t.Tape == tape })
}

// checkChain says what is wrong with the chain. The rest of tape.json can be trusted only if nothing is.
func (i *Info) checkChain() error {
	if c := i.Chain; c != nil {
		if n := len(c.Tapes); n == 0 || c.Tape != n || c.Tapes[n-1].Tape != i.Tape || c.Tapes[n-1].VolumeUUID != i.VolumeUUID || c.names(i.Tape) {
			return fmt.Errorf("%s is not the last of the %d tapes in its chain", i.Tape, n)
		}
	}
	for _, s := range i.Snapshots {
		for _, tape := range s.Needs {
			if !i.Chain.names(tape) {
				return fmt.Errorf("snapshot %d needs %s, which is no tape before it in its chain", s.Number, tape)
			}
		}
	}
	return nil
}

// Snapshot is the folders of the collection at one time. The manifest says which lines belong to
// it, by its Number.
type Snapshot struct {
	Number  int       `json:"number"` // on this tape, from 1 on
	TakenAt time.Time `json:"taken_at"`
	Full    bool      `json:"full"`  // everything was written again for it
	Files   int64     `json:"files"` // that it has, on this tape and on those that it needs
	// Needs are the numbers of the other tapes that have files of it, the earliest one first.
	Needs     []string `json:"needs,omitempty"`
	FilesHere int64    `json:"files_here"` // of Files, those on this tape
	Bytes     int64    `json:"bytes"`      // written for it
	// New, Changed and Deleted compare it with the one before, which can be on another tape.
	New     int64 `json:"new"`
	Changed int64 `json:"changed"`
	Deleted int64 `json:"deleted"`
	LeftOut int64 `json:"left_out"` // files that could not be read as they were
}

// File is a file in the folder.
type File struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 Hash   `json:"sha256"`
}

// Hash is a SHA-256 that is written as 64 hexadecimal digits.
type Hash [sha256.Size]byte

func (h Hash) String() string { return hex.EncodeToString(h[:]) }

// MarshalText implements encoding.TextMarshaler.
func (h Hash) MarshalText() ([]byte, error) { return []byte(h.String()), nil }

// UnmarshalText implements encoding.TextUnmarshaler.
func (h *Hash) UnmarshalText(text []byte) error {
	if len(text) != hex.EncodedLen(len(h)) {
		return fmt.Errorf("%d characters are not a SHA-256", len(text))
	}
	_, err := hex.Decode(h[:], text)
	return err
}

// Folder is the description that a tape has of itself.
type Folder struct {
	Info
	volume pack.Volume
	name   string            // where tape.json is
	names  map[string]string // where the others are, by their names in Info
}

// maxInfo is far more than a tape.json has. It is long only on a tape with photos or a summary,
// where it lists each file with pictures.
const maxInfo = 16 << 20

// Open finds the description on a volume and reads tape.json. The error is ErrNone,
// ErrNewer, ErrDamaged or one of the volume. Before something is added to a tape, call it
// and stop at ErrNewer.
func Open(ctx context.Context, v pack.Volume) (*Folder, error) {
	// The newer one is complete as soon as it is there, because it is written last.
	next, nextErr := open(ctx, v, infoFile+unfinished)
	if next != nil && next.whole() || errors.Is(nextErr, ErrNewer) || final(ctx, nextErr) {
		return next, nextErr
	}
	current, err := open(ctx, v, infoFile)
	switch {
	case current != nil || errors.Is(err, ErrNewer) || final(ctx, err):
		return current, err
	case next != nil:
		return next, nil
	case errors.Is(err, ErrNone):
		return nil, nextErr // which is that too, unless the one that is there is damaged
	}
	return nil, err
}

func final(ctx context.Context, err error) bool { return tape.IsFinal(err) || ctx.Err() != nil }

func open(ctx context.Context, v pack.Volume, name string) (*Folder, error) {
	content, err := readAll(ctx, v, folder+name, maxInfo)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNone
	}
	if err != nil {
		return nil, err
	}
	// The version first, because a newer one can have anything in the other fields.
	var version struct {
		Format        string `json:"format"`
		FormatVersion int    `json:"format_version"`
	}
	if err := json.Unmarshal(content, &version); err != nil {
		return nil, damaged(name, err)
	}
	if version.Format != format || version.FormatVersion < 1 {
		return nil, damaged(name, errors.New("it is not from tapeshelf"))
	}
	if version.FormatVersion > FormatVersion {
		newer := fault.New(fault.Conflict, "This tape was written by a newer version of tapeshelf: its format is version %d, and this tapeshelf knows versions up to %d. "+
			"Update tapeshelf to use the tape. Nothing on it was changed.", version.FormatVersion, FormatVersion)
		newer.Cause = ErrNewer
		return nil, newer
	}
	f := &Folder{volume: v, name: name, names: map[string]string{}}
	if err := json.Unmarshal(content, &f.Info); err != nil {
		return nil, damaged(name, err)
	}
	if err := f.checkChain(); err != nil {
		return nil, damaged(name, err)
	}
	for _, file := range f.Files {
		if file.Size < 0 || !ours(file.Name) || tape.ValidatePath(file.Name) != nil {
			return nil, damaged(name, fmt.Errorf("it lists the file %q with %d bytes", file.Name, file.Size))
		}
		// While tape.json has its first name, the others can have it too, and beside them
		// are the old files.
		names := []string{file.Name}
		if name != infoFile {
			names = []string{first(file.Name), file.Name}
		}
		for _, at := range names {
			if there, err := v.Stat(folder + at); err == nil && there.Size == file.Size {
				f.names[file.Name] = at
				break
			}
		}
	}
	return f, nil
}

// ours says whether tape.json can list a name: one in the folder itself, or in that with the
// photos or the old manifests, or one that a page with a summary can have.
func ours(name string) bool {
	if rest, ok := strings.CutPrefix(name, summaryFolder); ok {
		return summary.IsViewFile(rest)
	}
	name = strings.TrimPrefix(strings.TrimPrefix(name, historyFolder), photosFolder)
	return name != "" && !strings.Contains(name, "/")
}

// whole says whether every file is there. Whether it is right shows when it is read.
func (f *Folder) whole() bool { return len(f.names) == len(f.Files) }

func readAll(ctx context.Context, v pack.Volume, name string, limit int64) ([]byte, error) {
	file, err := v.Stat(name)
	if err != nil {
		return nil, err
	}
	if file.Size > limit {
		return nil, damaged(name, fmt.Errorf("it has %d bytes", file.Size))
	}
	in, err := v.Open(ctx, name, 0, tape.ToEnd)
	if err != nil {
		return nil, unreadable(name, err)
	}
	defer in.Close()
	content, err := io.ReadAll(io.LimitReader(in, limit))
	return content, unreadable(name, err)
}

func damaged(name string, why error) error { return fmt.Errorf("%w: %s: %w", ErrDamaged, name, why) }

// unreadable adds ErrDamaged to the errors that concern only this file.
func unreadable(name string, err error) error {
	if errors.Is(err, tape.ErrMedia) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, io.ErrUnexpectedEOF) {
		return damaged(name, err)
	}
	return err
}

// file passes the content of a file on and compares it with its hash at the end, if use
// has read it without an error. Until then, nothing that use got is certain.
func (f *Folder) file(ctx context.Context, name string, use func(io.Reader) error) error {
	at, ok := f.names[name]
	if !ok {
		return damaged(name, errors.New("it is missing or has another size"))
	}
	var want File
	for _, file := range f.Files {
		if file.Name == name {
			want = file
		}
	}
	in, err := f.volume.Open(ctx, folder+at, 0, want.Size)
	if err != nil {
		return unreadable(name, err)
	}
	defer in.Close()
	sum := sha256.New()
	all := &source{in: io.TeeReader(in, sum)}
	useErr := use(all)
	if all.err != nil {
		return unreadable(name, all.err)
	}
	if useErr != nil {
		return useErr
	}
	if _, err := io.Copy(io.Discard, all); err != nil {
		return unreadable(name, err)
	}
	if Hash(sum.Sum(nil)) != want.SHA256 {
		return damaged(name, errors.New("the content is different"))
	}
	return nil
}

// source remembers an error of the tape, which a decompressor could hide.
type source struct {
	in  io.Reader
	err error
}

func (s *source) Read(p []byte) (int, error) {
	n, err := s.in.Read(p)
	if err != nil && err != io.EOF {
		s.err = err
	}
	return n, err
}

// Check reads the whole folder and compares it with the hashes. To count as a proof, the
// volume must have been unmounted after Write, as for pipeline.Verify.
func (f *Folder) Check(ctx context.Context) error {
	_, err := f.check(ctx, f.Files)
	return err
}

// ZipsRead says what Check has found about the zip files with previews, by their numbers.
type ZipsRead struct {
	// Right are those that are what was written, with the photos whose previews they have. It
	// is nil if the list of these cannot be read.
	Right map[int64][]catalog.SHA256
	Wrong []int64
}

// CheckAll is Check for a tape that can be damaged: it also says what is left of the previews.
// That is right if the error is nil or concerns only files; see tape.IsFinal.
func (f *Folder) CheckAll(ctx context.Context) (ZipsRead, error) {
	wrong, err := f.check(ctx, f.Files)
	if final(ctx, err) {
		return ZipsRead{}, err
	}
	read := ZipsRead{Right: map[int64][]catalog.SHA256{}}
	for _, zip := range f.PreviewZips() {
		if slices.Contains(wrong, zip.Name) {
			read.Wrong = append(read.Wrong, zip.Number)
		} else {
			read.Right[zip.Number] = nil
		}
	}
	if len(read.Right) == 0 {
		return read, err
	}
	listErr := f.contents(ctx, read.Right)
	if final(ctx, listErr) {
		return ZipsRead{}, listErr
	}
	if listErr != nil {
		read.Right = nil
	}
	return read, errors.Join(err, listErr)
}

// CheckNew is Check for what was written from a moment on. The previews from before, which can
// be many gigabytes, were read back then, and nobody has touched them since. It returns which
// previews are in the zip files that it has read, by the number of the file.
func (f *Folder) CheckNew(ctx context.Context, from time.Time) (map[int64][]catalog.SHA256, error) {
	// A file has the time of the description, which has no fractions of a second.
	if from = from.Truncate(time.Second); from.IsZero() || from.After(f.WrittenAt) {
		from = f.WrittenAt
	}
	files := slices.DeleteFunc(slices.Clone(f.Files), func(file File) bool {
		there, err := f.volume.Stat(folder + f.names[file.Name])
		return err == nil && there.ModTime.Before(from)
	})
	if _, err := f.check(ctx, files); err != nil {
		return nil, err
	}
	read := map[int64][]catalog.SHA256{}
	for _, zip := range f.PreviewZips() {
		if slices.ContainsFunc(files, func(file File) bool { return file.Name == zip.Name }) {
			read[zip.Number] = nil
		}
	}
	if len(read) == 0 {
		return nil, nil
	}
	return read, f.contents(ctx, read)
}

// contents adds the photos to the zip files that are in zips.
func (f *Folder) contents(ctx context.Context, zips map[int64][]catalog.SHA256) error {
	return f.ListPreviews(ctx, func(content catalog.SHA256, zip int64) {
		if all, ok := zips[zip]; ok {
			zips[zip] = append(all, content)
		}
	})
}

// check returns the names of the files that are not what was written, and why.
func (f *Folder) check(ctx context.Context, files []File) (wrong []string, all error) {
	for _, file := range files {
		err := f.file(ctx, file.Name, func(io.Reader) error { return nil })
		if final(ctx, err) {
			return nil, err
		}
		if err != nil {
			wrong, all = append(wrong, file.Name), errors.Join(all, err)
		}
	}
	return wrong, all
}
