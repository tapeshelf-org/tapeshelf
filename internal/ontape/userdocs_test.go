package ontape

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/ontape/ontapetest"
	"github.com/tapeshelf-org/tapeshelf/test/userdocs"
)

// The page docs/user/without-tapeshelf.md is for somebody who has nothing but a tape. Its commands
// run as they are here, except for the two folders in TAPE and OUT. What cannot run is compared
// with the README of the tape, word for word: the commands that need LTFS or a drive, and those for
// the pieces of a large file, which TestReadme runs with two tapes.
func TestReadingATapeWithoutTapeshelf(t *testing.T) {
	t.Parallel()
	h := newHousehold(t)
	receipt, wedding := "family/documents/receipt-118.txt", "family/videos/wedding.mp4"
	h.scan(map[string]string{receipt: "receipt 118", "family/documents/letter.txt": "a letter", wedding: noise(1, 200_000), "large.img": noise(2, 9000)})
	w := h.newTape()
	w.pack(receipt, "family/documents/letter.txt")
	w.add(wedding)
	w.part("large.img", 0, 5000)
	w.finish()
	dir, out := w.tape.FilesDir(), t.TempDir()
	readme, err := os.ReadFile(filepath.Join(dir, "_tapeshelf", "README.txt"))
	h.ok(err)

	blocks, err := userdocs.Commands("../../docs/user/without-tapeshelf.md")
	h.ok(err)
	byHand := ontapetest.ByHand(t, string(readme)) // test/vm runs them on a drive
	var script strings.Builder
	script.WriteString("set -e\n")
	run, compared := 0, 0
	for _, block := range blocks {
		if strings.HasPrefix(block, "ltfs ") || strings.HasPrefix(block, "umount ") || strings.Contains(block, "one/parts") ||
			slices.Contains(byHand, block) {
			compared++
			for line := range strings.Lines(block) {
				if !strings.Contains(string(readme), strings.TrimSpace(line)) {
					t.Errorf("the README of a tape does not have the command %q", line)
				}
			}
			continue
		}
		run++
		for line := range strings.Lines(block) {
			switch {
			case strings.HasPrefix(line, "TAPE="):
				line = "TAPE=" + quote(dir) + "\n"
			case strings.HasPrefix(line, "OUT="):
				line = "OUT=" + quote(out) + "\n"
			}
			script.WriteString(line)
		}
	}
	if run != 6 || compared != 7 {
		t.Errorf("the page has %d blocks that run and %d that are compared, want 6 and 7", run, compared)
	}
	cmd := exec.CommandContext(t.Context(), "sh")
	cmd.Stdin = strings.NewReader(script.String())
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the commands\n%s\nend with %v and print\n%s", &script, err, output)
	}

	one := readTree(t, filepath.Join(out, "one"))
	if one["wedding.mp4"] != h.files[wedding] || one[receipt] != h.files[receipt] || len(one) != 2 {
		t.Errorf("%d files are back, and not the two of the page", len(one))
	}
	// The line that the page shows, and the checksum that it tells to compare.
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	names := fmt.Sprintf(`,"family/documents/pack-0001.tar",%q,`, receipt)
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "pack,b,") || !strings.Contains(lines[0], names) {
		t.Fatalf("the commands print\n%s", output)
	}
	if sum, _, _ := strings.Cut(lines[1], " "); len(sum) != 64 || !strings.Contains(lines[0], ","+sum+",") {
		t.Errorf("the checksum %q is not that of the manifest", lines[1])
	}
	catalog, err := os.ReadFile(filepath.Join(out, "catalog.db"))
	if err != nil || !strings.HasPrefix(string(catalog), "SQLite format 3\x00") {
		t.Errorf("there is no catalog: %v", err)
	}
}
