package drives

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// choose is Choose with nothing else in its transaction.
func (r *room) choose(serial string) (Change, error) {
	return r.Choose(serial, func(_ Change, store func(context.Context, *gen.Queries) error) error {
		return r.store.WriteTx(r.Context(), func(q *gen.Queries) error { return store(r.Context(), q) })
	})
}

// wantChosen checks which drives get jobs, also in the catalog.
func (r *room) wantChosen(when string, want ...string) {
	r.Helper()
	var got []string
	for _, d := range ChosenOf(r.List()) {
		got = append(got, d.Serial)
	}
	rows, err := r.store.Read().ListDrives(r.Context())
	must(r.T, err)
	var stored []string
	for _, row := range rows {
		if row.Role != nil {
			stored = append(stored, row.Serial)
		}
	}
	slices.Sort(stored)
	if !slices.Equal(got, want) || !slices.Equal(stored, want) {
		r.Errorf("%s: the jobs go to %v, and in the catalog to %v, want %v", when, got, stored, want)
	}
}

// Of two drives, nobody knows which one the user means.
func TestTheFirstScanChoosesOnlyASingleDrive(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		r.connect(deviceOf(r.addDrive("HU1")), deviceOf(r.addDrive("HU2")))
		r.run()
		r.wantState("HU1", StateNew)
		r.wantState("HU2", StateNew)
		r.wantChosen("with two at once")
		// It also does not matter which of them is there later.
		r.connect(r.connected[1])
		settle(scanEvery)
		r.wantChosen("with one of two")
		if d := r.wantState("HU2", StateNew); d.Replaced() {
			t.Error("a drive that never got jobs counts as a replaced one")
		}
		if _, err := r.choose("HU2"); err != nil {
			t.Fatal(err)
		}
		r.wantState("HU2", StateIdle)
		r.wantChosen("after the choice", "HU2")
	})
	// One that cannot be used is no choice.
	bubble(t, func(t *testing.T, r *room) {
		old, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "OLD", Generation: 4})
		must(t, err)
		r.connect(deviceOf(old), deviceOf(r.addDrive("HU1")))
		r.run()
		r.wantChosen("next to an LTO-4 drive", "HU1")
		_, err = r.choose("OLD")
		wantFault(t, "Choose of a refused drive", err, fault.NotFound)
	})
}

func TestChoose(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		first := r.withDrive()
		second := r.addDrive("HU2")
		r.connect(r.connected[0], deviceOf(second), r.addDrive("SIM"))
		settle(scanEvery)
		r.wantChosen("a later drive", "HU1", "SIM")
		r.forget()

		// Nothing has changed if the transaction fails, whenever that is.
		for _, late := range []bool{false, true} {
			failed := errors.New("the disk is full")
			_, err := r.Choose("HU2", func(_ Change, store func(context.Context, *gen.Queries) error) error {
				return r.store.WriteTx(t.Context(), func(q *gen.Queries) error {
					if late {
						must(t, store(t.Context(), q))
						if d, _ := r.Get("HU2"); !d.Chosen() {
							t.Error("somebody who decides after the transaction could still see the old roles")
						}
					}
					return failed
				})
			})
			wantError(t, "Choose without its transaction", err, failed)
			r.wantChosen("after a failure", "HU1", "SIM")
			r.wantEvents("after a failure")
		}

		first.PowerOff()
		settle(scanEvery)
		r.wantState("HU1", StateGone)
		r.wantChosen("the drive is switched off", "HU1", "SIM")
		r.forget()
		c, err := r.choose("HU2")
		must(t, err)
		if len(c.From) != 1 || c.From[0].Serial != "HU1" || c.To.Serial != "HU2" || !c.To.Chosen() || c.To.Version != 2 {
			t.Errorf("the change is %+v", c)
		}
		r.wantChosen("after the choice", "HU2", "SIM") // a simulated drive has nothing to do with it
		r.wantEvents("the choice", "HU1", "HU2")
		if c, err := r.choose("HU2"); err != nil || !c.Nothing() || c.To.Version != 2 {
			t.Errorf("the second time: %+v, %v", c, err)
		}
		if _, err := r.choose("HU1"); !errors.Is(err, tape.ErrDriveGone) {
			t.Errorf("a drive that is gone: %v", err)
		}

		// The old one comes back, also under another name and after a restart.
		first.PowerOn()
		settle(2 * time.Minute) // it starts first
		check := func(when string) {
			t.Helper()
			settle(pollEvery)
			if d := r.wantState("HU1", StateNew); !d.Replaced() || d.Version != 2 {
				t.Errorf("%s: %+v", when, d)
			}
			r.wantChosen(when, "HU2", "SIM")
		}
		check("the old one is back")
		moved := deviceOf(first)
		moved.info.Device = "/dev/nst7"
		r.connect(moved, deviceOf(second))
		check("with another name")
		r.stop()
		r.open(r.source)
		r.run()
		settle(pollEvery)
		r.wantState("HU2", StateIdle)
		if d := r.wantState("HU1", StateNew); d.Device != "/dev/nst7" {
			t.Errorf("it is at %s", d.Device)
		}

		must(t, func() error { _, err := r.choose("HU1"); return err }())
		r.wantState("HU1", StateIdle)
		r.wantState("HU2", StateNew)
		if n := strings.Count(r.log.String(), "another tape drive gets the jobs"); n != 2 {
			t.Errorf("the log has %d changes:\n%s", n, r.log)
		}
	})
}

func TestAround(t *testing.T) {
	t.Parallel()
	all := []Drive{{State: StateGone, Role: RoleAll}, {State: StateGone, Version: 2}, {State: StateNew}}
	if got := fmt.Sprint(Around(all)); got != fmt.Sprint([]Drive{all[0], all[2]}) {
		t.Errorf("Around = %s", got)
	}
}

func TestNoneReads(t *testing.T) {
	drive := func(g tape.Generation, role Role) Drive {
		return Drive{DriveInfo: tape.DriveInfo{Generation: g}, Role: role}
	}
	for _, tt := range []struct {
		name string
		all  []Drive
		want bool // about an LTO-5 tape
	}{
		{"nobody knows without a drive", nil, false},
		{"nor before one gets jobs", []Drive{drive(8, "")}, false},
		{"the same generation", []Drive{drive(5, RoleAll)}, false},
		{"two later", []Drive{drive(7, RoleAll)}, false},
		{"three later", []Drive{drive(8, RoleAll)}, true},
		{"a drive that was replaced does not help", []Drive{drive(5, ""), drive(8, RoleAll)}, true},
		{"one that only reads does", []Drive{drive(5, RoleReadOnly), drive(8, RoleAll)}, false},
	} {
		if got := NoneReads(tt.all, 5); got != tt.want {
			t.Errorf("%s: %t", tt.name, got)
		}
	}
}

func TestWhatTheRolesAllow(t *testing.T) {
	t.Parallel()
	for role, want := range map[Role]string{
		RoleAll:           "reads opens begins copies",
		RoleNewVolumes:    "reads begins copies",
		RoleFinishVolumes: "reads opens copies",
		RoleReadOnly:      "reads",
		"":                "",
	} {
		var got []string
		for _, w := range []struct {
			work Work
			name string
		}{{Reading, "reads"}, {OpenVolumes, "opens"}, {NewVolumes, "begins"}, {Copies, "copies"}} {
			if role.Allows(w.work) {
				got = append(got, w.name)
			}
		}
		if got := strings.Join(got, " "); got != want {
			t.Errorf("%q: %s, want %s", role, got, want)
		}
	}
}

func TestWhoAddsToOpenVolumes(t *testing.T) {
	t.Parallel()
	drive := func(g tape.Generation, role Role) Drive {
		return Drive{DriveInfo: tape.DriveInfo{Serial: fmt.Sprint(int(g)), Generation: g}, Role: role}
	}
	for _, tt := range []struct {
		all  []Drive
		on   tape.Generation
		want string
	}{
		{[]Drive{drive(5, RoleAll)}, 5, "5"},
		{[]Drive{drive(5, RoleNewVolumes)}, 5, ""}, // as it always was with one drive
		{[]Drive{drive(5, RoleFinishVolumes), drive(7, RoleNewVolumes)}, 5, "5"},
		{[]Drive{drive(5, RoleFinishVolumes), drive(7, RoleNewVolumes)}, 7, "7"},
		{[]Drive{drive(6, RoleFinishVolumes), drive(7, RoleNewVolumes)}, 6, "6"},
		{[]Drive{drive(5, RoleReadOnly), drive(6, RoleNewVolumes)}, 5, "6"},
		{[]Drive{drive(5, RoleReadOnly), drive(6, RoleAll)}, 5, "6"},
		{[]Drive{drive(5, ""), drive(6, RoleNewVolumes)}, 6, ""},
	} {
		var got []string
		for _, d := range tt.all {
			if Adds(tt.all, d, tt.on) {
				got = append(got, d.Serial)
			}
		}
		if got := strings.Join(got, " "); got != tt.want {
			t.Errorf("on LTO-%d: %s, want %s", int(tt.on), got, tt.want)
		}
	}
}

// stored runs the transaction of Add and SetRole with nothing else in it.
func (r *room) stored(store Store) error {
	return r.store.WriteTx(r.Context(), func(q *gen.Queries) error { return store(r.Context(), q) })
}

func codeOf(err error) fault.Code {
	if f, ok := errors.AsType[*fault.Error](err); ok {
		return f.Code
	}
	return ""
}

func (r *room) roles() string {
	var all []string
	for _, d := range r.List() {
		all = append(all, fmt.Sprintf("%s:%s", d.Serial, d.Role))
	}
	slices.Sort(all)
	return strings.Join(all, " ")
}

func TestAddSetRoleAndDismiss(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		r.withDrive() // HU1, LTO-5
		newer := deviceOf(r.addDrive("HU2"))
		newer.info.Generation = 7
		r.connect(r.connected[0], newer)
		settle(scanEvery)
		add := func(serial string) error {
			_, err := r.Add(serial, func(_ Addition, store Store) error { return r.stored(store) })
			return err
		}
		wantRoles := func(when, want string) {
			t.Helper()
			if got := r.roles(); got != want {
				t.Errorf("%s: %s, want %s", when, got, want)
			}
			rows, err := r.store.Read().ListDrives(t.Context())
			must(t, err)
			for _, row := range rows {
				role := ""
				if row.Role != nil {
					role = *row.Role
				}
				if !strings.Contains(want, row.Serial+":"+role) {
					t.Errorf("%s: the catalog has %s as %q", when, row.Serial, role)
				}
			}
		}

		// Later, and then yes after all.
		for range 2 {
			d, err := r.Dismiss(t.Context(), "HU2")
			must(t, err)
			if !d.Dismissed || d.State != StateNew || d.Replaced() {
				t.Errorf("a drive for later: %+v", d)
			}
		}
		if _, err := r.Dismiss(t.Context(), "HU1"); codeOf(err) != fault.Conflict {
			t.Errorf("a drive with jobs can be dismissed: %v", err)
		}
		if _, err := r.SetRole("HU2", 1, RoleAll, r.stored); codeOf(err) != fault.Conflict {
			t.Errorf("a drive without jobs gets a role: %v", err)
		}
		failed := errors.New("the disk is full")
		_, err := r.Add("HU2", func(Addition, Store) error { return failed })
		wantError(t, "Add without its transaction", err, failed)
		wantRoles("after a failure", "HU1:all HU2:")

		r.forget()
		must(t, add("HU2"))
		wantRoles("a newer drive", "HU1:finish_volumes HU2:all")
		r.wantEvents("a newer drive", "HU1", "HU2")
		if d := r.get("HU2"); d.Dismissed {
			t.Error("a drive with jobs is still for later")
		}
		must(t, add("HU2"))
		r.wantEvents("the second time")

		version := r.get("HU1").Version
		_, err = r.SetRole("HU1", version-1, RoleReadOnly, r.stored)
		if codeOf(err) != fault.Conflict {
			t.Errorf("a role for an old version: %v", err)
		}
		if _, err = r.SetRole("HU1", version, "some", r.stored); codeOf(err) != fault.BadRequest {
			t.Errorf("a role that does not exist: %v", err)
		}
		d, err := r.SetRole("HU1", version, RoleReadOnly, r.stored)
		must(t, err)
		if d.Role != RoleReadOnly || d.Version != version+1 {
			t.Errorf("with a new role: %+v", d)
		}

		// The other way round: the newer one works alone, and the older one comes back. A role
		// that somebody has chosen stays.
		_, err = r.choose("HU2")
		must(t, err)
		wantRoles("the newer one alone", "HU1: HU2:all")
		must(t, add("HU1"))
		wantRoles("an older drive", "HU1:finish_volumes HU2:all")
		_, err = r.choose("HU1")
		must(t, err)
		_, err = r.SetRole("HU1", r.get("HU1").Version, RoleNewVolumes, r.stored)
		must(t, err)
		must(t, add("HU2"))
		wantRoles("a role of the user", "HU1:new_volumes HU2:all")
	})
}
