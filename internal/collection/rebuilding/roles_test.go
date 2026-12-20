package rebuilding

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// setRole changes the role of a drive as the application does.
func (m *moving) setRole(serial string, role drives.Role) {
	m.t.Helper()
	m.must(m.engine.ChangeRoles(m.t.Context(), func(context.Context, *gen.Queries) (func(), error) {
		m.drives.SetRole(serial, role)
		return nil, nil
	}))
	m.wait(time.Second)
}

// later adds a job that begins in a minute, so that the roles can change before that.
func (m *moving) later(s job.Spec) int64 {
	m.t.Helper()
	s.ScheduledAt = new(time.Now().Add(time.Minute))
	j, err := m.engine.Queue(m.t.Context(), s)
	m.must(err)
	return j.ID
}

// wantDrives says which drives can run a job, and that it says why if there is none.
func (m *moving) wantDrives(id int64, want ...string) {
	m.t.Helper()
	j := m.get(id)
	if !slices.Equal(j.Drives, want) || strings.Contains(j.Blocked, "Give ") != (len(want) == 0) {
		m.t.Errorf("the drives %v can run the job, not %v, and it says %q", j.Drives, want, j.Blocked)
	}
}

// worn leaves T001 with a file that only the NAS has.
func (m *moving) worn() {
	m.t.Helper()
	m.must(m.tape("T001").Corrupt("a/2", 20_000))
	m.suspect("T001")
}

// The old drive makes the rebuilt tapes, because the new one would only fill a small part of one. Then
// the old one may only read.
func TestTheDriveOfARebuildMayOnlyRead(t *testing.T) {
	t.Parallel()
	for _, waits := range []bool{false, true} {
		name := "before it begins"
		if waits {
			name = "while it waits for a blank tape"
		}
		t.Run(name, func(t *testing.T) {
			withMoves(t, true, func(t *testing.T, m *moving) {
				m.free.Store(1e15)
				m.three()
				m.worn()
				m.drives.SetRole("HU2", drives.RoleFinishVolumes)
				id := m.later(Request{Tape: "T001"}.Spec())
				m.wantDrives(id, "HU2")
				if waits {
					if j := m.serve(id, func(j *job.Job) bool { return j.Wait != nil && j.Wait.Reason == job.ReasonBlankTape }); j.Wait == nil || j.Drive != "HU2" || j.Wait.Generation != 5 {
						t.Fatal(m.says(id))
					}
				}
				m.setRole("HU2", drives.RoleReadOnly)
				m.wantDrives(id, "HU1")

				m.setRole("HU1", drives.RoleReadOnly)
				m.wantDrives(id)
				m.wait(2 * time.Hour)
				if j := m.get(id); j.State != job.Queued {
					t.Errorf("nobody can do it: %s", m.says(id))
				}
				m.setRole("HU1", drives.RoleNewVolumes)
				m.wantDrives(id, "HU1")
				m.done(id)
				if j, n := m.get(id), m.tapeOf("T004"); j.Drive != "HU1" || n.Generation != 7 {
					t.Errorf("it ran on %s and made an %s tape", j.Drive, n.Generation.Printed())
				}
			})
		})
	}
}

// With one drive, the job is not for any other one.
func TestOnlyDriveOfARebuild(t *testing.T) {
	withMoves(t, false, func(t *testing.T, m *moving) {
		m.three()
		m.worn()
		m.drives.SetRole("HU1", drives.RoleFinishVolumes)
		m.insert(m.tape("T001")) // which the drive can only read
		m.wait(time.Minute)
		id := m.later(Request{Tape: "T001"}.Spec())
		m.wantDrives(id, "HU1")
		m.setRole("HU1", drives.RoleReadOnly)
		m.wantDrives(id)
		m.setRole("HU1", drives.RoleAll)
		m.wantDrives(id, "HU1")
		m.done(id)
	})
}

// The drive that moves a collection may only read, at each moment before something is on a new tape.
func TestTheDriveOfAMoveMayOnlyRead(t *testing.T) {
	t.Parallel()
	for _, two := range []bool{false, true} {
		for _, at := range []string{"before it begins", "it only finishes volumes", "it waits for an old tape", "it waits for a blank tape"} {
			if two && at == "it waits for a blank tape" {
				continue // it asks for both at once
			}
			t.Run(at+map[bool]string{true: ", with two drives"}[two], func(t *testing.T) {
				// With two drives, the new one cannot read the old tapes, so none can do it alone.
				withMovesTo(t, map[bool]tape.Generation{false: 7, true: 8}[two], two, jobtest.Everywhere, func(t *testing.T, m *moving) {
					m.three()
					id := m.later(MoveRequest{Collection: "games"}.Spec())
					switch at {
					case "it waits for an old tape":
						m.until(id, func(j *job.Job) bool { return j.State == job.Waiting })
					case "it waits for a blank tape":
						m.serve(id, func(j *job.Job) bool { return j.Wait != nil && j.Wait.Reason == job.ReasonBlankTape })
					}
					if at == "it only finishes volumes" {
						m.setRole("HU1", drives.RoleFinishVolumes)
					} else {
						m.setRole("HU1", drives.RoleReadOnly)
					}
					m.wantDrives(id)
					m.wait(2 * time.Hour)
					if j := m.get(id); j.State != job.Queued {
						t.Fatalf("nobody can do it: %s", m.says(id))
					}
					m.setRole("HU1", drives.RoleNewVolumes)
					if j := m.get(id); len(j.Drives) == 0 || j.Blocked != "" {
						t.Errorf("%v can do it, and it says %q", j.Drives, j.Blocked)
					}
					m.done(id)
					m.wantMoved("T004", []string{"T001", "T002", "T003"})
					m.wantOld()
				})
			})
		}
	}
}

// What has begun to write ends in its drive, on its tape.
func TestARebuildThatHasBegunStays(t *testing.T) {
	t.Parallel()
	writes := func(j *job.Job) bool {
		return slices.ContainsFunc(j.Steps, func(s job.Step) bool { return s.Name == job.StepWrite && s.State == job.StepRunning })
	}
	t.Run("a rebuild", func(t *testing.T) {
		withMoves(t, true, func(t *testing.T, m *moving) {
			m.free.Store(1e15)
			m.three()
			m.worn()
			m.drives.SetRole("HU2", drives.RoleFinishVolumes)
			id := m.later(Request{Tape: "T001"}.Spec())
			m.serve(id, func(j *job.Job) bool { return j.Wait != nil && j.Wait.Reason == job.ReasonBlankTape })
			blank, err := m.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: capacity})
			m.must(err)
			m.must(errors.Join(m.other.Eject(), m.other.TakeOut(), m.other.Insert(blank)))
			m.second.r.inside = blank
			m.until(id, writes)
			m.setRole("HU2", drives.RoleReadOnly)
			if j := m.until(id, func(j *job.Job) bool { return j.State == job.Done }); j.Drive != "HU2" || m.tapeOf("T004").Generation != 5 {
				t.Errorf("it has ended in %s", j.Drive)
			}
		})
	})
	t.Run("a move", func(t *testing.T) {
		withMoves(t, false, func(t *testing.T, m *moving) {
			m.three()
			id := m.later(MoveRequest{Collection: "games"}.Spec())
			m.serve(id, writes)
			m.setRole("HU1", drives.RoleReadOnly)
			m.done(id)
			m.wantMoved("T004", []string{"T001", "T002", "T003"})
		})
	})
}
