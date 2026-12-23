package web

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// chooserFiles is the only place that lets somebody choose folders for a collection. A page
// opens its dialog with routes.ChooseFolders.
const chooserFiles = "pages/collections/"

// secondChooser returns what a source file of this package has of a chooser for folders.
func secondChooser(source string) (found []string) {
	for what, pattern := range map[string]*regexp.Regexp{
		"a tree with boxes":              regexp.MustCompile(`\bui\.Tree\(`),
		"the folders of /storage":        regexp.MustCompile(`\.StorageTree\b`),
		"adding folders to a collection": regexp.MustCompile(`\.AddFolders?\(`),
		"making a collection of folders": regexp.MustCompile(`\.CreateCollection\(`),
	} {
		if pattern.MatchString(source) {
			found = append(found, what)
		}
	}
	for _, field := range regexp.MustCompile(`<(input|select|textarea)\b[^>]*name="folders?"[^>]*>`).FindAllString(source, -1) {
		if !strings.Contains(field, `type="hidden"`) {
			found = append(found, "a field for the folder of a collection")
		}
	}
	return found
}

// TestOneWayToChooseFolders finds a page that asks for the folders of a collection in a way of
// its own.
func TestOneWayToChooseFolders(t *testing.T) {
	uses := 0
	err := filepath.WalkDir("pages", func(path string, d fs.DirEntry, err error) error {
		isSource := strings.HasSuffix(path, ".templ") || strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_templ.go") && !strings.HasSuffix(path, "_test.go")
		if err != nil || d.IsDir() || !isSource {
			return err
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		found := secondChooser(string(source))
		if name, ours := strings.CutPrefix(filepath.ToSlash(path), chooserFiles); ours && (strings.HasPrefix(name, "chooser") || name == "tree.go") {
			uses += len(found)
			return nil
		}
		for _, what := range found {
			t.Errorf("%s has %s. Open the dialog of collections.Chooser with routes.ChooseFolders instead", path, what)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if uses < 4 {
		t.Errorf("the dialog itself has only %d of the things that this test looks for, so it would miss a second one", uses)
	}
}

func TestSecondChooserIsFound(t *testing.T) {
	for source, want := range map[string]int{
		`@ui.Tree("a", "b", "c") {`:                          1,
		`h.app.StorageTree(ctx, "")`:                         1,
		`h.app.AddFolder(ctx, id, f)`:                        1,
		`<input class="mono" name="folder" value={ f }/>`:    1,
		`<input type="checkbox" name="folder" value={ f }/>`: 1,
		`<select name="folders">`:                            1,
		`<input type="hidden" name="folder" value={ f }/>`:   0,
		`@ui.TreeItem(p)`:                                    0,
	} {
		if got := secondChooser(source); len(got) != want {
			t.Errorf("%s: found %q, want %d", source, got, want)
		}
	}
}
