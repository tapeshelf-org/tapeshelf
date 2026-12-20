package pack

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta/filemetatest"
)

// This file is about owners, modes and extended attributes in packs.

func one(name, value string) filemeta.Attribute {
	return filemeta.Attribute{Name: name, Value: []byte(value)}
}

// large are as many and as long attributes as there can be.
func large() filemeta.Attributes {
	var a filemeta.Attributes
	for i := range filemeta.MaxAttributes {
		a.List = append(a.List, one(fmt.Sprintf("user.%03d%s", i, strings.Repeat("%", 112)), strings.Repeat("\x00", 8)))
	}
	return a
}

// withDetails gives members everything that one can have, in many combinations.
func withDetails(all []Member) []Member {
	owners := []*filemeta.Owner{
		nil, {UID: 1000, GID: 100, Mode: 0o640}, {UID: maxID, GID: maxID + 1, Mode: 0o7755}, {UID: 1<<32 - 1, GID: 1<<32 - 2}, {},
	}
	attributes := []filemeta.Attributes{
		{}, {List: []filemeta.Attribute{one("user.colour", "red")}}, large(),
		// A value that looks like the end of the records.
		{List: []filemeta.Attribute{one("user.a=b%c d\n", "a\x00\xff\n"), one("user.trap", strings.Repeat("records=00000512\n", 100))}},
	}
	all = slices.Clone(all)
	for i := range all {
		all[i].Owner, all[i].Attributes = owners[i%len(owners)], attributes[i%len(attributes)]
	}
	return all
}

func TestRoundTripWithDetails(t *testing.T) {
	t.Parallel()
	bothWays(t, func(t *testing.T, r *rig) {
		all := withDetails(members())
		of, results := r.write("pack-0001.tar", all)
		r.ok(of.Err)
		r.ok(r.volume.Sync())
		for _, i := range rand.Perm(len(all)) {
			var content bytes.Buffer
			r.forget()
			r.ok(ReadOne(t.Context(), &content, r.volume, "pack-0001.tar", results[i].Entry))
			if !bytes.Equal(content.Bytes(), all[i].Source.(file).content) {
				t.Errorf("%q came back with other content", all[i].Name)
			}
			// It reads nothing in front of its headers, and those twice at most.
			e := results[i].Entry
			front := e.Offset - headersSize(e.Name) - ExtraSize(e.Name, all[i].Attributes)
			if lowest := slices.MinFunc(r.ranges, func(a, b [2]int64) int { return int(a[0] - b[0]) })[0]; lowest != front || r.opened > 2 {
				t.Errorf("%q: read from %d on in %d times, want %d", e.Name, lowest, r.opened, front)
			}
			if end := int64(0); i > 0 {
				if end = results[i-1].Offset + padded(results[i-1].Size); front != end {
					t.Errorf("there is a gap of %d bytes in front of %q", front-end, e.Name)
				}
			}
		}
		// One after the other, nothing is read again. The tape would have to wind back.
		r.opened = 0
		for name, err := range r.check("pack-0001.tar", entries(results)) {
			if err != nil {
				t.Errorf("%q: %v", name, err)
			}
		}
		if r.opened != 1 {
			t.Errorf("checking the whole pack opened it %d times", r.opened)
		}
		if bad := r.check("pack-0001.tar", []Entry{results[0].Entry, results[14].Entry}); bad[all[14].Name] != nil || r.opened != 2 {
			t.Errorf("going over some files: %v, opened %d times", bad, r.opened)
		}
	})
}

func TestDamageInFrontOfLongHeaders(t *testing.T) {
	t.Parallel()
	bothWays(t, func(t *testing.T, r *rig) {
		var all []Member
		for i := range 4 {
			m := member(fmt.Sprintf("f%d", i), file{content: random(3000)})
			m.Attributes = large()
			all = append(all, m)
		}
		of, results := r.write("p", all)
		r.ok(of.Err)
		// The last byte of a file does not matter for the next one.
		r.places = []int64{results[1].Offset + 2990}
		r.ok(ReadOne(t.Context(), io.Discard, r.volume, "p", results[2].Entry))
		if err := ReadOne(t.Context(), io.Discard, r.volume, "p", results[1].Entry); err == nil {
			t.Error("the damaged file can be read")
		}
		r.places = nil

		// A length that is wrong, in the records and in the attributes.
		for at, name := range map[int64]string{-blockSize - 5: "length", -blockSize - 3000: "attribute"} {
			of, results := r.write(name, all)
			r.ok(of.Err)
			r.ok(r.tape.Corrupt(name, results[1].Offset+at))
			for _, e := range entries(results) {
				err := ReadOne(t.Context(), io.Discard, r.volume, name, e)
				if (err != nil) != (e.Name == "f1" && name == "length") {
					t.Errorf("after a change of the %s, %s: %v", name, e.Name, err)
				}
			}
		}
	})
}

// The same members make the same bytes, because a job that goes on after a crash writes the
// pack again. Do not change these numbers; see "The format".
func TestHeadersWithDetailsNeverChange(t *testing.T) {
	t.Parallel()
	owner := &filemeta.Owner{UID: 1000, GID: 3_000_000, Mode: 0o4750}
	for _, test := range []struct {
		m      Member
		length int64
		sum    string
	}{
		{Member{Name: "Games/a.txt", Owner: owner}, 1536, "5d889863586ca044"},
		{Member{Name: "Games/a.txt", Attributes: filemeta.Attributes{List: []filemeta.Attribute{one("user.colour", "red")}}}, 1536, "940b34069515ed27"},
		{Member{Name: "Games/a.txt", Owner: owner, Attributes: large()}, 13312, "b2e1f450e249db0d"},
	} {
		b := headers(test.m, 5, someTime)
		if sum := fmt.Sprintf("%x", sha256.Sum256(b))[:16]; sum != test.sum || int64(len(b)) != test.length {
			t.Errorf("the headers have %d bytes with the hash %s", len(b), sum)
		}
	}
}

func TestHeadersOfAnyDetails(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(8, 9))
	for range 5000 {
		m := Member{Name: strings.Repeat("ab", r.IntN(2000)) + []string{"x", "\xff", "ł"}[r.IntN(3)]}
		id := func() uint32 { return uint32(r.Uint64N(1 << (1 + r.IntN(32)))) }
		if r.IntN(4) > 0 {
			m.Owner = &filemeta.Owner{UID: id(), GID: id(), Mode: uint16(r.IntN(1 << 12))}
		}
		room := r.IntN(filemeta.MaxSize)
		for i := range r.IntN(filemeta.MaxAttributes) {
			a := one(fmt.Sprintf("user.%d%s", i, strings.Repeat("=", r.IntN(200))), strings.Repeat("\n", r.IntN(1000)))
			if room -= len(a.Name) + len(a.Value); room < 0 {
				break
			}
			m.Attributes.List = append(m.Attributes.List, a)
		}
		size, when := r.Int64N(1<<(1+r.IntN(62))), time.Unix(r.Int64N(1<<40)-1<<39, r.Int64N(1e9))
		b := headers(m, size, when)
		e := Entry{Name: m.Name, Size: size}
		length := marked(b[:len(b)-blockSize], m.Name) + 2*blockSize
		if want := headersSize(m.Name) + ExtraSize(m.Name, m.Attributes); int64(len(b)) != want || length != want {
			t.Fatalf("%d bytes of headers, and the mark says %d, want %d", len(b), length, want)
		}
		if err := matches(b, e); err != nil {
			t.Fatalf("%+v: %v", m, err)
		}
		h, err := tar.NewReader(bytes.NewReader(b)).Next()
		if err != nil {
			t.Fatal(err)
		}
		owner := filemeta.Owner{Mode: 0o644}
		if m.Owner != nil {
			owner = *m.Owner
		}
		if h.Mode != int64(owner.Permissions()) || !h.ModTime.Equal(when) {
			t.Fatalf("%+v: the mode is %o, the time %s", m, h.Mode, h.ModTime)
		}
		if uint32(h.Uid) != owner.UID || uint32(h.Gid) != owner.GID {
			t.Fatalf("%+v: the owner is %d:%d", m, h.Uid, h.Gid)
		}
		for _, a := range m.Attributes.List {
			key := "SCHILY.xattr." + strings.NewReplacer("%", "%25", "=", "%3D").Replace(a.Name)
			if got, ok := h.PAXRecords[key]; !ok || got != string(a.Value) {
				t.Fatalf("%q is %q", a.Name, got)
			}
		}
	}
}

// Other programs get the mode, and GNU tar also the extended attributes.
func TestTarRestoresDetails(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	probe := filepath.Join(dir, "probe")
	if err := os.WriteFile(probe, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	filemetatest.Set(t, probe, "user.probe", nil)
	all := []Member{member("plain", file{content: []byte("1")}), member("with", file{content: []byte("2")}), member("after", file{content: []byte("3")})}
	all[1].Owner = &filemeta.Owner{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Mode: 0o6751}
	all[1].Attributes = filemeta.Attributes{List: []filemeta.Attribute{one("user.a=b%c", "a\x00\xff"), one("user.colour", "red")}}
	content, _ := made(t, all)
	if err := os.WriteFile(filepath.Join(dir, "pack.tar"), content, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, program := range tars(t) {
		to := filepath.Join(dir, program)
		if err := os.Mkdir(to, 0o755); err != nil {
			t.Fatal(err)
		}
		gnu := strings.Contains(run(t, "", program, "--version"), "GNU tar")
		options := []string{"-xpf", "../pack.tar"}
		if gnu {
			options = append(options, "--xattrs")
		}
		run(t, to, program, options...)
		for i, name := range []string{"plain", "with", "after"} {
			if got, err := os.ReadFile(filepath.Join(to, name)); err != nil || string(got) != fmt.Sprint(i+1) {
				t.Errorf("%s: %s is %q, %v", program, name, got, err)
			}
		}
		var info unix.Stat_t
		if err := unix.Lstat(filepath.Join(to, "with"), &info); err != nil || info.Mode&0o7777 != 0o751 {
			t.Errorf("%s: the mode is %o, %v", program, info.Mode, err)
		}
		if !gnu {
			continue
		}
		folder, err := os.Open(to)
		if err != nil {
			t.Fatal(err)
		}
		defer folder.Close()
		var r filemeta.Reader
		if got, err := r.Read(int(folder.Fd()), "with"); err != nil || !reflect.DeepEqual(got, all[1].Attributes) {
			t.Errorf("%s restores %v, %v", program, got, err)
		}
	}
}
