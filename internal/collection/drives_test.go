package collection

import (
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

func TestWritesTo(t *testing.T) {
	t.Parallel()
	drive := func(generation tape.Generation, role drives.Role, state drives.State) drives.Drive {
		return drives.Drive{DriveInfo: tape.DriveInfo{Generation: generation}, Role: role, State: state}
	}
	old, off := drive(5, drives.RoleAll, drives.StateIdle), drive(7, drives.RoleAll, drives.StateGone)
	reads, unknown := drive(8, drives.RoleReadOnly, drives.StateIdle), drive(6, "", drives.StateNew)
	for _, test := range []struct {
		drives []drives.Drive
		want   tape.Generation
	}{
		{nil, 0}, {[]drives.Drive{reads}, 0}, {[]drives.Drive{old, off, reads}, 5}, {[]drives.Drive{off, reads}, 7}, {[]drives.Drive{old, unknown}, 6},
	} {
		if got := writesTo(test.drives); got != test.want {
			t.Errorf("%+v write %s, want %s", test.drives, got, test.want)
		}
	}
}

func TestTapesFor(t *testing.T) {
	t.Parallel()
	for role, want := range map[drives.Role]bool{drives.RoleAll: true, "": true, drives.RoleNewVolumes: false, drives.RoleReadOnly: false} {
		tapes := TapesFor([]drives.Drive{{DriveInfo: tape.DriveInfo{Generation: 6}, Role: role, State: drives.StateGone}})
		if tapes.Append(5) != want || tapes.Append(6) != want || tapes.Append(7) {
			t.Errorf("a drive with the role %q: what it can add to is wrong", role)
		}
	}
	// Only the drive that gets the jobs counts, also if it is switched off.
	instead := []drives.Drive{
		{DriveInfo: tape.DriveInfo{Generation: 5}, Role: drives.RoleAll, State: drives.StateGone},
		{DriveInfo: tape.DriveInfo{Generation: 7}, State: drives.StateNew, Loaded: &drives.Loaded{Blank: true, Cartridge: tape.Tape{Generation: 7}}},
	}
	if got := TapesFor(instead); got.New != 5 || got.Blank != 0 || got.Append(7) {
		t.Errorf("a drive that nobody has chosen counts: %+v", got)
	}
	has := func(l drives.Loaded, of tape.Tape) drives.Drive {
		l.Cartridge = of
		return drives.Drive{DriveInfo: tape.DriveInfo{Generation: 8}, Loaded: &l}
	}
	blank, full := drives.Loaded{Blank: true}, drives.Loaded{Tape: "T001"}
	if got := TapesFor([]drives.Drive{
		has(blank, tape.Tape{Generation: 8}), has(full, tape.Tape{Generation: 8}), {},
		// Blank, but nothing can be written to them.
		has(blank, tape.Tape{Generation: 6}), has(blank, tape.Tape{Generation: 8, Variant: tape.VariantWORM}),
	}).Blank; got != 1 {
		t.Errorf("there are %d blank tapes in the drives, want 1", got)
	}
}
