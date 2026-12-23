package collection_test

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// Three homes with invented names. What tapeshelf suggests for them is what docs/product.md,
// "Suggestions", promises: a folder that people have made is one collection.

var (
	years  = []int{500, 800, 1500}
	always = []int{20, 200, 400, 900, 1500}
	works  = []int{5, 30, 80, 700}
	comes  = []int{5, 20, 45, 80}
)

// tenShares is a NAS on which somebody has sorted 9 TB for years.
var tenShares = sync.OnceValue(func() []catalog.FolderStats {
	files := []collection.Some{
		// 21 folders of games, one of them with very many old files.
		collection.Several("play/oldies/new*.txt", 5, kb, 20),
		collection.Several("play/system01/*.iso", 700, 1200*mb, years...),
		collection.Several("play/system02/*.iso", 500, 900*mb, always...),
		collection.Several("play/system03/*.rom", 60_000, 2*mb, years...),
		collection.Several("play/system04/*.rom", 40_000, 200*kb, years...),
		// The database of a program with the covers of the games.
		collection.Several("play/catalogue/covers/*.jpg", 15_000, 300*kb, always...),
		collection.Several("play/catalogue/covers/*.png", 9_000, 2*mb, always...),
		collection.Several("play/catalogue/db/*.db", 5, 2*gb, 5),
		// Series next to films, music and films for children.
		collection.Several("watch/films/all/*.mkv", 280, 4*gb, always...),
		collection.Several("watch/films/all/*.jpg", 280, 300*kb, always...),
		collection.Several("watch/cartoons/*.mkv", 180, 400*mb, years...),
		collection.Several("watch/spoken/all/*.mp3", 9_000, 9*mb, always...),
		collection.Several("watch/for children/series/*.mkv", 100, 500*mb, years...),
		// Of the backups of other computers, new ones come all the time, and old ones go.
		collection.Several("backups/dump/*.zst", 472, 3_240_000_000, 1, 3, 6, 9, 12, 18, 24, 50, 80, 130, 300),
		// Photo shoots by date, and a folder with what people have ordered.
		collection.Several("atelier/just in/*.nef", 3_000, 30*mb, 10, 20),
		collection.Several("atelier/\uf021design/\uf021templates/*.psd", 700, 170*mb, always...),
		collection.Several("atelier/\uf021design/orders/*.psd", 1_600, 130*mb, 60, 200, 300),
		collection.Several("atelier/\uf021design/orders/*.txt", 24_000, 20*kb, 60, 200, 300),
		collection.Several("keepsakes/lessons/*.mp4", 900, 100*mb, always...),
		collection.Several("keepsakes/relatives/tapes/*.avi", 300, 550*mb, 200, 300),
		collection.Several("keepsakes/relatives/prints/*.jpg", 1_500, 1_600*kb, years...),
		collection.Several("keepsakes/leaflets/*.pdf", 14_000, 300*kb, 100, 200, 500),
		collection.Several("pictures/library/*.nef", 5_000, 25*mb, always...),
		collection.Several("pictures/library/*.heic", 2_300, 10*mb, always...),
		collection.Several("pictures/library/*.xmp", 300, 4*kb, always...),
		// The small ones.
		collection.Several("installers/all/*.exe", 2_683, 10_800_000, 5, 20, 40, 60, 70, 80, 85, 700),
		collection.Several("museum/machines/all/*.adf", 2_697, 1_150_000, 100, 200, 300, 500),
		collection.Several("gallery/*.bin", 68, 29*mb, 40, 100, 200),
		collection.Several("letters/*.pdf", 2_190, 122*kb, 40, 100, 200),
	}
	for i := range int64(40) {
		files = append(files, collection.Several(fmt.Sprintf("play/oldies/disks%02d/*.img", i), 3_600, 10_600_000, years...))
	}
	for i := range int64(16) {
		files = append(files, collection.Several(fmt.Sprintf("play/system%02d/*.iso", 5+i), 30, (i+1)*300*mb, always...))
	}
	for i := range int64(8) {
		name := fmt.Sprintf("watch/series/Made-up Series %d (1999) Season 1-9 S01-S09 (1080p BluRay x265 10bit AAC 5.1)/*.mkv", i)
		files = append(files, collection.Several(name, 200, (i+2)*100*mb, years...))
	}
	for i := range 36 {
		folder := fmt.Sprintf("atelier/shoots/2026-%02d-%02d", i/3+1, i%3*9+1)
		age := 380 - 10*i
		files = append(files, collection.Several(folder+"/*.nef", 260, 28*mb, age), collection.Several(folder+"/*.jpg", 260, 3*mb, age))
	}
	return collection.StatsOf(files...)
})

// oneShare has everything in a single folder of the NAS.
func oneShare() []catalog.FolderStats {
	return collection.StatsOf(
		collection.Several("volume/films/*.mkv", 300, 5*gb, always...),
		collection.Several("volume/music/all/*.flac", 9_000, 30*mb, years...),
		collection.Several("volume/pictures/all/*.jpg", 20_000, 5*mb, always...),
		collection.Several("volume/work/texts/*.odt", 4_000, 300*kb, works...),
		collection.Several("volume/downloads/*.zip", 300, 200*mb, comes...),
		collection.Several("volume/readme.txt", 1, kb, 400),
	)
}

// threeFolders is all that a small home has.
func threeFolders() []catalog.FolderStats {
	return collection.StatsOf(
		collection.Several("papers/*.odt", 800, 200*kb, works...),
		collection.Several("photos/all/*.jpg", 8_000, 4*mb, always...),
		collection.Several("music/all/*.mp3", 2_000, 8*mb, years...),
	)
}

func (l *library) listed() string {
	var lines []string
	for _, n := range l.suggestions().New {
		line := fmt.Sprintf("%s (%s, %s) %d GB:", n.Name, n.Kind, n.Reason, n.Facts.Bytes/1e9)
		for _, f := range n.Folders {
			line += " " + strings.TrimPrefix(f, l.storage+"/")
		}
		for _, a := range n.Apart {
			line += fmt.Sprintf(", apart %s %d GB %s", strings.TrimPrefix(a.Path, l.storage+"/"), a.Bytes/1e9, a.Kind)
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func (l *library) wantListed(when, want string) {
	l.t.Helper()
	if got := l.listed(); got != want {
		l.t.Errorf("%s, there is\n%s\nwant\n%s", when, got, want)
	}
}

func TestHomes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		home []catalog.FolderStats
		want string
		no   string // what is not suggested
	}{
		{"ten shares", tenShares(), `Play (archive, partly_changing) 4330 GB: play
Watch (archive, partly_changing) 2255 GB: watch
Backups (archive, replaced) 1529 GB: backups
Atelier (archive, unclear) 742 GB: atelier, apart atelier/shoots 304 GB photos
Shoots (photos, pictures) 304 GB: atelier/shoots
Keepsakes (archive, partly_changing) 274 GB: keepsakes
Pictures (photos, pictures) 155 GB: pictures
Installers (snapshot, often_changed) 28 GB: installers
Museum, gallery & letters (archive, small_folders) 5 GB: museum gallery letters`, ""},
		{"one share that wraps everything", oneShare(), `Films (archive, growing_items) 1500 GB: volume/films
Music (archive, quiet) 283 GB: volume/music
Pictures (photos, pictures) 104 GB: volume/pictures
Work (snapshot, often_changed) 1 GB: volume/work`, "volume mixed none, volume/downloads short_lived leave_out"},
		{"three folders", threeFolders(), `Photos (photos, pictures) 33 GB: photos
Music (archive, quiet) 16 GB: music
Papers (snapshot, often_changed) 0 GB: papers`, ""},
		// The library of the mockups.
		{"the sample data", collection.StatsOf(
			collection.Several("games/ps5/*/game.pkg", 108, 38*gb, always...), collection.Several("games/ps4/*/game.pkg", 341, 8500*mb, always...),
			collection.Several("games/retro/all/*.rom", 420_000, 5*mb, years...), collection.Several("photos/all/*.nef", 98_000, 30*mb, always...),
			collection.Several("projects/work/*.c", 30_000, 10*mb, works...), collection.Several("docs/all/*.odt", 6_000, 2*mb, works...),
		), `Games (archive, quiet) 9345 GB: games
Photos (photos, pictures) 3082 GB: photos
Projects (snapshot, often_changed) 314 GB: projects
Docs (snapshot, often_changed) 12 GB: docs`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			l := newLibrary(t)
			l.seen(c.home)
			l.wantListed("after the scan", c.want)
			var no []string
			for _, f := range l.suggestions().Folders {
				if f.Suggestion == "" {
					no = append(no, fmt.Sprintf("%s %s %s", strings.TrimPrefix(f.Path, l.storage+"/"), f.Reason, f.Action))
				}
			}
			if got := strings.Join(no, ", "); got != c.no {
				t.Errorf("not suggested: %s, want %s", got, c.no)
			}
		})
	}
}

// Every suggestion can be accepted, in any order, until every folder has a place.
func TestAcceptEverything(t *testing.T) {
	t.Parallel()
	for name, home := range map[string][]catalog.FolderStats{"ten shares": tenShares(), "one share": oneShare(), "three folders": threeFolders()} {
		for _, last := range []bool{false, true} {
			t.Run(fmt.Sprint(name, " from the end ", last), func(t *testing.T) {
				t.Parallel()
				l := newLibrary(t)
				l.seen(home)
				for _, f := range home {
					l.must(os.MkdirAll(l.path(f.Path), 0o755))
				}
				for n := 0; ; n++ {
					s := l.suggestions()
					if len(s.New) == 0 {
						break
					}
					if n > 20 {
						t.Fatalf("there is no end: %s", l.listed())
					}
					one := s.New[0]
					if last {
						one = s.New[len(s.New)-1]
					}
					if c, _ := l.accept(one.ID); c.Name != one.Name || len(c.Folders) != len(one.Folders) {
						t.Errorf("%+v became %+v", one, c)
					}
				}
				for _, f := range l.suggestions().Folders {
					if f.Action == collection.GuessNew || f.Reason == collection.NotScanned {
						t.Errorf("%s is left: %s", f.Path, f.Reason)
					}
				}
			})
		}
	}
}

// An atelier has a folder of photos that is large enough for a collection of its own.
func TestAFolderApart(t *testing.T) {
	t.Parallel()
	atelier := func(t *testing.T) *library {
		l := newLibrary(t, "atelier/shoots/a", "atelier/orders", "atelier/scratch")
		l.seen(collection.StatsOf(
			collection.Several("atelier/shoots/a/*.nef", 9_000, 30*mb, always...), collection.Several("atelier/shoots/b/*.nef", 9_000, 30*mb, always...),
			collection.Several("atelier/orders/*.psd", 12_000, 30*mb, 60, 200, 300), collection.Several("atelier/scratch/*.mov", 90, 4*gb, comes...),
			collection.Several("other/*.bin", 50, 5*gb, years...),
		))
		return l
	}
	const (
		shoots  = "Shoots (photos, pictures) 566 GB: atelier/shoots"
		other   = "\nOther (archive, quiet) 250 GB: other"
		scratch = ", apart atelier/scratch 360 GB "
		both    = "Atelier (archive, partly_changing) 1303 GB: atelier" + scratch + ", apart atelier/shoots 566 GB photos\n" + shoots + other
	)
	id := func(l *library, name string) string {
		for _, n := range l.suggestions().New {
			if n.Name == name {
				return n.ID
			}
		}
		l.t.Fatalf("there is no %s: %s", name, l.listed())
		return ""
	}
	folders := func(l *library) string {
		all, err := l.List(l.t.Context())
		l.must(err)
		var text []string
		for _, c := range all {
			for _, f := range c.Folders {
				text = append(text, c.Name+"="+strings.TrimPrefix(f.Path, l.storage+"/"))
			}
		}
		slices.Sort(text)
		return strings.Join(text, " ")
	}

	// First the folder inside: then the other one is what is left.
	l := atelier(t)
	l.wantListed("at first", both)
	inner := id(l, "Shoots")
	l.accept(inner)
	l.wantListed("without the shoots", "Atelier (archive, unclear) 737 GB: atelier"+scratch+other)
	outer := id(l, "Atelier")
	l.accept(outer)
	l.wantListed("then", strings.TrimPrefix(other, "\n"))
	if got := folders(l); got != "Atelier=atelier Shoots=atelier/shoots" {
		t.Errorf("the collections have %s", got)
	}

	// First the one around it, which has everything until somebody takes the other one.
	l = atelier(t)
	outer = id(l, "Atelier")
	l.accept(outer)
	l.wantListed("with the atelier", shoots+other)
	inner = id(l, "Shoots")
	l.accept(inner)
	if got := folders(l); got != "Atelier=atelier Shoots=atelier/shoots" {
		t.Errorf("the collections have %s", got)
	}
	// Each can be undone alone.
	l.must(l.UndoSuggestion(t.Context(), outer))
	l.must(l.UndoSuggestion(t.Context(), inner))
	l.wantListed("after both are undone", both)

	// Who has made the collection without a suggestion has decided about all of it.
	l = atelier(t)
	l.create("Mine", collection.Archive, "atelier")
	l.wantListed("with a collection of the user", strings.TrimPrefix(other, "\n"))

	// What somebody has taken out does not count for the rest.
	l = atelier(t)
	l.create("Orders", collection.Archive, "atelier/orders")
	if _, err := l.SetExclusions(t.Context(), []string{l.path("atelier/scratch")}); err != nil {
		t.Fatal(err)
	}
	l.wantListed("with a part of the atelier in a collection", "Atelier (photos, pictures) 566 GB: atelier"+other)
	want := `Atelier (photos, pictures): atelier
Other (archive, quiet): other
atelier/shoots is pictures: create photos in Atelier
other is quiet: create archive in Other
atelier is pictures: create photos in Atelier`
	if got := l.summary(); got != want {
		t.Errorf("then there are\n%s\nwant\n%s", got, want)
	}
}

// A folder wraps the others only if they say more than all of it together.
func TestWhatOnlyWraps(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		files []collection.Some
		want  string
	}{
		{"photos of many years", []collection.Some{collection.Several("all/2019/*.nef", 9_000, 30*mb, years...), collection.Several("all/2020/*.nef", 9_000, 30*mb, always...)}, "Photos=all"},
		{"many films", []collection.Some{collection.Several("all/*/film.mkv", 300, 5*gb, years...)}, "Archive=all"},
		{"two large folders", []collection.Some{collection.Several("all/a/*.iso", 100, 5*gb, years...), collection.Several("all/b/*.iso", 100, 4*gb, years...), collection.Several("all/c/*.iso", 100, 10*mb, years...)}, "Archive=all/a Archive=all/b Archive=all/c"},
		{"two large folders beside another share", []collection.Some{collection.Several("all/a/*.iso", 100, 5*gb, years...), collection.Several("all/b/*.iso", 100, 4*gb, years...), collection.Several("c/*.iso", 100, 10*mb, years...)}, "Archive=all Archive=c"},
		{"two folders deep", []collection.Some{collection.Several("nas/all/a/*.iso", 100, 5*gb, years...), collection.Several("nas/all/b/*.iso", 100, 4*gb, years...)}, "Archive=nas/all/a Archive=nas/all/b"},
		{"a share with one folder, which has everything", []collection.Some{collection.Several("nas/all/a/*.iso", 100, gb, years...), collection.Several("nas/all/b/*.jpg", 100, 3*mb, years...), collection.Several("c/*.jpg", 100, 4*mb, years...)}, "Archive=nas/all/a Photos=c+nas/all/b"},
		{"a share with one folder, which has two large ones", []collection.Some{collection.Several("nas/all/a/*.iso", 100, 5*gb, years...), collection.Several("nas/all/b/*.iso", 100, 4*gb, years...), collection.Several("c/*.jpg", 100, 4*mb, years...)}, "Archive=nas Photos=c"},
		{"a share with one folder of one kind", []collection.Some{collection.Several("nas/all/*/a.iso", 100, gb, years...), collection.Several("c/*.jpg", 100, 4*mb, years...)}, "Archive=nas Photos=c"},
	} {
		l := newLibrary(t)
		l.seen(collection.StatsOf(c.files...))
		var got []string
		for _, n := range l.suggestions().New {
			var folders []string
			for _, f := range n.Folders {
				folders = append(folders, strings.TrimPrefix(f, l.storage+"/"))
			}
			got = append(got, strings.ToUpper(string(n.Kind[:1]))+string(n.Kind[1:])+"="+strings.Join(folders, "+"))
		}
		if text := strings.Join(got, " "); text != c.want {
			t.Errorf("%s: %s, want %s", c.name, text, c.want)
		}
	}
}

// Somebody has accepted a suggestion before tapeshelf went by the folders at the top: with
// folders of several shares, and with a reason that says nothing now.
func TestAcceptedBefore(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "watch/series/one", "keepsakes/tapes")
	l.seen(collection.StatsOf(collection.Several("watch/series/one/*.mkv", 100, gb, years...), collection.Several("watch/films/*.mkv", 100, 4*gb, years...), collection.Several("keepsakes/tapes/*.avi", 100, gb, years...)))
	c := l.create("One, tapes & more", collection.Archive, "watch/series/one", "keepsakes/tapes")
	const id = "0011223344556677"
	l.must(l.store.WriteTx(t.Context(), func(q *gen.Queries) error {
		var row int64
		all, err := catalog.In(t.Context(), q).Collections()
		if err != nil {
			return err
		}
		for _, r := range all {
			if r.Slug == c.ID {
				row = r.ID
			}
		}
		return catalog.In(t.Context(), q).Accept(catalog.Accepted{Collection: row, Suggestion: id, Details: `{"reason":"small_folders","facts":{"files":200,"bytes":200},"folders":["keepsakes/tapes","watch/series/one"]}`})
	}))
	s := l.suggestions()
	if len(s.Accepted) != 1 || !s.Accepted[0].CanUndo || s.Accepted[0].Reason != collection.SmallFolders || len(s.Accepted[0].Folders) != 2 {
		t.Fatalf("accepted are %+v", s.Accepted)
	}
	l.wantListed("beside it", "Watch (archive, quiet) 400 GB: watch")
	l.must(l.UndoSuggestion(t.Context(), id))
	l.wantListed("after undo", "Watch (archive, quiet) 500 GB: watch\nKeepsakes (archive, quiet) 100 GB: keepsakes")
}
