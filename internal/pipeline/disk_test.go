package pipeline

import (
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

// hooked is a Disk with something that happens after the first block was read.
type hooked struct {
	Disk
	then func()
}

func (h *hooked) Open() (Content, error) {
	c, err := h.Disk.Open()
	if err != nil {
		return nil, err
	}
	return &hookedContent{Content: c, h: h}, nil
}

type hookedContent struct {
	Content
	h *hooked
}

func (c *hookedContent) Read(p []byte) (int, error) {
	n, err := c.Content.Read(p)
	if c.h.then != nil {
		c.h.then()
		c.h.then = nil
	}
	return n, err
}

func TestChangedOnDisk(t *testing.T) {
	old := time.Unix(1.5e9, 0)
	put := func(path string, size int, at time.Time) error {
		return errors.Join(os.WriteFile(path, (&source{size: size}).content(), 0o600), os.Chtimes(path, at, at))
	}
	const size = 10*block + 7
	tests := []struct {
		name   string
		change func(path string) error
		want   string
	}{
		{"nothing", func(string) error { return nil }, "a: ok"},
		{"grows", func(path string) error { return errors.Join(os.Truncate(path, size+1), os.Chtimes(path, old, old)) }, "a: the file has changed"},
		{"becomes shorter", func(path string) error { return errors.Join(os.Truncate(path, 5*block), os.Chtimes(path, old, old)) }, "a: the file has changed"},
		{"written in place", func(path string) error {
			f, err := os.OpenFile(path, os.O_WRONLY, 0)
			if err != nil {
				return err
			}
			_, err = f.WriteAt([]byte("new"), 9*block)
			return errors.Join(err, f.Close())
		}, "a: the file has changed"},
		{"replaced", func(path string) error {
			return errors.Join(put(path+".new", size, old.Add(time.Second)), os.Rename(path+".new", path))
		}, "a: the file has changed"},
		{"replaced by the same", func(path string) error {
			return errors.Join(put(path+".new", size, old), os.Rename(path+".new", path))
		}, "a: ok"},
		{"removed", os.Remove, "a: the file has changed"},
	}
	for _, staged := range []bool{false, true} {
		for _, tt := range tests {
			name := tt.name
			if staged {
				name += ", through staging"
			}
			in(t, name, func(t *testing.T) {
				r := newRig(t)
				path := filepath.Join(t.TempDir(), "a")
				r.ok(put(path, size, old))
				o, want := small(), tt.want
				s := &hooked{Disk: Disk{Path: path}, then: func() { r.ok(tt.change(path)) }}
				var src Source = s
				if staged {
					o = staging(t)
					want += " (staged)"
					r.know(slowShare, 18*kB)
					src = elsewhere{s}
				}
				_, err := r.write(o, File{Name: "a", Source: src})
				r.ok(err)
				r.want(want)
				if info := r.results[0].Source; !info.Equal(Stamp{size, old}) {
					t.Errorf("source = %+v", info)
				}
				r.check()
				if tt.name == "removed" {
					r.ok(r.volume.Unmount())
					return
				}
				// The second time nothing changes, and the new content is written.
				if r.results[0].Err != nil {
					_, err = r.write(o, File{Name: "a", Source: src})
					r.ok(err)
					content, err := os.ReadFile(path)
					r.ok(err)
					if last := r.results[1]; last.Err != nil || last.SHA256 != sha256.Sum256(content) || last.Size != int64(len(content)) {
						t.Errorf("second result = %+v", last)
					}
				}
				r.ok(r.volume.Unmount())
			})
		}
	}
}

// elsewhere is a source on the slow share, and not on the disk of the test.
type elsewhere struct{ Source }

func (e elsewhere) Open() (Content, error) {
	c, err := e.Source.Open()
	if err != nil {
		return nil, err
	}
	return elsewhereContent{c}, nil
}

type elsewhereContent struct{ Content }

func (c elsewhereContent) Info() Info {
	info := c.Content.Info()
	info.Device = slowShare
	return info
}

func TestDiskErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		dir := t.TempDir()
		path := filepath.Join(dir, "a")
		r.ok(os.WriteFile(path, make([]byte, 100), 0o600))
		info, err := os.Stat(path)
		r.ok(err)
		now := stampOf(info)
		secret := filepath.Join(dir, "secret")
		r.ok(os.WriteFile(secret, nil, 0))
		tests := []struct {
			d    Disk
			want error
		}{
			{Disk{Path: path, Expect: now}, nil},
			{Disk{Path: path, Expect: Stamp{100, now.ModTime.Add(1)}}, ErrChanged},
			{Disk{Path: path, Expect: Stamp{99, now.ModTime}}, ErrChanged},
			{Disk{Path: path, Offset: 50, Length: 51}, ErrChanged},
			{Disk{Path: path, Offset: 101}, ErrChanged},
			{Disk{Path: filepath.Join(dir, "no")}, fs.ErrNotExist},
			{Disk{Path: dir}, ErrNotRegular},
			{Disk{Path: secret}, fs.ErrPermission},
			{Disk{Path: "/dev/null"}, ErrNotRegular},
		}
		if os.Getuid() == 0 { // root may read everything
			tests[7].want = nil
		}
		var files []File
		for i, tt := range tests {
			files = append(files, File{Name: string(rune('a' + i)), Source: tt.d})
		}
		_, err = r.write(small(), files...)
		r.ok(err)
		for i, tt := range tests {
			if got := r.results[i].Err; !errors.Is(got, tt.want) {
				t.Errorf("%+v: %v, want %v", tt.d, got, tt.want)
			}
		}
		r.ok(r.volume.Unmount())
	})
}

// Parts of a file are files of their own, and together they are the file again.
func TestPartsOfAFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		path := filepath.Join(t.TempDir(), "a")
		content := (&source{size: 100*kB + 3}).content()
		r.ok(os.WriteFile(path, content, 0o600))
		info, err := os.Stat(path)
		r.ok(err)
		part := func(name string, offset, length int64) File {
			return File{Name: name, Source: Disk{Path: path, Offset: offset, Length: length, Expect: stampOf(info)}}
		}
		_, err = r.write(small(), part("a.1", 0, 60*kB), part("a.2", 60*kB, 30*kB), part("a.3", 90*kB, 0))
		r.ok(err)
		r.want("a.1: ok", "a.2: ok", "a.3: ok")
		r.check()
		var all []byte
		for _, result := range r.results {
			in, err := r.volume.Open(t.Context(), result.File.Name, 0, -1)
			r.ok(err)
			b, err := io.ReadAll(in)
			r.ok(err)
			r.ok(in.Close())
			all = append(all, b...)
			if !result.Source.Equal(stampOf(info)) {
				t.Errorf("source = %+v, want that of the whole file", result.Source)
			}
		}
		if sha256.Sum256(all) != sha256.Sum256(content) {
			t.Error("the parts are not the file")
		}
		r.ok(r.volume.Unmount())
	})
}
