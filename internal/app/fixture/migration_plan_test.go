package fixture

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

func plan(t *testing.T, s Scenario, r app.MigrationRequest) app.MigrationPlan {
	t.Helper()
	p, err := Open(s).MigrationPlan(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestMigrationPlan(t *testing.T) {
	merge := app.MergeTapes
	for _, tt := range []struct {
		scenario Scenario
		request  app.MigrationRequest
		// The generation, whether there is such a drive, whether it reads and writes the old
		// tapes, whether merging is possible, the tapes to buy without and with it, and
		// whether one drive can read while the other one writes.
		want string
	}{
		{Migration, app.MigrationRequest{}, "lto7 drive:true reads:true writes:false merge:true buy:3/6 freed:2 direct:true"},
		{Migration, app.MigrationRequest{OldTapes: merge}, "lto7 drive:true reads:true writes:false merge:true buy:6/6 freed:3 direct:true"},
		{Migration, app.MigrationRequest{Replace: true}, "lto7 drive:true reads:true writes:false merge:true buy:6/6 freed:3 direct:false"},
		{Migration, app.MigrationRequest{Generation: 6, OldTapes: merge}, "lto6 drive:false reads:true writes:true merge:false buy:3/3 freed:0 direct:true"},
		{Migration, app.MigrationRequest{Generation: 8}, "lto8 drive:false reads:false writes:false merge:true buy:3/6 freed:2 direct:true"},
		{Migration, app.MigrationRequest{Generation: 8, Replace: true, OldTapes: merge}, "lto8 drive:false reads:false writes:false merge:false buy:3/3 freed:3 direct:false"},
		// Without a newer drive, it is the newest generation that still reads the tapes.
		{Everyday, app.MigrationRequest{}, "lto7 drive:false reads:true writes:false merge:true buy:3/6 freed:2 direct:true"},
		{Everyday, app.MigrationRequest{Generation: 5}, "lto7 drive:false reads:true writes:false merge:true buy:3/6 freed:2 direct:true"},
		{FreshInstall, app.MigrationRequest{}, "lto7 drive:false reads:true writes:false merge:false buy:6/6 freed:5 direct:true"},
	} {
		p := plan(t, tt.scenario, tt.request)
		got := fmt.Sprintf("%s drive:%t reads:%t writes:%t merge:%t buy:%d/%d freed:%d direct:%t",
			p.Request.Generation, p.Drive != nil, p.Reads(), p.Writes(), p.CanMerge, p.Buy, p.IfMerged, p.Freed, p.Direct)
		if got != tt.want {
			t.Errorf("%s %+v: %s\nwant %s", tt.scenario, tt.request, got, tt.want)
		}
		if !p.CanMerge && p.Request.OldTapes != app.KeepOldTapes {
			t.Errorf("%s %+v: the plan merges what cannot be merged", tt.scenario, tt.request)
		}
	}
}

// What each collection needs, and which tapes nobody needs any more, for each generation and with and
// without the old drive. The sample state is the one of CLAUDE.md: 3 blank LTO-5 tapes, the copy of
// PS5 Vol. 2 in the queue, and the one of PS4 Vol. 2 missing.
func TestMigrationCounts(t *testing.T) {
	const one = " retro-games:1 family-archive:1 projects-docs:1"
	for _, tt := range []struct {
		request app.MigrationRequest
		want    string
	}{
		{app.MigrationRequest{Generation: 6}, "needed:3 old:2/0 impossible:0 useless:0" + one},
		// The LTO-6 drive also writes the blank tapes, and the copies are on LTO-6.
		{app.MigrationRequest{Generation: 6, Replace: true}, "needed:5 old:0/0 impossible:0 useless:0" + one},
		{app.MigrationRequest{Generation: 7}, "needed:3 old:2/0 impossible:0 useless:0" + one},
		// T008 is closed, so it needs its copy too.
		{app.MigrationRequest{Generation: 7, Replace: true}, "needed:6 old:0/0 impossible:0 useless:3" + one},
		{app.MigrationRequest{Generation: 8}, "needed:3 old:2/0 impossible:0 useless:0" + one},
		{app.MigrationRequest{Generation: 8, Replace: true}, "needed:3 old:0/0 impossible:2 useless:3" + one},
		{app.MigrationRequest{Generation: 9}, "needed:3 old:2/0 impossible:0 useless:0" + one},
		{app.MigrationRequest{Generation: 9, Replace: true}, "needed:3 old:0/0 impossible:2 useless:3" + one},
		{app.MigrationRequest{Generation: 10, Replace: true}, "needed:3 old:0/0 impossible:2 useless:3" + one},

		{app.MigrationRequest{Generation: 7, Choices: map[string]app.MigrationChoice{photos: app.StartNow, docs: app.KeepChain}},
			"needed:3 old:2/0 impossible:0 useless:0 retro-games:1 photos:1 family-archive:1"},
		// 96 GB wait for PS5 and are being written, so nothing is left for a new volume.
		{app.MigrationRequest{Generation: 7, Choices: map[string]app.MigrationChoice{ps5: app.CloseOpen}}, "needed:3 old:2/0 impossible:0 useless:0" + one},
	} {
		p := plan(t, Everyday, tt.request)
		got := fmt.Sprintf("needed:%d old:%d/%d impossible:%d useless:%d", p.Needed, p.OldNeeded, p.BuyOld, p.Uncopied, p.Useless)
		for _, c := range p.Collections {
			if c.Begins > 0 {
				got += fmt.Sprintf(" %s:%d", c.Collection, c.Begins)
			}
			if tt.request.Replace && (c.Open != nil && tt.request.Generation > 7) != c.Stuck {
				t.Errorf("%+v: %s is stuck: %t", tt.request, c.Collection, c.Stuck)
			}
		}
		if got != tt.want {
			t.Errorf("%+v:\n%s\nwant\n%s", tt.request, got, tt.want)
		}
		if alone := len(p.OnlyOldDrive); (alone == 11) != (tt.request.Generation > 7) || alone != 0 && alone != 11 {
			t.Errorf("%+v: only the old drive reads %v", tt.request, p.OnlyOldDrive)
		}
		// The same question has the same answer.
		if again := plan(t, Everyday, tt.request); !reflect.DeepEqual(again, p) {
			t.Errorf("%+v: the second answer is another one", tt.request)
		}
	}
}

// The choices that are not possible do not count, and everything has a suggestion.
func TestMigrationChoices(t *testing.T) {
	for _, tt := range []struct {
		request app.MigrationRequest
		want    string
	}{
		{app.MigrationRequest{}, "ps5:finish_open photos:start_at_amount projects-docs:new_chain"},
		{app.MigrationRequest{Choices: map[string]app.MigrationChoice{ps5: app.CloseOpen, photos: app.StartNow, docs: app.KeepChain, ps4: app.StartNow}},
			"ps5:close_open photos:start_now projects-docs:keep_chain"},
		{app.MigrationRequest{Choices: map[string]app.MigrationChoice{ps5: app.NewChain}}, "ps5:finish_open photos:start_at_amount projects-docs:new_chain"},
		// The new drive writes to none of the old tapes.
		{app.MigrationRequest{Replace: true, Choices: map[string]app.MigrationChoice{ps5: app.FinishOpen, docs: app.KeepChain}},
			"ps5:close_open photos:start_at_amount projects-docs:new_chain"},
		{app.MigrationRequest{Generation: 6, Replace: true}, "ps5:finish_open photos:start_at_amount projects-docs:new_chain"},
		{app.MigrationRequest{OldTapes: app.MergeTapes}, "projects-docs:new_chain"},
	} {
		var got []string
		for _, c := range plan(t, Migration, tt.request).Collections {
			if c.Choice != "" {
				got = append(got, c.Collection+":"+string(c.Choice))
			}
		}
		if text := strings.Join(got, " "); text != tt.want {
			t.Errorf("%+v: %s\nwant %s", tt.request, text, tt.want)
		}
	}
}

// design writes the new tapes as "T012=T001+T006+new", and "-" for one without a number.
func design(p app.MigrationPlan, all bool) string {
	var tapes []string
	for _, m := range p.Moves {
		for _, n := range m.New {
			if !m.Chosen && !all {
				continue
			}
			var parts []string
			for _, part := range n.Parts {
				if part.Tape == "" {
					part.Tape = "new"
				}
				parts = append(parts, part.Tape)
			}
			id := n.ID
			if id == "" {
				id = "-"
			}
			tapes = append(tapes, id+"="+strings.Join(parts, "+"))
		}
	}
	return strings.Join(tapes, " ")
}

func TestMigrationMoves(t *testing.T) {
	const mockup = "T012=T001+T006+T008+new T013=T002+T004 T014=T007+new T015=T003+T005+new"
	for _, tt := range []struct {
		request app.MigrationRequest
		want    string
	}{
		{app.MigrationRequest{}, mockup},
		// Snapshots are not moved, whatever the address says.
		{app.MigrationRequest{Move: []string{ps4, docs, family}}, "T012=T002+T004"},
		{app.MigrationRequest{Move: []string{}}, ""},
		// 1.46 TB and 1.49 TB do not fit on 2.5 TB, and what waits comes last.
		{app.MigrationRequest{Generation: 6, Move: []string{ps5}}, "T012=T001 T013=T006 T014=T008+new"},
	} {
		p := plan(t, Migration, tt.request)
		if got := design(p, false); got != tt.want {
			t.Errorf("%+v: %s\nwant %s", tt.request, got, tt.want)
		}
		for _, m := range p.Moves {
			for _, n := range m.New {
				if n.Bytes() > n.Capacity {
					t.Errorf("%s has %d bytes on %d", n.Name, n.Bytes(), n.Capacity)
				}
			}
		}
	}
	if p := plan(t, Migration, app.MigrationRequest{}); p.Moves[0].New[0].Name != "PS5 Vol. 1–3" || p.Moves[2].New[0].Name != "Retro Games Vol. 1" {
		t.Errorf("the names are %q and %q", p.Moves[0].New[0].Name, p.Moves[2].New[0].Name)
	}
	if got := design(plan(t, FreshInstall, app.MigrationRequest{}), true); got != "" {
		t.Errorf("after the setup, there is something to move: %s", got)
	}
}

func TestMigrationMove(t *testing.T) {
	a := Open(Migration)
	m, err := a.MigrationMove(t.Context(), ps5)
	if err != nil || !m.Example || !m.Checked() || m.ReplacedAt != nil || len(m.All) != 4 || m.Items != 214 || m.Files != 19_433 || m.Marker != 5 {
		t.Errorf("PS5: %+v, %v", m, err)
	}
	var fate []string
	for _, o := range m.OldTapes {
		fate = append(fate, fmt.Sprintf("%s:%d:%s:%t", o.ID, o.KeepAs, o.Copy, o.Drive != ""))
	}
	if got := strings.Join(fate, " "); got != "T001:0:T101:false T006:0:T106:false T008:2::true" {
		t.Errorf("the old tapes: %s", got)
	}

	// The rest of the household does not know about the example.
	if tape, err := a.Tape(t.Context(), "T106"); err == nil {
		t.Errorf("T106 exists: %+v", tape)
	}
	if p := plan(t, Migration, app.MigrationRequest{}); p.Moves[0].Begun() {
		t.Error("the plan says that PS5 has begun")
	}

	m, err = a.MigrationMove(t.Context(), ps4)
	if err != nil || m.Begun() || len(m.OldTapes) != 0 || m.All[0].Job.State != job.Done {
		t.Errorf("PS4: %+v, %v", m, err)
	}
	if m, err := Open(Everyday).MigrationMove(t.Context(), ps5); err != nil || m.Begun() || m.Example || m.Generation != tape.Generation(7) {
		t.Errorf("PS5 without a new drive: %+v, %v", m, err)
	}
	if _, err := a.MigrationMove(t.Context(), "nothing"); err == nil {
		t.Error("a collection that does not exist has a move")
	}
}
