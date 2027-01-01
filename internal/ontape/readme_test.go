package ontape

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape/ontapetest"
)

// follow does what the README of a tape says, with nothing but its files. It returns the
// output of each step. The commands must not complain about anything.
func follow(t *testing.T, w *written, out string) map[string]string {
	t.Helper()
	steps, problems := try(t, w, out)
	if problems != "" {
		t.Errorf("the commands complain: %s", problems)
	}
	return steps
}

// try is follow for a tape that may be damaged. It also returns the error messages.
func try(t *testing.T, w *written, out string) (steps map[string]string, complaints string) {
	t.Helper()
	dir := w.tape.FilesDir()
	text, err := os.ReadFile(filepath.Join(dir, "_tapeshelf", "README.txt"))
	w.h.ok(err)
	// LTFS shows the dates of the files. The simulated tape only knows them.
	files, err := w.volume.List(w.h.Context())
	w.h.ok(err)
	for _, f := range files {
		w.h.ok(os.Chtimes(filepath.Join(dir, f.Path), f.ModTime, f.ModTime))
	}
	return ontapetest.Run(t, ontapetest.Commands(t, string(text), dir, out))
}

func readTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	return ontapetest.ReadTree(t, dir)
}

func hasDate(t *testing.T, path string, want time.Time) {
	t.Helper()
	if info, err := os.Stat(path); err != nil {
		t.Error(err)
	} else if !info.ModTime().Equal(want) {
		t.Errorf("%q has the date %s, want %s", path, info.ModTime().UTC(), want)
	}
}

func noise(seed uint64, n int) string {
	b, r := make([]byte, n), rand.New(rand.NewPCG(seed, seed))
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return string(b)
}

// fullTape has everything that a tape can have.
func fullTape(h *household) *written {
	h.Helper()
	h.keep = filemeta.Keep{Owner: true, Attributes: true}
	owner, attributes := filemeta.Owner{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Mode: 0o640}, withColour(strings.Repeat("red", 500))
	h.seen = map[string]catalog.Seen{"top.bin": {Owner: &owner, Attributes: &attributes}, "PS1/Crash/notes.txt": {Owner: &owner, Attributes: &attributes}}
	odd := "Odd/a \"quoted\"\nname, with a \\0101 $(touch no) `touch no`.txt"
	h.scan(map[string]string{
		"top.bin":                              noise(1, 700_000),
		"PS1/Crash, Bandicoot's [!] $HOME.bin": noise(2, 100_000),
		"PS1/Crash/readme.txt":                 "first",
		"PS1/Crash/notes.txt":                  "12 levels",
		"PS1/Crash/shot 01 [!].png":            noise(3, 5000),
		"PS1/Crash/empty":                      empty,
		"PS1/Crash/pack-0001.tar":              "a name of ours",
		"_tapeshelf/README.txt":                "a file of the user",
		"Docs/żółw – zażółć.txt":               "gęślą jaźń",
		"Docs/empty":                           empty,
		"Docs/report.txt":                      "report 1",
		"Docs/back.txt":                        "A",
		odd:                                    "odd",
		"-rf":                                  "a dash",
	})
	w := h.newTape()
	if _, err := w.describe(h.Context(), w.volume); err != nil {
		h.Fatal(err)
	}
	w.add("top.bin", "PS1/Crash, Bandicoot's [!] $HOME.bin", "Docs/report.txt", "Docs/empty", "Docs/back.txt", "-rf")
	w.pack("PS1/Crash/readme.txt", "PS1/Crash/notes.txt", "PS1/Crash/shot 01 [!].png", "PS1/Crash/empty", "PS1/Crash/pack-0001.tar")
	w.pack("_tapeshelf/README.txt", odd, "Docs/żółw – zażółć.txt")
	w.finish()

	// Later, with another mount: new versions, a duplicate, and one that was moved.
	h.scan(map[string]string{
		"PS1/Crash/readme.txt": "second",
		"Docs/report.txt":      "report 2",
		"Docs/back.txt":        "B",
		"Copies/top again.bin": h.files["top.bin"],
		"Copies/shot.png":      h.files["PS1/Crash/shot 01 [!].png"],
		"Copies/odd\n.txt":     "odd",
	})
	w.add("Docs/report.txt", "Docs/back.txt")
	w.pack("PS1/Crash/readme.txt")
	w.put("stranger.txt", noon, []byte("nobody knows"))
	w.record()
	h.scan(map[string]string{"Docs/back.txt": "A"})
	return w
}

// The README is true: with what it says and the standard tools, everything comes back.
func TestReadme(t *testing.T) {
	t.Parallel()
	h := newHousehold(t)
	big := "Images/a disk, in $2 'parts'.img"
	before, text := noise(8, 900_000), noise(9, 900_000)
	h.scan(map[string]string{big: before})
	w := fullTape(h)
	w.part(big, 0, 450_000) // of an older version
	w.part(big, 450_000, 460_000)
	w.record()
	h.scan(map[string]string{big: text})
	w.part(big, 0, 300_000)
	w.part(big, 300_000, 500_000)
	w.finish()
	out := t.TempDir()
	steps := follow(t, w, out)

	want := maps.Clone(h.files)
	delete(want, big)
	want[big+".part-000000000000000"], want[big+".part-000000000300000"] = text[:300_000], text[300_000:500_000]
	files := filepath.Join(out, "files")
	for path, content := range want {
		// Not from readTree, because tar can write the accents of a name in another way.
		if got, err := os.ReadFile(filepath.Join(files, path)); string(got) != content {
			t.Errorf("%q is back with %d bytes, want %d: %v", path, len(got), len(content), err)
		}
	}
	if got := readTree(t, files); len(got) != len(want) {
		t.Errorf("%d files are back, want %d: %q", len(got), len(want), slices.Sorted(maps.Keys(got)))
	}
	// This one is again as it was when it was written. The list has its new date, and the tape the old one.
	dates, back := maps.Clone(h.times), "Docs/back.txt"
	dates[back] = noon.Add(2*time.Hour + 13*time.Second)
	if !slices.ContainsFunc(w.lines(), func(l Line) bool { return l.Path == back && !l.Outdated && l.Modified.Equal(h.times[back]) }) {
		t.Errorf("the list does not have the new date of %s", back)
	}
	for path := range want {
		whole, _, _ := strings.Cut(path, ".part-")
		hasDate(t, filepath.Join(files, path), dates[whole])
	}
	hasDate(t, filepath.Join(out, "one", "whole"), h.times["top.bin"])
	hasDate(t, filepath.Join(out, "one", "packed"), h.times["PS1/Crash/notes.txt"])

	if info, err := os.Stat(filepath.Join(files, "PS1/Crash/notes.txt")); err != nil || info.Mode() != 0o640 {
		t.Errorf("a file from a pack has not got its mode back: %v, %v", info, err)
	}

	one := readTree(t, filepath.Join(out, "one"))
	if one["whole"] != h.files["top.bin"] || one["packed"] != one["PS1/Crash/notes.txt"] || one["packed"] != "12 levels" {
		t.Errorf("step 3 has made %q", slices.Collect(maps.Keys(one)))
	}
	if !strings.Contains(steps["2"], "file,b,") || !strings.Contains(steps["2"], `"top.bin"`) {
		t.Errorf("step 2 finds %q", steps["2"])
	}
	if steps["5"] != "" {
		t.Errorf("step 5 finds something wrong: %s", steps["5"])
	}
	if sum := sha256.Sum256([]byte(text)); strings.Contains(steps["3"], hex.EncodeToString(sum[:])) {
		t.Error("step 3 does not tell that a piece is missing")
	}
	if !strings.Contains(steps["6"], "T001|Games Vol. 1|1|home|ok|") || !strings.Contains(steps["6"], "\ntop.bin|T001|0\n") {
		t.Errorf("step 6 prints %s", steps["6"])
	}

	// The rest of the large file is on another tape, whose README goes on in the same place.
	second := h.newTape()
	second.part(big, 500_000, 900_000)
	second.finish()
	steps = follow(t, second, out)
	if joined := readTree(t, filepath.Join(out, "one"))["joined"]; joined != text {
		t.Errorf("the parts give %d bytes", len(joined))
	}
	hasDate(t, filepath.Join(out, "one", "joined"), h.times[big])
	if sum := sha256.Sum256([]byte(text)); !strings.Contains(steps["3"], hex.EncodeToString(sum[:])) || steps["5"] != "" {
		t.Errorf("step 3 prints %q, and step 5 %q", steps["3"], steps["5"])
	}
	if !strings.Contains(steps["6"], big+"|T001|0\n"+big+"|T002|500000\n") {
		t.Errorf("step 6 does not say where the parts are: %s", steps["6"])
	}
}

// A file that is again as it was before is not written again. So its current version has the smaller number,
// and the README tells to believe the list, which knows it from the next job on that writes to the tape.
func TestReadmeOfAFileThatWasChangedBack(t *testing.T) {
	t.Parallel()
	h := newHousehold(t)
	const plain, packed, second = "a/plain.txt", "a/packed.txt", "_tapeshelf/versions/2/a/plain.txt"
	outdated := func(w *written) map[string]bool {
		is := map[string]bool{}
		for _, l := range w.lines() {
			is[l.Name] = l.Outdated
		}
		return is
	}
	w := h.newTape()
	h.scan(map[string]string{plain: "A", packed: "packed A"})
	w.add(plain)
	w.pack(packed)
	w.finish()
	h.scan(map[string]string{plain: "B", packed: "packed B"})
	w.add(plain)
	w.pack(packed)
	w.finish()
	h.scan(map[string]string{plain: "A", packed: "packed A"})

	// No job has written to the tape since then, and the README says that the list cannot know it.
	if is := outdated(w); !is[plain] || is[second] {
		t.Errorf("before the next job, outdated is %v", is)
	}
	out := t.TempDir()
	follow(t, w, out)
	if got := readTree(t, filepath.Join(out, "files"))[plain]; got != "B" {
		t.Errorf("before the next job, step 4 gives %q, want what the list calls the current version", got)
	}

	h.scan(map[string]string{"b/other.txt": "other"})
	w.add("b/other.txt")
	w.finish()
	if is := outdated(w); is[plain] || !is[second] {
		t.Errorf("after the next job, outdated is %v", is)
	}
	out = t.TempDir()
	steps, _ := try(t, w, out)
	if got := readTree(t, filepath.Join(out, "files"))[plain]; got != "A" {
		t.Errorf("after the next job, step 4 gives %q, want the current version", got)
	}
	// tar takes the packs in their order on the tape. Step 5 finds that, and step 3 gets the file again.
	if steps["5"] != packed+": FAILED\n" {
		t.Errorf("step 5 prints %q", steps["5"])
	}
	if got := readTree(t, filepath.Join(out, "one"))["packed"]; got != "packed A" {
		t.Errorf("step 3 gives %q, want the current version", got)
	}

	text, err := w.tape.ReadFile("_tapeshelf/README.txt")
	h.ok(err)
	said := strings.Join(strings.Fields(string(text)), " ")
	for _, want := range []string{
		"The list of step 2 says which version is the current one, and not the number",
		`The column "outdated" decides which one is the current one, and not the number in a name`,
		"The list is as old as the last job that wrote to this tape",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("the README does not say %q", want)
		}
	}
}

// Step 5 prints nothing when all is well, so it must be seen to print something too.
func TestReadmeFindsDamage(t *testing.T) {
	t.Parallel()
	h := newHousehold(t)
	h.scan(map[string]string{"good.txt": "good", "bad.txt": "bad"})
	w := h.newTape()
	w.add("good.txt", "bad.txt")
	w.finish()
	h.ok(os.WriteFile(filepath.Join(w.tape.FilesDir(), "bad.txt"), []byte("odd"), 0o644))
	steps, _ := try(t, w, t.TempDir())
	if steps["5"] != "bad.txt: FAILED\n" {
		t.Errorf("step 5 prints %q", steps["5"])
	}
}

// What a tape does not have, its README does not explain.
func TestReadmeOfAnEmptyTape(t *testing.T) {
	t.Parallel()
	h := newHousehold(t)
	w := h.newTape()
	_, err := w.describe(t.Context(), w.volume)
	h.ok(err)
	text, err := w.tape.ReadFile("_tapeshelf/README.txt")
	h.ok(err)
	for _, want := range []string{"TAPE T001 - Games Vol. 1", "There are no files on it yet.", "LTO-5 or LTO-6 or LTO-7", "PS1 & PS2 <games>"} {
		if !bytes.Contains(text, []byte(want)) {
			t.Errorf("it does not say %q", want)
		}
	}
	for _, other := range []string{"summary", "exporter", "tar files with many", "have the same content", "more than one version", "in parts", "<no value>", "\n\n\n\n"} {
		if bytes.Contains(text, []byte(other)) {
			t.Errorf("it says %q", other)
		}
	}
	if t.Failed() {
		t.Logf("%s", text)
	}
	follow(t, w, t.TempDir())
}
