package jobtest

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// Hand is a tape that a test reads or writes by hand, in place of a job. It is in a drive of its own,
// which no server sees and which needs no time.
type Hand struct {
	Drive  *fake.Drive
	Volume tape.Volume
	// Made is what the library has, if the tape comes from NewTape.
	Made library.Tape

	t testing.TB
}

// hands gives each of these drives a serial number that no other one has.
var hands atomic.Int64

func inHand(t testing.TB, shelf *fake.Shelf, tp *fake.Tape) *Hand {
	t.Helper()
	drive, err := shelf.AddDrive(fake.DriveOptions{Serial: fmt.Sprint("HAND", hands.Add(1)), Generation: tp.State().Generation, Speed: fake.Instant})
	if err == nil {
		err = errors.Join(drive.Insert(tp), drive.Load(t.Context()))
	}
	if err != nil {
		t.Fatal(err)
	}
	return &Hand{t: t, Drive: drive}
}

func (h *Hand) must(err error) {
	h.t.Helper()
	if err != nil {
		h.t.Fatal(err)
	}
}

func (h *Hand) mount(mode tape.MountMode) {
	h.t.Helper()
	var err error
	h.Volume, err = h.Drive.Mount(h.t.Context(), mode)
	h.must(err)
}

// Mount mounts a tape that is in no drive.
func Mount(t testing.TB, shelf *fake.Shelf, tp *fake.Tape, mode tape.MountMode) *Hand {
	t.Helper()
	h := inHand(t, shelf, tp)
	h.mount(mode)
	return h
}

// NewTape makes a blank tape the next one for target, as the job with that number would do it. first is
// what library.Tx.FormattedAfter wants to know.
func NewTape(t testing.TB, shelf *fake.Shelf, tp *fake.Tape, l *library.Library, job int64, target library.Target, first int64) *Hand {
	t.Helper()
	h, ctx := inHand(t, shelf, tp), t.Context()
	status, err := h.Drive.Status(ctx)
	h.must(err)
	h.must(l.Change(ctx, func(tx *library.Tx) (err error) {
		if _, err = tx.Reserve(job, target); err == nil {
			h.Made, err = tx.Begin(job, *status.Tape)
		}
		return err
	}))
	h.must(h.Drive.Format(ctx, tape.FormatOptions{Name: h.Made.Name, Barcode: h.Made.Barcode}))
	h.mount(tape.ReadWrite)
	capacity := tp.State().Capacity
	h.must(l.Change(ctx, func(tx *library.Tx) (err error) {
		h.Made, err = tx.FormattedAfter(job, h.Volume.Info(), tape.Usage{Capacity: capacity, Free: capacity}, first)
		return err
	}))
	return h
}

// Put writes a file.
func (h *Hand) Put(name string, modTime time.Time, content []byte) {
	h.t.Helper()
	w, err := h.Volume.Create(h.t.Context(), name, modTime)
	h.must(err)
	_, err = w.Write(content)
	h.must(errors.Join(err, w.Close()))
}

// Place syncs the tape and says in each entry where the file with that name is.
func (h *Hand) Place(names []string, entries []catalog.Written) {
	h.t.Helper()
	h.must(h.Volume.Sync())
	for i, name := range names {
		f, err := h.Volume.Stat(name)
		h.must(err)
		entries[i].Partition, entries[i].Block = f.Position.Partition, f.Position.Block
	}
}

// End takes the tape out of the drive.
func (h *Hand) End() tape.Usage {
	h.t.Helper()
	usage, err := h.Volume.Usage()
	h.must(errors.Join(err, h.Volume.Unmount(), h.Drive.Eject(), h.Drive.TakeOut()))
	return usage
}

// LoseEnd cuts the power while the tape is mounted for writing, so that it has no end of data afterwards, and
// takes it out of the drive. It keeps the files of its last unmount, without those of before, which writes more.
func LoseEnd(t testing.TB, shelf *fake.Shelf, tp *fake.Tape, before ...func(*Hand)) {
	t.Helper()
	cut(t, shelf, tp, true, before...)
}

// NotUnmounted cuts the power while the tape is mounted for writing, and leaves its end of data. A drive with
// fake.DriveOptions.EndUnknown cannot tell it from a tape of LoseEnd before LTFS has looked, and nothing that
// only reads lets LTFS look: a mount wants a repair first.
func NotUnmounted(t testing.TB, shelf *fake.Shelf, tp *fake.Tape, before ...func(*Hand)) {
	t.Helper()
	cut(t, shelf, tp, false, before...)
}

func cut(t testing.TB, shelf *fake.Shelf, tp *fake.Tape, losesEnd bool, before ...func(*Hand)) {
	t.Helper()
	h := Mount(t, shelf, tp, tape.ReadWrite)
	for _, f := range before {
		f(h)
	}
	if losesEnd {
		h.Drive.LoseEnd()
	}
	h.Drive.PowerOff()
	if err := h.Volume.Unmount(); !errors.Is(err, tape.ErrDriveGone) {
		t.Fatalf("the unmount after the power cut: %v", err)
	}
	h.Drive.PowerOn()
	h.must(errors.Join(h.Drive.Load(t.Context()), h.Drive.Eject(), h.Drive.TakeOut()))
}

// Pack returns the tar file of a pack, and what is where in it.
func Pack(t testing.TB, members []pack.Member) (tar []byte, on []pack.Result) {
	t.Helper()
	p, err := pack.New(members)
	if err != nil {
		t.Fatal(err)
	}
	source, err := p.Open()
	if err != nil {
		t.Fatal(err)
	}
	tar, err = io.ReadAll(source)
	err = errors.Join(err, source.Check(), source.Close())
	on = p.Results(pipeline.Result{})
	for _, one := range on {
		err = errors.Join(err, one.Err)
	}
	if err != nil {
		t.Fatal(err)
	}
	return tar, on
}

// Content is a file for Pack that is on no disk.
type Content []byte

// Open implements pipeline.Source.
func (c Content) Open() (pipeline.Content, error) { return content{bytes.NewReader(c)}, nil }

type content struct{ *bytes.Reader }

func (c content) Info() pipeline.Info {
	return pipeline.Info{Size: c.Size(), Stamp: pipeline.Stamp{Size: c.Size(), ModTime: time.Unix(0, 0)}}
}
func (content) Check() error { return nil }
func (content) Close() error { return nil }

// Noise returns size bytes that cannot be compressed, other ones for each name.
func Noise(name string, size int) []byte {
	content := make([]byte, size)
	rand.NewChaCha8(sha256.Sum256([]byte(name))).Read(content) // never fails
	return content
}

// Untouched remembers what is on some tapes. check fails the test if that has changed.
func Untouched(t testing.TB, tapes ...*fake.Tape) (check func()) {
	t.Helper()
	print := func(tp *fake.Tape) string {
		files, err := tp.Files()
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%+v %+v", tp.State().Volume, files)
	}
	before := map[*fake.Tape]string{}
	for _, tp := range tapes {
		before[tp] = print(tp)
	}
	return func() {
		t.Helper()
		for tp, was := range before {
			if now := print(tp); now != was {
				t.Errorf("the tape %s has changed from\n%s\nto\n%s", tp.ID(), was, now)
			}
		}
	}
}

// Checksum is one of everything that is on a tape and in its chip.
func Checksum(t testing.TB, tp *fake.Tape) string {
	t.Helper()
	sum := sha256.New()
	err := filepath.WalkDir(filepath.Dir(tp.FilesDir()), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		content, err := os.ReadFile(path)
		fmt.Fprintf(sum, "%s %d %s", path, len(content), content)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sum.Sum(nil))
}
