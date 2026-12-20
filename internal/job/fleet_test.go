package job

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// generations are the tapes of these tests. T050 was formatted in no drive yet.
var generations = map[string]tape.Generation{"T005": 5, "T015": 5, "T007": 7, "T008": 8, "T009": 9, "T019": 9}

// drivesOf builds drives from words like "A5:all/T005" or "B7:all!gone", in the order of their
// age: the serial number, the generation, the role, the tape in it, which is "blank" or a number,
// and a state other than idle.
func drivesOf(t *testing.T, text string) *fleet {
	t.Helper()
	f := &fleet{tapes: generations}
	for word := range strings.FieldsSeq(text) {
		word, state, _ := strings.Cut(word, "!")
		word, loaded, _ := strings.Cut(word, "/")
		name, role, _ := strings.Cut(word, ":")
		d := drives.Drive{Role: drives.Role(role), State: drives.StateIdle}
		d.Serial = name[:1]
		if _, err := fmt.Sscan(name[1:], &d.Generation); err != nil {
			t.Fatal(err)
		}
		if state != "" {
			d.State = drives.State(state)
		}
		switch loaded {
		case "":
		case "blank":
			d.Loaded = &drives.Loaded{Blank: true, Cartridge: tape.Tape{Cartridge: "C1", Generation: d.Generation, Content: tape.ContentBlank}}
		default:
			d.Loaded = &drives.Loaded{Tape: loaded}
		}
		if d.Role != "" {
			f.drives = append(f.drives, d)
		}
	}
	return f
}

// withTapes adds to the jobs of queueOf what each one does, such as "read T005,T007". One that
// writes counts its tapes, as a job for a collection does. "both T005,T015" copies the first one to
// the second one with two drives, or to a blank one without that.
func withTapes(jobs []*gen.Job, of string) {
	for i, what := range strings.Split(of, "; ") {
		access, tapes, _ := strings.Cut(what, " ")
		at := slices.IndexFunc(jobs, func(j *gen.Job) bool { return j.ID == int64(i+1) })
		j := jobs[at]
		if access == "both" {
			from, onto, _ := strings.Cut(tapes, ",")
			j.Access, j.Tapes, j.NextTapes = string(ReadTape), encode([]string{from, onto}), new(encode([]string{from}))
			j.Pair = new(encode(Pair{Reads: from, Writes: onto, Least: generations[from]}))
			continue
		}
		j.Access, j.Tapes = access, encode(strings.FieldsFunc(tapes, func(r rune) bool { return r == ',' }))
		if access != string(ReadTape) {
			j.TapeIndex = 1
		}
	}
}

func TestWhichDriveGetsWhichJob(t *testing.T) {
	const (
		same   = "A5:all B5:all"
		finish = "A5:finish_volumes B7:all"
		far    = "A5:finish_volumes B9:all"
	)
	for _, tt := range []struct {
		name, drives, jobs, of string
		sees                   map[int64]Sight // for both drives
		want                   string          // what each drive takes
	}{
		{name: "the same generation", drives: same, jobs: "1:queued 2:queued", of: "append T005; new T050", want: "A1 B2"},
		{name: "the tape is in the other one", drives: "A5:all B5:all/T005", jobs: "1:queued", of: "append T005", want: "A- B1"},
		{name: "a blank one is in the other one", drives: "A5:all B5:all/blank", jobs: "1:queued", of: "new T050", want: "A- B1"},
		{name: "the second job goes round the first", drives: "A5:all B5:all/blank", jobs: "1:queued 2:queued", of: "new T050; read T005", want: "A2 B1"},
		{name: "the tape of the next job stays in", drives: "A5:all/T015 B5:all", jobs: "1:queued 2:queued", of: "read T005; read T015", want: "A2 B1"},
		{name: "a tape that a job wants is left alone", drives: "A5:all/T015 B5:all/T009", jobs: "1:queued 2:paused", of: "read T005; read T015", want: "A- B1"},

		{name: "an open volume of the old drive", drives: finish, jobs: "1:queued", of: "append T005", want: "A1 B-"},
		{name: "an open volume of the new drive", drives: finish, jobs: "1:queued", of: "append T007", want: "A- B1"},
		{name: "a new volume", drives: finish, jobs: "1:queued", of: "new T050", want: "A- B1"},
		{name: "also with an old blank tape", drives: "A5:finish_volumes/blank B7:all", jobs: "1:queued", of: "new T050", want: "A- B1"},
		{name: "which is used if the old drive writes everything", drives: "A5:all/blank B7:all", jobs: "1:queued", of: "new T050", want: "A1 B-"},
		{name: "the newest one writes", drives: "A5:all B7:all", jobs: "1:queued", of: "new T050", want: "A- B1"},
		{name: "the old one reads", drives: finish, jobs: "1:queued", of: "read T005", want: "A1 B-"},
		{name: "the new one reads if the old one works", drives: finish, jobs: "1:running@A 2:queued", of: "append T015; read T005", want: "A- B2"},
		{name: "a newer tape waits for the new one", drives: finish, jobs: "1:running@B 2:queued", of: "new T050; read T007", want: "A- B-"},
		{name: "and the jobs behind it go on", drives: finish, jobs: "1:running@B 2:queued 3:queued", of: "new T050; read T007; read T005", want: "A3 B-"},
		{name: "an old tape waits for the old one", drives: far, jobs: "1:running@A 2:queued 3:queued", of: "read T015; read T005; new T050", want: "A- B3"},
		{name: "also if that is switched off", drives: "A5:finish_volumes!gone B9:all", jobs: "1:queued 2:queued", of: "read T005; new T050", want: "B2"},
		{name: "a tape that nobody can read", drives: "A5:all B7:all", jobs: "1:queued", of: "read T009", want: "A1 B-"},
		{name: "a restore from two generations", drives: far, jobs: "1:running@A 2:queued", of: "read T015; read T005,T009", want: "A- B2"},

		{name: "new volumes next to a reader", drives: "A5:read_only B7:new_volumes", jobs: "1:queued 2:queued 3:queued", of: "append T005; append T007; read T005", want: "A3 B2"},
		{name: "nobody may add", drives: "A5:read_only B5:read_only", jobs: "1:queued 2:queued", of: "append T005; read T015", want: "A2 B-"},
		{name: "the reader reads", drives: "A7:all B5:read_only", jobs: "1:queued", of: "read T005", want: "A- B1"},
		{name: "a job for one drive", drives: finish, jobs: "1:queued=A", of: "new T050", want: "A1 B-"},

		{name: "two jobs for one tape", drives: same, jobs: "1:running@A 2:queued 3:queued", of: "append T005; read T005; read T015", want: "A- B3"},
		{name: "somebody has to bring the tape first", drives: same, jobs: "1:waiting@A/tape=A 2:queued 3:queued", of: "read T005; append T005; new T050", want: "A- B3"},
		{name: "another tape of the same restore", drives: same, jobs: "1:running@A 2:queued", of: "read T005,T015; read T015", want: "A- B2"},
		{name: "that one is in the drive", drives: "A5:all/T015 B5:all", jobs: "1:running@A 2:queued", of: "read T005,T015; read T015", want: "A- B-"},

		{name: "it waits, and the other drive works", drives: same, jobs: "1:waiting@A/tape 2:queued", of: "read T005; read T015", want: "A- B2"},
		{name: "its tape is in the other drive", drives: "A5:all B5:all/T005", jobs: "1:waiting@A/tape 2:queued", of: "read T005; read T015", sees: map[int64]Sight{1: Right}, want: "A1 B1"},
		{name: "not if the other one cannot use it", drives: far, jobs: "1:waiting@A/tape 2:queued", of: "read T005; new T050", sees: map[int64]Sight{1: Right}, want: "A1 B2"},
		{name: "nor if the other one is at work", drives: same, jobs: "1:waiting@A/tape 2:paused@B", of: "read T005; read T015", sees: map[int64]Sight{1: Right}, want: "A1 B-"},
		{name: "a wrong tape in the other drive", drives: "A5:all B5:all/T015", jobs: "1:waiting@A/tape", of: "read T005", sees: map[int64]Sight{1: Wrong}, want: "A1 B-"},
		{name: "a question stays in its drive", drives: "A5:all B5:all/blank", jobs: "1:waiting@A/decision", of: "new T050", sees: map[int64]Sight{1: Right}, want: "A1 B-"},

		{name: "its drive is gone", drives: "A5:all!gone B5:all", jobs: "1:waiting@A/drive", of: "append T005", sees: map[int64]Sight{1: Right}, want: "B-"},
		{name: "and the tape is in the other one", drives: "A5:all!gone B5:all/T005", jobs: "1:waiting@A/drive", of: "append T005", sees: map[int64]Sight{1: Right}, want: "B1"},
		{name: "after a restart nobody knows that yet", drives: "A5:all!busy B5:all/T005", jobs: "1:waiting@A/drive", of: "append T005", sees: map[int64]Sight{1: Right}, want: "A1 B-"},
		{name: "a person ejects a tape", drives: "A5:all!busy B5:all", jobs: "1:queued", of: "read T005", want: "B1"},
	} {
		f, jobs := drivesOf(t, tt.drives), queueOf(t, tt.jobs)
		withTapes(jobs, tt.of)
		var got []string
		for _, d := range f.drives {
			if d.State == drives.StateGone || d.State == drives.StateBusy && strings.HasPrefix(tt.want, "B") {
				continue // its worker does not ask
			}
			took := "-"
			if j, _ := f.next(jobs, d.Serial, func(j *gen.Job) Sight { return tt.sees[j.ID] }); j != nil {
				took = fmt.Sprint(j.ID)
			}
			got = append(got, d.Serial+took)
		}
		if got := strings.Join(got, " "); got != tt.want {
			t.Errorf("%s: %s, want %s", tt.name, got, tt.want)
		}
	}
}

// Whatever the roles, the generations and the tapes are: a job gets no drive that cannot use its
// tape while another one that gets such jobs can, and no two drives get the same job.
func TestNoDriveGetsATapeThatItCannotUse(t *testing.T) {
	tapes := []string{"T005", "T007", "T008", "T009", "T050", "T005,T009", "T008,T007"}
	loaded := []string{"", "/blank", "/T005", "/T009"}
	asked := 0
	for a := tape.Generation(5); a <= 10; a++ {
		for b := tape.Generation(5); b <= 10; b++ {
			for _, roleA := range drives.Roles() {
				for _, roleB := range drives.Roles() {
					for _, in := range loaded {
						f := drivesOf(t, fmt.Sprintf("A%d:%s%s B%d:%s", a, roleA, in, b, roleB))
						for _, access := range []Access{ReadTape, WriteNewTape, AppendToTape} {
							for _, of := range tapes {
								jobs := queueOf(t, "1:queued")
								withTapes(jobs, string(access)+" "+of)
								var got []string
								for i := range f.drives {
									d := &f.drives[i]
									j, _ := f.next(jobs, d.Serial, nil)
									if j == nil {
										continue
									}
									asked++
									got = append(got, d.Serial)
									if !d.Role.Allows(drives.Reading) || !usable(d, access, of) && usable(&f.drives[1-i], access, of) && f.allows(&f.drives[1-i], j) {
										t.Fatalf("A is LTO-%d with %q, B is LTO-%d with %q: %s gets a job to %s %s", a, roleA, b, roleB, d.Serial, access, of)
									}
								}
								if len(got) > 1 {
									t.Fatalf("both drives get the same job to %s %s", access, of)
								}
							}
						}
					}
				}
			}
		}
	}
	if asked < 1000 {
		t.Errorf("only %d jobs got a drive, so this says nothing", asked)
	}
}

// usable says it in other words than fleet.able does.
func usable(d *drives.Drive, access Access, of string) bool {
	all := strings.Split(of, ",")
	if access != ReadTape {
		g := generations[all[len(all)-1]]
		return g == 0 || d.Generation.Writes(g)
	}
	return of == "T050" || slices.ContainsFunc(all, func(t string) bool { return d.Generation.Reads(generations[t]) })
}

func TestAJobLeavesItsDrive(t *testing.T) {
	const pair = "A5:finish_volumes B9:all"
	for _, tt := range []struct {
		name, drives, of string
		was              drives.Role // when it got the drive A
		want             bool
		begun            func(j *gen.Job) // what it has done there already
	}{
		{name: "it goes on with its volume", drives: pair, of: "append T005", was: "finish_volumes"},
		{name: "a new volume begins", drives: pair, of: "new T050", was: "finish_volumes", want: true},
		{name: "a tape for the other one comes next", drives: pair, of: "read T009", was: "finish_volumes", want: true},
		{name: "there is still one that it can read", drives: pair, of: "read T009,T005", was: "finish_volumes"},
		{name: "nobody else can do it either", drives: "A5:finish_volumes B9:read_only", of: "new T050", was: "finish_volumes"},
		{name: "there is one drive", drives: "A5:finish_volumes", of: "new T050", was: "finish_volumes"},
		{name: "the other one is switched off", drives: "A5:finish_volumes B9:all!gone", of: "new T050", was: "finish_volumes", want: true},

		{name: "the role is a new one", drives: pair, of: "new T050", was: "all", want: true},
		{name: "also for an open volume", drives: "A5:read_only B5:all", of: "append T005", was: "all", want: true},
		{name: "its tape is formatted", drives: pair, of: "new T005", was: "all"},
		{name: "it has its list", drives: "A5:read_only B5:all", of: "append T005", was: "all", begun: func(j *gen.Job) { j.ItemsFixed = 1 }},
		{name: "it is the second tape", drives: pair, of: "new T050", was: "all", begun: func(j *gen.Job) { j.TapeIndex = 2 }},
		{name: "a copy stays with the generation of the original", drives: pair, of: "new T050", was: "all", begun: func(j *gen.Job) { j.TapeIndex = 0 }},
		{name: "unless the drive only reads", drives: "A5:read_only B9:all", of: "new T050", was: "all", want: true, begun: func(j *gen.Job) { j.TapeIndex = 0 }},
		{name: "a copy that has begun", drives: "A5:read_only B5:all", of: "copy T005", was: "all", begun: func(j *gen.Job) { j.TapeIndex = 0 }},
	} {
		jobs := queueOf(t, "1:running@A")
		withTapes(jobs, tt.of)
		jobs[0].DriveRole = string(tt.was)
		if tt.begun != nil {
			tt.begun(jobs[0])
		}
		if got := drivesOf(t, tt.drives).mustLeave(jobs[0]); got != tt.want {
			t.Errorf("%s: %t", tt.name, got)
		}
	}
}

func TestWhichDrivesCanRunAJob(t *testing.T) {
	for _, tt := range []struct{ drives, of, want string }{
		{"A5:finish_volumes B7:all", "new T050", "B"},
		{"A5:finish_volumes B7:all", "read T005", "A B"},
		{"A5:finish_volumes B7:all!gone", "append T007", "B"},
		{"A5:read_only B7:read_only", "new T050", ""},
		{"A5:all B7:all", "read T009", "A B"}, // it ends there with a message
		{"A5:all B7:", "read T007", "A"},
	} {
		jobs := queueOf(t, "1:queued")
		withTapes(jobs, tt.of)
		if got := drivesOf(t, tt.drives).candidates(jobs[0]); got == nil || strings.Join(got, " ") != tt.want {
			t.Errorf("%s for a job to %s: %v, want %s", tt.drives, tt.of, got, tt.want)
		}
	}
}
