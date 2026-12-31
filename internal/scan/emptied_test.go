package scan

import (
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// loseTape does what the registry does when the user says that the tape of archive is
// lost.
func (r *rig) loseTape() {
	r.t.Helper()
	ctx := r.t.Context()
	r.must(r.store.WriteTx(ctx, func(q *gen.Queries) error {
		tapes, err := q.ListTapes(ctx)
		if err != nil {
			return err
		}
		t := tapes[0]
		return errors.Join(
			q.SetTape(ctx, gen.SetTapeParams{ID: t.ID, Copy: t.Copy, WrittenAt: t.WrittenAt, Condition: string(library.Lost), Version: t.Version}),
			catalog.In(ctx, q).SetReadable(r.tape, false),
		)
	}))
}

// wantEmptied compares the folders that a scan found emptied, such as "/storage/a 2/6"
// for 2 files with 6 bytes.
func (r *rig) wantEmptied(s Status, want ...string) {
	r.t.Helper()
	var got []string
	for _, e := range s.Emptied {
		got = append(got, fmt.Sprintf("%s %d/%d", e.Path, e.Files, e.Bytes))
	}
	if !slices.Equal(got, want) {
		r.t.Errorf("emptied are %q, want %q", got, want)
	}
}

// question returns what the user can confirm about the only problem of a scan, and
// compares the number of files, and of those that are on no tape.
func (r *rig) question(s Status, files, notOnTape int64) Deletion {
	r.t.Helper()
	if len(s.Problems) != 1 || s.Problems[0].Deletion == nil {
		r.t.Fatalf("the problems are %+v, want one that can be confirmed", s.Problems)
	}
	p := s.Problems[0]
	if p.Deletion.Files != files || p.Deletion.NotOnTape.Files != notOnTape {
		r.t.Errorf("the question is about %+v, want %d files, %d of them on no tape", *p.Deletion, files, notOnTape)
	}
	if want := fmt.Sprintf(" %d of its %d files, with %d bytes, ", notOnTape, files, p.Deletion.NotOnTape.Bytes); !strings.Contains(p.Message, want) {
		r.t.Errorf("the message is %q, want %q in it", p.Message, want)
	}
	return *p.Deletion
}

// confirm says that the files of the only problem of a scan were deleted, and returns
// what the scan after that says.
func (r *rig) confirm(s Status) Status {
	r.t.Helper()
	began, err := r.ConfirmDeleted(r.t.Context(), s.Problems[0].Path, s.Problems[0].Deletion.Version)
	r.must(err)
	if began.State == Idle {
		r.t.Errorf("no scan has begun: %+v", began)
	}
	settle()
	return r.now()
}

// wantRefused expects that the files of the only problem of a scan do not count as
// deleted, and that no scan begins.
func (r *rig) wantRefused(s Status, code fault.Code) {
	r.t.Helper()
	before := r.now()
	_, err := r.ConfirmDeleted(r.t.Context(), s.Problems[0].Path, s.Problems[0].Deletion.Version)
	if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != code {
		r.t.Errorf("the answer is %v, want %s", err, code)
	}
	settle()
	if after := r.now(); !reflect.DeepEqual(after, before) {
		r.t.Errorf("the status was %+v and is %+v", before, after)
	}
}

// Everything in a folder is on tape, and then nothing is left of it. Whether the user
// has deleted it or the server has lost its disk, it must do no harm. So the test goes
// on with the same files back, after a night or after a month.
func TestAnEmptiedFolder(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		kind string
		// at is where the files are, below a.
		at    string
		mount bool // at is a share
		empty func(r *rig)
		want  string // the folder in the report
	}{
		"an ordinary folder": {"archive", "", false, func(r *rig) { r.remove("a/x", "a/sub") }, "/storage/a"},
		"the folder is gone": {"archive", "", false, func(r *rig) { r.remove("a") }, "/storage/a"},
		"only empty folders": {"archive", "", false, func(r *rig) { r.remove("a/x", "a/sub/y") }, "/storage/a"},
		"a share inside":     {"archive", "share/", true, func(r *rig) { r.remove("a/share/x", "a/share/sub") }, "/storage/a/share"},
		"a snapshot":         {"snapshot", "", false, func(r *rig) { r.remove("a/x", "a/sub") }, "/storage/a"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, func(r *rig) {
				ctx := r.t.Context()
				r.must(r.store.WriteTx(ctx, func(q *gen.Queries) error {
					tx := catalog.In(ctx, q)
					all, err := tx.Collections()
					if err != nil {
						return err
					}
					all[0].Kind = c.kind
					return tx.Set(all[0])
				}))
				if c.mount {
					r.mount("a/share", "server:/share", storage.Network)
					r.write("a/stays=here")
				}
				x, y := "a/"+c.at+"x", "a/"+c.at+"sub/y"
				r.write(x+"=one", y+"=three")
				r.scan()
				r.archive(x, y)
				if c.mount {
					r.archive("a/stays")
				}
				time.Sleep(time.Second)
				r.tapeWritten()
				time.Sleep(time.Minute)

				for _, away := range []time.Duration{24 * time.Hour, 30 * 24 * time.Hour} {
					c.empty(r)
					s := r.scan()
					r.wantProblems(s)
					r.wantEmptied(s, c.want+" 2/8")
					r.wantChanges(s, catalog.Changes{Gone: 2})
					if got, want := r.changes(), fmt.Sprintf("deleted %s saved, deleted %s saved", x, y); got != want {
						t.Errorf("the changes are %s, want %s", got, want)
					}
					// The collection was seen completely.
					sources, err := r.Catalog.Sources(ctx, r.slugs["all"])
					if err != nil || !sources[0].ScannedAt.Equal(s.StartedAt.Truncate(time.Second)) {
						t.Errorf("the folder was scanned last at %+v, %v", sources, err)
					}
					time.Sleep(away)
					s = r.scan()
					r.wantProblems(s)
					r.wantEmptied(s) // it is said once
					r.wantChanges(s, catalog.Changes{})

					r.opened()
					r.write(x+"=one", y+"=three")
					s = r.scan()
					r.wantProblems(s)
					r.wantChanges(s, catalog.Changes{Returned: 2})
					if got := r.changes(); got != "" || r.waiting() != 0 {
						t.Errorf("after the files are back, %d wait for a tape, and the changes are %q", r.waiting(), got)
					}
					if got := r.opened(); len(got) != 0 {
						t.Errorf("%q were read again", got)
					}
				}

				// It is still a folder of the collection.
				c.empty(r)
				r.scan()
				r.write("a/" + c.at + "next year=film")
				r.wantChanges(r.scan(), catalog.Changes{New: 1})
				if n := r.waiting(); n != 1 {
					t.Errorf("%d files wait for a tape, want the new one", n)
				}
			})
		})
	}
}

// What is missing on a tape, and what the user sees after saying that it was deleted.
func TestAnEmptiedFolderThatIsNotOnTape(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		before func(r *rig)
		state  string // of a/x after the confirmation
	}{
		"never written": {func(r *rig) {}, "never"},
		"changed after it was written": {func(r *rig) {
			r.archive("a/x")
			r.write("a/x=one has changed")
			r.scan()
		}, "older_version"},
		"changed, and nobody has read it yet": {func(r *rig) {
			r.archive("a/x")
			r.write("a/x=one has changed")
			r.fault("a/x", syscall.EIO)
			r.scan()
		}, "older_version"},
		"the only tape is lost": {func(r *rig) {
			r.archive("a/x")
			r.loseTape()
		}, "lost"},
		"written but not read back": {func(r *rig) {
			f := r.file("a/x")
			_, err := r.Catalog.RecordWritten(r.t.Context(), r.tape, 31, catalogtest.Now, []catalog.Written{{
				Partition: "b", Block: 1000, Size: f.Size, Content: &catalog.WrittenContent{File: f.ID, Size: f.Size, ModTime: f.ModTime, SHA256: *f.SHA256},
			}})
			r.must(err)
		}, "unverified"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, func(r *rig) {
				r.source("all", "b")
				r.write("a/x=one", "a/sub/y=three", "b/other=b")
				r.scan()
				r.tape = catalogtest.Tape(r.t, r.store, r.slugs["all"])
				c.before(r)
				lost := name == "the only tape is lost"
				if !lost {
					r.archive("a/sub/y")
				}
				r.remove("a/x", "a/sub")
				var s Status
				var d Deletion
				for range 2 { // the question stays the same from scan to scan
					before := d
					s = r.scan()
					r.wantProblems(s, "/storage/a empty")
					r.wantEmptied(s)
					r.wantChanges(s, catalog.Changes{})
					if got := r.files("all"); got["a/x"] == "deleted" || got["a/sub/y"] != "present" {
						t.Errorf("the files are %v", got)
					}
					d = r.question(s, 2, map[bool]int64{false: 1, true: 2}[lost])
					if before.Version != "" && before != d {
						t.Errorf("the question was %+v and is %+v", before, d)
					}
				}

				s = r.confirm(s)
				r.wantProblems(s)
				r.wantEmptied(s, fmt.Sprintf("/storage/a 2/%d", d.Bytes))
				r.wantChanges(s, catalog.Changes{Gone: 2})
				if got := r.changes(); !strings.Contains(got, "deleted a/x "+c.state) {
					t.Errorf("the changes are %s, want a/x with %s", got, c.state)
				}
				r.wantProblems(r.scan())

				// The user was wrong. What no tape has waits again.
				waiting := r.waiting()
				r.write("a/x=one has changed", "a/sub/y=three")
				r.fault("a/x", nil)
				s = r.scan()
				if s.Result != Complete || s.Changes.Returned+s.Changes.Changed != 2 || r.waiting() <= waiting {
					t.Errorf("the status is %+v, and %d files wait", s, r.waiting())
				}
			})
		})
	}
}

// Files that are kept for later are on no tape, so the question stays. It is the same one
// whatever is chosen, and the choice is still there when the files come back.
func TestAnEmptiedFolderThatIsKeptForLater(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.source("all", "b")
		r.write("a/x=one", "a/sub/y=three", "b/other=b")
		r.scan()
		r.tape = catalogtest.Tape(r.t, r.store, r.slugs["all"])
		r.archive("a/sub/y")
		choose := func(later bool) {
			r.must(r.store.WriteTx(r.t.Context(), func(q *gen.Queries) error {
				_, err := catalog.In(r.t.Context(), q).Choose(r.slugs["all"], []catalog.Choice{{Later: later, Folder: "a"}})
				return err
			}))
		}
		choose(true)
		if got := r.waiting(); got != 1 {
			t.Errorf("%d files wait, want only b/other", got)
		}
		r.remove("a/x", "a/sub")
		s := r.scan()
		r.wantProblems(s, "/storage/a empty")
		r.wantEmptied(s)
		r.question(s, 2, 1)

		// Nothing that the question is about is another one now.
		choose(false)
		choose(true)
		s = r.confirm(s)
		r.wantProblems(s)
		r.wantChanges(s, catalog.Changes{Gone: 2})
		if got := r.changes(); !strings.Contains(got, "deleted a/x never") {
			t.Errorf("the changes are %s", got)
		}

		r.write("a/x=one", "a/sub/y=three")
		s = r.scan()
		later, err := r.Catalog.Statistics(r.t.Context(), r.slugs["all"])
		r.must(err)
		if s.Result != Complete || later.LaterFiles != 1 || later.WaitingFiles != 1 {
			t.Errorf("the status is %+v, and the collection has %+v", s, later)
		}
	})
}

// A file that nobody has read has no hash, so no tape can have it as far as anybody
// knows.
func TestAnEmptiedFolderThatNobodyHasRead(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/x=one")
		r.fault("a/x", syscall.EIO)
		r.scan()
		r.want("a/x=unread")
		r.remove("a/x")
		s := r.scan()
		r.question(s, 1, 1)
		if !strings.Contains(s.Problems[0].Message, "3 bytes, is on no tape.") {
			t.Errorf("the message is %q", s.Problems[0].Message)
		}
		r.wantProblems(r.confirm(s))
		r.want("a/x=deleted")
	})
}

// Whether everything is on tape does not matter where the files may still be somewhere.
func TestAShareThatIsNotThereIsNeverEmptied(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		do      func(r *rig)
		problem string
	}{
		"unmounted, an empty folder is left":  {func(r *rig) { r.unmount("a/share"); r.remove("a/share/y") }, "/storage/a/share not_mounted"},
		"unmounted, and the folder is gone":   {func(r *rig) { r.unmount("a/share"); r.remove("a/share") }, "/storage/a/share not_mounted"},
		"another empty share":                 {func(r *rig) { r.mount("a/share", "server:/other", storage.Network); r.remove("a/share/y") }, "/storage/a/share other_mount"},
		"it does not answer":                  {func(r *rig) { r.fault("a/share", syscall.ETIMEDOUT); r.remove("a/share/y") }, "/storage/a/share unreachable"},
		"the folder above does not answer":    {func(r *rig) { r.fault("a", syscall.ETIMEDOUT); r.unmount("a/share"); r.remove("a/share") }, "/storage/a unreachable"},
		"it is unmounted while it is scanned": {func(r *rig) { r.remove("a/share/y"); r.nas.onList = r.once("a/share", func() { r.unmount("a/share") }) }, "/storage/a/share changed"},
		"it is mounted again meanwhile": {func(r *rig) {
			r.remove("a/share/y")
			r.nas.onList = r.once("a/share", func() { r.mount("a/share", "server:/share", storage.Network) })
		}, "/storage/a/share changed"},
		"the files come back meanwhile": {func(r *rig) {
			r.remove("a/share/y")
			r.nas.onList = r.once("free", func() {
				time.Sleep(time.Millisecond) // the share is scanned at the same time, and has to look empty first
				r.write("a/share/y=two")
			})
		}, "/storage/a/share changed"},
		"a part of it may not be read": {func(r *rig) {
			r.remove("a/share/y")
			r.mkdir("a/share/deep")
			r.fault("a/share/deep", fs.ErrPermission)
		}, "/storage/a/share/deep forbidden"},
		"a link is in its place": {func(r *rig) {
			r.unmount("a/share")
			r.must(r.Catalog.SetScannedMount(r.t.Context(), "a/share", ""))
			r.rename("a", "elsewhere")
			r.must(syscall.Symlink("elsewhere", r.root+"/a"))
		}, "/storage/a missing"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, func(r *rig) {
				r.mount("a/share", "server:/share", storage.Network)
				r.write("a/x=one", "a/share/y=two", "free/z=three")
				r.scan()
				r.archive("a/x", "a/share/y")
				c.do(r)
				s := r.scan()
				found := false
				for _, p := range s.Problems {
					found = found || p.Path+" "+string(p.Reason) == c.problem
					if p.Deletion != nil {
						t.Errorf("the user is asked about %+v", p)
					}
				}
				if !found || s.Result != Incomplete || len(s.Emptied) != 0 {
					t.Errorf("the status is %+v, want the problem %s", s, c.problem)
				}
				r.want("a/x=present", "a/share/y=present")
			})
		})
	}
}

// once returns a hook for onList that does something before a folder is listed for the
// first time.
func (r *rig) once(folder string, do func()) func(string) {
	done := false
	return func(path string) {
		if path == folder && !done {
			done = true
			do()
		}
	}
}

// What was moved is moved, wherever it went, and only the rest is asked about.
func TestAnEmptiedFolderWhoseFilesWereMoved(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		rest  string // a file in a that is moved nowhere
		saved bool
		gone  bool // the folder a too
	}{
		"all of them":                  {},
		"and one is deleted":           {rest: "a/rest", saved: true},
		"and one is gone without tape": {rest: "a/rest"},
		"with the folder":              {rest: "a/rest", saved: true, gone: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, func(r *rig) {
				r.source("all", "b")
				r.source("second", "c")
				// None of the files that move is on tape.
				r.write("a/1=one", "a/sub/2=two two", "a/3=three", "b/stays=b", "c/stays=c")
				if c.rest != "" {
					r.write(c.rest + "=the rest")
				}
				r.scan()
				if c.saved {
					r.archive(c.rest)
				}
				r.rename("a/1", "b/1")
				r.rename("a/sub", "c/sub")
				r.mkdir("later")
				r.rename("a/3", "later/3")
				if c.rest != "" {
					r.remove(c.rest)
				}
				if c.gone {
					r.remove("a")
				}
				s := r.scan()
				// Nobody knows yet where a/3 is, and no tape has it.
				files, missing := int64(1), int64(1)
				if c.rest != "" {
					files++
					if !c.saved {
						missing++
					}
				}
				r.question(s, files, missing)
				r.wantChanges(s, catalog.Changes{New: 2, Moved: 2})
				moved := []string{"b/stays=present", "a/1=moved to b/1", "a/sub/2=moved to c/sub/2", "b/1=present"}
				want := append(slices.Clone(moved), "a/3=present")
				if c.rest != "" {
					want = append(want, c.rest+"=present")
				}
				r.want(want...)

				// The other folder comes into a collection, some scans later.
				r.wantRepeated(s)
				r.source("second", "later")
				s = r.scan()
				moved = append(moved, "a/3=moved to later/3")
				switch {
				case c.rest == "":
					r.wantProblems(s)
					r.wantEmptied(s)
					r.want(moved...)
				case c.saved:
					r.wantProblems(s)
					r.wantEmptied(s, "/storage/a 1/8")
					r.want(append(moved, c.rest+"=deleted")...)
				default:
					r.question(s, 1, 1)
					r.wantProblems(r.confirm(s))
					r.want(append(moved, c.rest+"=deleted")...)
				}
			})
		})
	}
}

// wantRepeated scans again and expects the same problems and no changes.
func (r *rig) wantRepeated(before Status) {
	r.t.Helper()
	s := r.scan()
	r.wantChanges(s, catalog.Changes{})
	withoutTime := func(all []Problem) []Problem {
		all = slices.Clone(all)
		for i := range all {
			all[i].At = nil
		}
		return all
	}
	if !reflect.DeepEqual(withoutTime(s.Problems), withoutTime(before.Problems)) {
		r.t.Errorf("the problems were %+v and are %+v", before.Problems, s.Problems)
	}
}

// Equal files stay in their collection if they can, and each new path is taken once.
func TestEqualFilesInTwoCollections(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.source("second", "b")
		r.write("a/1=same", "a/stays=a", "b/2=same", "b/stays=b")
		r.scan()
		// The names would fit better the other way round.
		r.rename("a/1", "a/2")
		r.rename("b/2", "b/1")
		r.wantChanges(r.scan(), catalog.Changes{New: 2, Moved: 2})
		r.want("a/1=moved to a/2", "a/2=present", "a/stays=present")
		if got := r.files("second"); got["b/2"] != "moved to b/1" {
			t.Errorf("the other collection has %v", got)
		}
		// If the collection is deleted, nobody knows any more where the file went.
		r.rename("a/2", "b/z")
		r.scan()
		r.want("a/1=moved to a/2", "a/2=moved to b/z", "a/stays=present")
		ctx := r.t.Context()
		r.must(r.store.WriteTx(ctx, func(q *gen.Queries) error {
			tx := catalog.In(ctx, q)
			sources, err := tx.Sources()
			if err != nil {
				return err
			}
			if err := tx.RemoveSource(sources[1].ID); err != nil {
				return err
			}
			return tx.Delete(r.slugs["second"])
		}))
		r.want("a/1=moved to a/2", "a/2=deleted", "a/stays=present")
	})
}

// The answer of the user is for what the user has seen, and for nothing else.
func TestAConfirmationThatIsTooLate(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change func(r *rig)
		code   fault.Code
		// refused is false if only the scan can find out.
		refused bool
		after   string // the problem after another scan
	}{
		"a file is there again":        {func(r *rig) { r.write("a/x=one") }, fault.Conflict, true, ""},
		"a new file further down":      {func(r *rig) { r.write("a/deep/er/new=new") }, fault.Conflict, true, ""},
		"another share is there":       {func(r *rig) { r.mount("a", "server:/other", storage.Network) }, fault.Conflict, true, "/storage/a other_mount"},
		"the share was unmounted":      {func(r *rig) { r.unmount("a") }, fault.Conflict, true, "/storage/a not_mounted"},
		"it does not answer now":       {func(r *rig) { r.fault("a", syscall.ETIMEDOUT) }, fault.SourceUnreachable, true, "/storage/a unreachable"},
		"a tape was lost since":        {func(r *rig) { r.loseTape() }, fault.Conflict, true, "/storage/a empty"},
		"the folder is not in it now":  {func(r *rig) { r.must(r.collections.RemoveFolder(r.t.Context(), "all", 1)) }, fault.Conflict, true, ""},
		"a tape is lost while it runs": {func(r *rig) { r.nas.onList = r.later("a", func() { r.loseTape() }) }, "", false, "/storage/a empty"},
		"it is unmounted while it runs": {func(r *rig) {
			r.nas.onList = r.later("a", func() { r.unmount("a") })
		}, "", false, "/storage/a not_mounted"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, func(r *rig) {
				r.mount("a", "server:/share", storage.Network)
				r.write("a/x=one", "a/y=two")
				r.scan()
				r.archive("a/y")
				r.remove("a/x", "a/y")
				s := r.scan()
				r.question(s, 2, 1)
				c.change(r)
				if c.refused {
					r.wantRefused(s, c.code)
				} else if s := r.confirm(s); s.Result != Incomplete || len(s.Emptied) != 0 || s.Changes.Gone != 0 {
					t.Errorf("the status is %+v", s)
				}
				if got := r.files("all"); name != "the folder is not in it now" && (got["a/x"] != "present" || got["a/y"] != "present") {
					t.Errorf("the files are %v", got)
				}
				if c.after != "" {
					r.wantProblems(r.scan(), c.after)
				}
			})
		})
	}
}

// The answer comes after confirmLimit, although the share still hangs.
func TestAConfirmationForAShareThatHangs(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.mount("a", "server:/share", storage.Network)
		r.write("a/x=one")
		r.scan()
		r.remove("a/x")
		s := r.scan()
		r.question(s, 1, 1)
		r.nas.hangs = "a"
		r.wantRefused(s, fault.SourceUnreachable)
		r.nas.hangs = ""
		r.want("a/x=present")
		r.wantProblems(r.scan(), "/storage/a empty")
	})
}

// later is once for the second time that a folder is listed. The first time is the look
// before the scan.
func (r *rig) later(folder string, do func()) func(string) {
	times := 0
	return func(path string) {
		if path == folder {
			if times++; times == 2 {
				do()
			}
		}
	}
}

func TestWhatCannotBeConfirmed(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.source("all", "b")
		r.write("a/x=one", "b/y=two", "c/z=three")
		r.scan()
		r.remove("a/x", "b/y")
		s := r.scan()
		r.wantProblems(s, "/storage/a empty", "/storage/b empty")
		a, b := s.Problems[0], s.Problems[1]
		for _, c := range []struct {
			path, version string
			code          fault.Code
		}{
			{a.Path, "", fault.BadRequest},
			{a.Path, "9f3a", fault.Conflict},
			{a.Path, b.Deletion.Version, fault.Conflict},
			{"/storage/c", a.Deletion.Version, fault.Conflict},
			{"", a.Deletion.Version, fault.Conflict},
		} {
			_, err := r.ConfirmDeleted(r.t.Context(), c.path, c.version)
			if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != c.code {
				t.Errorf("%q %q: %v, want %s", c.path, c.version, err, c.code)
			}
		}

		// Not while a scan runs, because it can find something else.
		release := r.hold("b")
		_, err := r.Start(r.t.Context(), Options{})
		r.must(err)
		settle()
		_, err = r.ConfirmDeleted(r.t.Context(), a.Path, a.Deletion.Version)
		if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != fault.Conflict || !strings.Contains(f.Message, "is running") {
			t.Errorf("while a scan runs: %v", err)
		}
		release()
		settle()

		// One answer is for one folder, also after a restart.
		r.end()
		r.make()
		r.run()
		_, err = r.ConfirmDeleted(r.t.Context(), a.Path, a.Deletion.Version)
		r.must(err)
		settle()
		s = r.now()
		r.wantProblems(s, "/storage/b empty")
		r.wantEmptied(s, "/storage/a 1/3")
		r.want("a/x=deleted", "b/y=present")
	})
}

// A Mac and Windows leave a file of their own where the files were. The scan does not see it, and
// neither does the confirmation.
func TestAConfirmationWithFilesThatAreLeftOut(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		left    string // what is there besides
		refused bool
	}{
		"in the folder":         {"a/.DS_Store", false},
		"in a folder below":     {"a/sub/Thumbs.db", false},
		"a new file":            {"a/new", true},
		"a new file with it":    {"a/sub/new", true},
		"the marker of an item": {"a/sub/" + catalog.Marker, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, func(r *rig) {
				r.patterns(firstPatterns...)
				r.write("a/x=one", "a/sub/y=three")
				r.scan()
				r.remove("a/x", "a/sub/y")
				r.write("a/.DS_Store=finder", "a/sub/.DS_Store=finder")
				if !c.refused {
					r.write(c.left + "=left")
				}
				s := r.scan()
				r.wantProblems(s, "/storage/a empty")
				r.question(s, 2, 2)
				if c.refused {
					r.write(c.left + "=left")
					r.wantRefused(s, fault.Conflict)
					return
				}
				s = r.confirm(s)
				r.wantProblems(s)
				r.want("a/sub/y=deleted", "a/x=deleted")
			})
		})
	}
}

// "Scan now" takes the place of a scan that waits for a job, and the answer of the user
// still holds.
func TestAConfirmationWaitsForAJob(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.source("all", "b")
		r.write("a/x=one", "b/y=two")
		r.scan()
		r.remove("a/x")
		s := r.scan()
		r.touch("b/y", old.Add(time.Hour)) // has to be read
		r.use(57)
		time.Sleep(time.Minute)
		_, err := r.ConfirmDeleted(r.t.Context(), s.Problems[0].Path, s.Problems[0].Deletion.Version)
		r.must(err)
		time.Sleep(time.Hour)
		if s = r.now(); s.WaitsForJob != 57 {
			t.Fatalf("the status is %+v", s)
		}
		_, err = r.Start(r.t.Context(), Options{})
		r.must(err)
		time.Sleep(time.Minute)
		r.want("a/x=present", "b/y=present")
		r.use(0)
		time.Sleep(time.Minute)
		r.wantProblems(r.now())
		r.want("a/x=deleted", "b/y=present")
	})
}

// A scan that is cancelled marks no more files, and the next one does the rest.
func TestACancelledScanOfAnEmptiedFolder(t *testing.T) {
	t.Parallel()
	for name, saved := range map[string]bool{"all on tape": true, "confirmed": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, func(r *rig) {
				r.write("a/x=one", "a/y=two")
				r.scan()
				if saved {
					r.archive("a/x", "a/y")
				}
				r.remove("a/x", "a/y")
				cancel := func() {
					_, err := r.Cancel(r.t.Context())
					r.must(err)
				}
				var s Status
				if saved {
					r.onSend = cancel
					s = r.scan()
				} else {
					s = r.scan()
					r.onSend = cancel
					s = r.confirm(s)
				}
				if s.Result != Cancelled || len(s.Emptied) != 0 || s.Changes.Gone != 0 {
					t.Errorf("the status is %+v", s)
				}
				r.want("a/x=present", "a/y=present")
				r.onSend = nil
				s = r.scan()
				if saved {
					r.wantProblems(s)
					r.wantEmptied(s, "/storage/a 2/6")
					return
				}
				// Nobody remembers an answer that was not carried out.
				r.question(s, 2, 2)
				r.wantProblems(r.confirm(s))
				r.want("a/x=deleted", "a/y=deleted")
			})
		})
	}
}

// A pool such as mergerfs shows what its other disks have, so a lost disk can empty one
// folder, take another one away and leave a part of a third.
func TestAPoolThatHasLostADisk(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.source("all", "b")
		r.source("all", "c")
		r.source("all", "d")
		r.mount("", "pool", storage.Local)
		files := []string{"a/x=one", "b/x=two", "c/here=here", "c/lost=three", "c/lost too=four", "d/x=five"}
		r.write(files...)
		r.scan()
		r.archive("a/x", "b/x", "c/here", "c/lost")
		r.remove("a/x", "b", "c/lost", "c/lost too", "d")
		s := r.scan()
		r.wantProblems(s, "/storage/d missing")
		r.question(s, 1, 1)
		r.wantEmptied(s, "/storage/a 1/3", "/storage/b 1/3")
		// Of c, something is left, so nobody asks. See "What it cannot see" in product.md.
		r.want("a/x=deleted", "b/x=deleted", "c/here=present", "c/lost=deleted", "c/lost too=deleted", "d/x=present")

		r.write(files...) // the disk is back
		s = r.scan()
		r.wantProblems(s)
		r.wantChanges(s, catalog.Changes{Returned: 4})
		if n := r.waiting(); n != 2 {
			t.Errorf("%d files wait for a tape, want those that no tape has", n)
		}
	})
}

// A share comes back, but with something else on it.
func TestAnEmptiedShareWithOtherFiles(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.mount("a", "server:/share", storage.Network)
		r.write("a/x=one", "a/y=two")
		r.scan()
		r.archive("a/x", "a/y")
		r.remove("a/x", "a/y")
		r.wantProblems(r.scan())
		r.write("a/x=something else", "a/z=new")
		s := r.scan()
		r.wantProblems(s)
		r.wantChanges(s, catalog.Changes{New: 1, Changed: 1})
		r.want("a/x=present", "a/y=deleted", "a/z=present")
		// The tape still has the version from before.
		if f := r.file("a/x"); len(f.Versions) != 2 || len(f.Versions[0].Locations) != 1 {
			t.Errorf("the versions are %+v", f.Versions)
		}

		// Files that no tape has, and something new before anybody has answered.
		r.remove("a/x", "a/z")
		r.question(r.scan(), 2, 2)
		r.write("a/other=other")
		r.wantProblems(r.scan()) // the folder is not empty, so they are as deleted as in any other
		r.want("a/x=deleted", "a/y=deleted", "a/z=deleted", "a/other=present")
	})
}

func TestAFolderThatWasNeverSeen(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.scan() // a is empty from the beginning
		r.source("all", "b")
		s := r.scan()
		r.wantProblems(s, "/storage/b missing")
		if s.Problems[0].Deletion != nil {
			t.Errorf("the user is asked about %+v", s.Problems[0])
		}
		r.remove("a") // nothing was ever there
		r.mkdir("b")
		r.wantProblems(r.scan())
	})
}

// The files count as deleted, and then the tape that has them is lost. If they are back
// on the NAS, they have to be written once more.
func TestTheTapeIsLostAfterTheFolderWasEmptied(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		r.write("a/x=one")
		r.scan()
		r.archive("a/x")
		r.remove("a/x")
		r.wantProblems(r.scan())
		r.loseTape()
		r.wantProblems(r.scan())
		if got := r.changes(); got != "deleted a/x lost" {
			t.Errorf("the changes are %s", got)
		}
		r.write("a/x=one")
		r.wantChanges(r.scan(), catalog.Changes{Returned: 1})
		if got := r.changes(); got != "new a/x lost" || r.waiting() != 1 {
			t.Errorf("%d files wait, and the changes are %s", r.waiting(), got)
		}
	})
}
