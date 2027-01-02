//go:build vtl

package vm

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os/exec"
	"slices"
	"strings"

	"github.com/klauspost/compress/zstd"
)

// filmsCompose adds a folder with films, the sample exporter, and the same one with a page of its
// own.
const filmsCompose = `
services:
  tapeshelf:
    volumes:
      - /mnt/nas/films:/storage/films:ro
  films: &exporter
    build: ./test/exporters/kit
    image: tapeshelf/exporter
    pull_policy: build
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    volumes:
      - ./test/exporters/sample:/exporter:ro
      - /srv/films:/table:ro
      - /tmp
    environment:
      FOLDER: /table
  pages:
    <<: *exporter
    command: [python, /table/page.py]
`

// moreFilms adds to the folder of films and to the table of the sample exporter: some names that
// are difficult, or a number of short films, each with a picture of its own. Files of more than
// 1 MB are on the tape under their own names, and the others are in packs.
const moreFilms = `
import csv, os, random, struct, sys, unicodedata, zlib
os.umask(0o022)
what, first, last = sys.argv[1], int(sys.argv[2]), int(sys.argv[3])

def film(path, size, title, picture=""):
    path = "films/" + path
    os.makedirs(os.path.dirname("/mnt/nas/" + path), exist_ok=True)
    with open("/mnt/nas/" + path, "wb") as file:
        file.write(os.urandom(size))
    table.writerow([path, title, "", "", "", picture])

def picture(name, seed):
    some = random.Random(seed)
    rows = b"".join(b"\0" + bytes(some.randrange(256) for _ in range(3)) * 200 for _ in range(300))
    part = lambda kind, data: struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))
    with open("/srv/films/" + name, "wb") as file:
        file.write(b"\x89PNG\r\n\x1a\n" + part(b"IHDR", struct.pack(">IIBBBBB", 200, 300, 8, 2, 0, 0, 0))
                   + part(b"IDAT", zlib.compress(rows)) + part(b"IEND", b""))
    return name

rows = open("/srv/films/entries.csv", "a", newline="", encoding="utf-8")
table = csv.writer(rows)
if what == "names":
    nfd = unicodedata.normalize("NFD", "Amélie.mkv")
    for place, (path, size) in enumerate([
            ("ż" * 127 + "/" + "ó" * 125 + ".mkv", 1_300_000), ("ł" * 127 + "/" + "ę" * 125 + ".txt", 3000),
            ("Amélie.mkv", 1_300_001), (nfd, 1_300_002), ("ALIEN.mkv", 1_300_003), ("Alien.mkv", 1_300_004),
            ("What? “50%” <of> it: all | * 🎬.mkv", 1_300_005), ("%41 %.mkv", 1_300_006), ("two\nlines.mkv", 1_300_007),
            ("trailing. /a .mkv", 1_300_008), ("-rf.mkv", 1_300_009)]):
        film(path, size, "Name %d" % place, picture("pictures/name-%d.png" % place, "name %d" % place))
else:
    for i in range(first, last):
        film("shorts/%04d/Short film %04d.mkv" % (i // 100, i), 1000 + i, "Short film %04d" % i, picture("pictures/%04d.png" % i, i))
rows.close()
`

// pagePy is the sample exporter with a page of its own.
const pagePy = `
import runpy
import tapeshelf_exporter as kit

serve = kit.serve

def with_page(export, name, version):
    def both(request, items, out):
        export(request, items, out)
        out.view("/table/view")
    serve(both, name=name + " with a page", version=version)

kit.serve = with_page
runpy.run_path("/exporter/exporter.py")
`

// films makes the folder of films and the table of the sample exporter, and returns a machine with both
// in its compose file.
func (m machine) films() machine {
	m.t.Helper()
	m.run(`rm -rf /srv/films /mnt/nas/films
		mkdir -p /srv/films /srv/out /mnt/nas/films/'Metropolis (1927)'
		cp -r /srv/repo/test/exporters/sample/entries.csv /srv/repo/test/exporters/sample/pictures /srv/films
		cd /mnt/nas/films
		head -c 1500000 /dev/urandom > 'Metropolis (1927)/Metropolis.mkv'
		echo subtitles > 'Metropolis (1927)/Metropolis.srt'
		for f in 'Nosferatu (1922)' 'Nosferatu (1922) 1995' 'Podróż na Księżyc (1902)' 'The General (1926)' 'Letters from the attic'; do
			head -c 1200000 /dev/urandom > "$f.mkv"
		done`)
	m.give("/srv/repo/compose.films.yml", filmsCompose)
	m.give("/srv/films/more.py", moreFilms)
	m.give("/srv/films/page.py", pagePy)
	m.compose += "-f compose.films.yml "
	return m
}

// summaries adds to one tape four times. Each time the summary in _tapeshelf is replaced: by a
// longer one, by a page that the exporter has brought, and by another one that has folders where
// the first has files. After each time, the tape is read without tapeshelf.
func (m machine) summaries() {
	m = m.films()
	// 4 of the 6 in the sample have a picture, and two of them the same one.
	const names = 11
	m.more("names", 0, names)
	m.more("shorts", 0, 600)

	m.begin()
	const tape = "E00001L5"
	m.blank(tape)
	m.insert(hp, tape)
	m.collect("films")
	// What is on a virtual tape never reaches the usual limits.
	m.change(map[string]any{"archive": map[string]any{"keep_open_above_bytes": 0}, "exporter": map[string]any{"address": "http://films:8080"}})
	m.updated(6+names+600, 3+names+600)
	m.finished(m.write("films"))
	first := m.summaryOn(tape, 6+names+600, 4+names+600)
	if got := first.titles["films/Podróż na Księżyc (1902).mkv"]; got != "Podróż na Księżyc" {
		m.t.Errorf("the title is %q", got)
	}

	// More of them, with another file for their pictures, and one has another title.
	m.more("shorts", 600, 900)
	m.run("sed -i 's/^films.Metropolis (1927),Metropolis,/films\\/Metropolis (1927),Metropolis again,/' /srv/films/entries.csv")
	m.add(6+names+900, 3+names+900)
	second := m.summaryOn(tape, 6+names+900, 4+names+900)
	if got := second.titles["films/Metropolis (1927)"]; got != "Metropolis again" {
		m.t.Errorf("the title is %q", got)
	}
	second.keeps(m, first)

	// The page of an exporter, with as many files as it may have, and long names.
	m.run(`cd /srv/films && mkdir -p view/shelf view/` + strings.Repeat("d", 200) + `
		echo '<!doctype html><script src="data.js"></script>one' > view/index.html
		for i in $(seq 195); do echo "file $i" > "view/shelf/$i.js"; done
		echo long > view/` + strings.Repeat("d", 200) + "/" + strings.Repeat("f", 40) + `.js
		echo style > view/style.css
		echo Capital > view/Readme.txt`)
	m.more("shorts", 900, 901)
	m.change(map[string]any{"exporter": map[string]any{"address": "http://pages:8080"}})
	m.add(6+names+901, 3+names+901)
	third := m.summaryOn(tape, 6+names+901, 4+names+901)
	third.keeps(m, second)
	third.has(m, "view")

	// A folder with the name of a file, and a file with the name of a folder.
	m.run(`cd /srv/films && rm -rf view && mkdir -p view/style.css/deep
		echo '<!doctype html><script src="data.js"></script>two' > view/index.html
		echo 'a file now' > view/shelf
		echo 'below a folder now' > view/style.css/deep/style.css
		echo small > view/readme.txt`)
	m.more("shorts", 901, 902)
	m.add(6+names+902, 3+names+902)
	fourth := m.summaryOn(tape, 6+names+902, 4+names+902)
	fourth.keeps(m, third)
	fourth.has(m, "view")

	m.check("T001")
	m.run("rm -rf /mnt/nas/restore/back")
	m.restore("films", tape)
	m.end()
	m.eject(hp, tape)
	m.compare("films", tape)
}

// give writes a file in the VM.
func (m machine) give(name, content string) {
	m.t.Helper()
	if out, err := m.try("cat > "+name, content); err != nil {
		m.t.Fatalf("write %s: %v\n%s", name, err, out)
	}
}

func (m machine) more(what string, first, last int) {
	m.t.Helper()
	m.run(fmt.Sprintf("python3 /srv/films/more.py %s %d %d", what, first, last))
}

// change changes the collection of films.
func (m machine) change(body map[string]any) {
	m.t.Helper()
	var c struct {
		Version int64 `json:"version"`
	}
	m.must(m.ask("GET", "/collections/films", nil, &c))
	body["version"] = c.Version
	m.must(m.ask("PATCH", "/collections/films", body, nil))
}

// add brings what is new to the tape in the drive.
func (m machine) add(entries, pictures int) {
	m.t.Helper()
	m.must(m.ask("POST", "/scan", struct{}{}, nil))
	m.await("the new films", func() bool { return m.waiting("films") > 0 })
	m.updated(entries, pictures)
	m.finished(m.write("films"))
}

// updated asks the exporter and waits until all small pictures are made, because no job does.
func (m machine) updated(entries, pictures int) {
	m.t.Helper()
	type state struct {
		Running *struct{} `json:"running"`
		Last    *struct {
			Entries int `json:"entries"`
			LeftOut int `json:"left_out_entries"`
			Without int `json:"entries_without_path"`

			Files *struct {
				Ready   int `json:"ready"`
				Waiting int `json:"waiting"`
			} `json:"picture_files"`
		} `json:"last"`
		Failure json.RawMessage `json:"failure"`
	}
	var s state
	m.must(m.ask("POST", "/collections/films/summary/update", struct{}{}, nil))
	m.await("the pictures of the summary", func() bool {
		s = state{}
		m.must(m.ask("GET", "/collections/films/summary", nil, &s))
		return s.Running == nil && (string(s.Failure) != "null" || s.Last != nil && s.Last.Files != nil && s.Last.Files.Waiting == 0)
	})
	if string(s.Failure) != "null" {
		m.t.Fatalf("the exporter has failed with %s", s.Failure)
	}
	if l := s.Last; l.Entries != entries || l.LeftOut+l.Without != 0 || l.Files.Ready != pictures {
		m.t.Fatalf("the exporter said %+v with the pictures %+v, want %d entries and %d pictures", l, l.Files, entries, pictures)
	}
}

// onTape is the folder _tapeshelf of a tape, as another program finds it.
type onTape struct {
	files  map[string][]byte
	titles map[string]string // of the entries, by their paths
}

// summaryOn takes the tape out, reads its folder _tapeshelf with nothing but LTFS, and puts the
// tape back. Every file that tape.json lists has to be there, and nothing else. The entries in the
// list and on the page have to name pictures that exist.
func (m machine) summaryOn(tape string, entries, pictures int) onTape {
	m.t.Helper()
	m.run(m.compose + "stop tapeshelf 2>&1")
	m.eject(hp, tape)
	m.run("edit_tape -l 10 -m " + tape + " -w on")
	m.insert(hp, tape)
	m.give("/srv/bin/folder", `#!/bin/sh
set -eu
mkdir /tmp/tape
ltfs -o devname=/dev/sg0 /tmp/tape
cd /tmp/tape/_tapeshelf
tar --create --file /out/folder.tar .
cd / && umount /tmp/tape
while grep -qx ltfs /proc/[0-9]*/comm 2> /dev/null; do sleep 0.1; done
`)
	m.run("chmod +x /srv/bin/folder")
	if out, err := m.contain("-v /srv/bin:/srv/bin:ro -v /srv/out:/out", "/srv/bin/folder"); err != nil {
		m.t.Fatalf("read the folder: %v\n%s", err, out)
	}
	m.eject(hp, tape)
	m.run("edit_tape -l 10 -m " + tape + " -w off")
	m.insert(hp, tape)
	m.run(m.compose + "up --detach --wait --wait-timeout 60 2>&1")

	packed, err := exec.CommandContext(m.t.Context(), "./vm.sh", "ssh", "cat /srv/out/folder.tar").Output()
	m.must(err)
	f := onTape{map[string][]byte{}, map[string]string{}}
	var folders []string
	for in := tar.NewReader(bytes.NewReader(packed)); ; {
		h, err := in.Next()
		if err == io.EOF {
			break
		}
		m.must(err)
		name := strings.TrimPrefix(h.Name, "./")
		if h.Typeflag == tar.TypeDir {
			folders = append(folders, name)
			continue
		}
		f.files[name], err = io.ReadAll(in)
		m.must(err)
	}
	for _, folder := range folders {
		if !slices.ContainsFunc(slices.Collect(maps.Keys(f.files)), func(name string) bool { return strings.HasPrefix(name, folder) }) {
			m.t.Errorf("the folder %q is empty", folder)
		}
	}

	var info struct {
		Files []struct {
			Name   string `json:"name"`
			Size   int    `json:"size"`
			SHA256 string `json:"sha256"`
		} `json:"files"`
		Summary struct {
			Entries  int `json:"entries"`
			Pictures int `json:"pictures"`
		} `json:"summary"`
	}
	m.must(json.Unmarshal(f.files["tape.json"], &info))
	listed := map[string]bool{"tape.json": true}
	for _, want := range info.Files {
		listed[want.Name] = true
		got, there := f.files[want.Name]
		if sum := sha256.Sum256(got); !there || len(got) != want.Size || hex.EncodeToString(sum[:]) != want.SHA256 {
			m.t.Errorf("tape.json lists %+v, and the tape has %d bytes (%v)", want, len(got), there)
		}
	}
	for name := range f.files {
		if !listed[name] {
			m.t.Errorf("tape.json does not list %s", name)
		}
	}

	unpacked, err := zstd.NewReader(bytes.NewReader(f.files["summary.jsonl.zst"]))
	m.must(err)
	defer unpacked.Close()
	with := 0
	lines := json.NewDecoder(unpacked)
	m.must(lines.Decode(&struct{}{})) // the header
	for lines.More() {
		var e struct{ Path, Title, Picture string }
		m.must(lines.Decode(&e))
		f.titles[e.Path] = e.Title
		if e.Picture != "" {
			with++
			file, id, _ := strings.Cut(strings.TrimPrefix(e.Picture, "summary/"), "#")
			f.wantPicture(m, e.Path, file, id)
		}
	}
	if len(f.titles) != entries || with != pictures || info.Summary.Entries != entries || info.Summary.Pictures != pictures {
		m.t.Errorf("the tape has %d entries, %d with a picture, and says %+v, want %d and %d", len(f.titles), with, info.Summary, entries, pictures)
	}

	var data struct {
		Entries []struct {
			Path    string
			Picture *struct{ File, ID string }
		}
	}
	f.call(m, "data.js", "tapeshelfSummary(", &data)
	with = 0
	for _, e := range data.Entries {
		if _, known := f.titles[e.Path]; !known {
			m.t.Errorf("only the page has %q", e.Path)
		}
		if e.Picture != nil {
			with++
			f.wantPicture(m, e.Path, e.Picture.File, e.Picture.ID)
		}
	}
	if len(data.Entries) != entries || with != pictures {
		m.t.Errorf("the page has %d entries, %d with a picture, want %d and %d", len(data.Entries), with, entries, pictures)
	}
	if !bytes.Contains(f.files["summary/index.html"], []byte("data.js")) {
		m.t.Error("the page does not load its data")
	}
	m.t.Logf("read %d files in _tapeshelf, %d bytes, with %d entries", len(f.files), len(packed), entries)
	return f
}

// call reads what a script of the page passes to a function.
func (f onTape) call(m machine, name, function string, to any) {
	m.t.Helper()
	text, ok := strings.CutPrefix(strings.TrimSpace(string(f.files["summary/"+name])), function)
	text, end := strings.CutSuffix(text, ")")
	if !ok || !end {
		m.t.Fatalf("%s does not call %s…): %.80q", name, function, f.files["summary/"+name])
	}
	m.must(json.Unmarshal([]byte(text), to))
}

// wantPicture looks for a picture in its script, as the page does.
func (f onTape) wantPicture(m machine, path, file, id string) {
	m.t.Helper()
	_, rest, found := strings.Cut(string(f.files["summary/"+file]), `"`+id+`":"data:image/jpeg;base64,`)
	content, _, _ := strings.Cut(rest, `"`)
	jpeg, err := base64.StdEncoding.DecodeString(content)
	if !found || err != nil || !bytes.HasPrefix(jpeg, []byte("\xff\xd8\xff")) {
		m.t.Errorf("%q has the picture %s in %s, which is not there: %v", path, id, file, err)
	}
}

// keeps checks that the files with pictures of an earlier job are as they were.
func (f onTape) keeps(m machine, before onTape) {
	m.t.Helper()
	for name, content := range before.files {
		if strings.HasPrefix(name, "summary/pictures-0") && !bytes.Equal(f.files[name], content) {
			m.t.Errorf("%s has changed", name)
		}
	}
}

// has compares the page on the tape with the folder that the exporter has.
func (f onTape) has(m machine, folder string) {
	m.t.Helper()
	want := map[string]string{}
	for line := range strings.Lines(m.run("cd /srv/films/" + folder + " && find . -type f -exec sha256sum {} +")) {
		sum, name, _ := strings.Cut(strings.TrimSpace(line), "  ./")
		want[name] = sum
	}
	got := map[string]string{}
	for name, content := range f.files {
		name, ok := strings.CutPrefix(name, "summary/")
		if sum := sha256.Sum256(content); ok && name != "data.js" && !strings.HasPrefix(name, "pictures-") {
			got[name] = hex.EncodeToString(sum[:])
		}
	}
	if !maps.Equal(got, want) {
		m.t.Errorf("the page on the tape has %d files, and the exporter %d:\n%v\n%v", len(got), len(want), got, want)
	}
}
