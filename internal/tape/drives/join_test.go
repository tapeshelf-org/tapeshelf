package drives

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

func TestJoin(t *testing.T) {
	t.Parallel()
	shelf, err := fake.Open(t.TempDir())
	must(t, err)
	add := func(serial string) tape.Drive {
		d, err := shelf.AddDrive(fake.DriveOptions{Serial: serial, Generation: 5})
		must(t, err)
		return d
	}
	nas, agent, twin := add("NAS1"), add("HU1"), add("HU2")
	var failing error
	agents := func(context.Context) ([]tape.Drive, error) {
		if failing != nil {
			return nil, failing
		}
		return []tape.Drive{nas, agent, twin}, nil
	}
	local := func(context.Context) ([]tape.Drive, error) { return []tape.Drive{nas}, nil }
	serials := func(source Source) ([]string, error) {
		found, err := source(t.Context())
		var all []string
		for _, d := range found {
			all = append(all, d.Info().Serial)
		}
		return all, err
	}

	joined := Join(local, nil, agents)
	if got, err := serials(joined); err != nil || !slices.Equal(got, []string{"NAS1", "HU1", "HU2"}) {
		t.Errorf("Join = %v, %v", got, err)
	}
	// One source that cannot say anything does not take the drives of the other away.
	failing = errors.New("no answer")
	if got, err := serials(joined); err != nil || !slices.Equal(got, []string{"NAS1", "HU1", "HU2"}) {
		t.Errorf("with a source that fails, Join = %v, %v", got, err)
	}
	broken := func(context.Context) ([]tape.Drive, error) { return nil, errors.New("no drives") }
	if _, err := serials(Join(broken, agents)); err == nil {
		t.Error("Join of sources that all fail has no error")
	}
	if got, err := serials(Join()); err != nil || len(got) != 0 {
		t.Errorf("Join() = %v, %v", got, err)
	}
}

// A drive in another computer has the start of that one.
func TestTheBootOfADrive(t *testing.T) {
	t.Parallel()
	bubble(t, func(t *testing.T, r *room) {
		here, there := deviceOf(r.addDrive("HU1")), &booted{deviceOf(r.addDrive("HU2"))}
		r.connect(here, there)
		r.run()
		for serial, want := range map[string]string{"HU1": "local", "HU2": "the other one"} {
			must(t, r.Use(t.Context(), serial, 57, func(d tape.Drive) error {
				if got := tape.BootOf(d, "local"); got != want {
					t.Errorf("%s: BootOf = %q, want %q", serial, got, want)
				}
				return nil
			}))
		}
	})
}

type booted struct{ *device }

func (b *booted) Boot() string { return "the other one" }
