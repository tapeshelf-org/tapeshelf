package app

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

const tb = 1_000_000_000_000

// home has two collections with two copies on tapes of one generation: PS5 has a full volume with its
// copy, one that waits for its copy, and an open one, and Docs has a chain with a copy. The drive
// has all jobs, and nobody has another one.
func home(g tape.Generation) MigrationState {
	s := MigrationState{Drives: []drives.Drive{driveOf("OLD", g, drives.RoleAll)}, Version: "v", Blank: new(4), StartNow: map[string]tape.Generation{}}
	for n := range 30 {
		s.Numbers = append(s.Numbers, fmt.Sprintf("T%03d", n+11))
	}
	ps5 := collection.Collection{ID: "ps5", Name: "PS5", LabelName: "PS5", Kind: collection.Archive, State: collection.Active, Copies: 2,
		Settings: collection.Settings{Archive: &collection.ArchiveSettings{StartVolumeAt: tb / 5}}}
	docs := collection.Collection{ID: "docs", Name: "Docs", LabelName: "Docs", Kind: collection.Snapshot, State: collection.Active, Copies: 2}
	docs.Statistics.Bytes, docs.Statistics.OnTapeBytes = tb/10, tb/10
	size := plan.Capacity(g)
	add := func(c *collection.Collection, volume int, state library.VolumeState, used int64, second library.CopyState) {
		v := library.Volume{Collection: c.ID, Number: volume, State: state, Generation: g, Chains: c.Kind == collection.Snapshot}
		for n, copied := range []library.CopyState{library.CopyWritten, second} {
			v.Copies = append(v.Copies, library.Copy{Number: n + 1, State: copied})
			if copied == library.CopyWritten {
				s.Tapes = append(s.Tapes, library.Tape{
					ID: fmt.Sprintf("T%03d", len(s.Tapes)+1), Generation: g, Collection: c.ID, Volume: volume, Copy: n + 1, Condition: library.OK,
					Full: state == library.VolumeClosed, Usage: tape.Usage{Capacity: size, Free: size - used},
				})
			}
		}
		c.Volumes = append(c.Volumes, v)
	}
	add(&ps5, 1, library.VolumeClosed, size, library.CopyWritten)
	add(&ps5, 2, library.VolumeClosed, size, library.CopyPlanned)
	add(&ps5, 3, library.VolumeOpen, size/2, library.CopyPlanned)
	add(&docs, 1, library.VolumeOpen, size/10, library.CopyWritten)
	s.Collections = []collection.Collection{ps5, docs}
	return s
}

func driveOf(serial string, g tape.Generation, role drives.Role) drives.Drive {
	d := drives.Drive{Role: role, State: drives.StateIdle}
	if role == "" {
		d.State = drives.StateNew
	}
	d.Serial, d.Generation = serial, g
	return d
}

// outline writes a plan in one line.
func outline(p MigrationPlan) string {
	text := fmt.Sprintf("buy %d+%d, impossible %d, useless %d:", p.Buy, p.BuyOld, p.Uncopied, p.Useless)
	for _, c := range p.Collections {
		text += fmt.Sprintf(" %s %s", c.Collection, c.Choice)
		if len(c.Options) > 0 {
			text += "?"
		}
		if c.Stuck {
			text += " stuck"
		}
		text += fmt.Sprintf(" %d+%d", c.Begins, c.Copies)
	}
	return text
}

// Any generation from LTO-5 on can be the old one and any later one the new one, also over several
// steps.
func TestPlanOfAnyGeneration(t *testing.T) {
	t.Parallel()
	const (
		// The copy of PS5 Vol. 2 stays on the old generation.
		both = "buy 2+0, impossible 0, useless 2: ps5 finish_open? 0+0 docs new_chain? 1+1"
		// Vol. 3 is closed, so it needs its copy as well.
		reads = "buy 4+0, impossible 0, useless 4: ps5 close_open 0+0 docs new_chain 1+1"
		none  = "buy 2+0, impossible 1, useless 4: ps5 close_open stuck 0+0 docs new_chain stuck 1+1"
	)
	for old := tape.Generation(5); old < 10; old++ {
		for to := old + 1; to <= 10; to++ {
			want := map[bool]string{false: both, true: none}
			switch {
			case to.Writes(old):
				want[false] = "buy 2+0, impossible 0, useless 0: ps5 finish_open? 0+0 docs new_chain? 1+1"
				want[true] = "buy 3+0, impossible 0, useless 0: ps5 finish_open? 0+0 docs new_chain? 1+1"
			case to.Reads(old):
				want[true] = reads
			}
			for replace, want := range want {
				s := home(old)
				p := PlanMigration(s, MigrationRequest{Generation: to, Replace: replace})
				if got := outline(p); got != want {
					t.Errorf("from LTO-%d to LTO-%d, replace %t:\n%s\nwant\n%s", old, to, replace, got, want)
				}
				if (len(p.OnlyOldDrive) == len(s.Tapes)) == to.Reads(old) {
					t.Errorf("from LTO-%d to LTO-%d: only the old drive reads %v", old, to, p.OnlyOldDrive)
				}
				if p.Generations[0] != old+1 {
					t.Errorf("LTO-%d: the first possible generation is LTO-%d", old, p.Generations[0])
				}
			}
		}
	}
}

func TestPlanWithRoles(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		change func(s *MigrationState)
		asked  MigrationRequest
		want   string
	}{
		// What a role does not allow, nobody can choose. But nobody closes the tapes either.
		"an old drive that only reads": {
			func(s *MigrationState) { s.Drives[0].Role = drives.RoleReadOnly }, MigrationRequest{Generation: 7},
			"buy 3+0, impossible 0, useless 4: ps5 close_open stuck 0+0 docs new_chain stuck 1+1",
		},
		// LTO-9 cannot read the originals, but the old drive can, and a copy goes through staging.
		"it reads for the copies": {
			func(s *MigrationState) { s.Drives[0].Role = drives.RoleReadOnly }, MigrationRequest{Generation: 9},
			"buy 3+0, impossible 0, useless 4: ps5 close_open stuck 0+0 docs new_chain stuck 1+1",
		},
		// Both are there, and no drive only finishes volumes. So the newest one makes the copies.
		"both drives have all jobs": {
			func(s *MigrationState) { s.Drives = append(s.Drives, driveOf("NEW", 7, drives.RoleAll)) }, MigrationRequest{},
			"buy 0+0, impossible 0, useless 0: ps5 finish_open? 0+0 docs new_chain? 1+1",
		},
		"nobody has counted the blank tapes": {
			func(s *MigrationState) { s.Blank = nil }, MigrationRequest{Generation: 7},
			"buy 2+1, impossible 0, useless 0: ps5 finish_open? 0+0 docs new_chain? 1+1",
		},
		"a drive that nobody has chosen does nothing": {
			func(s *MigrationState) { s.Drives[0].Role = "" }, MigrationRequest{Generation: 7},
			"buy 4+0, impossible 0, useless 4: ps5 close_open 0+0 docs new_chain 1+1",
		},
		"a second drive that is older still": {
			func(s *MigrationState) { s.Drives = append(s.Drives, driveOf("NEXT", 8, drives.RoleAll)) }, MigrationRequest{Generation: 9},
			"buy 2+0, impossible 0, useless 0: ps5 finish_open? 0+0 docs new_chain? 1+1",
		},
		"the new chain of one that is stopped never begins": {
			func(s *MigrationState) { s.Collections[1].State = collection.Stopped }, MigrationRequest{Generation: 7},
			"buy 0+0, impossible 0, useless 2: ps5 finish_open? 0+0 docs new_chain? 0+0",
		},
		// 18 TB do not fit on the open volume. Two of the three full volumes need their copies now.
		"much waits": {
			func(s *MigrationState) { s.Collections[0].Statistics.WaitingBytes = 17 * tb }, MigrationRequest{Generation: 7, Choices: map[string]MigrationChoice{"ps5": CloseOpen, "docs": KeepChain}},
			"buy 5+0, impossible 0, useless 2: ps5 close_open? 3+2 docs keep_chain? 0+0",
		},
	} {
		s := home(5)
		tt.change(&s)
		p := PlanMigration(s, tt.asked)
		if got := outline(p); got != tt.want {
			t.Errorf("%s:\n%s\nwant\n%s", name, got, tt.want)
		}
	}
}

// After a plan was applied, what was chosen is the suggestion.
func TestPlanAfterApplying(t *testing.T) {
	t.Parallel()
	s := home(5)
	s.Drives[0].Role = drives.RoleFinishVolumes
	s.Drives = append(s.Drives, driveOf("NEW", 7, drives.RoleAll))
	s.Applied = &library.GenerationPlan{Generation: 7}
	if got, want := outline(PlanMigration(s, MigrationRequest{})), "buy 0+1, impossible 0, useless 0: ps5 finish_open? 0+0 docs keep_chain? 0+0"; got != want {
		t.Errorf("nothing is leaving:\n%s\nwant\n%s", got, want)
	}
	for i := range s.Tapes {
		s.Tapes[i].Leaving = !s.Tapes[i].Full
	}
	p := PlanMigration(s, MigrationRequest{})
	if got, want := outline(p), "buy 0+1, impossible 0, useless 0: ps5 close_open? 0+0 docs new_chain? 1+1"; got != want {
		t.Errorf("all are leaving:\n%s\nwant\n%s", got, want)
	}
	set := choicesOf(p, s)
	if set.Generation != 7 || !set.Leaving["T004"] || !set.Leaving["T005"] || !set.Leaving["T006"] || len(set.Leaving) != 3 {
		t.Errorf("the choices are stored as %+v", set)
	}
	// Nothing is left to choose when the new volume has begun, and nothing is taken back then.
	s.Tapes = append(s.Tapes, library.Tape{ID: "T009", Generation: 7, Collection: "ps5", Volume: 4, Copy: 1, Condition: library.OK})
	p = PlanMigration(s, MigrationRequest{})
	if c := p.Collections[0]; len(c.Options) != 0 || c.Choice != "" || slices.Contains([]string{"T004"}, c.Open.ID) {
		t.Errorf("the new volume has begun: %+v", c)
	}
	if set := choicesOf(p, s); len(set.Leaving) != 2 {
		t.Errorf("the choices are stored as %+v", set)
	}
}

// The chain of each copy is on two tapes, and only the last one is open. What somebody chooses is about that one, and
// the tapes before it stay closed.
func TestChoicesForAChainOnTwoTapes(t *testing.T) {
	t.Parallel()
	for choice, begins := range map[MigrationChoice]int{NewChain: 1, KeepChain: 0} {
		s := home(5)
		s.Drives = append(s.Drives, driveOf("NEW", 7, ""))
		for _, i := range []int{4, 5} { // T005 and T006
			s.Tapes[i].Full = true
			s.Tapes = append(s.Tapes, library.Tape{ID: fmt.Sprintf("T00%d", i+3), Generation: 5, Collection: "docs", Volume: 2, Copy: s.Tapes[i].Copy,
				Condition: library.OK, Usage: tape.Usage{Capacity: plan.Capacity(5), Free: plan.Capacity(5) / 2}})
		}
		p := PlanMigration(s, MigrationRequest{Choices: map[string]MigrationChoice{"docs": choice}})
		docs := p.Collections[1]
		if docs.Choice != choice || docs.Open.ID != "T007" || docs.Full != 1 || docs.Next != 3 || docs.Begins != begins || docs.Copies != begins {
			t.Errorf("%s: %+v", choice, docs)
		}
		leaves := choice == NewChain
		if set := choicesOf(p, s).Leaving; len(set) != 3 || set["T007"] != leaves || set["T008"] != leaves { // and one of PS5
			t.Errorf("%s is stored as %+v", choice, set)
		}
		if move := p.Moves[1]; move.Chosen || move.Usual {
			t.Errorf("%s: the snapshots are moved: %+v", choice, move)
		}
	}
}

// An LTO-5 drive writes 140 MB/s. If it has written that, nobody knows how fast the folders are, and
// the plan must not say that they are too slow for the next drive.
// Only something that is different from what was applied can be applied.
func TestPlanChanges(t *testing.T) {
	t.Parallel()
	s := home(5)
	if PlanMigration(s, MigrationRequest{Generation: 7}).Changes() {
		t.Error("without such a drive")
	}
	found := driveOf("NEW", 7, "")
	found.State = drives.StateNew
	s.Drives = append(s.Drives, found)
	if !PlanMigration(s, MigrationRequest{}).Changes() {
		t.Error("a new drive gets jobs")
	}
	s.Drives[0].Role, s.Drives[1].Role, s.Drives[1].State = drives.RoleFinishVolumes, drives.RoleAll, drives.StateIdle
	if !PlanMigration(s, MigrationRequest{}).Changes() {
		t.Error("nothing was applied so far")
	}
	s.Applied = &library.GenerationPlan{Generation: 7}
	for want, requests := range map[bool][]MigrationRequest{
		false: {{}, {Choices: map[string]MigrationChoice{"ps5": FinishOpen, "docs": KeepChain}}, {Choices: map[string]MigrationChoice{"ps5": StartNow}}},
		true:  {{Replace: true}, {Choices: map[string]MigrationChoice{"ps5": CloseOpen}}, {Choices: map[string]MigrationChoice{"docs": NewChain}}},
	} {
		for _, r := range requests {
			if PlanMigration(s, r).Changes() != want {
				t.Errorf("%+v: changes something: %t", r, !want)
			}
		}
	}
	s.Drives = s.Drives[1:] // the old one was replaced, so there is nothing to replace any more
	if PlanMigration(s, MigrationRequest{Replace: true}).Changes() {
		t.Error("the same plan again")
	}
}

// Without a tape, the drive that gets jobs says what is newer, not the one that was found. A plan that was
// applied stays on the page, also if its drive is the only one.
func TestPlanWithoutTapes(t *testing.T) {
	t.Parallel()
	for old := tape.Generation(5); old < 10; old++ {
		for to := old + 1; to <= 10; to++ {
			found := driveOf("NEW", to, "")
			found.State = drives.StateNew
			s := MigrationState{Drives: []drives.Drive{driveOf("OLD", old, drives.RoleAll), found}, Numbers: []string{"T001"}}
			if p := PlanMigration(s, MigrationRequest{}); p.Request.Generation != to || p.Drive == nil || p.Generations[0] != old+1 {
				t.Errorf("%s to %s: %+v", old, to, p)
			}
			s.Drives = []drives.Drive{driveOf("NEW", to, drives.RoleAll)}
			s.Applied = &library.GenerationPlan{Generation: to}
			if p := PlanMigration(s, MigrationRequest{}); p.AppliedAt == nil && to < 10 || !slices.Contains(p.Generations, to) {
				t.Errorf("%s to %s, after it was applied: %+v", old, to, p)
			}
		}
	}
	// A home that begins with a newer drive has nothing to move from.
	s := MigrationState{Drives: []drives.Drive{driveOf("NEW", 7, drives.RoleAll)}, Numbers: []string{"T001"}}
	if p := PlanMigration(s, MigrationRequest{}); slices.Contains(p.Generations, 7) || p.AppliedAt != nil {
		t.Errorf("the first drive: %+v", p)
	}
}

func TestLimitedByTheDrive(t *testing.T) {
	t.Parallel()
	for rate, want := range map[int64]bool{0: false, 95e6: false, 130e6: true, 140e6: true} {
		if got := limited(rate, 5); got != want {
			t.Errorf("%d: %t", rate, got)
		}
	}
	for source, want := range map[int64]bool{0: false, 95e6: true, 110e6: false} {
		s := home(5)
		s.Source = source
		if p := PlanMigration(s, MigrationRequest{Generation: 7}); p.ThroughStaging != want {
			t.Errorf("with a source of %d: %t", source, p.ThroughStaging)
		}
	}
}

// The files that a move keeps of what is gone from the NAS are those on tapes that count, not all that
// are gone: one on a lost tape, or one that was never written, has nothing to copy.
func TestMoveKeepsWhatTheTapesHave(t *testing.T) {
	t.Parallel()
	s := home(5)
	s.Collections[0].Statistics.Gone = 21
	s.GoneOnTape = map[string]int64{"ps5": 19}
	for _, m := range PlanMigration(s, MigrationRequest{Generation: 7}).Moves {
		if want := s.GoneOnTape[m.Collection]; m.Gone != want {
			t.Errorf("%s keeps %d files that are gone, want %d", m.Collection, m.Gone, want)
		}
	}
}

// What only an older copy has comes along with its tape, so the plan counts it and leaves room for it.
func TestMoveWithWhatOlderCopiesHave(t *testing.T) {
	t.Parallel()
	bytes := func(older int64) (tape, all int64, tapes int) {
		s := home(5)
		s.OnOlder = map[string]int64{"T001": older}
		move := PlanMigration(s, MigrationRequest{Generation: 7}).Moves[0]
		for _, one := range move.New {
			for _, part := range one.Parts {
				if all += part.Bytes; part.Tape == "T001" {
					tape = part.Bytes
				}
			}
		}
		return tape, all, len(move.New)
	}
	tape, all, tapes := bytes(0)
	for _, more := range []int64{tb / 10, 3 * tb} {
		if gotTape, gotAll, gotTapes := bytes(more); gotTape != tape+more || gotAll != all+more || gotTapes != tapes+int(more/(3*tb)) {
			t.Errorf("with %d bytes more, T001 has %d, all have %d on %d tapes; without, %d, %d and %d", more, gotTape, gotAll, gotTapes, tape, all, tapes)
		}
	}
}

// An older copy is no tape of its own in the plan as long as the newer tape counts. Without that one, it is what
// moves, also if nothing else is left.
func TestMoveOfWhatIsLeft(t *testing.T) {
	t.Parallel()
	s := home(5)
	s.Tapes = s.Tapes[:2]
	s.Tapes[0].PartOf, s.Tapes[0].Generation = "T002", 5
	s.Tapes[1].FirstVolume, s.Tapes[1].Generation = 1, 6
	check := func(when string, want string) {
		t.Helper()
		p := PlanMigration(s, MigrationRequest{Generation: 7})
		var got []string
		for _, one := range p.Old {
			got = append(got, fmt.Sprintf("%s:%d", one.Generation, one.Tapes))
		}
		for _, one := range p.Moves[0].Old {
			got = append(got, one.ID)
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s, the plan has %q, want %q", when, got, want)
		}
	}
	check("with T002", "lto6:1 T002")
	s.Tapes[1].Condition = library.Lost
	check("without T002", "lto5:1 T001")
	if g, fromTape := oldestInUse(s.Tapes, s.Drives[:0]); g != 5 || !fromTape {
		t.Errorf("the oldest tape in use is of %v, %t", g, fromTape)
	}
}

// The state of the note stays "writing" after an interruption, so it is only being written while the
// drive that has the tape works without a job. Nothing more is tried in the same stay.
func TestTheNoteOfAnOldTape(t *testing.T) {
	loaded := func(number, stay string) *drives.Loaded { return &drives.Loaded{Tape: number, Stay: stay} }
	for _, tt := range []struct {
		name  string
		state library.MarkState
		drive drives.Drive
		want  string
	}{
		{"the marker has the drive", library.MarkWriting, drives.Drive{State: drives.StateBusy, Loaded: loaded("T001", "a")}, "writing"},
		{"interrupted, and still in the drive", library.MarkWriting, drives.Drive{State: drives.StateIdle, Loaded: loaded("T001", "a")}, "interrupted rests"},
		{"interrupted, and a job has the drive", library.MarkWriting, drives.Drive{State: drives.StateBusy, Job: 57, Loaded: loaded("T001", "a")}, "interrupted rests"},
		{"interrupted, and inserted again", library.MarkWriting, drives.Drive{State: drives.StateIdle, Loaded: loaded("T001", "b")}, "interrupted"},
		{"interrupted, with another tape in the drive", library.MarkWriting, drives.Drive{State: drives.StateBusy, Loaded: loaded("T002", "a")}, "interrupted"},
		{"interrupted, and the drive is empty", library.MarkWriting, drives.Drive{State: drives.StateBusy}, "interrupted"},
		{"later, and still in the drive", library.MarkLater, drives.Drive{State: drives.StateIdle, Loaded: loaded("T001", "a")}, "later rests"},
		{"later, and inserted again", library.MarkLater, drives.Drive{State: drives.StateIdle, Loaded: loaded("T001", "b")}, "later"},
		{"waiting", library.MarkWaiting, drives.Drive{State: drives.StateIdle, Loaded: loaded("T001", "")}, ""},
	} {
		one := OldTape{Tape: library.Tape{ID: "T001", Mark: &library.Mark{State: tt.state, Stay: map[bool]string{true: "a"}[tt.state != library.MarkWaiting]}}}
		one.setNote([]drives.Drive{tt.drive})
		var got []string
		for _, s := range []struct {
			is   bool
			name string
		}{{one.Writing, "writing"}, {one.Interrupted, "interrupted"}, {one.Later, "later"}, {one.Rests, "rests"}} {
			if s.is {
				got = append(got, s.name)
			}
		}
		if strings.Join(got, " ") != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}

// Which drive has an old tape, and whether that one writes a note at all.
func TestTheDriveOfAnOldTape(t *testing.T) {
	reads, writes := driveOf("A", 5, drives.RoleReadOnly), driveOf("B", 6, drives.RoleAll)
	reads.Loaded, writes.Loaded = &drives.Loaded{Tape: "T001"}, &drives.Loaded{Tape: "T002"}
	for number, want := range map[string]string{"T001": "A lto5 true", "T002": "B lto6 false", "T003": " unknown false"} {
		one := OldTape{Tape: library.Tape{ID: number}}
		one.setDrive([]drives.Drive{reads, writes, driveOf("C", 7, drives.RoleAll)})
		if got := fmt.Sprint(one.Drive, " ", one.In, " ", one.OnlyReads); got != want {
			t.Errorf("%s: %q, want %q", number, got, want)
		}
	}
}

// Of a note that is not complete, the page says what is there. Only the file is ever tried again.
func TestTheRestOfANote(t *testing.T) {
	both := []string{library.MarkChip, library.MarkFile}
	for _, tt := range []struct {
		name      string
		missing   []string
		condition library.Condition
		want      string
	}{
		{"the file is missing", []string{library.MarkFile}, library.Replaced, "marked chip"},
		{"the chip is missing", []string{library.MarkChip}, library.Replaced, "marked file"},
		{"both are missing", both, library.Replaced, ""},
		{"both are missing, and the tape is damaged", both, library.Damaged, "none"},
	} {
		one := OldTape{Tape: library.Tape{ID: "T001", Copy: 2, Condition: tt.condition, Mark: &library.Mark{State: library.MarkPartly, Missing: tt.missing, Main: "T012", MainName: "PS5 Vol. 1"}}}
		one.setNote(nil)
		var got []string
		for _, s := range []struct {
			is   bool
			name string
		}{{one.MarkedAt != nil, "marked"}, {one.ChipOnly, "chip"}, {one.FileOnly, "file"}, {one.NoNote, "none"}} {
			if s.is {
				got = append(got, s.name)
			}
		}
		if strings.Join(got, " ") != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}
