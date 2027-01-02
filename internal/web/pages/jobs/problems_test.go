package jobs

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

func sampleProblems(t *testing.T, s fixture.Scenario) app.Problems {
	t.Helper()
	p, err := fixture.Open(s).Problems(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// folder is a problem of a scan. d may be nil.
func folder(path string, reason scan.Reason, d *scan.Deletion) app.Problem {
	return app.Problem{
		Kind: app.ProblemFolder, OpenedAt: *at(3, 4), Collection: "movies", CollectionName: "Movies",
		Scan: &scan.Problem{Path: path, Reason: reason, Message: path + " does not answer. Check the server or the disk from which it comes.", Deletion: d},
	}
}

func deletion(files, notOnTape int64) *scan.Deletion {
	return &scan.Deletion{Amount: catalog.Amount{Files: files, Bytes: files * 5e9}, NotOnTape: catalog.Amount{Files: notOnTape, Bytes: notOnTape * 5e9}, Version: "v1"}
}

// real are the problems that the application can have today.
func real(t *testing.T) []app.Problem {
	all := states(t)
	stopped, source := all["stopped"], all["source"]
	return []app.Problem{
		{Kind: app.ProblemJob, Job: &stopped},
		{Kind: app.ProblemJob, Job: &source},
		folder("/storage/movies/2025", scan.Empty, deletion(90, 2)),
		folder("/storage/movies/2024", scan.Missing, deletion(1, 1)),
		folder("/storage/movies/2023", scan.Unreachable, nil),
		dirty(tape.AlertCleanPeriodic),
	}
}

// stored are the problems of jobs as the application has them: what is not known yet is empty.
func stored(t *testing.T) map[string]app.Problem {
	all := states(t)
	stopped, waits, runs := all["stopped"], all["source"], all["stopped"]
	runs.State = job.Running
	unreachable := app.Problem{
		ID: 11, Kind: app.ProblemSource, Job: &waits, Collection: "ps5", CollectionName: "PS5", Path: "/storage/ps5",
		Why: "The share that was mounted at /storage/ps5 is not there. Mount it again.", RetryEvery: 15 * time.Minute, RetryFor: 6 * time.Hour,
	}
	trying, gaveUp := unreachable, unreachable
	trying.Job, trying.Tape, trying.Items, trying.ItemsLeft = &runs, "T008", 2, 1
	gaveUp.Job, gaveUp.Tape, gaveUp.Items, gaveUp.ItemsLeft = &stopped, "T008", 2, 1
	snapshot, takes := unreachable, waits
	takes.Kind = collection.SnapshotJob
	snapshot.Job = &takes
	write := app.Problem{ID: 12, Kind: app.ProblemWriteError, Job: &stopped, Drive: "HU1", Collection: "ps5", CollectionName: "PS5", Message: "The drive could not format the blank tape."}
	verify := write
	verify.ID, verify.Kind, verify.Tape, verify.Volume, verify.Message = 13, app.ProblemVerifyFailed, "T008", "PS5 Vol. 3", "T008 did not have what was written to it."
	unreadable, small := verify, verify
	unreadable.ID, unreadable.Kind, unreadable.Message = 16, app.ProblemTapeUnreadable, "LTFS could not read T008. Clean the drive and try again."
	small.ID, small.Kind, small.Message = 17, app.ProblemTapeTooSmall, "T008 is empty and has room for only 90 GB, so nothing of what waits in PS5 fits on it."
	drive := app.Problem{ID: 14, Kind: app.ProblemDriveGone, Job: &stopped, Drive: "HU1", Message: "The drive was gone 3 times.", Gone: problem.GoneFacts{Times: 3}}
	ltfs, both := drive, drive
	ltfs.Message, ltfs.Gone.Ended = "LTFS ended 3 times.", 3
	both.Message, both.Gone.Ended = "The job was interrupted 3 times.", 1
	return map[string]app.Problem{
		"unreadable": unreadable, "small": small, "unreachable": unreachable, "trying": trying, "gave up": gaveUp, "write": write, "verify": verify, "snapshot": snapshot,
		"command": {ID: 15, Kind: app.ProblemCommand, Job: &stopped, CollectionName: "Docs", Message: "The command that runs before each snapshot of Docs has failed with the exit code 3."},
		"drive":   drive, "ltfs": ltfs, "drive and ltfs": both,
	}
}

func dirty(alerts ...tape.Alert) app.Problem {
	info := tape.DriveInfo{Serial: "HU10427XJK", Vendor: "HP", Model: "Ultrium 5-SCSI", Generation: 5}
	return app.Problem{Kind: app.ProblemDriveDirty, Drive: info.Serial, Dirty: &drives.Drive{DriveInfo: info, Alerts: alerts}}
}

func TestProblemFragments(t *testing.T) {
	for name, p := range map[string]app.Problems{
		"mockup":   sampleProblems(t, fixture.Everyday),
		"real":     {All: real(t), More: 1_200},
		"none":     sampleProblems(t, fixture.FreshInstall),
		"scanning": {Scanning: true},
	} {
		golden.Check(t, "problems-"+name, Problems(newProblems(p, golden.Now)))
	}
	for name, p := range map[string]app.Problems{
		"none": {}, "examples": {Examples: true, All: real(t)}, "one": {All: real(t)[:1]}, "many": {All: real(t), More: 1_200},
	} {
		golden.Check(t, "problem-note-"+name, ProblemNote(newProblemNote(p)))
	}
}

// noEnd is the card about a tape without an end of data in the sample data.
func noEnd(t *testing.T) app.Problem {
	t.Helper()
	_, p, err := fixture.Open(fixture.Everyday).NoEnd(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// The card says where the files are now, and what somebody can do. Nothing on it changes the tape.
func TestTapeWithoutAnEnd(t *testing.T) {
	golden.Check(t, "problems-no-end", Problems(newProblems(app.Problems{All: []app.Problem{noEnd(t)}}, golden.Now)))

	const list, what = "See the files", "What to do now"
	for name, tt := range map[string]struct {
		change func(*app.Problem)
		says   string
		not    string
		links  string
	}{
		"nobody has counted": {func(p *app.Problem) { p.NoEnd = problem.NoEndFacts{FoundAt: p.NoEnd.FoundAt} }, "tapeshelf is looking now where else its files are.", "Of 0 files", what},
		"many files":         {func(*app.Problem) {}, "Of 24,310 files on it, 24,201 are on the NAS and 109 (3.1 GB) exist nowhere else.", "", "Choose what to restore " + list + " " + what},
		"one file": {func(p *app.Problem) {
			f := &p.NoEnd
			f.Files, f.OnNASFiles, f.OnTapesFiles, f.OnlyFiles, f.OnlyBytes = 6, 3, 2, 1, 5e9
			f.Only = []problem.FileVersion{{File: 88213, Version: 2}}
		}, "Of 6 files on it, 3 are on the NAS, 2 are on another tape that counts and 1 (5.0 GB) exists nowhere else.", "", "Restore 1 file " + list + " " + what},
		"nobody knows all of it": {func(p *app.Problem) {
			f := &p.NoEnd
			f.OnNASFiles, f.OnlyFiles, f.Unknown = f.Files, 0, true
		}, "nobody can say whether they exist somewhere else", "Restore what exists nowhere else", what},
		"not seen":  {func(p *app.Problem) { p.NoEnd.NotSeenFiles = 2 }, "no scan has seen 2 files of these on the NAS", "", "Choose what to restore " + list + " " + what},
		"snapshots": {func(p *app.Problem) { p.Snapshots = true }, "The next snapshot begins a new one with a full copy", "with the next job", "Choose what to restore " + list + " " + what},
	} {
		p := noEnd(t)
		tt.change(&p)
		vm := newProblem(p, golden.Now)
		text := strings.Join(vm.Text, " ")
		var links []string
		for _, b := range vm.Buttons {
			if b.Action.URL != "" || b.Link.Href == "" {
				t.Errorf("%s: a button of the card changes something: %+v", name, b)
			}
			links = append(links, b.Link.Label)
		}
		if !strings.Contains(text, tt.says) || tt.not != "" && strings.Contains(text, tt.not) || !strings.Contains(text, "Do not repair this tape with ltfsck") || strings.Join(links, " ") != tt.links {
			t.Errorf("%s: the card says %q with the links %q", name, text, links)
		}
		if name == "one file" && vm.Buttons[0].Link.Href != routes.RestoreWith(routes.RestoreView{Files: []string{"88213:2"}}) {
			t.Errorf("the restore is %s", vm.Buttons[0].Link.Href)
		}
		if name == "many files" && vm.Buttons[0].Link.Href != routes.RestoreWith(routes.RestoreView{Tape: "T005"}) {
			t.Errorf("the restore of many files is %s", vm.Buttons[0].Link.Href)
		}
	}
}

// The card says how much exists only on the tape, what a power cut would do, and what each answer costs.
func TestTheOnlyCopy(t *testing.T) {
	card, err := fixture.Open(fixture.Everyday).OnlyCopy(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	golden.Check(t, "problems-only-copy", Problems(newProblems(app.Problems{All: []app.Problem{card}}, golden.Now)))

	const both = "*Add to this tape=continue, Use a blank tape=use_blank_tape"
	for name, tt := range map[string]struct {
		facts   problem.OnlyCopyFacts
		title   string
		says    []string
		not     string
		buttons string
	}{
		"an archive": {
			problem.OnlyCopyFacts{Files: 1_204, Bytes: 82e9}, "T008 has files that exist nowhere else",
			[]string{"1,204 files, 82 GB, exist only on T008, and the job would add to this tape.", "If the power is cut", "nobody asks about T008 again. “Use a blank tape” costs a blank tape: T008 gets nothing more, and the room", "such as a second copy, nobody is asked."}, "chain", both,
		},
		"one file, in doubt": {
			problem.OnlyCopyFacts{Files: 1, Bytes: 5e9, Unsure: 1}, "T008 has files that exist nowhere else",
			[]string{"1 file, 5.0 GB, exists only on T008", "For all of them, the NAS or another tape should have a copy, but that is not certain"}, "", both,
		},
		"some in doubt": {
			problem.OnlyCopyFacts{Files: 1_300, Bytes: 5e9, Unsure: 1_200, Unknown: true}, "T008 has files that exist nowhere else",
			[]string{"For 1,200 of them, the NAS", "The tape can also have files that the catalog does not know."}, "", both,
		},
		"nobody knows the files": {
			problem.OnlyCopyFacts{Unknown: true}, "T008 may have files that exist nowhere else",
			[]string{"The catalog does not know everything that is on this tape"}, "0 files", both,
		},
		"a chain": {
			problem.OnlyCopyFacts{Files: 3, Bytes: 700, Chain: true}, "T008 has files that exist nowhere else",
			[]string{"T008 gets nothing more, its chain of snapshots ends, and this snapshot is a full copy on the new tape."}, "the room", both,
		},
		"a full tape that lacks files": {
			problem.OnlyCopyFacts{Files: 3, Bytes: 700, Adds: true}, "T008 has files that exist nowhere else",
			[]string{"If you do not want that, cancel the job. Then the tape stays as it is, without the files that it lacks."}, "blank tape", "*Add to this tape=continue, Cancel job",
		},
	} {
		p := card
		p.OnlyCopy = tt.facts
		vm := newProblem(p, golden.Now)
		text := strings.Join(vm.Text, " ")
		for _, says := range tt.says {
			if !strings.Contains(text, says) {
				t.Errorf("%s: the card does not say %q, but %q", name, says, text)
			}
		}
		if tt.not != "" && strings.Contains(text, tt.not) {
			t.Errorf("%s: the card says %q", name, text)
		}
		var buttons []string
		for _, b := range vm.Buttons {
			label := b.Action.Label
			if b.Action.Value != "" {
				label += "=" + b.Action.Value
			}
			if b.Action.Kind == ui.BtnPrimary {
				label = "*" + label
			}
			buttons = append(buttons, label)
		}
		if got := strings.Join(buttons, ", "); got != tt.buttons || vm.Title != tt.title || vm.Meta != "job #57 · PS5 Vol. 3" {
			t.Errorf("%s: the card %q, %q has the buttons %q, want %q", name, vm.Title, vm.Meta, got, tt.buttons)
		}
	}
}

func TestProblemCards(t *testing.T) {
	type card struct {
		title, meta string
		box         ui.BoxKind
		says        string
		buttons     string
	}
	sample := sampleProblems(t, fixture.Everyday).All
	stored, lost, damaged, snapshots := stored(t), sample[4], sample[4], sample[4]
	snapshots.Snapshots = true
	now := lost.Check // the card says what is true now, if somebody has looked
	now.Lost, now.OnTapes = 3, 6
	lost.CheckNow, damaged.CheckNow = &now, nil
	damaged.Check = problem.CheckFacts{Files: 5, Description: true}
	unlisted := damaged
	unlisted.Check = problem.CheckFacts{Files: 5, Unlisted: true}
	older, given := unlisted, unlisted // nothing rebuilds an older copy
	older.Older, given.Older, given.Damaged = true, true, true
	changed := folder("/storage/new", scan.Changed, nil)
	changed.CollectionName, changed.Collection = "", ""
	for _, tt := range []struct {
		problem app.Problem
		want    card
	}{
		{sample[0], card{"Stopped by a power cut", "job #57 · PS5 → T008", ui.BoxWarn, "Writing stopped on Dec 18, 03:12. If the drive kept its power, everything up to the last saved index, on Dec 18, 02:58, is safe", "*Continue · insert T008=continue, Later=later"}},
		{sample[1], card{"A folder can't be reached", "job #58 · Family archive → T010", ui.BoxWarn, "28 of 6,519 items are left. tapeshelf tries again every 15 min for 6 h.", "Try now=retry, Finish without them, add them later=finish_without"}},
		{sample[2], card{"A folder is empty, and not everything from it is on tape", "scan, Dec 18, 21:05 · Retro Games", ui.BoxWarn, "Safe on tape: 371,540 files. Not on tape: 41,589 files, 630 GB.", "Look again, Show the files /collections/retro-games/files, I deleted them?"}},
		{sample[3], card{"Write error on T011", "job #59 · Retro Games Vol. 2", ui.BoxBad, "a media error at 420 GB", "*Insert a blank tape=use_blank_tape, Clean the drive first"}},
		{sample[4], card{"T001 failed its check", "check · PS5 Vol. 1", ui.BoxBad, "2,140 of 12,903 files can't be read. Every one of them still exists on the NAS or on another copy at Family house.", "*Rebuild the tape /tapes/T001/rebuild, Check again=check_again, Show the files /tapes/T001/unreadable"}},
		{lost, card{"T001 failed its check", "check · PS5 Vol. 1", ui.BoxBad, "3 of them exist nowhere else", "*Rebuild the tape /tapes/T001/rebuild, Check again=check_again, Show the files /tapes/T001/unreadable"}},
		{damaged, card{"T001 failed its check", "check · PS5 Vol. 1", ui.BoxBad, "The description that the tape has of itself", "*Rebuild the tape /tapes/T001/rebuild, Check again=check_again"}},
		{unlisted, card{"T001 failed its check", "check · PS5 Vol. 1", ui.BoxBad, "There are also files on the tape that the catalog does not know, and not all of them can be read.", "*Rebuild the tape /tapes/T001/rebuild, Check again=check_again"}},
		{older, card{"T001 failed its check", "check · PS5 Vol. 1", ui.BoxBad, "restore what only this tape has now, while it still counts", "*What to do now /tapes/T001/rebuild, Check again=check_again"}},
		{given, card{"T001 failed its check", "check · PS5 Vol. 1", ui.BoxBad, "restore what only this tape has, to a folder of a collection", "*What to do now /tapes/T001/rebuild, Check again=check_again"}},
		{snapshots, card{"T001 failed its check", "check · PS5 Vol. 1", ui.BoxBad, "2,140 of 12,903 files", "*What to do now /tapes/T001/rebuild, Check again=check_again, Show the files /tapes/T001/unreadable"}},
		{real(t)[0], card{"Stopped with a problem", "job #57 · PS5: 2 new items → Vol. 3 · T008", ui.BoxBad, "T008 is full. Other jobs may use the drive", "*Continue, Cancel job?"}},
		{real(t)[1], card{"Waiting for a folder", "job #57 · PS5: 2 new items → Vol. 3 · T008", ui.BoxWarn, "A folder on the NAS cannot be read. The job goes on by itself", "Skip, run the next job, Remind me in 1 h, Cancel job?"}},
		{real(t)[2], card{"A folder is empty, and not everything from it is on tape", "scan, Dec 18, 03:04 · Movies", ui.BoxWarn, "Safe on tape: 88 files. Not on tape: 2 files, 10 GB.", "Look again, Show the files /collections/movies/files, I deleted them?"}},
		{real(t)[3], card{"A folder is gone, and not everything from it is on tape", "scan, Dec 18, 03:04 · Movies", ui.BoxWarn, "Nothing from it is on tape yet: 1 file, 5.0 GB.", "Look again, Show the files /collections/movies/files, I deleted them?"}},
		{real(t)[4], card{"A folder can't be reached", "scan, Dec 18, 03:04 · Movies", ui.BoxWarn, "does not answer. Check the server or the disk from which it comes. The files that tapeshelf knows", "Look again"}},
		{real(t)[5], card{"The drive asks for cleaning", "HP Ultrium 5-SCSI · LTO-5 · HU10427XJK", ui.BoxWarn, "insert an LTO Universal cleaning cartridge", "Clean the drive first"}},
		{dirty(20, 22), card{"The drive asks for cleaning", "HP Ultrium 5-SCSI · LTO-5 · HU10427XJK", ui.BoxWarn, "was used up and has not cleaned the drive. Take another one. When no job", "Clean the drive first"}},
		{stored["unreachable"], card{"A folder can't be reached", "job #57 · PS5", ui.BoxWarn, "Mount it again. tapeshelf tries again every 15 min for 6 h.", "Try now=retry, Finish without them, add them later=finish_without"}},
		{stored["trying"], card{"A folder can't be reached", "job #57 · PS5 → T008", ui.BoxWarn, "1 of 2 items are left. tapeshelf is trying again now.", ""}},
		{stored["gave up"], card{"A folder can't be reached", "job #57 · PS5 → T008", ui.BoxWarn, "tapeshelf has tried again for 6 h and has stopped the job", "Try now=retry, Finish without them, add them later=finish_without"}},
		{stored["write"], card{"Write error on a blank tape", "job #57 · PS5", ui.BoxBad, "The drive could not format", "*Insert a blank tape=use_blank_tape, Clean the drive first"}},
		{stored["verify"], card{"T008 does not keep what is written to it", "job #57 · PS5 Vol. 3", ui.BoxBad, "T008 did not have", "*Insert a blank tape=use_blank_tape, Clean the drive first"}},
		{stored["unreadable"], card{"LTFS can't read T008", "job #57 · PS5 Vol. 3", ui.BoxBad, "Clean the drive and try again.", "*Try again=retry, Clean the drive first, Go on without T008=use_blank_tape"}},
		{stored["small"], card{"Nothing that waits fits on T008", "job #57 · PS5 Vol. 3", ui.BoxWarn, "has room for only 90 GB", "*Insert a blank tape=use_blank_tape"}},
		{stored["drive"], card{"The drive was gone several times", "job #57 · PS5: 2 new items → Vol. 3", ui.BoxBad, "The drive was gone 3 times.", "*Continue=continue"}},
		{stored["ltfs"], card{"LTFS ended several times", "job #57 · PS5: 2 new items → Vol. 3", ui.BoxBad, "LTFS ended 3 times.", "*Continue=continue"}},
		{stored["drive and ltfs"], card{"The drive was gone, and LTFS ended", "job #57 · PS5: 2 new items → Vol. 3", ui.BoxBad, "interrupted 3 times.", "*Continue=continue"}},
		{stored["command"], card{"The command before the snapshot of Docs has failed", "job #57 · Docs", ui.BoxWarn, "failed with the exit code 3", "*Run it again=retry, Show its output /jobs/57/log"}},
		{stored["snapshot"], card{"A folder can't be reached", "job #57 · PS5", ui.BoxWarn, "Mount it again.", "Try now=retry, Finish without a snapshot=finish_without"}},
		{changed, card{"A folder has changed during the scan", "scan, Dec 18, 03:04", ui.BoxWarn, "", "Look again"}},
		{folder("/storage/x", scan.Forbidden, nil), card{"A folder could not be scanned", "scan, Dec 18, 03:04 · Movies", ui.BoxWarn, "", "Look again"}},
	} {
		vm := newProblem(tt.problem, golden.Now)
		got := card{title: vm.Title, meta: vm.Meta, box: vm.Box, says: strings.Join(vm.Text, " ")}
		var buttons []string
		for _, b := range vm.Buttons {
			label, kind := b.Link.Label+" "+b.Link.Href, b.Link.Kind
			if a := b.Action; a.URL != "" {
				label, kind = a.Label, a.Kind
				if a.Value != "" {
					label += "=" + a.Value
				}
				if a.Confirm != "" {
					label += "?"
				}
				if a.Target != "#"+problemsID || a.Of == "" {
					t.Errorf("%s: the button %+v changes something else, or does not say what it means", tt.want.title, a)
				}
			}
			if kind == ui.BtnPrimary {
				label = "*" + label
			}
			buttons = append(buttons, label)
		}
		got.buttons = strings.Join(buttons, ", ")
		if !strings.Contains(got.says, tt.want.says) {
			t.Errorf("%s says %q, want %q", tt.want.title, got.says, tt.want.says)
		}
		if got.says = tt.want.says; got != tt.want {
			t.Errorf("%+v\nwant %+v", got, tt.want)
		}
	}
}

// Every way in which files can exist somewhere else has its words.
func TestTapeCheckText(t *testing.T) {
	for want, f := range map[string]problem.CheckFacts{
		"1 of 9 files can't be read. Every one of them still exists on the NAS.":                              {Files: 9, Unreadable: 1, OnNAS: 1},
		"2 of 9 files can't be read. Every one of them still exists on another copy at Office.":               {Files: 9, Unreadable: 2, OnTapes: 2, CopyPlace: "Office"},
		"3 of 9 files can't be read. Every one of them still exists on the NAS or on another copy.":           {Files: 9, Unreadable: 3, OnNAS: 1, OnTapes: 2},
		"3 of 9 files can't be read. 1 of them exists nowhere else, and the others do.":                       {Files: 9, Unreadable: 3, OnNAS: 2, Lost: 1},
		"3 of 9 files can't be read. tapeshelf knows no other place with them.":                               {Files: 9, Unreadable: 3, Lost: 3},
		"1 of 1 file can't be read. tapeshelf knows no other place with them. " + copy.ProblemTapeDescription: {Files: 1, Unreadable: 1, Lost: 1, Description: true},
	} {
		if got := strings.Join(tapeCheckText(f, ""), " "); got != want {
			t.Errorf("%+v: %s", f, got)
		}
	}
}

// The button sends exactly what the card shows, and says what it means before that.
func TestIDeletedThem(t *testing.T) {
	vm := newProblem(real(t)[2], golden.Now)
	last := vm.Buttons[len(vm.Buttons)-1].Action
	if want := (DeletionVM{FormID: vm.ID + "-form", Path: "/storage/movies/2025", Version: "v1"}); vm.Deletion == nil || *vm.Deletion != want || last.Form != want.FormID {
		t.Errorf("%+v, sent by %+v", vm.Deletion, last)
	}
	for _, want := range []string{"/storage/movies/2025", "counts 90 files as deleted", "On no tape: 2 files, 10 GB.", "Nothing is deleted from the NAS or from a tape"} {
		if !strings.Contains(last.Confirm, want) {
			t.Errorf("the question is %q, want %q in it", last.Confirm, want)
		}
	}
	// After a recovery, the words are those of the scan.
	p := folder("/storage/movies/2025", scan.MostlyGone, deletion(90, 0))
	vm = newProblem(p, golden.Now)
	last = vm.Buttons[len(vm.Buttons)-1].Action
	if vm.Title != copy.ProblemNotFound || !slices.Equal(vm.Text, []string{p.Scan.Message}) || vm.Deletion == nil || !strings.Contains(last.Confirm, "Did you delete 90 files in /storage/movies/2025?") {
		t.Errorf("%+v, sent by %+v", vm, last)
	}
	if newProblem(real(t)[4], golden.Now).Deletion != nil {
		t.Error("a folder that does not answer can count as deleted")
	}
}

// Every card has an id of its own, which no other problem takes over.
func TestIDsOfProblems(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range append(sampleProblems(t, fixture.Everyday).All, real(t)...) {
		id := newProblem(p, golden.Now).ID
		if seen[id] && p.Job == nil {
			t.Errorf("two problems have the id %s", id)
		}
		seen[id] = true
	}
	stopped := job.Job{ID: 2, State: job.Stopped}
	if one, other := (app.Problem{ID: 2, Kind: app.ProblemPowerCut}), (app.Problem{Kind: app.ProblemJob, Job: &stopped}); problemCardID(one) == problemCardID(other) {
		t.Error("a problem and a job with the same number have the same id")
	}
}

func TestProblemCount(t *testing.T) {
	for _, tt := range []struct {
		p    app.Problems
		want string
	}{
		{app.Problems{}, ""}, {app.Problems{All: real(t)[:1]}, "1 problem is waiting for you."},
		{app.Problems{All: real(t), More: 7}, "13 problems are waiting for you."}, {app.Problems{All: real(t), Examples: true}, ""},
	} {
		if got := newProblemNote(tt.p).Open; got != tt.want {
			t.Errorf("the page Jobs says %q, want %q", got, tt.want)
		}
		if got := newProblems(tt.p, golden.Now).Summary; got != tt.want && !tt.p.Examples {
			t.Errorf("the page Problems says %q, want %q", got, tt.want)
		}
	}
}

// The examples of the sample data say so below the title, so that the cards begin at the top of
// the page, beside the side column.
func TestProblemsExamples(t *testing.T) {
	t.Parallel()
	examples := app.Problems{All: real(t), Examples: true}
	if got := problemsSub(examples); got != "When something goes wrong, the job stops in a safe place and waits here for you. These are examples of what that looks like." {
		t.Errorf("with examples: %s", got)
	}
	if got := problemsSub(app.Problems{All: real(t)}); got != "When something goes wrong, the job stops in a safe place and waits here for you." {
		t.Errorf("without examples: %s", got)
	}
	vm := newProblems(examples, golden.Now)
	if problemStatusClass(vm) != "visually-hidden" || vm.Status == "" {
		t.Errorf("with examples, the status line is %q in %q", vm.Status, problemStatusClass(vm))
	}
	if vm := newProblems(app.Problems{All: real(t)}, golden.Now); problemStatusClass(vm) != "soft" {
		t.Errorf("a real list has its status line: %+v", vm)
	}
}

func TestProblemsPage(t *testing.T) {
	rec := ask(newRecorder().handler(t).ProblemsPage, "GET", "/problems", "/problems")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	golden.CheckPage(t, "problems-page", rec.Body.String())

	// Without the problems, the page has the menu and the message.
	a := newRecorder()
	a.noProblem = fault.New(fault.SourceUnreachable, "The catalog is being replaced.")
	rec = ask(a.handler(t).ProblemsPage, "GET", "/problems", "/problems")
	if rec.Code == http.StatusOK || !strings.Contains(rec.Body.String(), "The catalog is being replaced.") {
		t.Errorf("status %d:\n%s", rec.Code, rec.Body.String())
	}
}

func TestLargeCheckCardUsesStoredFacts(t *testing.T) {
	t.Parallel()
	p := app.Problem{
		ID: 1, Kind: app.ProblemTapeCheck, Tape: "T001", Volume: "Games Vol. 1",
		Check: problem.CheckFacts{Files: 30_000, Unreadable: 20_001, OnNAS: 20_000, Lost: 1},
	}
	vm := newProblem(p, golden.Now)
	text := strings.Join(vm.Text, " ")
	for _, want := range []string{
		"The last check has found this, and the NAS or the other tapes may have changed since.",
		"20,001 of 30,000 files can't be read. 1 of them exists nowhere else, and the others do.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the card says %q, want %q", text, want)
		}
	}
}
