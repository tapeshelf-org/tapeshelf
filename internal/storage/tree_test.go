package storage

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/guard"
)

// tree makes files and folders below a new folder. A name that ends with a slash is
// a folder.
func tree(t *testing.T, paths ...string) string {
	t.Helper()
	root := t.TempDir()
	for _, p := range paths {
		full := filepath.Join(root, p)
		must(t, os.MkdirAll(filepath.Dir(full), 0o755))
		if strings.HasSuffix(p, "/") {
			must(t, os.MkdirAll(full, 0o755))
		} else {
			must(t, os.WriteFile(full, []byte(p), 0o644))
		}
	}
	return root
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func namesOf(nodes []Node) []string {
	list := []string{}
	for _, n := range nodes {
		list = append(list, n.Name)
	}
	return list
}

func TestTree(t *testing.T) {
	root := tree(t, "storage/home/ann/a.txt", "storage/home/ann/.cache/x", "storage/games/retro games/x", "storage/Zoo/", "storage/readme.txt")
	storage := filepath.Join(root, "storage")
	f := New(Config{Root: storage})
	for folder, want := range map[string][]string{
		"":                           {"Zoo", "games", "home"},
		storage:                      {"Zoo", "games", "home"},
		storage + "/":                {"Zoo", "games", "home"},
		storage + "//home/./ann/":    {".cache"},
		storage + "/games":           {"retro games"},
		storage + "/home/ann/.cache": {},
	} {
		nodes, err := f.Tree(t.Context(), folder, nil)
		if err != nil || !reflect.DeepEqual(namesOf(nodes), want) {
			t.Errorf("Tree(%q) = %q, %v, want %q", folder, namesOf(nodes), err, want)
		}
		for _, n := range nodes {
			if n.Path != filepath.Join(storage, n.Path[len(storage):]) || filepath.Base(n.Path) != n.Name {
				t.Errorf("Tree(%q) has the path %q for %s", folder, n.Path, n.Name)
			}
			if n.Totals != nil || n.Collection != "" || n.CollectionsInside != nil {
				t.Errorf("Tree(%q) claims to know %+v", folder, n.Facts)
			}
		}
	}
}

func TestTreeHasWhatTheCatalogKnows(t *testing.T) {
	root := tree(t, "home/ann/", "home/bob/")
	f := New(Config{Root: root})
	ann := Facts{Totals: &Totals{Bytes: 38e9, Files: 412}, Collection: "family-archive"}
	var asked []string
	known := func(_ context.Context, folder string, _ []string) (map[string]Facts, error) {
		asked = append(asked, folder)
		return map[string]Facts{"ann": ann, "gone": {Collection: "ps5"}}, nil
	}
	nodes, err := f.Tree(t.Context(), root+"/home", known)
	want := []Node{{"ann", root + "/home/ann", ann}, {"bob", root + "/home/bob", Facts{}}}
	if err != nil || !reflect.DeepEqual(nodes, want) {
		t.Errorf("Tree = %+v, %v", nodes, err)
	}
	if _, err := f.Tree(t.Context(), "", known); err != nil || !slices.Equal(asked, []string{"home", ""}) {
		t.Errorf("the catalog was asked for %q, %v", asked, err)
	}
	broken := errors.New("disk I/O error")
	if _, err := f.Tree(t.Context(), "", func(context.Context, string, []string) (map[string]Facts, error) { return nil, broken }); !errors.Is(err, broken) {
		t.Errorf("Tree = %v, want the error of the catalog", err)
	}
}

// Nothing outside the storage folder can be listed, and the errors say nothing about
// what is there.
func TestTreeStaysInside(t *testing.T) {
	root := tree(t, "storage/home/ann/", "storage/file", "secret/inside/", "storage-old/inside/")
	storage := filepath.Join(root, "storage")
	for link, to := range map[string]string{
		"absolute": root + "/secret", "relative": "../secret", "home/up": "../../secret", "inside": "home", "loop": "loop", "root": "/",
	} {
		must(t, os.Symlink(to, filepath.Join(storage, link)))
	}
	must(t, syscall.Mkfifo(filepath.Join(storage, "pipe"), 0o600))
	f := New(Config{Root: storage})

	if nodes, err := f.Tree(t.Context(), "", nil); err != nil || !slices.Equal(namesOf(nodes), []string{"home"}) {
		t.Errorf("the storage folder has %q, %v, want only the real folder", namesOf(nodes), err)
	}
	for _, tt := range []struct {
		path string
		code fault.Code
	}{
		{"/", fault.BadRequest}, {"/etc", fault.BadRequest}, {root, fault.BadRequest}, {root + "/secret", fault.BadRequest},
		{storage + "-old", fault.BadRequest}, {"home", fault.BadRequest}, {".", fault.BadRequest}, {"..", fault.BadRequest},
		{storage + "/..", fault.BadRequest}, {storage + "/../secret", fault.BadRequest}, {storage + "/home/../../secret", fault.BadRequest},
		{storage + "/home/..", fault.BadRequest}, {"/../" + storage, fault.BadRequest}, {storage + "/home\x00/ann", fault.BadRequest},
		{storage + "/absolute", fault.NotFound}, {storage + "/relative", fault.NotFound}, {storage + "/relative/inside", fault.NotFound},
		{storage + "/home/up", fault.NotFound}, {storage + "/inside", fault.NotFound}, {storage + "/inside/ann", fault.NotFound},
		{storage + "/loop", fault.NotFound}, {storage + "/root", fault.NotFound}, {storage + "/root/etc", fault.NotFound},
		{storage + "/file", fault.NotFound}, {storage + "/file/x", fault.NotFound}, {storage + "/pipe", fault.NotFound}, {storage + "/none", fault.NotFound},
		{storage + "/" + strings.Repeat("a", 5000), fault.NotFound},
	} {
		nodes, err := f.Tree(t.Context(), tt.path, nil)
		problem, isFault := errors.AsType[*fault.Error](err)
		if !isFault || problem.Code != tt.code || nodes != nil {
			t.Errorf("Tree(%.80q) = %q, %v, want %s", tt.path, namesOf(nodes), err, tt.code)
		} else if strings.Contains(strings.ReplaceAll(problem.Message, tt.path, ""), "secret") {
			t.Errorf("Tree(%.80q) says where a link leads: %s", tt.path, problem.Message)
		}
	}
}

// openFolder is safe without the check in Tree before it.
func TestOpenFolderNeverGoesUp(t *testing.T) {
	root := tree(t, "storage/home/", "secret/")
	for _, rel := range []string{"..", "../secret", "home/..", "home/../../secret", ".", "home//", "/", "/etc"} {
		if f, err := openFolder(root+"/storage", rel); err == nil {
			f.Close()
			t.Errorf("openFolder(%q) is %s, want an error", rel, f.Name())
		}
	}
}

// While one goroutine exchanges a folder and a link to the outside all the time,
// others list it. They get the real folder or an error, but never what is outside.
func TestExchangedLinkNeverLeadsOutside(t *testing.T) {
	root := tree(t, "storage/a/real/deep/", "secret/stolen/real/", "secret/real/stolen/")
	storage := filepath.Join(root, "storage")
	must(t, os.Symlink(root+"/secret", storage+"/link"))
	must(t, os.Symlink(root+"/secret/stolen", storage+"/link2"))

	ctx, stop := context.WithCancel(t.Context())
	var exchange sync.WaitGroup
	exchange.Go(func() {
		for i := 0; ctx.Err() == nil; i++ {
			link := storage + []string{"/link", "/link2"}[i%2]
			for _, step := range [][2]string{{storage + "/a", storage + "/away"}, {link, storage + "/a"}, {storage + "/a", link}, {storage + "/away", storage + "/a"}} {
				if err := os.Rename(step[0], step[1]); err != nil {
					t.Error(err)
					return
				}
			}
		}
	})
	results := map[string]int{}
	for range 5000 {
		for _, rel := range []string{"a", "a/real"} {
			list, err := names(ctx, storage, rel, func(fs.DirEntry) bool { return true })
			if err != nil {
				results["error"]++
				continue
			}
			for _, name := range list {
				results[name]++
			}
		}
	}
	stop()
	exchange.Wait()
	if results["stolen"] > 0 {
		t.Errorf("the outside was listed: %v", results)
	}
	if results["real"] == 0 || results["deep"] == 0 || results["error"] == 0 {
		t.Errorf("the exchange was not noticed at all, so this test proves nothing: %v", results)
	}
}

func TestStorageFolderMayBeALink(t *testing.T) {
	root := tree(t, "disk/games/")
	must(t, os.Symlink(root+"/disk", root+"/storage"))
	f := New(Config{Root: root + "/storage"})
	nodes, err := f.Tree(t.Context(), "", nil)
	if err != nil || len(nodes) != 1 || nodes[0].Path != root+"/storage/games" {
		t.Errorf("Tree = %+v, %v", nodes, err)
	}
}

func TestTreeWithoutAStorageFolder(t *testing.T) {
	_, err := New(Config{Root: t.TempDir() + "/none"}).Tree(t.Context(), "", nil)
	if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != fault.NotFound {
		t.Errorf("Tree = %v, want not_found", err)
	}
}

func TestErrorsOfFolders(t *testing.T) {
	for _, tt := range []struct {
		err     error
		code    fault.Code
		message string
	}{
		{&fs.PathError{Err: syscall.EACCES}, fault.SourceUnreachable, "not allowed to open /storage/a"},
		{syscall.ESTALE, fault.SourceUnreachable, "/storage/a cannot be read"},
		{guard.ErrNoAnswer, fault.SourceUnreachable, "/storage/a does not answer"},
	} {
		f, _ := errors.AsType[*fault.Error](explain("/storage/a", tt.err))
		if f == nil || f.Code != tt.code || !strings.Contains(f.Message, tt.message) || !errors.Is(f.Cause, tt.err) {
			t.Errorf("explain(%v) = %+v", tt.err, f)
		}
	}
}

func TestFind(t *testing.T) {
	root := tree(t, "storage/home/ann/a.txt", "secret/")
	storage := filepath.Join(root, "storage")
	must(t, os.Symlink(filepath.Join(storage, "home"), filepath.Join(storage, "link")))
	f := New(Config{Root: storage})
	for folder, want := range map[string]string{"/home": "home", "/home/ann/": "home/ann", "//home/./ann": "home/ann"} {
		if got, err := f.Find(t.Context(), storage+folder); err != nil || got != want {
			t.Errorf("Find(%q) = %q, %v, want %q", folder, got, err, want)
		}
	}
	for folder, want := range map[string]fault.Code{
		"": fault.BadRequest, storage: fault.BadRequest, storage + "/": fault.BadRequest, storage + "/../secret": fault.BadRequest, "home": fault.BadRequest,
		storage + "/none": fault.NotFound, storage + "/home/ann/a.txt": fault.NotFound, storage + "/link": fault.NotFound, storage + "/link/ann": fault.NotFound,
	} {
		if _, err := f.Find(t.Context(), folder); codeOf(err) != want {
			t.Errorf("Find(%q) = %v, want %s", folder, err, want)
		}
	}
	if got, err := f.Relative(storage + "/none/at/all/"); err != nil || got != "none/at/all" {
		t.Errorf("Relative = %q, %v", got, err)
	}
}

func codeOf(err error) fault.Code {
	if f, ok := errors.AsType[*fault.Error](err); ok {
		return f.Code
	}
	return ""
}

func TestKindsOfFolders(t *testing.T) {
	n := newNAS(table{
		{id: 1, root: "/", path: "/", filesystem: "ext4"},
		{id: 2, parent: 1, root: "/", path: "/storage/games", filesystem: "nfs4"},
		{id: 3, parent: 2, root: "/", path: "/storage/games/cloud", filesystem: "fuse.rclone"},
	})
	got, err := n.Kinds(t.Context(), []string{"home", "games", "games/retro", "games/cloud/x", "games2"})
	if want := []Kind{Local, Network, Network, Cloud, Local}; err != nil || !slices.Equal(got, want) {
		t.Errorf("Kinds = %v, %v, want %v", got, err, want)
	}
}
