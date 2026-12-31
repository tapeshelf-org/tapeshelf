package main

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTheSourcePackagesOfAnImage(t *testing.T) {
	t.Parallel()
	got, err := sourcePackages(`Package: tini
Status: install ok installed
Source: tini (0.19.0-3)
Version: 0.19.0-3+b8
Static-Built-Using: glibc (= 2.41-12), rust-a+b (= 1:2~rc1-1)
Description: a small
 Source: nothing

Package: bash
Status: install ok installed
Version: 5.2.37-2+b5

Package: libc6
Status: install ok installed
Source: glibc
Version: 2.41-12

Package: gone
Status: deinstall ok config-files
Version: 1
`)
	want := []source{{"bash", "5.2.37-2+b5"}, {"glibc", "2.41-12"}, {"rust-a+b", "1:2~rc1-1"}, {"tini", "0.19.0-3"}}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("sourcePackages = %v, %v, want %v", got, err, want)
	}
	for _, bad := range []string{"", "Package: a\nSource: ../a\nVersion: 1\n", "Package: a\nVersion: 1/../2\n"} {
		if got, err := sourcePackages(bad); err == nil {
			t.Errorf("sourcePackages(%q) = %v", bad, got)
		}
	}
}

func dsc(name, version string, files map[string]string) string {
	text := "-----BEGIN PGP SIGNED MESSAGE-----\nHash: SHA512\n\nSource: " + name + "\nVersion: " + version + "\nChecksums-Sha256:\n"
	for name, content := range files {
		text += fmt.Sprintf(" %x %d %s\n", sha256.Sum256([]byte(content)), len(content), name)
	}
	return text + "Files:\n 0 1 other\n\n-----BEGIN PGP SIGNATURE-----\nVersion: 9\n"
}

// servers plays the mirrors of Debian and the archive of old versions.
func servers(t *testing.T, content map[string]string) debian {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		text, ok := content[r.URL.Path]
		switch {
		case requests.Add(1) == 1: // the first one of each test is refused, and must be repeated
			w.WriteHeader(http.StatusServiceUnavailable)
		case !ok:
			w.WriteHeader(http.StatusNotFound)
		default:
			io.WriteString(w, text)
		}
	}))
	t.Cleanup(server.Close)
	return debian{pools: []string{server.URL + "/debian", server.URL + "/security"}, snapshot: server.URL, wait: time.Millisecond, out: io.Discard}
}

func TestCollect(t *testing.T) {
	t.Parallel()
	d := servers(t, map[string]string{
		"/debian/liba/liba/liba_1.0-1.dsc": dsc("liba", "2:1.0-1", map[string]string{"liba_1.0.orig.tar.xz": "code", "liba_1.0-1.debian.tar.xz": "patches"}),
		// The mirror has another file with this name, and the one for security updates the right one.
		"/debian/liba/liba/liba_1.0.orig.tar.xz":     "other",
		"/security/liba/liba/liba_1.0.orig.tar.xz":   "code",
		"/debian/liba/liba/liba_1.0-1.debian.tar.xz": "patches",
		"/mr/package/gone/1+x/srcfiles":              `{"fileinfo":{"aa":[{"name":"gone_1+x.dsc"}],"bb":[{"name":"gone_1+x.tar.xz"}]}}`,
		"/file/aa":                                   dsc("gone", "1+x", map[string]string{"gone_1+x.tar.xz": "old"}),
		"/file/bb":                                   "old",
	})
	var manifests []string
	for range 2 {
		l, err := newLayout(filepath.Join(t.TempDir(), "out"))
		if err != nil {
			t.Fatal(err)
		}
		if err := d.collect(t.Context(), l, []source{{"gone", "1+x"}, {"liba", "2:1.0-1"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := l.finish("v1-sources", "abc"); err != nil {
			t.Fatal(err)
		}
		var index struct{ Manifests []descriptor }
		read(t, l.dir, "index.json", &index)
		manifests = append(manifests, index.Manifests[0].Digest)
		var manifest struct{ Layers []descriptor }
		read(t, l.dir, "blobs/sha256/"+strings.TrimPrefix(index.Manifests[0].Digest, "sha256:"), &manifest)
		got := map[string]string{}
		for _, layer := range manifest.Layers {
			data, err := os.ReadFile(filepath.Join(l.dir, "blobs/sha256", strings.TrimPrefix(layer.Digest, "sha256:")))
			if err != nil || int64(len(data)) != layer.Size || fmt.Sprintf("sha256:%x", sha256.Sum256(data)) != layer.Digest {
				t.Errorf("the layer %v has %d bytes, %v", layer, len(data), err)
			}
			got[layer.Annotations["org.opencontainers.image.title"]] = string(data)
		}
		names := func(archive string) (all string) {
			for r := tar.NewReader(strings.NewReader(got[archive])); ; {
				h, err := r.Next()
				if err == io.EOF {
					return all
				}
				if err != nil {
					t.Fatal(err)
				}
				all += h.Name + " "
			}
		}
		if got := names("liba_1.0-1.tar"); got != "liba_1.0-1.debian.tar.xz liba_1.0-1.dsc liba_1.0.orig.tar.xz " {
			t.Errorf("liba has %s", got)
		}
		if got := names("gone_1+x.tar"); got != "gone_1+x.dsc gone_1+x.tar.xz " {
			t.Errorf("gone has %s", got)
		}
		if want := fmt.Sprintf("liba_1.0-1.tar\tliba\t2:1.0-1\tliba_1.0.orig.tar.xz\t4\t%x\n", sha256.Sum256([]byte("code"))); !strings.Contains(got["SOURCES.tsv"], want) {
			t.Errorf("SOURCES.tsv has no %q:\n%s", want, got["SOURCES.tsv"])
		}
		if files, _ := os.ReadDir(l.dir); len(files) != 3 {
			t.Errorf("the folder has %v", files)
		}
	}
	if manifests[0] != manifests[1] {
		t.Error("the second run has made another artifact")
	}
}

func read(t *testing.T, dir, name string, to any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err == nil {
		err = json.Unmarshal(data, to)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestASourceThatCannotBeHad(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		content map[string]string
		want    string
	}{
		"nowhere":         {nil, "404"},
		"another version": {map[string]string{"/debian/a/a/a_1.dsc": dsc("a", "3:1", nil)}, `the .dsc is that of "a" "3:1"`},
		"a damaged file": {map[string]string{
			"/debian/a/a/a_1.dsc": dsc("a", "1", map[string]string{"a.tar": "right"}), "/debian/a/a/a.tar": "wrong",
		}, "but the .dsc says 5"},
		"a file outside": {map[string]string{"/debian/a/a/a_1.dsc": dsc("a", "1", map[string]string{"../a.tar": "x"})}, "the .dsc has the line"},
		"no files":       {map[string]string{"/debian/a/a/a_1.dsc": "Source: a\nVersion: 1\n"}, "the .dsc has the line"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l, err := newLayout(filepath.Join(t.TempDir(), "out"))
			if err != nil {
				t.Fatal(err)
			}
			if err := servers(t, tt.content).collect(t.Context(), l, []source{{"a", "1"}}); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want %q in it", err, tt.want)
			}
		})
	}
}

func TestNormalise(t *testing.T) {
	t.Parallel()
	var results [2]bytes.Buffer
	for i := range results {
		var in bytes.Buffer
		w := tar.NewWriter(&in)
		w.WriteHeader(&tar.Header{Name: "a.c", Size: 4, Mode: 0o755, Uid: i, ModTime: time.Unix(int64(i)*1000, 0)})
		w.Write([]byte("code"))
		w.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: "b", Linkname: "a.c"})
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if err := normalise(&in, &results[i]); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Contains(results[0].Bytes(), []byte("code")) || !bytes.Equal(results[0].Bytes(), results[1].Bytes()) {
		t.Error("the archives differ, or have no content")
	}
}

func TestTheDockerfileNamesTheSourceOfLTFS(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("../../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	if found := ltfsSource.FindAllString(string(data), -1); len(found) != 1 {
		t.Errorf("found %q", found)
	}
}
