package pack

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"path"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote/remotetest"
)

// file is a source in memory, because not every file system takes every name.
type file struct {
	content []byte
	modTime time.Time
	// size is what the file system says, if it is not len(content).
	size        int64
	open, check error
	read        func(p []byte) (int, error) // in place of the content
}

func (f file) Open() (pipeline.Content, error) {
	if f.open != nil {
		return nil, f.open
	}
	if f.size == 0 {
		f.size = int64(len(f.content))
	}
	return &opened{file: f, left: bytes.NewReader(f.content)}, nil
}

type opened struct {
	file
	left io.Reader
}

func (o *opened) Info() pipeline.Info {
	return pipeline.Info{Size: o.size, Stamp: pipeline.Stamp{Size: o.size, ModTime: o.modTime}, Device: 7}
}

func (o *opened) Read(p []byte) (int, error) {
	if o.read != nil {
		return o.read(p)
	}
	return o.left.Read(p)
}
func (o *opened) Check() error { return o.check }
func (o *opened) Close() error { return nil }

func member(name string, f file) Member {
	return Member{Name: name, Size: max(f.size, int64(len(f.content))), Source: f}
}

func random(size int) []byte {
	b := make([]byte, size)
	r := rand.New(rand.NewPCG(1, uint64(size)))
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return b
}

var someTime = time.Date(2021, 3, 4, 5, 6, 7, 123456789, time.UTC)

// members have every kind of name, size and time that a NAS can have.
func members() []Member {
	var all []Member
	for i, name := range []string{
		"short", "Games/PS1/café/żółw.txt", "with a line\nbreak", "not UTF-8 \xff\xfe", "-rf", "a\\b\t\"'*?[x]",
		strings.Repeat("n", 100), strings.Repeat("n", 101), strings.Repeat("folder/", 20) + "f", "long/" + strings.Repeat("n", 300),
		strings.Repeat("ł", 127) + "/" + strings.Repeat("\xe0", 255), strings.Repeat(strings.Repeat("d", 200)+"/", 19) + "deep",
		// At these lengths, the records need another block.
		strings.Repeat("e", 200) + "/" + strings.Repeat("e", 183), strings.Repeat("e", 200) + "/" + strings.Repeat("e", 184), "pack-0001.tar",
	} {
		size := []int{0, 1, 511, 512, 513, 100_000}[i%6]
		when := []time.Time{someTime, time.Unix(1e9, 0), time.Unix(-2, 5e8), time.Unix(-1, 999999999), time.Unix(0, 1), time.Unix(1<<33, 7), {}}[i%7]
		all = append(all, member(name, file{content: random(size), modTime: when}))
	}
	return all
}

// spy counts what is read from a volume, next to the drive.
type spy struct {
	tape.Volume
	opened int
	bytes  int64
	ranges [][2]int64
	// places cannot be read. Each has 10 bytes, and everything between them is fine.
	places []int64
	// flipped are bytes that come back changed.
	flipped []int64
}

func (s *spy) forget() { s.opened, s.bytes, s.ranges = 0, 0, nil }

func (s *spy) Open(ctx context.Context, path string, offset, length int64) (io.ReadCloser, error) {
	s.opened++
	in, err := s.Volume.Open(ctx, path, offset, length)
	if err != nil {
		return nil, err
	}
	s.ranges = append(s.ranges, [2]int64{offset, offset + length})
	var from io.Reader = in
	for _, place := range s.places {
		if offset < place+10 {
			from = io.MultiReader(io.LimitReader(in, max(place-offset, 0)), failure{})
			break
		}
	}
	return struct {
		io.Reader
		io.Closer
	}{counting{&changing{from, offset, s.flipped}, &s.bytes}, in}, nil
}

// failure is a place that cannot be read.
type failure struct{}

func (failure) Read([]byte) (int, error) { return 0, tape.ErrMedia }

type changing struct {
	from    io.Reader
	at      int64
	flipped []int64
}

func (c *changing) Read(p []byte) (int, error) {
	n, err := c.from.Read(p)
	for _, place := range c.flipped {
		if place >= c.at && place < c.at+int64(n) {
			p[place-c.at] ^= 0xff
		}
	}
	c.at += int64(n)
	return n, err
}

// spying puts a spy around each volume.
type spying struct {
	tape.Drive
	mounted *spy // the last one
}

func (d *spying) Mount(ctx context.Context, mode tape.MountMode) (tape.Volume, error) {
	v, err := d.Drive.Mount(ctx, mode)
	if err != nil {
		return nil, err
	}
	d.mounted = &spy{Volume: v}
	return d.mounted, nil
}

type counting struct {
	from io.Reader
	n    *int64
}

func (c counting) Read(p []byte) (int, error) {
	n, err := c.from.Read(p)
	*c.n += int64(n)
	return n, err
}

type rig struct {
	*testing.T
	drive  *fake.Drive
	tape   *fake.Tape
	spying *spying
	from   tape.Drive        // that mounts: spying, or the same one in another computer
	cable  *remotetest.Cable // to that computer, or nil
	volume tape.Volume
	*spy
	p *pipeline.Pipeline
	o pipeline.Options
}

func newRig(t *testing.T) *rig {
	t.Helper()
	shelf, err := fake.Open(t.TempDir())
	r := &rig{T: t, p: pipeline.New(), o: pipeline.Options{Buffer: 4e6}}
	r.ok(err)
	r.drive, err = shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: fake.Instant})
	r.ok(err)
	r.tape, err = shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: 200e6})
	r.ok(err)
	r.ok(r.drive.Insert(r.tape))
	r.ok(r.drive.Load(t.Context()))
	r.ok(r.drive.Format(t.Context(), tape.FormatOptions{Name: "Test", Barcode: "T00001L5"}))
	r.spying = &spying{Drive: r.drive}
	r.from = r.spying
	r.mount()
	t.Cleanup(func() { r.ok(r.volume.Unmount()) })
	return r
}

func (r *rig) mount() {
	r.Helper()
	v, err := r.from.Mount(r.Context(), tape.ReadWrite)
	r.ok(err)
	r.volume, r.spy = v, r.spying.mounted
}

// away moves the drive into another computer, so that Read without a writer uses tape.Digester.
func (r *rig) away() {
	r.Helper()
	r.ok(r.volume.Unmount())
	r.from, r.cable = remotetest.Away(r.T, r.spying)
	r.mount()
	if _, ok := tape.As[tape.Digester](r.volume); !ok {
		r.Fatal("the volume is no Digester")
	}
	r.Cleanup(func() { r.ok(r.volume.Unmount()) }) // before the connection ends
}

// bothWays runs a test with the drive beside the program, and with one in another computer.
func bothWays(t *testing.T, f func(t *testing.T, r *rig)) {
	t.Helper()
	for _, away := range []bool{false, true} {
		t.Run(map[bool]string{false: "beside", true: "away"}[away], func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			if away {
				r.away()
			}
			f(t, r)
		})
	}
}

func (r *rig) ok(err error) {
	r.Helper()
	if err != nil {
		r.Fatal(err)
	}
}

// write writes one pack as a job does.
func (r *rig) write(name string, members []Member) (pipeline.Result, []Result) {
	r.Helper()
	p, err := New(members)
	r.ok(err)
	var of pipeline.Result
	_, err = r.p.Write(r.Context(), r.volume, slices.Values([]pipeline.File{{Name: name, Source: p}}), r.o, func(result pipeline.Result) error {
		of = result
		return nil
	})
	if !errors.Is(err, pipeline.ErrUnreachable) { // a share that hangs ends Write
		r.ok(err)
	}
	results := p.Results(of)
	if of.Err == nil && len(members) > 1 && of.Size != p.Size() {
		r.Errorf("%s has %d bytes, and Size said %d", name, of.Size, p.Size())
	}
	return of, results
}

// entries returns the members that are in the pack.
func entries(results []Result) []Entry {
	var all []Entry
	for _, r := range results {
		if r.Err == nil {
			all = append(all, r.Entry)
		}
	}
	return all
}

// check reads a pack in one pass, and returns the error of each entry by its name.
func (r *rig) check(name string, entries []Entry) map[string]error {
	r.Helper()
	errs := map[string]error{}
	r.ok(Read(r.Context(), r.volume, name, entries, nil, func(e Entry, err error) error {
		errs[e.Name] = err
		return nil
	}))
	if len(errs) != len(entries) {
		r.Errorf("%d answers for %d entries", len(errs), len(entries))
	}
	return errs
}

func TestRoundTrip(t *testing.T) {
	t.Parallel()
	bothWays(t, func(t *testing.T, r *rig) {
		all := members()
		of, results := r.write("Games/pack-0001.tar", all)
		r.ok(of.Err)
		r.ok(r.volume.Sync())
		r.ok(r.volume.Unmount())
		r.mount()

		// Any order works, and each reads only its own headers and bytes.
		for _, i := range rand.Perm(len(all)) {
			want, got := all[i].Source.(file), results[i]
			if got.Err != nil || got.Name != all[i].Name || !got.Source.ModTime.Equal(want.modTime) {
				t.Fatalf("%q: %+v", all[i].Name, got)
			}
			var content bytes.Buffer
			r.forget()
			r.ok(ReadOne(t.Context(), &content, r.volume, "Games/pack-0001.tar", got.Entry))
			if !bytes.Equal(content.Bytes(), want.content) || sha256.Sum256(want.content) != got.SHA256 {
				t.Errorf("%q came back with other content", got.Name)
			}
			front := got.Offset - headersSize(got.Name)
			if i > 0 && front != results[i-1].Offset+padded(results[i-1].Size) {
				t.Errorf("there is a gap in front of %q", got.Name)
			}
			if want := [][2]int64{{front, got.Offset + got.Size}}; !slices.Equal(r.ranges, want) || r.bytes != want[0][1]-want[0][0] {
				t.Errorf("%q: read %d bytes in %v, want %v", got.Name, r.bytes, r.ranges, want)
			}
			ranges, bytes := r.ranges, r.bytes
			r.forget()
			r.ok(ReadOne(t.Context(), io.Discard, r.volume, "Games/pack-0001.tar", got.Entry))
			if !slices.Equal(r.ranges, ranges) || r.bytes != bytes {
				t.Errorf("%q: without a writer, it read %d bytes in %v", got.Name, r.bytes, r.ranges)
			}
		}

		r.opened = 0
		for name, err := range r.check("Games/pack-0001.tar", entries(results)) {
			if err != nil {
				t.Errorf("%q: %v", name, err)
			}
		}
		if r.opened != 1 {
			t.Errorf("checking the whole pack opened it %d times", r.opened)
		}
	})
}

// Without any list, the pack itself says everything about its files, and exactly what the list says.
func TestContents(t *testing.T) {
	t.Parallel()
	bothWays(t, func(t *testing.T, r *rig) {
		all := members()
		owner := &filemeta.Owner{UID: 1000, GID: 100, Mode: 0o600}
		all[1].Owner = owner
		all[1].Attributes = filemeta.AttributesOf(map[string]string{"user.a=b%": "c"})
		_, results := r.write("pack-0001.tar", all)
		r.ok(r.volume.Sync())
		read := int64(0)
		got, whole, err := Contents(t.Context(), r.volume, "pack-0001.tar", func(n int64) error { read = n; return nil })
		r.ok(err)
		if !whole || len(got) != len(all) {
			t.Fatalf("%d files, whole %t, want %d", len(got), whole, len(all))
		}
		for i, one := range got {
			if one.Entry != results[i].Entry || !one.ModTime.Equal(all[i].Source.(file).modTime) {
				t.Errorf("%+v, want %+v", one, results[i])
			}
			if i == 1 && (one.Owner == nil || *one.Owner != *owner || !reflect.DeepEqual(one.Attributes, all[1].Attributes)) || i != 1 && one.Owner != nil {
				t.Errorf("%q has the owner %+v and the attributes %+v", one.Name, one.Owner, one.Attributes)
			}
		}
		if last := results[len(results)-1]; read < last.Offset+last.Size {
			t.Errorf("only %d bytes were read", read)
		}
		stop := errors.New("stop")
		if _, _, err := Contents(t.Context(), r.volume, "pack-0001.tar", func(int64) error { return stop }); !errors.Is(err, stop) {
			t.Errorf("the reading goes on: %v", err)
		}
	})
}

// Nothing says how many files a pack should have, so only the two empty blocks at its end show that it is
// whole. A pack can be cut anywhere, also between two files.
func TestContentsOfACutPack(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	of, results := r.write("whole.tar", members())
	r.ok(r.volume.Sync())
	content := r.read("whole.tar")
	ends := []int64{0} // of each file in the pack
	for _, one := range results {
		ends = append(ends, one.Offset+padded(one.Size))
	}
	last := ends[len(ends)-1]
	cuts := map[int64]int{last + 1: len(results), last + blockSize: len(results), last + EndSize - 1: len(results)}
	for i, end := range ends {
		cuts[end] = i
	}
	n := 0
	for size, files := range cuts {
		n++
		name := fmt.Sprintf("cut-%d.tar", n)
		w, err := r.volume.Create(t.Context(), name, someTime)
		r.ok(err)
		_, err = w.Write(content[:size])
		r.ok(errors.Join(err, w.Close(), r.volume.Sync()))
		got, whole, err := Contents(t.Context(), r.volume, name, nil)
		if err != nil || whole || len(got) != files {
			t.Errorf("cut at %d of %d: %d files, whole %t, %v; want %d", size, of.Size, len(got), whole, err, files)
		}
	}
}

// The headers must stay as they are, because ReadOne finds those on old tapes by their
// length. Do not change these numbers; see "The format".
func TestHeadersNeverChange(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		size   int64
		length int64
		sum    string
	}{
		{"Games/a.txt", 5, 1536, "e27d9970225686a5"},
		{strings.Repeat("long/", 100) + "\xff", 9 << 30, 2048, "e1dae4f21f33101e"},
	} {
		b := headers(Member{Name: test.name}, test.size, someTime)
		if sum := fmt.Sprintf("%x", sha256.Sum256(b))[:16]; sum != test.sum || int64(len(b)) != test.length || headersSize(test.name) != test.length {
			t.Errorf("the headers of %.20q have %d bytes with the hash %s", test.name, len(b), sum)
		}
	}
}

func TestHeadersOfAnyFile(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(8, 9))
	for range 5000 {
		name := []byte(strings.Repeat("ab", r.IntN(1200)) + "x")
		for range r.IntN(4) {
			name[r.IntN(len(name))] = []byte("\xff\n é")[r.IntN(5)]
		}
		size, when := r.Int64N(1<<(1+r.IntN(62))), time.Unix(r.Int64N(1<<40)-1<<39, r.Int64N(1e9))
		b := headers(Member{Name: string(name)}, size, when)
		if err := matches(b, Entry{Name: string(name), Size: size}); err != nil || int64(len(b)) != headersSize(string(name)) {
			t.Fatalf("%q with %d bytes of %s: %d bytes of headers, %v", name, size, when, len(b), err)
		}
		if matches(b, Entry{Name: string(name), Size: size + 1}) == nil || matches(b, Entry{Name: string(name) + "x", Size: size}) == nil {
			t.Fatalf("the headers of %q are right for another file", name)
		}
	}
}

func TestFilesThatChange(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	content := random(70_000)
	disk := errors.New("input/output error")
	failing := func(after int) func(p []byte) (int, error) {
		return func(p []byte) (int, error) {
			if after <= 0 {
				return 0, disk
			}
			n := min(len(p), after)
			after -= n
			return n, nil
		}
	}
	grown := member("grown", file{content: content})
	grown.Size = 69_632 // 136 blocks, and it needs 137 now
	smaller := member("smaller since the scan", file{content: content})
	smaller.Size = 1e6
	all := []Member{
		member("gone", file{open: fs.ErrNotExist}),
		member("a", file{content: content}),
		member("shorter", file{content: content, size: 80_000}),
		member("forbidden", file{open: fs.ErrPermission}),
		member("b", file{content: content[1:]}),
		member("touched", file{content: content, check: pipeline.ErrChanged}),
		smaller,
		grown,
		member("broken disk", file{size: 80_000, read: failing(60_000)}),
		member("c", file{content: nil}),
	}
	of, results := r.write("pack-0001.tar", all)
	r.ok(of.Err)
	want := map[string]error{
		"gone": fs.ErrNotExist, "shorter": pipeline.ErrChanged, "forbidden": fs.ErrPermission,
		"touched": pipeline.ErrChanged, "grown": pipeline.ErrChanged, "broken disk": pipeline.ErrUnreachable,
	}
	for i, m := range all {
		if got := results[i]; !errors.Is(got.Err, want[m.Name]) || got.Err != nil && got.Entry != (Entry{}) {
			t.Errorf("%s: %+v, want %v", m.Name, got, want[m.Name])
		}
	}
	if results[7].Source.Size != 70_000 {
		t.Errorf("the size for the next try is %d", results[7].Source.Size)
	}
	for name, err := range r.check("pack-0001.tar", entries(results)) {
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Nothing of the others is there.
	names := ""
	for _, e := range listed(t, r.read("pack-0001.tar")) {
		names += e.Name + ", "
	}
	if names != "a, b, smaller since the scan, c, " {
		t.Errorf("the pack has %s", names)
	}
}

func (r *rig) read(name string) []byte {
	r.Helper()
	in, err := r.volume.Open(r.Context(), name, 0, tape.ToEnd)
	r.ok(err)
	content, err := io.ReadAll(in)
	r.ok(errors.Join(err, in.Close()))
	return content
}

// Without a single good member there is no pack, and every member has its reason.
func TestNoPack(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	gone, locked := member("gone", file{open: fs.ErrNotExist}), member("locked", file{open: fs.ErrPermission})
	good, away := member("good", file{content: []byte("x")}), member("away", file{open: errors.New("stale file handle")})
	large := func(f file) Member { f.size = LargeFrom; return member("large\n", f) }
	zeros := func(p []byte) (int, error) { clear(p); return len(p), nil }
	for name, test := range map[string]struct {
		members []Member
		want    []error
	}{
		"all are bad":          {[]Member{gone, locked}, []error{fs.ErrNotExist, fs.ErrPermission}},
		"one that is gone":     {[]Member{gone}, []error{fs.ErrNotExist}},
		"the share is gone":    {[]Member{good, gone, away, away, away, away, away, good}, []error{5: pipeline.ErrUnreachable, 7: pipeline.ErrUnreachable}},
		"one, touched":         {[]Member{large(file{read: zeros, check: pipeline.ErrChanged})}, []error{pipeline.ErrChanged}},
		"one, shorter":         {[]Member{large(file{content: []byte("x")})}, []error{pipeline.ErrChanged}},
		"one, cannot be read":  {[]Member{large(file{read: func([]byte) (int, error) { return 0, fs.ErrInvalid }})}, []error{pipeline.ErrUnreachable}},
		"one, and it is empty": {[]Member{member("empty", file{check: pipeline.ErrChanged})}, []error{pipeline.ErrChanged}},
	} {
		of, results := r.write("pack-0001.tar", test.members)
		if !errors.Is(of.Err, test.want[0]) && test.want[0] != nil || of.Err == nil {
			t.Errorf("%s: the pack has the error %v", name, of.Err)
		}
		for i, want := range test.want {
			if got := results[i]; got.Err == nil || want != nil && !errors.Is(got.Err, want) {
				t.Errorf("%s: member %d has the error %v, want %v", name, i, got.Err, want)
			}
		}
		if files, err := r.volume.List(t.Context()); err != nil || len(files) != 0 {
			t.Errorf("%s: the volume has %v, %v", name, files, err)
		}
	}
}

// Four unreadable files in a row are four bad files, and the pack goes on.
func TestSomeUnreadableFiles(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	good, away := member("good", file{content: []byte("x")}), member("away", file{open: errors.New("input/output error")})
	of, results := r.write("pack-0001.tar", []Member{away, away, away, away, good, away, away, away, good})
	if of.Err != nil || len(entries(results)) != 2 {
		t.Errorf("%v, %+v", of.Err, results)
	}
}

// A large file does not go through memory, and may have another size than expected.
func TestLargeFile(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	content := random(LargeFrom + 1000)
	m := member("large\nfile", file{content: content, modTime: someTime})
	m.Size = LargeFrom
	of, results := r.write("pack-0001.tar", []Member{m})
	r.ok(of.Err)
	if want := EntrySize(m.Name, int64(len(content))) + EndSize; of.Size != want {
		t.Errorf("the pack has %d bytes, want %d", of.Size, want)
	}
	var got bytes.Buffer
	r.ok(ReadOne(t.Context(), &got, r.volume, "pack-0001.tar", results[0].Entry))
	if !bytes.Equal(got.Bytes(), content) {
		t.Error("the content is different")
	}
}

// A slow share is read again from the beginning, through staging. Only the last reading
// counts.
func TestReadTwice(t *testing.T) {
	t.Parallel()
	p, err := New([]Member{member("a", file{content: []byte("a")}), member("b", file{content: []byte("b")})})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		c, err := p.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(c)
		if err := errors.Join(err, c.Check(), c.Close()); err != nil || int64(len(content)) != p.Size() || len(listed(t, content)) != 2 {
			t.Errorf("%d bytes, %v", len(content), err)
		}
		if c.Info().Device != 7 {
			t.Error("the speed of the share cannot be measured")
		}
	}
	if got := p.Results(pipeline.Result{}); got[1].Offset != 3584 {
		t.Errorf("%+v", got)
	}
}

func TestDamage(t *testing.T) {
	t.Parallel()
	bothWays(t, func(t *testing.T, r *rig) {
		var all []Member
		for i := range 40 {
			all = append(all, member(fmt.Sprintf("f%02d", i), file{content: random(99_000 + i)}))
		}
		write := func(name string) []Entry {
			t.Helper()
			of, results := r.write(name, all)
			r.ok(of.Err)
			return entries(results)
		}
		// bad returns the first and the last bad entry, and how many there are.
		bad := func(name string, entries []Entry, want error) string {
			t.Helper()
			errs, names := r.check(name, entries), []string{}
			for _, e := range entries {
				if err := errs[e.Name]; err != nil {
					names = append(names, e.Name)
					if !errors.Is(err, want) {
						t.Errorf("%s: %s: %v, want %v", name, e.Name, err, want)
					}
				}
			}
			if len(names) == 0 {
				return ""
			}
			return fmt.Sprint(names[0], "-", names[len(names)-1], " ", len(names))
		}

		// One byte in the content, in a header, and in what lies between two files.
		for at, want := range map[int64]string{0: "f07-f07 1", -400: "f07-f07 1", -1000: "f07-f07 1", 98_999: "f07-f07 1", 99_100: ""} {
			name := fmt.Sprintf("flipped%d", at)
			entries := write(name)
			r.ok(r.tape.Corrupt(name, entries[7].Offset+at))
			if got := bad(name, entries, pipeline.ErrMismatch); got != want {
				t.Errorf("after a change at %d, %q are bad, want %q", at, got, want)
			}
		}

		// From file 30 on, nothing can be read. The drive is asked about three times: for file
		// 30, after 0.5 MB, and no file begins a further 1 MB behind that.
		entries := write("unreadable")
		r.ok(r.tape.MakeUnreadable("unreadable", entries[30].Offset+10))
		r.opened = 0
		if got := bad("unreadable", entries, tape.ErrMedia); got != "f30-f39 10" || r.opened != 2 {
			t.Errorf("%s cannot be read, after %d times", got, r.opened)
		}

		// Another pack than the one that is meant, a shorter one, and none.
		other := slices.Clone(entries)
		other[3].Name, other[4].Size, other[5].Offset, other[6].Offset = "f3x", 98_999, other[5].Offset+1, 0
		if got := bad("flipped99100", other, pipeline.ErrMismatch); got != "f3x-f06 4" {
			t.Errorf("%s are different", got)
		}
		short := r.read("flipped99100")[:entries[35].Offset+5]
		w, err := r.volume.Create(t.Context(), "short", someTime)
		r.ok(err)
		_, err = w.Write(short)
		r.ok(errors.Join(err, w.Close()))
		if got := bad("short", entries, pipeline.ErrMismatch); got != "f35-f39 5" {
			t.Errorf("%s are not in the short pack", got)
		}
		if got := bad("nowhere", entries, fs.ErrNotExist); got != "f00-f39 40" {
			t.Errorf("%s are not in a missing pack", got)
		}
	})
}

func TestGoesOnBehindADamagedPlace(t *testing.T) {
	t.Parallel()
	bothWays(t, func(t *testing.T, r *rig) {
		var all []Member
		for i := range 60 {
			all = append(all, member(fmt.Sprintf("f%02d", i), file{content: random(100_000)}))
		}
		of, results := r.write("p", all)
		r.ok(of.Err)
		r.forget()
		r.places = []int64{results[10].Offset + 50, results[30].Offset + 50}
		var bad []string
		r.ok(Read(t.Context(), r.volume, "p", entries(results), nil, func(e Entry, err error) error {
			if err != nil {
				bad = append(bad, e.Name)
			}
			return nil
		}))
		if got := strings.Join(bad, " "); got != "f10 f11 f12 f13 f14 f15 f30 f31 f32 f33 f34 f35" || r.opened != 3 {
			t.Errorf("%s cannot be read, after %d attempts", got, r.opened)
		}
		r.ok(ReadOne(t.Context(), io.Discard, r.volume, "p", results[11].Entry))
	})
}

func TestReadSeveral(t *testing.T) {
	t.Parallel()
	bothWays(t, func(t *testing.T, r *rig) {
		all := members()
		of, results := r.write("p", all)
		r.ok(of.Err)
		some := []Entry{results[11].Entry, results[2].Entry, results[5].Entry}
		got := map[string]*bytes.Buffer{}
		to := func(e Entry) (io.Writer, error) {
			got[e.Name] = &bytes.Buffer{}
			return got[e.Name], nil
		}
		r.ok(Read(t.Context(), r.volume, "p", some, to, func(_ Entry, err error) error { return err }))
		for _, i := range []int{2, 5, 11} {
			if !bytes.Equal(got[all[i].Name].Bytes(), all[i].Source.(file).content) {
				t.Errorf("%q is different", all[i].Name)
			}
		}
		if r.opened != 1 {
			t.Errorf("the pack was opened %d times", r.opened)
		}

		// Errors that are not about the pack end it.
		full, stop := errors.New("disk full"), errors.New("stop")
		if err := ReadOne(t.Context(), writer(func([]byte) (int, error) { return 0, full }), r.volume, "p", some[0]); err != full {
			t.Errorf("the error of the writer became %v", err)
		}
		if err := Read(t.Context(), r.volume, "p", some, func(Entry) (io.Writer, error) { return nil, full }, nil); err != full {
			t.Errorf("the error of to became %v", err)
		}
		if err := Read(t.Context(), r.volume, "p", some, nil, func(Entry, error) error { return stop }); err != stop {
			t.Errorf("the error of done became %v", err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := ReadOne(ctx, io.Discard, r.volume, "p", some[0]); !errors.Is(err, context.Canceled) {
			t.Errorf("the end of the context became %v", err)
		}
		r.drive.PowerOff()
		var gone *pipeline.TapeError
		if err := ReadOne(t.Context(), io.Discard, r.volume, "p", some[0]); !errors.As(err, &gone) || !errors.Is(err, tape.ErrDriveGone) {
			t.Errorf("the loss of the drive became %v", err)
		}
		_ = r.volume.Unmount() // it fails too
	})
}

type writer func([]byte) (int, error)

func (w writer) Write(p []byte) (int, error) { return w(p) }

func TestNames(t *testing.T) {
	t.Parallel()
	var files []tape.File
	for _, name := range []string{"Games/pack-0411.tar", "pack-0007.tar", "Games/pack-9999", "Games/Pack-5000.tar", "x/pack-05000.tar", "pack-5000.tar/x"} {
		files = append(files, tape.File{Path: name})
	}
	n := NamesAfter(files)
	for _, test := range [][2]string{
		{"Games/PS1", "Games/PS1/pack-0412.tar"},
		{"Games/PS1", "Games/PS1/pack-0413.tar"},
		{"", "pack-0414.tar"},
		{"Games/line\nbreak/in", "Games/pack-0415.tar"}, // a folder, or a file that is the item itself
		{"\xff", "pack-0416.tar"},
		{"Games/pack-0007.tar", "Games/pack-0417.tar"}, // that name belongs to the packs
		{"_tapeshelf/mine", "pack-0418.tar"},           // and this folder to tapeshelf
	} {
		got := n.Next(test[0])
		if err := tape.ValidatePath(got); got != test[1] || err != nil {
			t.Errorf("the pack for %q is %q, want %q; %v", test[0], got, test[1], err)
		}
		if i, ok := number(path.Base(got)); !ok || i != n.last || Storable(got) {
			t.Errorf("%q is not known as the name of a pack", got)
		}
	}
	if got := NamesAfter([]tape.File{{Path: "pack-9999.tar"}}).Next("a"); got != "a/pack-10000.tar" {
		t.Errorf("after 9999 comes %s", got)
	}
	if !IsName("pack-0414.tar") || IsName("pack-414.tar") || IsName("a.tar") {
		t.Error("IsName does not know the names of packs")
	}
	for name, want := range map[string]bool{
		"a/b": true, "a/pack-0001.tar": false, "pack-12345.tar/b": false, "pack-1.tar": true, "pack-0001.tar.gz": true,
		"a\nb": false, "pack--001.tar": true, "pack-+001.tar": true, "pack-0001": true,
		"caf\u00e9/a": true, "cafe\u0301/a": false, // LTFS would compose the second one
		strings.Repeat("a/", 1840) + "b": true, strings.Repeat("a/", 1890) + "b": false, // too long with what is added to it
		"_tapeshelf": false, "_tapeshelf/a/b": false, "_TapeShelf/a": false, "a/_tapeshelf/b": true, "_tapeshelf2/a": true,
	} {
		if Storable(name) != want {
			t.Errorf("Storable(%q) is %t", name, !want)
		}
	}
}

func TestNewRefuses(t *testing.T) {
	t.Parallel()
	for _, members := range [][]Member{
		nil, {{Name: ""}}, {{Name: "/a"}}, {{Name: "a/../b"}}, {{Name: "a\x00"}}, {{Name: "a", Size: -1}},
		{{Name: "a"}, {Name: "b", Size: LargeFrom}},
	} {
		if _, err := New(members); err == nil {
			t.Errorf("%+v became a pack", members)
		}
	}
}

// slow is a source on a share that needs time for an answer. Use it on the fake clock.
type slow struct {
	file
	answer        time.Duration
	reading, most *atomic.Int32
	until         chan struct{} // if not nil, it hangs as long as this is open
}

func (s slow) Open() (pipeline.Content, error) {
	s.most.Store(max(s.most.Load(), s.reading.Add(1)))
	defer s.reading.Add(-1)
	if s.until != nil {
		<-s.until
	}
	time.Sleep(s.answer)
	return s.file.Open()
}

func TestReadsAhead(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var reading, most atomic.Int32
		var all []Member
		for i := range 100 {
			all = append(all, Member{Name: fmt.Sprint(i), Size: 1, Source: slow{file{content: []byte{byte(i)}}, time.Second, &reading, &most, nil}})
		}
		begin := time.Now()
		_, got := made(t, all)
		if took := time.Since(begin); took > 20*time.Second || most.Load() != readers {
			t.Errorf("100 files took %s, with %d at the same time", took, most.Load())
		}
		for i, e := range got {
			if e.Name != fmt.Sprint(i) || e.SHA256 != sha256.Sum256([]byte{byte(i)}) {
				t.Fatalf("file %d is %+v", i, e)
			}
		}

		// Large files do not all come into memory at once.
		most.Store(0)
		for i := range 10 {
			all[i].Size = LargeFrom / 2
		}
		made(t, all[:10])
		if most.Load() != 2 {
			t.Errorf("%d files of 8 MB were read at the same time", most.Load())
		}

		p, err := New(append([]Member{member("fast", file{})}, all...))
		if err != nil {
			t.Fatal(err)
		}
		c, err := p.Open() // it returns while the others are still being read
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Close(); err != nil || reading.Load() != 0 {
			t.Errorf("%d files are still being read after Close", reading.Load())
		}
	})
}

// Small files are what makes a share slow, so staging must work for packs too.
func TestPackThroughStaging(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.o.Block, r.o.Staging, r.o.StageBelow = 10_000, t.TempDir(), 1e6
		var reading, most atomic.Int32
		var all []Member
		for i := range 100 {
			all = append(all, Member{Name: fmt.Sprint(i), Size: 1000, Source: slow{file{content: random(1000 - i)}, time.Second, &reading, &most, nil}})
		}
		of, results := r.write("p", all)
		if r.ok(of.Err); !of.Staged {
			t.Errorf("the pack did not go through staging: %v", of.NotStaged)
		}
		for name, err := range r.check("p", entries(results)) {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
	})
}

// A share that does not answer ends Write, and nothing is left when it answers later.
func TestShareThatHangs(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		var reading, most atomic.Int32
		hangs := make(chan struct{})
		source := slow{file{content: []byte("x")}, time.Second, &reading, &most, hangs}
		of, results := r.write("p", []Member{member("a", file{content: []byte("a")}), {Name: "b", Size: 1, Source: source}, {Name: "c", Size: 1, Source: source}})
		for i, result := range append(results, Result{Err: of.Err}) {
			if !errors.Is(result.Err, pipeline.ErrUnreachable) {
				t.Errorf("%d: %v", i, result.Err)
			}
		}
		close(hangs)
		time.Sleep(time.Minute)
		of, results = r.write("p", []Member{member("a", file{content: []byte("a")}), member("b", file{content: []byte("b")})})
		if of.Err != nil || len(entries(results)) != 2 {
			t.Errorf("afterwards: %v", of.Err)
		}
	})
}
