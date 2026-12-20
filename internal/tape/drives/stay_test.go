package drives

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// An answer about the tape in the drive counts as long as the name of its stay is the
// same, so everything that can exchange the tape or what is on it must change the name.
func TestStay(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		do   func(t *testing.T, r *room, d *fake.Drive, in *fake.Tape)
		kept bool
	}{
		"nothing happens": {func(*testing.T, *room, *fake.Drive, *fake.Tape) { settle(time.Hour) }, true},
		"a job looks at it": {func(t *testing.T, r *room, _ *fake.Drive, _ *fake.Tape) {
			must(t, r.Use(t.Context(), "HU1", 1, func(d tape.Drive) error {
				v, err := d.Mount(t.Context(), tape.ReadOnly)
				if err != nil {
					return err
				}
				return v.Unmount()
			}))
		}, true},
		"it is out for a moment": {func(t *testing.T, _ *room, d *fake.Drive, in *fake.Tape) {
			must(t, d.Eject())
			settle(pollEvery)
			must(t, d.Insert(in))
		}, false},
		"it is out between two questions": {func(t *testing.T, _ *room, d *fake.Drive, in *fake.Tape) {
			must(t, d.PullOut())
			must(t, d.Insert(in))
		}, false},
		"the drive is off for a moment": {func(_ *testing.T, _ *room, d *fake.Drive, _ *fake.Tape) {
			d.PowerOff()
			settle(pollEvery)
			d.PowerOn()
		}, false},
		"it is another volume": {func(t *testing.T, r *room, _ *fake.Drive, _ *fake.Tape) {
			must(t, r.Use(t.Context(), "HU1", 1, func(d tape.Drive) error {
				if err := d.Erase(t.Context(), r.get("HU1").Loaded.Cartridge.Cartridge); err != nil {
					return err
				}
				return d.Format(t.Context(), tape.FormatOptions{Name: "BACKUP", Barcode: "AAAAAAL5"})
			}))
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			bubble(t, func(t *testing.T, r *room) {
				d := r.withDrive()
				in := r.insert(d, fake.TapeOptions{Content: tape.ContentVolume})
				settle(time.Minute)
				loaded := r.get("HU1").Loaded
				before := loaded.Stay
				if before == "" {
					t.Fatal("the stay has no name")
				}
				tt.do(t, r, d, in)
				settle(5 * time.Minute)
				after := r.get("HU1").Loaded
				if after == nil || after.Cartridge.Cartridge != loaded.Cartridge.Cartridge || after.Stay == "" {
					t.Fatalf("Loaded = %+v, want the same tape", after)
				}
				if (after.Stay == before) != tt.kept {
					t.Errorf("the stay was %s and is %s, want the same one: %v", before, after.Stay, tt.kept)
				}
			})
		})
	}
}

// Nobody knows what another program does with the tape, or what a drive means that only
// answers with errors.
func TestStayEndsInDoubt(t *testing.T) {
	t.Parallel()
	for _, doubt := range []error{tape.ErrBusy, errors.New("i/o error")} {
		t.Run(doubt.Error(), func(t *testing.T) {
			bubble(t, func(t *testing.T, r *room) {
				f := r.addDrive("HU1")
				d := deviceOf(f)
				var failing atomic.Bool
				d.status = func(ctx context.Context) (tape.Status, error) {
					if failing.Load() {
						return tape.Status{}, doubt
					}
					return f.Status(ctx)
				}
				r.connect(d)
				r.run()
				r.insertBlank(f)
				before := r.get("HU1").Loaded.Stay
				failing.Store(true)
				settle(time.Minute)
				if l := r.get("HU1").Loaded; l == nil || l.Stay != "" {
					t.Errorf("Loaded = %+v, want the tape without a stay", l)
				}
				failing.Store(false)
				settle(time.Minute)
				if after := r.get("HU1").Loaded.Stay; after == "" || after == before {
					t.Errorf("the stay was %s and is %q, want another one", before, after)
				}
			})
		})
	}
}

func TestStaysOfAnotherProcess(t *testing.T) {
	t.Parallel()
	var names []string
	for range 2 {
		bubble(t, func(t *testing.T, r *room) {
			d := r.withDrive()
			r.insertBlank(d)
			names = append(names, r.get("HU1").Loaded.Stay)
		})
	}
	if names[0] == names[1] {
		t.Errorf("two processes have called their first stay %s", names[0])
	}
}

// Somebody can exchange the tape between a look at the page and a click on the button.
func TestEjectOnlyTheTapeThatWasSeen(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		d := r.withDrive()
		in := r.insert(d, fake.TapeOptions{Content: tape.ContentVolume})
		settle(time.Minute)
		seen := r.get("HU1").Loaded.Stay
		must(t, d.PullOut())
		must(t, d.Insert(in))
		// The registry has not looked since.
		if now := r.get("HU1").Loaded.Stay; now != seen {
			t.Fatal("the registry knows about it already")
		}
		wantFault(t, "EjectStay", r.EjectStay(t.Context(), "HU1", seen), fault.Conflict)
		settle(time.Minute)
		if r.get("HU1").Loaded == nil {
			t.Fatal("the tape is out")
		}
		must(t, r.EjectStay(t.Context(), "HU1", r.get("HU1").Loaded.Stay))
		settle(time.Minute)
		if l := r.get("HU1").Loaded; l != nil {
			t.Errorf("Loaded = %+v, want no tape", l)
		}
		must(t, r.EjectStay(t.Context(), "HU1", seen)) // the drive is empty, which is what they want
	})
}
