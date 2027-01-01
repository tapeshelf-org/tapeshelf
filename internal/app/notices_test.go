package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/backup"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/describing"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/relay"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/restoring"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/checking/drivecheck"
	"github.com/tapeshelf-org/tapeshelf/internal/notify"
	"github.com/tapeshelf-org/tapeshelf/internal/notify/notices"
	"github.com/tapeshelf-org/tapeshelf/internal/notify/notifytest"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/schedule"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/summary/summarytest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
)

// told is an application with two drives, with T001 on the shelf and T002 reserved for job 2,
// that tells a recorder everything.
type told struct {
	*App
	t        *testing.T
	ctx      context.Context
	bus      *events.Bus
	recorder notifytest.Recorder
	watching func() // starts the watcher
}

// whenTold runs f in a bubble that begins at a time of the day. The drives are asked every two
// seconds, so a day takes some seconds.
func whenTold(t *testing.T, at schedule.Daily, f func(r *told)) {
	synctest.Test(t, func(t *testing.T) {
		r := &told{t: t, ctx: access.With(t.Context(), accesstest.Owner)}
		time.Sleep(time.Until(at.Due(time.Now(), time.Now())))
		log, st, bus := slog.New(slog.DiscardHandler), storetest.New(t), events.New()
		r.bus = bus
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		shelf, err := fake.Open(t.TempDir())
		must(err)
		var both []tape.Drive
		for _, serial := range []string{"HU1", "HU2"} {
			d, err := shelf.AddDrive(fake.DriveOptions{Serial: serial, Generation: 8})
			must(err)
			both = append(both, d)
		}
		chooseAll(t, st, both)
		registry, err := drives.Open(r.ctx, log, st, bus, func(context.Context) ([]tape.Drive, error) { return both, nil })
		must(err)
		ctx, stop := context.WithCancel(t.Context())
		var running []chan struct{}
		run := func(f func(context.Context)) {
			done := make(chan struct{})
			running = append(running, done)
			go func() { defer close(done); f(ctx) }()
		}
		run(registry.Run)
		engine := job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: registry, Explain: Explain})
		engine.Register("wait", waitKind())
		engine.Register(collection.SnapshotCopyJob, waitKind()) // what is told about it depends on its kind
		long := &jobtest.Kind{
			OnDescribe: func(params json.RawMessage) (job.Description, error) {
				return job.Description{Title: "PS5: 2 new items → Vol. 1", Drive: "HU1", Tapes: []string{"T001", "T002"}, Access: job.ReadTape, Steps: []string{job.StepVerify}}, nil
			},
			OnStep: func(ctx context.Context, run *job.Run) (job.Outcome, error) {
				var took time.Duration
				err := run.Params(&took)
				select {
				case <-time.After(took):
				case <-ctx.Done():
					err = ctx.Err()
				}
				run.Detail("2 files could not be read and go on waiting.")
				return job.End(), err
			},
		}
		engine.Register("long", long)
		engine.Register(collection.WriteJob, long)
		engine.Register(restoring.Name, long)
		engine.Register(drivecheck.Name, long)
		must(engine.Start(r.ctx))
		defer func() {
			stop()
			engine.Stop()
			for _, done := range running {
				<-done
			}
		}()

		// Nobody can write into a file, so every backup fails.
		blocked := filepath.Join(t.TempDir(), "file")
		must(os.WriteFile(blocked, nil, 0o600))
		cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir(), "TAPESHELF_BACKUP_DIR=" + filepath.Join(blocked, "backup"), "TAPESHELF_NTFY_URL=https://ntfy.example.org/topic"})
		must(err)
		current, err := settings.Open(r.ctx, cfg, st)
		must(err)
		backups, err := backup.Open(r.ctx, backup.Config{Log: log, Store: st, Bus: bus, DataDir: cfg.DataDir.Value, Settings: current.Get})
		must(err)

		r.App = New(log, st, registry, engine, Versions{})
		steps := setuptest.Done(t, st, bus)
		r.UseSetup(steps)
		r.UseSettings(current)
		r.UseLibrary(newLibrary(t, st, bus))
		r.UseCatalog(nil, backups)
		r.UseNotifier(notify.New(r.ctx, log, current.Get, cfg.Secrets))
		watcher := notices.Watcher{Log: log, Store: st, Bus: bus, Sender: &r.recorder, Settings: current.Get, Ready: steps.Done}
		r.watching = func() {
			// The weekly summary needs the whole application, so test/e2e has it.
			watcher.Events = slices.DeleteFunc(r.Notices(), func(e notices.Event) bool { return e.Name == config.EventWeeklySummary })
			run(watcher.Run)
			r.pass(5 * time.Second)
		}
		run(backups.Run)
		f(r)
	})
}

func (r *told) pass(d time.Duration) {
	time.Sleep(d)
	jobtest.Settle()
}

func (r *told) add(kind string, params any) int64 {
	r.t.Helper()
	content, err := json.Marshal(params)
	if err != nil {
		r.t.Fatal(err)
	}
	j, err := r.QueueJob(r.ctx, job.Spec{Kind: kind, Params: content})
	if err != nil {
		r.t.Fatal(err)
	}
	r.pass(10 * time.Second)
	return j.ID
}

// want compares the messages since the last time, as "title | text".
func (r *told) want(when string, want ...string) {
	r.t.Helper()
	var got []string
	for _, m := range r.recorder.Take() {
		got = append(got, m.Title+" | "+strings.ReplaceAll(m.Text, "\n", " / "))
	}
	if !slices.Equal(got, want) {
		r.t.Errorf("%s: the messages are\n%s\nwant\n%s", when, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

var noon, early = schedule.Daily{Hour: 12}, schedule.Daily{Hour: 5, Minute: 30}

// A copy with two drives needs two tapes at once, and one message names both with their drives.
func TestTellingAboutBothTapes(t *testing.T) {
	whenTold(t, noon, func(r *told) {
		r.watching()
		add := func(title string, w job.Wait) int64 {
			return r.add("wait", waitJob{Title: title, Tapes: []string{"T001", "T002"}, Wait: &w})
		}
		original := job.Wanted{Reason: job.ReasonTape, Tape: "T001", Drive: "HU2"}
		id := add("copy", job.Wait{Reason: job.ReasonBlankTape, Generation: 8, Drive: "HU1", Also: &original})
		r.want("both", "Insert a blank LTO-8 tape and T001 | It becomes T002. / Job #1, “copy”, waits for both. / "+
			"The blank tape goes into the drive HP Ultrium 8-SCSI · LTO-8, HU1, and T001 into the drive HP Ultrium 8-SCSI · LTO-8, HU2.")
		if _, err := r.SnoozeJob(r.ctx, id, time.Hour, nil); err != nil {
			t.Fatal(err)
		}
		add("begun", job.Wait{Reason: job.ReasonTape, Tape: "T002", Drive: "HU1", Also: &original})
		r.want("a tape that was begun", "Insert T002 and T001 | Job #2, “begun”, waits for both. / "+
			"T002 goes into the drive HP Ultrium 8-SCSI · LTO-8, HU1, and T001 into the drive HP Ultrium 8-SCSI · LTO-8, HU2.")
		add("one", job.Wait{Reason: job.ReasonTape, Tape: "T001", Drive: "HU2"})
		r.want("only the original", "Insert T001 | Job #3, “one”, waits for it. / Put it into the drive HP Ultrium 8-SCSI · LTO-8, HU2.")
	})
}

// With two drives, the message about a tape that came out says which one it was, in the words of the
// pages.
func TestTellingWhichDriveItIsOutOf(t *testing.T) {
	whenTold(t, noon, func(r *told) {
		row := gen.SetEjectionParams{Drive: "HU2", At: 1000, State: "out", Tape: "T001"}
		if err := r.store.WriteTx(r.ctx, func(q *gen.Queries) error { return q.SetEjection(r.ctx, row) }); err != nil {
			t.Fatal(err)
		}
		found, err := r.ejectNotices(r.ctx, notices.Moment{})
		if err != nil || len(found) != 1 {
			t.Fatalf("%+v, %v", found, err)
		}
		if _, text, _ := found[0].Message(r.ctx); !strings.Contains(text, "The drive is HP Ultrium 8-SCSI · LTO-8, HU2.") {
			t.Errorf("the message is %q", text)
		}
	})
}

func TestTellingWhichTape(t *testing.T) {
	whenTold(t, noon, func(r *told) {
		r.watching()
		old := r.add("wait", waitJob{Title: "old", Drive: "HU1", Wait: &job.Wait{Reason: job.ReasonTape, Tape: "T001"}})
		r.want("its own tape", "Insert T001 | Job #1, “old”, waits for it. / Put it into the drive HP Ultrium 8-SCSI · LTO-8, HU1.")
		request, err := r.TapeRequest(r.ctx, old)
		if n := request.Notified; err != nil || n == nil || n.Title != "Insert T001" || time.Since(n.At) > 15*time.Second || n.Link != "" {
			t.Errorf("the page says %+v, %v", n, err)
		}
		blank := r.add("wait", waitJob{Title: "new", Drive: "HU2", Tapes: []string{"T002"}, Wait: &job.Wait{Reason: job.ReasonBlankTape, Generation: 8}})
		r.want("a blank tape", "Insert a blank LTO-8 tape | It becomes T002. / Job #2, “new”, waits for it. / Put it into the drive HP Ultrium 8-SCSI · LTO-8, HU2.")

		if _, err := r.SnoozeJob(r.ctx, old, time.Hour, nil); err != nil {
			t.Fatal(err)
		}
		r.pass(59 * time.Minute)
		r.want("it is snoozed")
		r.pass(2 * time.Minute)
		r.want("the reminder", "Insert T001 | Job #1, “old”, waits for it. / Put it into the drive HP Ultrium 8-SCSI · LTO-8, HU1.")

		if _, err := r.SkipJob(r.ctx, blank, nil); err != nil {
			t.Fatal(err)
		}
		r.pass(time.Hour)
		r.want("it was skipped")
		r.add("wait", waitJob{Title: "wrong", Drive: "HU2", Wait: &job.Wait{Reason: job.ReasonTape, Tape: "T001", WrongTape: "T00004L8"}})
		r.want("another tape was inserted", "Insert T001 | Job #3, “wrong”, waits for it. / Put it into the drive HP Ultrium 8-SCSI · LTO-8, HU2.")
		if request, err := r.TapeRequest(r.ctx, 2); err != nil || request.Notified != nil {
			t.Errorf("the page of the skipped job says %+v, %v", request.Notified, err)
		}
	})
}

// A job that has begun at night by itself asks for its tape in the morning. One that somebody
// has run before its time asks at once.
func TestTellingInTheMorning(t *testing.T) {
	whenTold(t, early, func(r *told) {
		r.noQuietHours()
		r.watching()
		scheduled := func(drive, tape string, in time.Duration) int64 {
			params, _ := json.Marshal(waitJob{Title: tape, Drive: drive, Wait: &job.Wait{Reason: job.ReasonTape, Tape: tape}})
			j, err := r.QueueJob(r.ctx, job.Spec{Kind: "wait", Params: params, Automatic: true, ScheduledAt: new(time.Now().Add(in))})
			if err != nil {
				t.Fatal(err)
			}
			return j.ID
		}
		id := scheduled("HU1", "T001", 10*time.Minute)
		early := scheduled("HU2", "T002", 24*time.Hour)
		r.pass(15 * time.Minute)
		if request, err := r.TapeRequest(r.ctx, id); err != nil || request.Notified != nil {
			t.Errorf("at night, the page says %+v, %v", request.Notified, err)
		}
		r.want("at night")
		if _, err := r.RunJobNow(r.ctx, early); err != nil {
			t.Fatal(err)
		}
		r.pass(time.Minute)
		r.want("somebody has run it", "Insert T002 | Job #2, “T002”, waits for it. / Put it into the drive HP Ultrium 8-SCSI · LTO-8, HU2.")
		r.pass(70 * time.Minute)
		r.want("before seven")
		r.pass(5 * time.Minute)
		r.want("at seven", "Insert T001 | Job #1, “T001”, waits for it. / Put it into the drive HP Ultrium 8-SCSI · LTO-8, HU1.")
	})
}

// noQuietHours makes the night a time like any other for the settings.
func (r *told) noQuietHours() {
	r.t.Helper()
	current, err := r.settings.Get(r.ctx)
	if err == nil {
		_, err = r.settings.Update(r.ctx, current.Version, settings.Changes{"notify.quiet_from": "23:00", "notify.quiet_to": "23:00"}, nil)
	}
	if err != nil {
		r.t.Fatal(err)
	}
}

// The second chain of a snapshot that was taken at night asks for its tape in the morning, as the
// first one does, also without quiet hours. One that somebody adds asks at once.
func TestTellingAboutTheSecondChainInTheMorning(t *testing.T) {
	t.Parallel()
	whenTold(t, early, func(r *told) {
		r.noQuietHours()
		r.watching()
		second := func(drive, tape string, automatic bool) {
			t.Helper()
			params, _ := json.Marshal(waitJob{Title: tape, Drive: drive, Wait: &job.Wait{Reason: job.ReasonTape, Tape: tape}})
			if _, err := r.QueueJob(r.ctx, job.Spec{Kind: collection.SnapshotCopyJob, Params: params, Automatic: automatic}); err != nil {
				t.Fatal(err)
			}
			r.pass(time.Minute)
		}
		second("HU1", "T001", true)
		r.want("at night")
		second("HU2", "T002", false)
		r.want("somebody has added one", "Insert T002 | Job #2, “T002”, waits for it. / Put it into the drive HP Ultrium 8-SCSI · LTO-8, HU2.")
		r.pass(time.Until(time.Date(2000, 1, 1, 6, 59, 59, 0, time.Now().Location())))
		r.want("before seven")
		r.pass(5 * time.Second)
		r.want("at seven", "Insert T001 | Job #1, “T001”, waits for it. / Put it into the drive HP Ultrium 8-SCSI · LTO-8, HU1.")
	})
}

// The second chain of snapshots waits for something that only the user can change. Each reason is
// one message, and the next reason is another one, in the next morning as for every copy or check
// that is due.
func TestTellingWhyTheSecondChainWaits(t *testing.T) {
	whenTold(t, early, func(r *told) {
		t := r.t
		r.noQuietHours()
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		log, files := slog.New(slog.DiscardHandler), catalog.New(r.store)
		r.UseCollections(collection.New(r.store, r.bus, storage.New(storage.Config{Root: t.TempDir(), Log: log, Bus: r.bus})))
		docs, err := files.AddCollection(r.ctx, catalog.Collection{Slug: "docs", Name: "Docs", LabelName: "Docs", Kind: string(collection.Snapshot), Copies: 2, CreatedAt: time.Now()})
		must(err)
		scan, err := files.StartScan(r.ctx, time.Now())
		must(err)
		_, err = files.RecordScan(r.ctx, catalog.Batch{Scan: scan, Collection: docs, Found: []catalog.Found{{Path: "docs/plan.txt", Item: "docs/plan.txt", Size: 1000, ModTime: time.Now()}}})
		must(err)
		// chain makes the tape of a chain for volume 1, as the job does.
		chain := func(job int64, copy int) (made library.Tape) {
			t.Helper()
			must(r.library.Change(r.ctx, func(tx *library.Tx) (err error) {
				_, err1 := tx.Reserve(job, library.Target{Collection: "docs", Volume: 1, Copy: copy})
				begun, err2 := tx.Begin(job, tape.Tape{Generation: 8})
				made, err = tx.Formatted(job, tape.VolumeInfo{UUID: fmt.Sprint("docs ", copy), Barcode: begun.Barcode}, tape.Usage{Capacity: 1e12, Free: 1e12})
				return errors.Join(err1, err2, err)
			}))
			return made
		}
		first := chain(10, 1)
		// snapshot takes one on the first chain, and returns its number.
		snapshot := func(job int64) (id int64) {
			t.Helper()
			must(r.store.WriteTx(r.ctx, func(q *gen.Queries) (err error) {
				tx := catalog.In(r.ctx, q)
				if id, err = tx.Freeze("docs", job, time.Now()); err != nil {
					return err
				}
				_, err = tx.PutSnapshotOnTape(id, first.Row, 1000, false)
				return errors.Join(err, tx.SnapshotDone(id))
			}))
			r.bus.Publish(events.SnapshotTaken{Collection: "docs"})
			r.pass(10 * time.Second)
			return id
		}
		const title = "The last snapshot of Docs has no copy 2 yet"

		must(r.library.SetBlankTapes(r.ctx, 1)) // T002 is promised to job 2
		taken := snapshot(10)
		r.watching()
		r.want("no blank tape", title+" | The job that writes it is added as soon as there is a blank tape that isn't planned for something else.")
		r.pass(time.Hour)
		r.want("an hour later")
		must(r.library.SetBlankTapes(r.ctx, 2))
		r.pass(10 * time.Second)
		r.want("there is one")

		// The second chain has the first snapshot, and is at another place when the next one is taken.
		second := chain(11, 2)
		must(r.store.WriteTx(r.ctx, func(q *gen.Queries) error {
			tx := catalog.In(r.ctx, q)
			_, err := tx.PutSnapshotCopy(taken, second.Row, 11, 1000, false)
			return errors.Join(err, tx.SnapshotCopyDone(11))
		}))
		_, err = r.library.AddPlace(r.ctx, library.PlaceChanges{Name: new("Office")})
		must(err)
		_, err = r.library.Arrive(r.ctx, second.ID, "office")
		must(err)
		snapshot(12)
		r.want("the same night") // one message a day is enough for what is due
		r.pass(40 * time.Minute)
		r.want("in the morning", title+" | It goes on T103, which is at Office. Bring this tape to the drive, and the job is added. Until then only one tape has this snapshot.")
		r.pass(time.Hour)
		r.want("an hour later again")
	})
}

func TestTellingProblems(t *testing.T) {
	whenTold(t, early, func(r *told) {
		r.add("wait", waitJob{Title: "fails early", Fails: true})
		r.pass(time.Second)
		r.watching()
		r.want("what was over before is no news")
		id := r.add("wait", waitJob{Title: "stops", Stops: true})
		r.want("a job has stopped", "Stopped: stops | The tape is full. / Job #2, “stops”.")
		media := r.add("wait", waitJob{Title: "media", Problem: problem.WriteError})
		r.want("a stored problem", "Write error on T001 | Why. / Job #3, “media”.")
		r.add("wait", waitJob{Title: "fails", Fails: true})
		r.want("a job has failed", "Failed: fails | Another tape than the expected one is in the drive. / Job #4, “fails”.")
		r.add("wait", waitJob{Title: "cleaning", Drive: "HU1", Wait: &job.Wait{Reason: job.ReasonCleaning}})
		r.want("the user is getting the cartridge")
		r.pass(5 * time.Minute)
		r.want("after a while", "Insert a cleaning cartridge | Job #5, “cleaning”.")

		r.pass(90 * time.Minute)
		r.want("in the morning", "3 problems are waiting for you | Stopped: stops / The tape is full. / Job #2, “stops”. / "+
			" / Write error on T001 / Why. / Job #3, “media”. /  / Insert a cleaning cartridge / Job #5, “cleaning”.")
		for _, id := range []int64{id, media, 5} {
			if _, err := r.CancelJob(r.ctx, id); err != nil {
				t.Fatal(err)
			}
		}
		r.pass(time.Hour)
		r.want("they were cancelled")

		// One night without a backup is no problem, two days are one.
		m := notices.Moment{Now: time.Now(), Since: time.Now()}
		for _, tt := range []struct {
			later time.Duration
			want  string
		}{{47 * time.Hour, ""}, {48 * time.Hour, "The catalog has no new backup"}} {
			m.Now = m.Since.Add(tt.later)
			all, err := r.problemNotices(r.ctx, m)
			got, text := "", ""
			for _, n := range all {
				if strings.HasPrefix(n.Key, "backup/") {
					got, text, _ = n.Message(r.ctx)
				}
			}
			if why, _ := r.catalog.backups.Failing(); err != nil || got != tt.want || why == "" || got != "" && text != "There was no backup yet.\n"+why {
				t.Errorf("%s without a backup: %q, %q, %v", tt.later, got, text, err)
			}
		}
	})
}

// Whoever gets the message must not look for the tape at home.
func TestTellingThatATapeIsAway(t *testing.T) {
	t.Parallel()
	for _, travels := range []bool{false, true} {
		t.Run(fmt.Sprint("on a trip=", travels), func(t *testing.T) {
			t.Parallel()
			whenTold(t, noon, func(r *told) {
				r.watching()
				name := "Family house"
				family, err := r.library.AddPlace(r.ctx, library.PlaceChanges{Name: &name})
				if err != nil {
					t.Fatal(err)
				}
				where := "at Family house"
				if travels {
					trip, err := r.library.NextTrip(r.ctx)
					if err == nil {
						trip, err = r.library.EditTrip(r.ctx, trip.ID, trip.Version, library.TripChanges{To: &family.ID, Tapes: &[]string{"T001"}})
					}
					if err == nil {
						_, err = r.library.Pack(r.ctx, trip.ID, trip.Version, nil)
					}
					if err != nil {
						t.Fatal(err)
					}
					where = "on the way to Family house"
				} else if _, err := r.library.Arrive(r.ctx, "T001", family.ID); err != nil {
					t.Fatal(err)
				}
				r.add("wait", waitJob{Title: "old", Drive: "HU1", Wait: &job.Wait{Reason: job.ReasonTape, Tape: "T001"}})
				r.want(where, "Insert T001 | T001 is "+where+", so bring it to the drive first. / Job #1, “old”, waits for it. / Put it into the drive HP Ultrium 8-SCSI · LTO-8, HU1.")
			})
		})
	}
}

func TestTellingThatAJobIsDone(t *testing.T) {
	whenTold(t, noon, func(r *told) {
		r.watching()
		r.add("long", 10*time.Minute)
		r.pass(15 * time.Minute)
		r.want("a short one")
		r.add(collection.WriteJob, 65*time.Minute)
		r.want("it runs")
		r.pass(65 * time.Minute)
		r.want("a long one", "Finished: PS5: 2 new items → Vol. 1 | Job #2 took 1 h 05 min. / Tapes: T001 and T002. / 2 files could not be read and go on waiting. / Everything that was written was read back and compared.")
		// This one only reads tapes, so it has written nothing that could be read back.
		r.add(drivecheck.Name, 65*time.Minute)
		r.pass(66 * time.Minute)
		r.want("the check of a drive", "Finished: PS5: 2 new items → Vol. 1 | Job #3 took 1 h 05 min. / Tapes: T001 and T002. / 2 files could not be read and go on waiting.")
		// A restore has compared what the tape gave, and nobody has read the files on the NAS again.
		r.add(restoring.Name, 65*time.Minute)
		r.pass(66 * time.Minute)
		r.want("a restore", "Finished: PS5: 2 new items → Vol. 1 | Job #4 took 1 h 05 min. / Tapes: T001 and T002. / 2 files could not be read and go on waiting. / Each restored file was compared with its checksum while it was read from the tape.")
		// A kind about which nobody has decided claims nothing.
		r.add("long", 65*time.Minute)
		r.pass(66 * time.Minute)
		r.want("another kind", "Finished: PS5: 2 new items → Vol. 1 | Job #5 took 1 h 05 min. / Tapes: T001 and T002. / 2 files could not be read and go on waiting.")
		last := r.add("long", 20*time.Minute)
		r.pass(15 * time.Minute)
		if _, err := r.CancelJob(r.ctx, last); err != nil {
			t.Fatal(err)
		}
		r.pass(time.Minute)
		r.want("a cancelled one")
	})
}

func TestTellingThatAJobWasDoneLongAgo(t *testing.T) {
	whenTold(t, noon, func(r *told) {
		m := notices.Moment{Now: time.Now(), Since: time.Now()}
		r.add("long", 15*time.Minute)
		r.pass(20 * time.Minute)
		for _, tt := range []struct {
			later time.Duration
			want  int
		}{{0, 1}, {22 * time.Hour, 1}, {7 * 24 * time.Hour, 0}} {
			m.Now = time.Now().Add(tt.later)
			if got, err := r.finishedNotices(r.ctx, m); err != nil || len(got) != tt.want {
				t.Errorf("%s later: %+v, %v", tt.later, got, err)
			}
		}
	})
}

func TestTellingWhatIsDue(t *testing.T) {
	whenTold(t, noon, func(r *told) {
		r.watching()
		r.want("nothing is due")
		if err := r.library.Change(r.ctx, func(tx *library.Tx) error { return tx.Suspect("T001") }); err != nil {
			t.Fatal(err)
		}
		r.pass(10 * time.Second)
		r.want("a suspect tape", "T001 is due for a check | Something went wrong with this tape, so the whole tape has to be read before you rely on it. No drive here can read it, so the check needs another one.")
		// After a check, the problem says it, and the tape does not have to be read again for that.
		if err := r.store.WriteTx(r.ctx, func(q *gen.Queries) error {
			_, err := problem.Open(r.ctx, q, 0, problem.New{Kind: problem.TapeCheck, Tape: "T001", Message: "1 file cannot be read.", Facts: problem.CheckFacts{Unreadable: 1}}, time.Now())
			return err
		}); err != nil {
			t.Fatal(err)
		}
		m := notices.Moment{Now: time.Now(), Since: time.Now()}
		if due, err := r.dueNotices(r.ctx, m); err != nil || len(due) > 0 {
			t.Errorf("after a check that has failed: %+v, %v", due, err)
		}
	})
	// Nothing runs in this one, because a year is long also on the fake clock.
	synctest.Test(t, func(t *testing.T) {
		log, st, bus := slog.New(slog.DiscardHandler), storetest.New(t), events.New()
		a := New(log, st, nil, job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: &jobtest.Drives{}}), Versions{})
		a.UseLibrary(newLibrary(t, st, bus))
		look := func(want string) {
			t.Helper()
			found, err := a.dueNotices(t.Context(), notices.Moment{Now: time.Now().UTC()})
			got := ""
			for _, n := range found {
				title, text, _ := n.Message(t.Context())
				got += n.Key + " | " + title + " | " + text
			}
			if err != nil || got != want {
				t.Errorf("%q, %v, want %q", got, err, want)
			}
		}
		look("")
		tp, err := a.library.Tape(t.Context(), "T001")
		if err != nil {
			t.Fatal(err)
		}

		// A copy waits for something that only the user can change, and then for nobody.
		connected, free := &jobtest.Drives{}, int64(0)
		a.UseCopies(copying.New(relay.Config{Log: log, Store: st, Catalog: catalog.New(st), Library: a.library, Drives: connected, Free: func(string) (int64, error) { return free, nil }}))
		look("")
		err = st.WriteTx(t.Context(), func(q *gen.Queries) error {
			tx := catalog.In(t.Context(), q)
			all, err := tx.Collections()
			all[0].Copies = 2
			return errors.Join(err, tx.Set(all[0]))
		})
		setuptest.Done(t, st, bus)
		if err != nil {
			t.Fatal(err)
		}
		look("copy/ps5/1/2/no_drive | Copy 2 of PS5 Vol. 1 is missing | No drive here can read T001 and write its copy. Both happen in the same drive.")
		shelf, err := fake.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		d, err := shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5})
		if err != nil {
			t.Fatal(err)
		}
		connected.Set(d)
		look("copy/ps5/1/2/staging | Copy 2 of PS5 Vol. 1 is missing | The staging folder must take everything that is on T001. It needs 1.0 GB free and has 0 B.")
		free = 1e15
		look("")

		time.Sleep(time.Until(*tp.NextCheckAt))
		look(fmt.Sprintf("check/T001/%d | T001 is due for a check | PS5 Vol. 1. It was formatted on %s, and the whole tape was not read since.",
			tp.NextCheckAt.Unix(), "Jan 1, 2000"))
	})
}

// TestTellingWhatIsOut has each tape that has come out by itself, or should have. The package
// ejecting has the tests of when that is.
func TestTellingWhatIsOut(t *testing.T) {
	log, st, bus := slog.New(slog.DiscardHandler), storetest.New(t), events.New()
	registry, err := drives.Open(t.Context(), log, st, bus, func(context.Context) ([]tape.Drive, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	a := New(log, st, registry, job.New(job.Config{Log: log, Store: st, Bus: bus, Drives: &jobtest.Drives{}}), Versions{})
	a.UseLibrary(newLibrary(t, st, bus))
	const why, stuck = "No job needs it, so tapeshelf has ejected it.", "No job needs it, but the drive did not give it out. Tapeshelf does not try it again. Press “Eject now”, or the button of the drive."
	tell := func(row gen.SetEjectionParams, want string) {
		t.Helper()
		row.Drive, row.At = "HU1", 1000
		if err := st.WriteTx(t.Context(), func(q *gen.Queries) error { return q.SetEjection(t.Context(), row) }); err != nil {
			t.Fatal(err)
		}
		found, err := a.ejectNotices(t.Context(), notices.Moment{})
		got := ""
		for _, n := range found {
			title, text, _ := n.Message(t.Context())
			got += n.Key + " | " + title + " | " + strings.ReplaceAll(text, "\n", " / ")
		}
		if want != "" {
			want = "eject/HU1/1000 | " + want
		}
		if err != nil || got != want {
			t.Errorf("%+v: %q, %v, want %q", row, got, err, want)
		}
	}
	tell(gen.SetEjectionParams{State: "kept", Tape: "T001"}, "")
	tell(gen.SetEjectionParams{State: "leaving", Tape: "T001"}, "")
	tell(gen.SetEjectionParams{State: "out", Tape: "T001"}, "T001 is out of the drive | "+why+" / PS5 Vol. 1. Put it into the case marked T001.")
	tell(gen.SetEjectionParams{State: "out", Blank: 1}, "A blank tape is out of the drive | "+why+" / Put it back with the other blank tapes.")
	tell(gen.SetEjectionParams{State: "out", Name: "K00003L8"}, "A tape is out of the drive | It says “K00003L8”, and is not in the catalog. / "+why)
	tell(gen.SetEjectionParams{State: "out"}, "A tape is out of the drive | It is not in the catalog. / "+why)
	tell(gen.SetEjectionParams{State: "stuck", Tape: "T001"}, "T001 does not come out of the drive | "+stuck)
	tell(gen.SetEjectionParams{State: "stuck", Blank: 1}, "A blank tape does not come out of the drive | "+stuck)
	tell(gen.SetEjectionParams{State: "stuck"}, "A tape does not come out of the drive | It is not in the catalog. / "+stuck)

	// A copy that came home for a job belongs somewhere else.
	_, err = a.library.AddPlace(t.Context(), library.PlaceChanges{Name: new("Family house")})
	err = errors.Join(err, st.WriteTx(t.Context(), func(q *gen.Queries) error {
		all, err1 := catalog.In(t.Context(), q).Collections()
		_, err2 := library.SetCopyPlaces(t.Context(), q, all[0].ID, []string{"family-house"})
		return errors.Join(err1, err2)
	}), a.library.Change(t.Context(), func(tx *library.Tx) error {
		_, err1 := tx.Reserve(3, library.Target{Collection: "ps5", Volume: 1, Copy: 2})
		begun, err2 := tx.Begin(3, tape.Tape{Generation: 5})
		_, err3 := tx.Formatted(3, tape.VolumeInfo{UUID: "copy", Barcode: begun.Barcode}, tape.Usage{Capacity: 1500, Free: 100})
		return errors.Join(err1, err2, err3, tx.Written(begun.ID, tape.Usage{Capacity: 1500, Free: 100}), tx.Fill(begun.ID))
	}))
	if err != nil {
		t.Fatal(err)
	}
	tell(gen.SetEjectionParams{State: "out", Tape: "T101"}, "T101 is out of the drive | "+why+" / PS5 Vol. 1. Put it into the case marked T101. / It belongs at Family house.")
}

// However often an exporter fails, it is one message until it gives a good answer.
func TestTellingThatAnExporterHasFailed(t *testing.T) {
	whenTold(t, noon, func(r *told) {
		t := r.t // the exporter has to end in the bubble
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		log, exporter := slog.New(slog.DiscardHandler), summarytest.Start(t)
		r.UseCollections(collection.New(r.store, r.bus, storage.New(storage.Config{Root: t.TempDir(), Log: log, Bus: r.bus})))
		r.UseSummaries(describing.New(describing.Config{
			Log: log, Collections: r.collections, Catalog: catalog.New(r.store), Bus: r.bus, Folder: filepath.Join(t.TempDir(), "summaries"),
			Dial: exporter.Dial, Size: r.store.Size, Free: func(string) (int64, error) { return 1 << 40, nil },
			Tapes: func(context.Context) ([]library.Tape, error) { return nil, nil },
		}))
		ctx, stop := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); r.summaries.Run(ctx) }()
		defer func() { stop(); <-done }()
		change := func(to collection.ExporterChanges) {
			t.Helper()
			c, err := r.collections.Get(r.ctx, "ps5")
			must(err)
			_, err = r.UpdateCollection(r.ctx, "ps5", c.Version, collection.Changes{Exporter: &to})
			must(err)
		}
		write := func() {
			t.Helper()
			_, err := r.summaries.ForWrite(r.ctx, "ps5", 1, func(string, time.Duration) {})
			must(err)
			r.pass(10 * time.Second)
		}
		byHand := func() {
			t.Helper()
			_, err := r.UpdateSummary(r.ctx, "ps5")
			must(err)
			r.pass(10 * time.Second)
		}
		const why = "No summary from the exporter at http://films:8080: nothing answers at this port; check the address, and whether the exporter is running."

		change(collection.ExporterChanges{Address: new(summarytest.Address)})
		exporter.Gone()
		write()
		r.pass(time.Minute)
		r.watching()
		r.want("what was before is no news")
		exporter.Says()
		write()
		exporter.Gone()
		byHand()
		r.want("whoever asks by hand sees it on the page")
		change(collection.ExporterChanges{Remove: true})
		change(collection.ExporterChanges{Address: new(summarytest.Address)})

		write()
		r.want("a job has asked", "The exporter of PS5 has failed | "+why+" / It has never given a summary, so new tapes get none. They are written all the same.")
		for range 3 {
			write()
			byHand()
			r.pass(12 * time.Hour)
		}
		r.want("it fails again and again")

		exporter.Says()
		at := time.Now()
		write()
		r.pass(time.Hour)
		exporter.Gone()
		write()
		r.want("it is night, and a tape is written all the same")
		r.pass(8 * time.Hour)
		last := "New tapes get the last good summary, from " + format.DateTime(at, time.Now()) + ". They are written all the same."
		all := r.recorder.Take()
		if len(all) != 1 || !strings.HasSuffix(all[0].Text, last) || !slices.Equal(all[0].To, []notify.Channel{notify.Email, notify.Extra}) {
			t.Errorf("after a good answer, the messages are %+v, want one with %q", all, last)
		}
		change(collection.ExporterChanges{Remove: true})
		r.pass(time.Hour)
		r.want("the exporter was removed")
	})
}

// Somebody is told once about a tape without an end of data, as soon as it is known what is only there, and not if
// that is nothing.
func TestTellsOnceAboutATapeWithoutAnEnd(t *testing.T) {
	whenTold(t, noon, func(r *told) {
		r.watching()
		do := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		do(r.library.Change(r.ctx, func(tx *library.Tx) error { return errors.Join(tx.SetUnlisted("T001", true), tx.NoEnd("T001")) }))
		r.pass(time.Hour)
		r.want("nobody has counted")
		do(r.library.CountNoEnd(r.ctx))
		r.pass(time.Minute)
		r.want("counted", "T001 has no end of data | The power was gone while this tape was written, and now its end of data is missing."+
			" tapeshelf cannot say yet whether everything on it exists somewhere else. tapeshelf can still restore from it. Do not repair this tape with ltfsck or another program, because that has made tapes unreadable.")
		r.pass(26 * time.Hour)
		r.want("the next morning")
	})
	n := problemNotice(Problem{ID: 1, Kind: ProblemTapeNoEnd, Tape: "T001", NoEnd: problem.NoEndFacts{Counted: true, OnlyFiles: 1_204}})
	if _, text, err := n.Message(t.Context()); err != nil || !n.Once || n.Unsure || !strings.Contains(text, "1,204 files on it exist nowhere else.") {
		t.Errorf("with files that only the tape has, the message is %q, %v, %+v", text, err, n)
	}
}

// Every problem has a title of its own, also a new kind.
func TestTitlesOfProblems(t *testing.T) {
	var all []Problem
	for i, kind := range problem.Kinds() {
		all = append(all, Problem{ID: int64(i + 1), Kind: ProblemKind(kind), Tape: "T001", Message: "Why.", Job: &job.Job{ID: 57, Title: "PS5"}})
	}
	for _, reason := range []scan.Reason{scan.Unreachable, scan.Missing, scan.Empty, scan.MostlyGone, scan.Changed, scan.Forbidden} {
		all = append(all, Problem{Kind: ProblemFolder, Path: "/storage/" + string(reason), Scan: &scan.Problem{Reason: reason, Message: "Why.", Deletion: &scan.Deletion{}}})
	}
	for _, reason := range []job.Reason{job.ReasonSource, job.ReasonDrive, job.ReasonCleaning, job.ReasonDecision} {
		all = append(all, Problem{Kind: ProblemJob, Job: &job.Job{ID: 57, Title: "PS5", State: job.Waiting, Wait: &job.Wait{Reason: reason}}})
	}
	keys := map[string]bool{}
	for _, p := range all {
		n := problemNotice(p)
		title, text, err := n.Message(t.Context())
		if err != nil || title == "" || title == string(p.Kind) || text == "" || keys[n.Key] || !strings.HasPrefix(n.Page, "/") {
			t.Errorf("%s: %+v %q, %q, %v", p.Kind, n, title, text, err)
		}
		keys[n.Key] = true
	}
}

func TestNotifiesOnlyWithAWay(t *testing.T) {
	for _, tt := range []struct {
		name  string
		env   []string
		rules []config.NotifyRule
		want  bool
	}{
		{"nothing is set up", nil, nil, false},
		{"the phone", []string{"TAPESHELF_NTFY_URL=https://ntfy.example.org/topic"}, nil, true},
		{"only email, which the rule does not want", []string{"TAPESHELF_SMTP_URL=smtps://mail.example.org", "TAPESHELF_MAIL_TO=you@example.org"}, nil, false},
		{"another service", []string{"TAPESHELF_NOTIFY_URLS=gotify://example.org/token"}, nil, true},
		{"the rule is switched off", []string{"TAPESHELF_NTFY_URL=https://ntfy.example.org/topic"}, []config.NotifyRule{{Event: config.EventTapeNeeded}}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			log, st := slog.New(slog.DiscardHandler), storetest.New(t)
			cfg, err1 := config.Load(append(tt.env, "TAPESHELF_DATA_DIR="+t.TempDir()))
			current, err2 := settings.Open(t.Context(), cfg, st)
			if err := errors.Join(err1, err2); err != nil {
				t.Fatal(err)
			}
			if tt.rules != nil {
				if _, err := current.Update(t.Context(), 1, settings.Changes{"notify.rules": tt.rules}, nil); err != nil {
					t.Fatal(err)
				}
			}
			a := New(log, st, nil, nil, Versions{})
			a.UseSettings(current)
			a.UseNotifier(notify.New(t.Context(), log, current.Get, cfg.Secrets))
			if got, err := a.tellsAboutTapes(t.Context()); err != nil || got != tt.want {
				t.Errorf("%t, %v", got, err)
			}
		})
	}
}

// A job's persisted wait is the input to the notifier. Stop its engine before
// changing that input, so it cannot overwrite the wait being tested.
func TestTapeMessagesFollowTheGenerationButNotTheDrive(t *testing.T) {
	t.Parallel()
	whenTold(t, noon, func(r *told) {
		id := r.add("wait", waitJob{Title: "new", Drive: "HU1", Tapes: []string{"T002"}, Wait: &job.Wait{Reason: job.ReasonBlankTape, Generation: 5}})
		r.jobs.Stop()
		r.watching()
		r.want("the first generation", "Insert a blank LTO-5 tape | It becomes T002. / Job #1, “new”, waits for it. / Put it into the drive HP Ultrium 8-SCSI · LTO-8, HU1.")
		change := func(generation tape.Generation, drive string) {
			t.Helper()
			w, err := json.Marshal(job.Wait{Reason: job.ReasonBlankTape, Generation: generation, Drive: drive})
			if err == nil {
				err = r.store.WriteTx(r.ctx, func(q *gen.Queries) error {
					return q.UpdateJob(r.ctx, gen.UpdateJobParams{ID: id, State: string(job.Waiting), Wait: new(string(w)), Drive: drive, HoldsDrive: 1})
				})
			}
			if err != nil {
				t.Fatal(err)
			}
			r.bus.Publish(events.JobUpdated{Job: id})
			r.pass(10 * time.Second)
		}
		change(8, "HU1")
		r.want("another blank generation", "Insert a blank LTO-8 tape | It becomes T002. / Job #1, “new”, waits for it. / Put it into the drive HP Ultrium 8-SCSI · LTO-8, HU1.")
		change(8, "HU2")
		r.want("the same blank tape in another drive")
	})
}
