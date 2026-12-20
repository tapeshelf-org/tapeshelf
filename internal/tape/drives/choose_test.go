package drives

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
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
