package pack

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/remote/remotetest"
)

// report is everything that Read says about a pack, and where the drive began to read.
func report(ctx context.Context, v tape.Volume, s *spy, name string, entries []Entry) (said, opened string) {
	s.forget()
	var b strings.Builder
	err := Read(ctx, v, name, entries, nil, func(e Entry, err error) error {
		fmt.Fprintf(&b, "%s: %v\n", e.Name, err)
		return nil
	})
	fmt.Fprintln(&b, "end:", err)
	for _, r := range s.ranges {
		opened += fmt.Sprint("opened at ", r[0], "\n")
	}
	return b.String(), opened
}

// differing has the lines of a that b has not, and the other way round.
func differing(a, b string) string {
	var lines []string
	for i, texts := range [][2]string{{a, b}, {b, a}} {
		for line := range strings.Lines(texts[0]) {
			if !strings.Contains(texts[1], line) {
				lines = append(lines, []string{"beside: ", "away: "}[i]+line)
			}
		}
	}
	return strings.Join(lines, "")
}

// Whatever is wrong with a pack, with its tape or with what the catalog says about it, Read says the
// same with the drive in another computer, word for word. The drive reads the same places, unless the
// catalog has files that overlap. Then the pack is opened once more at such a place.
func TestTheSameWithEveryDamage(t *testing.T) {
	t.Parallel()
	var all []Member
	for i := range 40 {
		m := member(fmt.Sprintf("a%s/f%02d", strings.Repeat("long", i%5*30), i), file{content: random([]int{0, 10, 511, 512, 90_000, 400_000}[i%6])})
		if i%7 == 3 {
			m.Attributes = large()
		}
		all = append(all, m)
	}
	beside, away := newRig(t), newRig(t)
	away.away()
	var entriesOfAll []Entry
	for _, r := range []*rig{beside, away} {
		of, results := r.write("p", all)
		r.ok(of.Err)
		r.ok(r.volume.Sync())
		entriesOfAll = entries(results)
	}
	size := entriesOfAll[len(entriesOfAll)-1].Offset
	random := rand.New(rand.NewPCG(5, 6))
	kinds, overlaps := map[string]int{}, 0
	for range 200 {
		some := slices.Clone(entriesOfAll)
		for random.IntN(3) == 0 { // the catalog knows something else
			switch e := &some[random.IntN(len(some))]; random.IntN(6) {
			case 0:
				e.Name += "x"
			case 1:
				e.Size = random.Int64N(1000)
			case 2:
				e.Offset += 512 * random.Int64N(5)
			case 3:
				e.Offset -= 7
			case 4:
				e.Size = size
			case 5:
				e.SHA256[3]++
			}
		}
		for random.IntN(4) == 0 {
			from := random.IntN(len(some) - 1)
			some = slices.Delete(some, from, from+1+random.IntN(min(5, len(some)-from-1)))
		}
		var places, flipped []int64
		near := func() int64 { // also in the headers, which are small
			return max(0, entriesOfAll[random.IntN(len(entriesOfAll))].Offset-3000+random.Int64N(4000))
		}
		for random.IntN(2) == 0 {
			places = append(places, near(), random.Int64N(size))
		}
		slices.Sort(places)
		for random.IntN(2) == 0 {
			flipped = append(flipped, near(), random.Int64N(size))
		}
		overlap := false
		for i := 1; i < len(some); i++ {
			overlap = overlap || some[i].Offset-headersSize(some[i].Name) < some[i-1].Offset+some[i-1].Size
		}
		var got, opened [2]string
		for i, r := range []*rig{beside, away} {
			r.places, r.flipped = places, flipped
			got[i], opened[i] = report(t.Context(), r.volume, r.spy, "p", some)
		}
		if overlap {
			overlaps++
			opened[1] = opened[0]
		}
		if got[0] != got[1] || opened[0] != opened[1] {
			t.Fatalf("with the places %v and the changes %v:\n%s\n%q\n%q", places, flipped, differing(got[0], got[1]), opened[0], opened[1])
		}
		for _, kind := range []string{"<nil>", "damaged", "close to", "content is different", "there is ", "too short", "no file can be", "header"} {
			if strings.Contains(strings.ReplaceAll(got[0], "end: <nil>", ""), kind) {
				kinds[kind]++
			}
		}
	}
	if len(kinds) != 8 || overlaps > 100 {
		t.Errorf("not every kind of damage was tried: %v, and %d times with files that overlap", kinds, overlaps)
	}
}

// hollow is a drive with one large pack of zeros, except for the headers.
type hollow struct {
	tape.Drive
	volume tape.Volume
}

func (hollow) Info() tape.DriveInfo                                         { return tape.DriveInfo{Serial: "HU1", Generation: 5} }
func (hollow) Status(context.Context) (tape.Status, error)                  { return tape.Status{}, nil }
func (d hollow) Mount(context.Context, tape.MountMode) (tape.Volume, error) { return d.volume, nil }

type hollowVolume struct {
	tape.Volume
	size    int64
	headers map[int64][]byte // by where they begin
}

func (hollowVolume) Info() tape.VolumeInfo      { return tape.VolumeInfo{} }
func (hollowVolume) Usage() (tape.Usage, error) { return tape.Usage{}, nil }
func (hollowVolume) Unmount() error             { return nil }
func (v hollowVolume) List(context.Context) ([]tape.File, error) {
	return []tape.File{{Path: "p", Size: v.size}}, nil
}
func (v hollowVolume) Stat(string) (tape.File, error) { return tape.File{Path: "p", Size: v.size}, nil }
func (v hollowVolume) Open(_ context.Context, _ string, offset, length int64) (io.ReadCloser, error) {
	return io.NopCloser(io.LimitReader(&hollowReader{v, offset}, length)), nil
}

type hollowReader struct {
	v  hollowVolume
	at int64
}

func (r *hollowReader) Read(p []byte) (int, error) {
	clear(p)
	for at, h := range r.v.headers {
		if from := max(at, r.at); from < min(at+int64(len(h)), r.at+int64(len(p))) {
			copy(p[from-r.at:], h[from-at:])
		}
	}
	r.at += int64(len(p))
	return len(p), nil
}

// The tape winds only over what is larger than gap, also if that is a file with wrong headers, and
// then a place there that cannot be read does not matter.
func TestLargeGaps(t *testing.T) {
	t.Parallel()
	const MB = 1 << 20
	v := hollowVolume{headers: map[int64][]byte{}}
	var all []Entry
	add := func(name string, behind, size int64) {
		h := headers(Member{Name: name}, size, time.Time{})
		v.headers[v.size+behind] = h
		sum := sha256.New()
		_, _ = io.CopyN(sum, zero{}, size)
		all = append(all, Entry{Name: name, Offset: v.size + behind + int64(len(h)), Size: size, SHA256: [32]byte(sum.Sum(nil))})
		v.size = all[len(all)-1].Offset + size
	}
	add("a", 0, MB)
	add("b", 50*MB, 512)   // it reads on
	add("c", 65*MB, 70*MB) // it does not
	add("d", 0, 512)
	wrong := slices.Clone(all)
	wrong[2].Name = "x"
	s := &spy{Volume: v}
	far, cable := remotetest.Away(t, hollow{volume: s})
	away, err := far.Mount(t.Context(), tape.ReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name    string
		entries []Entry
		places  []int64
		opened  int
		bad     string
	}{
		{"nothing is wrong", all, nil, 2, ""},
		{"a damaged gap", all, []int64{20 * MB}, 2, "b"},
		{"a damaged gap that is left out", all, []int64{100 * MB}, 2, ""},
		{"wrong headers of a large file", wrong, nil, 3, "x"},
		{"and it is damaged", wrong, []int64{150 * MB}, 3, "x"},
	} {
		s.places = tt.places
		beside, opened := report(t.Context(), s, s, "p", tt.entries)
		before := cable.Bytes()
		got, openedAway := report(t.Context(), away, s, "p", tt.entries)
		if got != beside || openedAway != opened {
			t.Errorf("%s:\n%s\n%q\n%q", tt.name, differing(beside, got), opened, openedAway)
		}
		if moved := cable.Bytes() - before; moved > 50_000 {
			t.Errorf("%s: %d bytes went over the connection", tt.name, moved)
		}
		bad := ""
		for line := range strings.Lines(got) {
			if name, err, _ := strings.Cut(line, ": "); err != "<nil>\n" {
				bad += name
			}
		}
		if s.opened != tt.opened || bad != tt.bad {
			t.Errorf("%s: opened %d times, and %q is bad. Want %d and %q", tt.name, s.opened, bad, tt.opened, tt.bad)
		}
	}
	if err := away.Unmount(); err != nil {
		t.Error(err)
	}
}

type zero struct{}

func (zero) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// A check moves less than one hundredth of what the tape has, packs of files of 300 kB included.
func TestWhatTravels(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.away()
	var all []Member
	for i := range 60 {
		all = append(all, member(fmt.Sprintf("Photos/2026-12-20/IMG_%04d.jpg", i), file{content: random(300_000 + i)}))
	}
	_, results := r.write("pack-0001.tar", all)
	whole, _ := r.write("large", []Member{member("large", file{content: random(5_000_000)})})
	r.ok(r.volume.Unmount())
	r.mount()

	before := r.cable.Bytes()
	r.forget()
	for name, err := range r.check("pack-0001.tar", entries(results)) {
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	ofPack := r.cable.Bytes() - before
	_, err := r.p.Verify(t.Context(), r.volume, slices.Values([]pipeline.Expected{whole.Expected()}), r.o, func(v pipeline.Verified) error { return v.Err })
	r.ok(err)
	moved := r.cable.Bytes() - before
	if r.bytes < 60*300_000+5_000_000 || ofPack > 60*2500 || moved > r.bytes/100 {
		t.Errorf("the tape has read %d bytes, and %d went over the connection, %d of them for the pack", r.bytes, moved, ofPack)
	}
	t.Logf("%d bytes of %d, which is %.2f %%", moved, r.bytes, float64(moved)/float64(r.bytes)*100)
}

// Wherever the connection breaks, no file counts as right that was not compared, and the check ends.
func TestBreakDuringACheck(t *testing.T) {
	t.Parallel()
	var all []Member
	for i := range 12 {
		all = append(all, member(fmt.Sprint(i), file{content: random(50_000)}))
	}
	for after := int64(1); after < 30_000; after += 1777 {
		t.Run(fmt.Sprint(after), func(t *testing.T) {
			t.Parallel()
			r := newRig(t)
			_, results := r.write("p", all)
			r.ok(r.tape.Corrupt("p", results[11].Offset)) // the last one is wrong
			r.ok(r.volume.Unmount())
			d, cable := remotetest.Away(t, r.spying)
			v, err := d.Mount(t.Context(), tape.ReadOnly)
			r.ok(err)
			cable.CutAfter(after)
			right := 0
			var gone *pipeline.TapeError
			err = Read(t.Context(), v, "p", entries(results), nil, func(e Entry, err error) error {
				if err == nil {
					right++
				} else if e.Name != "11" || !errors.Is(err, pipeline.ErrMismatch) {
					t.Errorf("%s: %v", e.Name, err)
				}
				return nil
			})
			if err != nil && (!errors.As(err, &gone) || !errors.Is(err, tape.ErrDriveGone)) || err == nil && right != 11 || right > 11 {
				t.Errorf("%d are right, and then %v", right, err)
			}
			if after < 10_000 && err == nil {
				t.Error("the connection did not break")
			}
		})
	}
}
