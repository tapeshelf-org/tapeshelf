package pack

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
)

// This file reads packs with programs that know nothing of tapeshelf.

// listed returns what the library of Go finds in a pack.
func listed(t *testing.T, content []byte) []Entry {
	t.Helper()
	source := bytes.NewReader(content)
	var all []Entry
	for r := tar.NewReader(source); ; {
		h, err := r.Next()
		if err == io.EOF {
			return all
		}
		if err != nil {
			t.Fatal(err)
		}
		offset := int64(len(content) - source.Len())
		file, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, Entry{h.Name, offset, h.Size, sha256.Sum256(file)})
	}
}

// made returns a pack as it is on the tape.
func made(t *testing.T, members []Member) ([]byte, []Entry) {
	t.Helper()
	p, err := New(members)
	if err != nil {
		t.Fatal(err)
	}
	c, err := p.Open()
	if err != nil {
		t.Fatal(err)
	}
	content, err := io.ReadAll(c)
	if err := errors.Join(err, c.Check(), c.Close()); err != nil {
		t.Fatal(err)
	}
	return content, entries(p.Results(pipeline.Result{}))
}

func TestGoReadsAPack(t *testing.T) {
	t.Parallel()
	content, want := made(t, members())
	got := listed(t, content)
	if len(got) != len(want) {
		t.Fatalf("%d files, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%+v, want %+v", got[i], want[i])
		}
	}
}

// tars returns the tar programs of this computer. One must be there.
func tars(t *testing.T) []string {
	t.Helper()
	if _, err := exec.LookPath("tar"); err != nil {
		t.Fatal("this test needs the program tar: ", err)
	}
	var found []string
	for _, name := range []string{"tar", "gtar", "bsdtar"} {
		if _, err := exec.LookPath(name); err == nil {
			found = append(found, name)
		}
	}
	return found
}

// run runs a program with a locale in which names are UTF-8.
func run(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	var errs bytes.Buffer
	cmd.Dir, cmd.Stderr = dir, &errs
	cmd.Env = append(os.Environ(), "LC_ALL=C.UTF-8")
	out, err := cmd.Output()
	if err != nil {
		t.Errorf("%s %q: %v: %s", name, args, err, errs.String())
	}
	return string(out)
}

func TestTarUnpacksAPack(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var all []Member
	for _, m := range members() {
		// The file system of macOS refuses names that are not UTF-8. Whether tar gets
		// their bytes right shows where the file system has them.
		probe := filepath.Join(dir, "probe", filepath.FromSlash(m.Name))
		if err := os.MkdirAll(filepath.Dir(probe), 0o755); err != nil {
			continue
		}
		if f, err := os.Create(probe); err == nil {
			f.Close()
			all = append(all, m)
		}
	}
	if len(all) < 11 {
		t.Fatalf("only %d files are left", len(all))
	}
	content, _ := made(t, all)
	if err := os.WriteFile(filepath.Join(dir, "pack-0412.tar"), content, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, program := range tars(t) {
		to := filepath.Join(dir, program)
		if err := os.Mkdir(to, 0o755); err != nil {
			t.Fatal(err)
		}
		run(t, to, program, "-xf", "../pack-0412.tar")
		for _, m := range all {
			want := m.Source.(file)
			path := filepath.Join(to, filepath.FromSlash(m.Name))
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, want.content) {
				t.Errorf("%s: %q has %d bytes, want %d; %v", program, m.Name, len(got), len(want.content), err)
				continue
			}
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			// bsdtar makes -0.5 out of -1.5, so before 1970 it can be wrong by two seconds.
			off, before := info.ModTime().Sub(want.modTime), want.modTime.Unix() < 0
			if off != 0 && !want.modTime.IsZero() && !(before && strings.HasPrefix(run(t, "", program, "--version"), "bsdtar") && off > 0 && off < 2*time.Second) {
				t.Errorf("%s: %q is from %s, want %s", program, m.Name, info.ModTime(), want.modTime)
			}
		}
	}
}

// tar must find its way over a file that does not fit into the old field for the size.
// The file is sparse, so it takes no room.
func TestTarKnowsLargeFiles(t *testing.T) {
	t.Parallel()
	const size = 9 << 30
	name := filepath.Join(t.TempDir(), "pack-0001.tar")
	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	large, after := headers(Member{Name: "large"}, size, someTime), headers(Member{Name: "after"}, 5, someTime)
	_, err1 := f.Write(large)
	_, err2 := f.WriteAt(append(after, "hello"...), int64(len(large))+size)
	if err := errors.Join(err1, err2, f.Truncate(int64(len(large))+size+EntrySize("after", 5)+EndSize)); err != nil {
		t.Fatal(err)
	}
	for _, program := range tars(t) {
		list := run(t, "", program, "-tvf", name)
		if !strings.Contains(list, strconv.Itoa(size)) || !strings.Contains(list, "after") {
			t.Errorf("%s lists %s", program, list)
		}
	}
}

// These are the commands of the package comment.
func TestCommandsForOneFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	content, all := made(t, members())
	if err := os.WriteFile(filepath.Join(dir, "pack-0412.tar"), content, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, program := range tars(t) {
		// The tar of macOS finds no name with other letters than these, not even in its own
		// archives.
		name := strings.Repeat("folder/", 20) + "f"
		run(t, dir, program, "-xf", "pack-0412.tar", name)
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || len(got) != 511 {
			t.Errorf("%s: %q, %v", program, got, err)
		}
	}
	for _, e := range all {
		if e.Size == 0 {
			continue // head of macOS refuses it, and nobody needs a command for an empty file
		}
		command := fmt.Sprintf("OFFSET=%d; dd if=pack-0412.tar bs=512 skip=$((OFFSET / 512)) | head -c %d > b.txt", e.Offset, e.Size)
		run(t, dir, "sh", "-c", command)
		if got, err := os.ReadFile(filepath.Join(dir, "b.txt")); err != nil || sha256.Sum256(got) != e.SHA256 {
			t.Errorf("dd gives %d bytes for %q, want %d; %v", len(got), e.Name, e.Size, err)
		}
	}
}

// inMemory is a volume with one file.
type inMemory struct {
	Volume
	content []byte
}

func (m inMemory) Open(context.Context, string, int64, int64) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(m.content)), nil
}

func TestMembers(t *testing.T) {
	t.Parallel()
	content, want := made(t, members())
	got, err := Members(t.Context(), inMemory{content: content}, "pack")
	if err != nil || len(got) != len(want) {
		t.Fatalf("%d files, want %d; %v", len(got), len(want), err)
	}
	for i, m := range got {
		if m.Name != want[i].Name || m.Size != want[i].Size {
			t.Errorf("%+v, want %+v", m, want[i])
		}
		if m.Name == "short" && !m.ModTime.Equal(time.Date(2021, 3, 4, 5, 6, 7, 123456789, time.UTC)) {
			t.Errorf("the time of %s is %v", m.Name, m.ModTime)
		}
		if end := want[i].Offset + m.Size/2; m.Size > 1 {
			if got, err := Members(t.Context(), inMemory{content: content[:end]}, "pack"); err == nil {
				t.Errorf("a pack that ends in %s has %v", m.Name, got)
			}
		}
	}
}
