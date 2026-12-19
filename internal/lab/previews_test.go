package lab

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/preview/previewtest"
)

func TestPreviews(t *testing.T) {
	previewtest.Need(t)
	path := os.Getenv("PATH")
	f := newFakeLab(t)
	t.Setenv("PATH", path) // the real programs
	source := filepath.Join(t.TempDir(), "private name")
	if err := os.MkdirAll(filepath.Join(source, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	photo := previewtest.Photo{Width: 300, Height: 200}
	files := map[string][]byte{
		"a.jpg": photo.JPEG(), "b.JPEG": photo.JPEG(), "sub/c.jpg": photo.JPEG(), "raw.nef": photo.NEF(), "v.mp4": previewtest.Camera,
		"broken.jpg": []byte("nothing"), "notes.txt": []byte("no photo"),
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(source, name), content, 0o400); err != nil {
			t.Fatal(err)
		}
	}
	// Not in a bubble, where no time would pass.
	dir := filepath.Join(t.TempDir(), "report")
	err := f.run(t.Context(), []string{"previews", "--source", source, "--sizes", "96", "--workers", "1,2", "--files", "4", "--report", dir})
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(dir, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report struct{ Results previewResults }
	if err := json.Unmarshal(content, &report); err != nil {
		t.Fatal(err)
	}
	got := report.Results
	if got.Found["jpg"] != 4 || got.Found["nef"] != 1 || got.Found["mp4"] != 1 || len(got.Found) != 3 {
		t.Errorf("found %v", got.Found)
	}
	if len(got.Cases) != 6 {
		t.Fatalf("there are %d cases, want 3 types with 1 and 2 workers", len(got.Cases))
	}
	for i, c := range got.Cases {
		if c.Workers != 1+i%2 || c.Px != 96 || c.PerSecond <= 0 || c.Cores <= 0 || c.LargestProgram < 1<<20 || c.PreviewBytes < 200 || c.Bytes == 0 {
			t.Errorf("case %d: %+v", i+1, c)
		}
		if wanted := (i == 0 || i == 1); wanted != (c.Files == 4) || wanted != (len(c.Failed) == 1) || (c.UsedBefore == 0) != (i%2 == 0) {
			t.Errorf("case %d: %+v", i+1, c)
		}
	}
	for _, name := range []string{"report.json", "summary.txt", "previews.csv"} {
		if text, err := os.ReadFile(filepath.Join(dir, name)); err != nil || strings.Contains(string(text), "private") || !strings.Contains(string(text), "nef") {
			t.Errorf("%s names a folder of the user or has no result: %s, %v", name, text, err)
		}
	}
	for name, want := range files {
		if content, err := os.ReadFile(filepath.Join(source, name)); err != nil || string(content) != string(want) {
			t.Errorf("%s was changed, %v", name, err)
		}
	}
}
