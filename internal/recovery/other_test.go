package recovery

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/archiving"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/token"
)

// one writes one tape.
func (r *rig) one() *fake.Tape {
	r.Helper()
	t := r.blank()
	r.put(things("games"))
	r.archive("games", t)
	return t
}

// found checks what the page says about the tape in the drive.
func (r *rig) found(want FoundKind) {
	r.Helper()
	f, err := r.recovery.FoundIn(r.recovery.Drives()[0].Loaded)
	r.must(err)
	if f == nil || f.Kind != want {
		r.Errorf("the tape in the drive is %+v, want %s", f, want)
	}
}

// rewrite changes tape.json on a tape, as another program could.
func (r *rig) rewrite(t *fake.Tape, change func(map[string]any)) {
	r.Helper()
	r.insert(t)
	v, err := r.drive.Drive.Mount(r.Context(), tape.ReadWrite)
	r.must(err)
	content, err := t.ReadFile(description)
	r.must(err)
	var fields map[string]any
	r.must(json.Unmarshal(content, &fields))
	change(fields)
	content, err = json.Marshal(fields)
	r.must(err)
	r.must(v.Remove(description))
	out, err := v.Create(r.Context(), description, time.Now())
	r.must(err)
	_, err = out.Write(content)
	r.must(errors.Join(err, out.Close(), v.Unmount()))
}

// content is trees for a tape that can be without a volume.
func (r *rig) content(t *fake.Tape) string {
	if t.State().Content != tape.ContentVolume {
		return fmt.Sprintf("%+v", t.State())
	}
	return r.trees(t)
}

// A tape that is of no use gets a clear answer, changes nothing, and the normal setup goes on.
func TestTapesOfNoUse(t *testing.T) {
	t.Parallel()
	foreign := func(o fake.TapeOptions) func(*rig) *fake.Tape {
		return func(r *rig) *fake.Tape {
			o.Generation, o.Capacity = 5, 20e6
			tp, err := r.shelf.AddTape(o)
			r.must(err)
			return tp
		}
	}
	changed := func(change func(map[string]any)) func(*rig) *fake.Tape {
		return func(r *rig) *fake.Tape {
			tp := r.one()
			r.rewrite(tp, change)
			return tp
		}
	}
	for name, test := range map[string]struct {
		tape   func(*rig) *fake.Tape
		says   string
		kind   FoundKind // "" for nothing to remember
		needed bool      // the tape looks like one of ours
	}{
		"blank":                {foreign(fake.TapeOptions{}), "The tape in the drive is blank.", "", false},
		"data without LTFS":    {foreign(fake.TapeOptions{Content: tape.ContentOther}), "tapeshelf has not archived anything on the tape", FoundForeign, false},
		"of another program":   {foreign(fake.TapeOptions{Content: tape.ContentVolume}), "tapeshelf has not archived anything on the tape", FoundForeign, false},
		"of a newer version":   {changed(func(f map[string]any) { f["format_version"] = 2 }), "A newer version of tapeshelf has written this tape.", FoundNewer, true},
		"not JSON":             {func(r *rig) *fake.Tape { tp := r.one(); r.must(tp.Corrupt(description, 0)); return tp }, "cannot be read", FoundDamaged, true},
		"unreadable":           {func(r *rig) *fake.Tape { tp := r.one(); r.must(tp.MakeUnreadable(description, 0)); return tp }, "cannot be read", FoundDamaged, true},
		"of another volume":    {changed(func(f map[string]any) { f["volume_uuid"] = "../../etc" }), "cannot be read", FoundDamaged, true},
		"a number that is not": {changed(func(f map[string]any) { f["tape"] = "T001/../../x" }), "cannot be read", FoundDamaged, true},
		"control characters":   {changed(func(f map[string]any) { f["volume_name"] = "a\x1b[2Jb" }), "cannot be read", FoundDamaged, true},
	} {
		t.Run(name, func(t *testing.T) {
			with(t, func(r *rig) {
				tp := test.tape(r)
				r.lose()
				before, catalog := r.content(tp), r.dump()
				told := r.read(tp)
				r.says(told, test.says)
				r.says(told, "with a warning: true")
				if test.kind != "" {
					r.found(test.kind)
				}
				r.has(test.needed, "")
				r.insert(nil)
				r.has(false, "")
				if entries, _ := os.ReadDir(filepath.Join(r.data, Folder, tapesFolder)); len(entries) > 0 || r.rounds > 0 {
					r.Errorf("%v is left, and the instance started again %d times", entries, r.rounds)
				}
				if after := r.content(tp); after != before {
					r.Errorf("the tape has\n%s\nand had\n%s", after, before)
				}
				after := r.dump()
				for _, table := range []string{"tapes", "collections", "files", "recovery_state"} {
					if strings.Join(after[table], "") != strings.Join(catalog[table], "") {
						r.Errorf("the table %s has %v", table, after[table])
					}
				}
			})
		})
	}
}

// The tapes of two libraries have the same numbers.
func TestAnotherLibrary(t *testing.T) {
	with(t, func(r *rig) {
		ours := r.one()
		r.close()
		r.open(r.TempDir())
		r.must(r.setup.End(r.Context()))
		theirs, bad := r.blank(), r.blank()
		r.put(things("docs"))
		r.archive("docs", theirs)
		r.put(things("music"))
		r.archive("music", bad)
		// Without its copy of the catalog, nothing says to which library this one belongs, and the job does
		// not say that it does.
		r.must(bad.Corrupt(copied, 100))
		r.lose()

		r.read(ours)
		want := r.onTapes()
		r.says(r.read(theirs), "This tape belongs to another tapeshelf")
		r.found(FoundOther)
		r.has(true, "T001 source")
		r.insert(nil)
		if got := r.onTapes(); got != want {
			r.Errorf("the catalog has\n%s\nwant\n%s", got, want)
		}

		// The same after the setup, when a tape only adds files.
		r.must(r.setup.End(r.Context()))
		r.restart()
		r.says(r.read(theirs), "This tape belongs to another tapeshelf")
		r.says(r.read(bad), "Nothing says whether this tape belongs to this library")
		if got := r.onTapes(); got != want {
			r.Errorf("the catalog has\n%s\nwant\n%s", got, want)
		}
	})
}

// LTFS wants to repair a tape that was in the drive during a power cut, which writes to it.
func TestNeedsRepair(t *testing.T) {
	with(t, func(r *rig) {
		tp := r.one()
		r.insert(tp)
		v, err := r.drive.Drive.Mount(r.Context(), tape.ReadWrite)
		r.must(err)
		out, err := v.Create(r.Context(), "half", time.Now())
		r.must(err)
		_, err = out.Write(make([]byte, 1000))
		r.must(err)
		r.drive.PowerOff()
		out.Abort()
		_ = v.Unmount() // which fails, as the drive is gone
		r.drive.PowerOn()
		r.lose()
		before := r.trees(tp)
		r.insert(tp)
		j, err := r.engine.Queue(r.Context(), Spec())
		r.must(err)
		r.says(r.until(j.ID, job.Waiting), "close its write-protect tab")
		r.insert(tp)
		r.wait(10 * time.Second)
		r.until(j.ID, job.Waiting) // the tab is still open
		r.must(errors.Join(r.drive.Drive.TakeOut(), tp.SetWriteProtected(true)))
		r.insert(tp)
		r.until(j.ID, job.Done)
		r.has(true, "T001 source")
		if after := r.trees(tp); after != before {
			r.Errorf("the tape has\n%s\nand had\n%s", after, before)
		}
	})
}

// The tape that is asked for cannot be read, so the recovery goes on without it.
func TestDamagedTape(t *testing.T) {
	with(t, func(r *rig) {
		games, docs, music := r.three()
		r.more(games)
		r.must(games.MakeUnreadable(description, 0))
		r.must(docs.Corrupt(manifest, 200))
		r.lose()
		r.read(docs) // the copy of the catalog has what its own list does not
		r.read(music)
		r.says(r.read(games), "What T001 says about itself cannot be read, so the catalog may lack files")
		r.has(true, "T001 damaged, T002 read, T003 source")
		tapes, err := r.library.Tapes(r.Context())
		if r.must(err); !tapes[0].Full {
			r.Error("something could be written behind files that nobody knows")
		}
	})
}

// Of a tape whose list of files is damaged and that has no copy of the catalog, only a part is
// there, and the catalog says so. A tape that is not in the catalog at all would not hold that up.
func TestDamagedList(t *testing.T) {
	with(t, func(r *rig) {
		tp := r.one()
		r.must(errors.Join(tp.Corrupt(manifest, 300), tp.Corrupt(copied, 100)))
		r.lose()
		again := r.recovery.Again
		r.recovery.Again = func() {}
		told := r.read(tp)
		r.recovery.Again = again
		r.says(told, "The list of the files on T001 is damaged")
		p, err := r.recovery.prepared()
		r.must(err)
		p.Tapes = slices.Insert(p.Tapes, 0, Tape{Tape: library.Tape{ID: "T009", UUID: "nobody"}, Has: Damaged})
		r.must(writeJSON(r.recovery.path(preparedFile), p))
		r.restart()
		r.has(true, "T009 damaged, T001 damaged")
		if len(r.rows("SELECT * FROM recovery_state")) == 0 {
			r.Error("the catalog is not in use")
		}
		tapes, err := r.library.Tapes(r.Context())
		if r.must(err); len(tapes) != 1 || !tapes[0].Full {
			r.Errorf("the tapes are %+v", tapes)
		}
	})
}

func TestStartFresh(t *testing.T) {
	with(t, func(r *rig) {
		games, _, music := r.three()
		r.lose()
		r.insert(games)
		r.has(true, "") // it looks like one of ours
		for _, word := range []string{"", "fresh", "FRESH "} {
			r.fails(r.recovery.StartFresh(r.Context(), word), fault.ConfirmRequired, "confirm must be FRESH")
		}
		r.has(true, "")
		r.must(r.recovery.StartFresh(r.Context(), "FRESH"))
		r.has(false, "") // with the same tape in the drive
		r.restart()
		r.has(false, "")

		// Whoever changes their mind can read a tape all the same.
		r.read(music)
		r.has(true, "T001 wanted, T002 wanted, T003 source")
		r.must(r.recovery.StartFresh(r.Context(), "FRESH"))
		r.has(false, "")
		r.read(games)
		r.has(true, "T001 source")
		if len(r.dump()["tapes"]) != 1 {
			r.Error("the catalog was not recovered")
		}

		// It is in use, and goes away again.
		r.must(r.recovery.StartFresh(r.Context(), "FRESH"))
		r.wait(time.Second)
		r.has(false, "")
		left := r.dump()
		if len(left["tapes"])+len(left["collections"])+len(left["files"])+len(left["jobs"]) > 0 {
			r.Error("something of the recovered catalog is left")
		}
		if _, err := os.Stat(filepath.Join(r.data, Folder)); err == nil {
			r.Error("the folder is still there")
		}

		r.must(r.setup.End(r.Context()))
		r.fails(r.recovery.StartFresh(r.Context(), "FRESH"), fault.Conflict, "nothing to recover")
		r.fails(r.recovery.Skip(r.Context(), "T001"), fault.Conflict, "nothing to recover")
	})
}

// Somebody who has begun with the setup does not lose that to a tape.
func TestNotInTheMiddleOfTheSetup(t *testing.T) {
	with(t, func(r *rig) {
		tp := r.one()
		r.lose()
		name, kind := "books", collection.Archive
		_, err := r.collections.Create(r.Context(), collection.Changes{Name: &name, Kind: &kind}, nil)
		r.must(err)
		r.insert(tp)
		r.has(false, "")
		_, err = r.engine.Queue(r.Context(), Spec())
		r.fails(err, fault.Conflict, "start tapeshelf with an empty data folder")
	})
}

// The job that has made the copy counts as done, as its files are on the tape, and one that was waiting
// is cancelled. Neither goes on, and what they had reserved is free.
func TestUnfinishedJobsEnd(t *testing.T) {
	with(t, func(r *rig) {
		first, second := r.blank(), r.blank()
		r.put(things("games"))
		r.put(things("docs"))
		r.insert(first)
		for _, name := range []string{"games", "docs"} {
			_, err := r.engine.Queue(r.Context(), archiving.Spec(name, false))
			r.must(err)
		}
		r.until(1, job.Done)
		r.until(2, job.Waiting)
		r.wait(24 * time.Hour)
		r.lose()
		r.read(first)
		r.wantDone(1, "T001", "Archived 5 files, ")
		r.says(r.until(2, job.Cancelled), "This job was not done when that copy was made")
		if tapes := r.dump()["tapes"]; len(tapes) != 1 {
			r.Errorf("the catalog has the tapes %v", tapes)
		}
		r.must(r.setup.End(r.Context()))
		r.drive.mu.Lock()
		r.drive.reading = false
		r.drive.mu.Unlock()
		r.archive("docs", second)
		if n := len(r.dump()["tapes"]); n != 2 {
			r.Errorf("the catalog has %d tapes", n)
		}
	})
}

// What belongs to the new instance stays, and what a copy brings along does not come back.
func TestTokensAndDrives(t *testing.T) {
	with(t, func(r *rig) {
		role := "all"
		add := func(serial string, token string, role *string) {
			r.must(r.store.WriteTx(r.Context(), func(q *gen.Queries) error {
				_, err := q.AddDrive(r.Context(), gen.AddDriveParams{Serial: serial, Vendor: "HP", Model: "U3", Generation: 5, Role: role, AddedAt: 1})
				return errors.Join(err, q.AddToken(r.Context(), gen.AddTokenParams{ID: token, Name: token, Scope: "admin", Hash: []byte(strings.Repeat(token, 32)[:32]), CreatedAt: 1}))
			}))
		}
		add("OLD", "a", &role)
		tp := r.one()
		r.lose()
		add("NEW", "b", &role)
		// A computer that was accepted before the catalog came back, and another whose token was revoked.
		tokens := token.New(slog.New(slog.DiscardHandler), r.store)
		secret, gone := access.NewSecret(), access.NewSecret()
		accepted, err := tokens.Accept(r.Context(), "workshop, accepted", access.HashOf(secret))
		r.must(err)
		revoked, err := tokens.Accept(r.Context(), "garage, accepted", access.HashOf(gone))
		r.must(err)
		r.must(tokens.Revoke(r.Context(), revoked.ID))
		r.read(tp)
		got := r.dump()
		if all := strings.Join(got["tokens"], ""); len(got["tokens"]) != 2 || !strings.Contains(all, "name=b") || strings.Contains(all, "name=a") {
			r.Errorf("the tokens are %s", all)
		}
		tokens = token.New(slog.New(slog.DiscardHandler), r.store)
		if c, err := tokens.Caller(r.Context(), secret); err != nil || c.Token != accepted.ID || c.Scope != access.Drive {
			r.Errorf("the accepted computer is %+v, %v after the recovery", c, err)
		}
		_, err = tokens.Caller(r.Context(), gone)
		if u, ok := errors.AsType[*token.Unknown](err); !ok || u.Revoked.IsZero() || u.Name != "garage, accepted" {
			r.Errorf("the revoked token: %v", err)
		}
		list, err := r.store.Read().ListDrives(r.Context())
		r.must(err)
		for _, d := range list {
			if chosen := d.Role != nil; chosen != (d.Serial == "NEW") {
				r.Errorf("%s gets jobs: %t", d.Serial, chosen)
			}
		}
		if len(list) != 2 {
			r.Errorf("the drives are %+v", list)
		}
	})
}

func TestNoRoom(t *testing.T) {
	with(t, func(r *rig) {
		tp := r.one()
		r.lose()
		for _, room := range []int64{reserve, reserve + 10_000, reserve + 1_000_000} {
			r.room = room
			r.insert(tp)
			j, err := r.engine.Queue(r.Context(), Spec())
			r.must(err)
			r.says(r.until(j.ID, job.Stopped), "The data folder has no room")
			r.room = 0
			_, err = r.engine.Resume(r.Context(), j.ID)
			r.must(err)
			r.until(j.ID, job.Done)
			r.has(true, "T001 source")
			r.must(r.recovery.StartFresh(r.Context(), Word))
			r.wait(time.Second)
		}
	})
}

// The process ends at any moment, and the next one goes on until the catalog is there.
func TestGoesOnAfterAPowerCut(t *testing.T) {
	t.Parallel()
	const moments, groups = 12, 4
	for first := range groups { // at the same time, because each moment is a whole recovery
		t.Run(fmt.Sprint("group ", first), func(t *testing.T) { with(t, func(r *rig) { r.cutsPower(first, moments, groups) }) })
	}
}

func (r *rig) cutsPower(first, moments, groups int) {
	tp := r.one()
	want := r.dump()
	for at := first; at < moments; at += groups {
		r.lose()
		r.insert(tp)
		j, err := r.engine.Queue(r.Context(), Spec())
		r.must(err)
		time.Sleep(time.Duration(at) * 40 * time.Millisecond)
		r.restart()
		for range 200 {
			if r.wait(100 * time.Millisecond); len(r.rows("SELECT * FROM recovery_state")) > 0 {
				break
			}
		}
		r.wait(time.Second)
		r.has(true, "T001 source")
		r.same(want, r.dump())
		if j.ID != 1 {
			r.Errorf("the job is %d", j.ID)
		}
	}
}

// After the setup, the process ends when a tape was read and the catalog has the tape, but none of its
// files yet. The next one adds them.
func TestGoesOnAfterTheSetup(t *testing.T) {
	with(t, func(r *rig) {
		games, docs, music := r.three()
		want := r.onTapes()
		r.lose()
		r.read(games)
		r.must(r.setup.End(r.Context()))
		r.insert(docs)
		held, release := make(chan struct{}), make(chan struct{})
		r.drive.onUnmount = func() {
			close(held)
			<-release
		}
		j, err := r.engine.Queue(r.Context(), Spec())
		r.must(err)
		<-held
		all, err := r.recovery.collected()
		r.must(err)
		i := slices.IndexFunc(all, func(c *collected) bool { return c.Info.Collection.Name == "docs" })
		if i < 0 {
			close(release)
			r.Fatal("the tape was not read")
		}
		one := all[i]
		// This is the first transaction of add.
		r.must(r.store.WriteTx(r.Context(), func(q *gen.Queries) error {
			if _, err := collectionOf(r.Context(), q, one); err != nil {
				return err
			}
			tx, err := r.library.In(r.Context(), q)
			if err == nil {
				_, err = tx.Describe(described(one))
			}
			return err
		}))
		go func() { time.Sleep(time.Second); close(release) }()
		r.restart()
		r.until(j.ID, job.Done)
		r.read(music)
		if got := r.onTapes(); got != want {
			r.Errorf("the catalog has\n%s\nwant\n%s", got, want)
		}
	})
}

// Without its drive, the job does not say that it reads.
func TestTheDriveIsGone(t *testing.T) {
	with(t, func(r *rig) {
		tp := r.one()
		r.lose()
		r.insert(tp)
		r.drive.onMount = r.drive.PowerOff
		j, err := r.engine.Queue(r.Context(), Spec())
		r.must(err)
		if told := r.until(j.ID, job.Waiting); !strings.HasPrefix(told, "waiting\nThe drive was gone. The job goes on when it is back.") {
			r.Errorf("the job says: %s", told)
		}
		r.drive.PowerOn()
		r.until(j.ID, job.Done)
	})
}

// The process ends while the catalog is replaced: before it, and after everything was prepared.
func TestSettleAgain(t *testing.T) {
	with(t, func(r *rig) {
		tp := r.one()
		want := r.dump()
		r.lose()
		ended := r.recovery.Again
		r.recovery.Again = func() {}
		r.read(tp)
		r.recovery.Again = ended
		p, err := r.recovery.prepared()
		r.must(err)
		r.must(r.recovery.complete(r.Context(), r.recovery.path(prepareFolder), p))
		if len(r.dump()["tapes"]) > 0 {
			r.Error("the catalog is in use already")
		}
		r.restart()
		r.has(true, "T001 source")
		r.same(want, r.dump())
		r.restart()
		r.has(true, "T001 source")
		r.same(want, r.dump())
		if r.rounds > 0 {
			r.Error("it was replaced twice")
		}
	})
}

// If the catalog cannot be put in place, the instance runs on, says why and does not try again
// and again.
func TestSettleFails(t *testing.T) {
	with(t, func(r *rig) {
		tp := r.one()
		r.lose()
		r.recovery.Again = func() {}
		r.read(tp)
		r.close()
		prepared := filepath.Join(r.data, Folder, prepareFolder, store.FileName)
		good, err := os.ReadFile(prepared)
		r.must(errors.Join(err, os.WriteFile(prepared, []byte("this is no database, whatever happened to it"), 0o600)))
		r.open(r.data)
		s, err := r.recovery.State(r.Context())
		if r.must(err); !s.Needed || !strings.Contains(s.Problem, "could not be put in place") || r.rounds > 0 {
			r.Errorf("the state is %+v after %d rounds", s, r.rounds)
		}
		r.must(os.WriteFile(prepared, good, 0o600))
		r.restart()
		r.has(true, "T001 source")
	})
}

// What the page says when the recovered catalog could not be put in place is true for the reason, and what it says
// helps, without a restart by hand.
func TestAfterSettleHasFailed(t *testing.T) {
	t.Parallel()
	const room, again = "Make room", "Read any of the tapes again"
	for name, tt := range map[string]struct {
		err         error // in place of the one of Settle
		says, never string
	}{
		"damaged, and read again":       {nil, again, room},
		"no room for the database":      {fmt.Errorf("replace: %w", store.ErrNoRoom), room, again},
		"no room for a file":            {&os.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC}, room, again},
		"no right to write to the file": {&os.PathError{Op: "write", Path: "x", Err: syscall.EACCES}, again, room},
	} {
		t.Run(name, func(t *testing.T) {
			with(t, func(r *rig) {
				tp := r.one()
				r.lose()
				r.recovery.Again = func() {}
				r.read(tp)
				r.close()
				r.must(os.WriteFile(filepath.Join(r.data, Folder, prepareFolder, store.FileName), []byte("this is no database, whatever happened to it"), 0o600))
				r.open(r.data)
				if tt.err != nil {
					r.recovery.Failed = tt.err
				}
				s, err := r.recovery.State(r.Context())
				if r.must(err); !strings.Contains(s.Problem, tt.says) || strings.Contains(s.Problem, tt.never) {
					r.Errorf("the problem is %q", s.Problem)
				}
				r.read(tp)
				if s, err := r.recovery.State(r.Context()); err != nil || s.Problem != "" || !s.InUse || r.rounds != 1 {
					r.Errorf("after reading the tape again, the state is %+v, %v, after %d rounds", s, err, r.rounds)
				}
			})
		})
	}
}

// The catalog of a first tape is in use, and the one with a second tape cannot take its place. Somebody can still
// start with an empty one.
func TestStartFreshAfterSettleHasFailed(t *testing.T) {
	with(t, func(r *rig) {
		games, docs, _ := r.three()
		r.lose()
		r.read(games)
		r.has(true, "T001 source")
		r.recovery.Again = func() {}
		r.read(docs)
		r.close()
		r.must(os.WriteFile(filepath.Join(r.data, Folder, prepareFolder, store.FileName), []byte("this is no database, whatever happened to it"), 0o600))
		r.open(r.data)
		if s, err := r.recovery.State(r.Context()); err != nil || s.Problem == "" {
			r.Errorf("the state is %+v, %v", s, err)
		}
		r.must(r.recovery.StartFresh(r.Context(), Word))
		r.wait(time.Second)
		if s, err := r.recovery.State(r.Context()); err != nil || s.Problem != "" || len(s.Tapes) > 0 || len(r.rows("SELECT * FROM tapes")) > 0 {
			r.Errorf("afterwards the state is %+v, %v", s, err)
		}
	})
}
