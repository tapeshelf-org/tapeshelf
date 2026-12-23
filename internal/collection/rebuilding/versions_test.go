package rebuilding

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
)

// docs/tape-format.md promises that the larger one of two numbers with the same path is newer. Whoever has
// only the tape relies on that, so the tests in this file compare the names on tapes with the catalog.

// nth is a version of the file a/1 as it is on an old tape under the number n.
func nth(n int, text string) onOld {
	f := onOld{path: "a/1", content: []byte(text)}
	if n > 1 {
		f.as = fmt.Sprintf("_tapeshelf/versions/%d/a/1", n)
	}
	return f
}

// wantVersions says which versions of a/1 a tape has, the smallest number first, such as "1 v1" and "2 v2",
// and that they are in the order that they have in the catalog.
func (m *moving) wantVersions(number string, want ...string) {
	m.t.Helper()
	type version struct {
		on      int
		known   int64
		content string
	}
	age := map[catalog.SHA256]int64{}
	for _, v := range m.known("a/1").Versions {
		age[*v.SHA256] = v.N
	}
	list, err := m.tape(number).Files()
	m.must(err)
	var all []version
	for _, f := range list {
		if name, n := ontape.Version(f.Path); name == "a/1" {
			has, err := m.tape(number).ReadFile(f.Path)
			m.must(err)
			all = append(all, version{n, age[sha256.Sum256(has)], string(has)})
		}
	}
	slices.SortFunc(all, func(a, b version) int { return cmp.Compare(a.on, b.on) })
	var got []string
	for i, v := range all {
		if got = append(got, fmt.Sprint(v.on, " ", v.content)); i > 0 && v.known < all[i-1].known {
			m.t.Errorf("on %s, number %d is version %d of the catalog, and number %d is version %d", number, all[i-1].on, all[i-1].known, v.on, v.known)
		}
	}
	if !slices.Equal(got, want) {
		m.t.Errorf("%s has %q, want %q", number, got, want)
	}
}

func (m *moving) wantOneTape() {
	m.t.Helper()
	if len(m.made) != 1 {
		m.t.Errorf("the job has used %d blank tapes", len(m.made))
	}
}

// versionCase is a way on which a move brings several versions of a file to one tape.
type versionCase struct {
	name string
	old  func(*moving)
	want []string
}

// olderInTheSecondRound is the one with the most to go wrong: the oldest version comes last.
var olderInTheSecondRound = versionCase{"an older copy of the second volume has the older version", func(m *moving) {
	m.volume(1, nth(1, "v2"), one("a/2"))
	m.volume(2, nth(1, "v1"), one("e/1"))
	m.wait(2e9)
	m.scanAs("a/1", []byte("v2")) // it is as it was before
	m.merged(2, 2, one("e/1"), nth(1, "v3"))
}, []string{"1 v1", "2 v2", "3 v3"}}

var versionCases = []versionCase{
	olderInTheSecondRound,
	{"one tape", func(m *moving) {
		m.volume(1, nth(1, "v1"), nth(2, "v2"), one("a/2"), nth(3, "v3"))
	}, []string{"1 v1", "2 v2", "3 v3"}},
	{"three volumes", func(m *moving) {
		m.volume(1, nth(1, "v1"))
		m.volume(2, nth(1, "v2"), one("a/2"))
		m.volume(3, nth(1, "v3"))
	}, []string{"1 v1", "2 v2", "3 v3"}},
	{"a later volume has the older version", func(m *moving) {
		m.volume(1, nth(1, "v2"), one("a/3"))
		m.volume(2, nth(1, "v1"), one("a/2"))
		m.scanAs("a/1", []byte("v2"))
	}, []string{"1 v1", "2 v2"}},
	{"the first volume has the version in between", func(m *moving) {
		m.volume(1, nth(1, "v2"), nth(2, "v0"))
		m.volume(2, nth(1, "v1"))
		m.scanAs("a/1", []byte("v2"))
		m.volume(3, nth(1, "v3"))
	}, []string{"1 v0", "2 v1", "3 v2", "4 v3"}},
	{"an older copy has the older version", func(m *moving) {
		m.volume(1, nth(1, "v1"), one("a/2"))
		m.wait(2e9)
		m.merged(1, 1, nth(1, "v2"), one("a/2"))
	}, []string{"1 v1", "2 v2"}},
	{"a tape has the wrong order", func(m *moving) {
		m.volume(1, nth(2, "v1"), nth(1, "v2"), one("a/2"))
	}, []string{"1 v1", "2 v2"}},
	{"a file is as it was before", func(m *moving) { // the content of version 1 is that of version 3 too
		m.volume(1, nth(1, "v1"), nth(2, "v2"))
		m.scanAs("a/1", []byte("v1"))
	}, []string{"1 v2", "2 v1"}},
	{"another tape has the version in between", func(m *moving) {
		m.volume(1, nth(1, "v1"), nth(2, "v2"), nth(3, "v3"))
		m.copy = 2
		m.volume(1, nth(1, "v1"), nth(2, "v2"), nth(3, "v3"))
		m.must(m.tape("T001").MakeUnreadable("_tapeshelf/versions/2/a/1", 0))
	}, []string{"1 v1", "2 v2", "3 v3"}},
	{"another tape has the first ones", func(m *moving) {
		m.volume(1, nth(1, "v1"), nth(2, "v2"), nth(3, "v3"))
		m.copy = 2
		m.volume(1, nth(1, "v1"), nth(2, "v2"), nth(3, "v3"))
		m.must(m.tape("T001").MakeUnreadable("a/1", 0))
		m.must(m.tape("T001").MakeUnreadable("_tapeshelf/versions/2/a/1", 0))
	}, []string{"1 v1", "2 v2", "3 v3"}},
	{"nobody has the first one", func(m *moving) { // its number stays free, because somebody can find it later
		m.volume(1, nth(1, "v1"), nth(2, "v2"))
		m.must(m.tape("T001").MakeUnreadable("a/1", 0))
	}, []string{"2 v2"}},
	{"nobody has the one of the first volume", func(m *moving) {
		m.volume(1, nth(1, "v1"), one("a/2"))
		m.volume(2, nth(1, "v2"))
		m.must(m.tape("T001").MakeUnreadable("a/1", 0))
	}, []string{"2 v2"}},
}

func TestMoveKeepsTheOrderOfVersions(t *testing.T) {
	t.Parallel()
	for _, tt := range versionCases {
		t.Run(tt.name, func(t *testing.T) {
			bothWays(t, func(t *testing.T, m *moving, two bool) {
				tt.old(m)
				m.free.Store(1e15)
				id := m.start()
				m.done(id)
				m.wantVersions(m.last(id), tt.want...)
				m.wantOneTape()
				m.wantEmpty()
			})
		})
	}
}

// Files may be on the new tape already when the job goes on, and perhaps the catalog does not know them.
func TestPowerCutKeepsTheOrderOfVersions(t *testing.T) {
	t.Parallel()
	for _, tt := range []versionCase{olderInTheSecondRound, versionCases[slices.IndexFunc(versionCases, func(c versionCase) bool { return c.name == "another tape has the first ones" })]} {
		for _, with := range []struct {
			two   bool
			spool int64
		}{{false, jobtest.Everywhere}, {true, jobtest.Everywhere}, {true, 5_000_000}} {
			for n := 3; n <= 24; n += max(3*step/2, 1) {
				t.Run(fmt.Sprintf("%s, two drives %v, spool %d, %d", tt.name, with.two, with.spool, n), func(t *testing.T) {
					withMovesTo(t, 7, with.two, with.spool, func(t *testing.T, m *moving) {
						tt.old(m)
						m.free.Store(1e15)
						held, release := m.drive.HoldAfter(n)
						id := m.start()
						if j := m.serve(id, until(held)); j.State.Finished() {
							t.Fatalf("the job has only %d operations", len(m.drive.Operations()))
						}
						restart := m.crash(func() {
							if with.two {
								m.other.PowerOff()
								m.other.PowerOn()
							}
						})
						go release()
						restart()
						m.done(id)
						m.wantVersions(m.last(id), tt.want...)
						m.wantEmpty()
					})
				})
			}
		}
	}
}

// rebuilds rebuilds a tape on one that was blank.
func (m *moving) rebuilds(number string) string {
	m.t.Helper()
	if m.tapeOf(number).Condition == library.OK {
		m.suspect(number)
	}
	id, err := m.queue(Request{Tape: number})
	m.must(err)
	m.done(id)
	return m.last(id)
}

// The sources of a rebuild are read one after the other: the NAS has only the newest version, and it is asked
// before the other tapes.
func TestRebuildKeepsTheOrderOfVersions(t *testing.T) {
	t.Parallel()
	three := []onOld{nth(1, "v1"), nth(2, "v2"), nth(3, "v3"), one("a/2")}
	for name, tt := range map[string]struct {
		unreadable []string // on T001
		copy       []onOld
		want       []string
	}{
		"all from others":           {[]string{"a/1", "_tapeshelf/versions/2/a/1", "_tapeshelf/versions/3/a/1"}, three, []string{"1 v1", "2 v2", "3 v3"}},
		"the last two from others":  {[]string{"_tapeshelf/versions/2/a/1", "_tapeshelf/versions/3/a/1"}, three, []string{"1 v1", "2 v2", "3 v3"}},
		"the one in between":        {[]string{"_tapeshelf/versions/2/a/1"}, three, []string{"1 v1", "2 v2", "3 v3"}},
		"nobody has the first one":  {[]string{"a/1", "_tapeshelf/versions/3/a/1"}, nil, []string{"2 v2", "3 v3"}},
		"nobody has the second one": {[]string{"_tapeshelf/versions/2/a/1", "_tapeshelf/versions/3/a/1"}, nil, []string{"1 v1", "3 v3"}},
	} {
		t.Run(name, func(t *testing.T) {
			withMovesTo(t, 5, false, jobtest.Everywhere, func(t *testing.T, m *moving) {
				m.volume(1, three...)
				if tt.copy != nil {
					m.copy = 2
					m.volume(1, tt.copy...)
				}
				for _, name := range tt.unreadable {
					m.must(m.tape("T001").MakeUnreadable(name, 0))
				}
				m.wantVersions(m.rebuilds("T001"), tt.want...)
				m.wantOneTape()
			})
		})
	}
}

// A rebuilt tape lacks a version, and gets it when somebody brings the tape that has it.
func TestAMissingVersionComesLater(t *testing.T) {
	withMovesTo(t, 5, false, jobtest.Everywhere, func(t *testing.T, m *moving) {
		m.volume(1, nth(1, "v1"), nth(2, "v2"), one("a/2"))
		m.copy = 2
		m.volume(1, nth(1, "v1"), nth(2, "v2"), one("a/2"))
		m.mark("T101", library.Lost)
		m.must(m.tape("T001").MakeUnreadable("a/1", 0))
		made := m.rebuilds("T001")
		m.wantVersions(made, "2 v2")
		m.mark("T101", library.OK)
		m.allow(made)
		id, err := m.queue(Request{Tape: made, Adds: true, WaitForCopy: true})
		m.must(err)
		m.done(id)
		m.wantVersions(made, "1 v1", "2 v2")
	})
}

// A copy has the names of its original.
func TestACopyKeepsTheOrderOfVersions(t *testing.T) {
	t.Parallel()
	for _, two := range []bool{false, true} {
		t.Run(fmt.Sprintf("two drives %v", two), func(t *testing.T) {
			withMovesTo(t, 5, two, jobtest.Everywhere, func(t *testing.T, m *moving) {
				m.volume(1, nth(1, "v1"), nth(2, "v2"), nth(3, "v3"))
				m.free.Store(1e15)
				spec := copying.Request{Tape: "T001", Copy: 2}.Spec()
				j, err := m.engine.Queue(t.Context(), spec)
				m.must(err)
				m.done(j.ID)
				m.wantVersions(m.last(j.ID), "1 v1", "2 v2", "3 v3")
			})
		})
	}
}

// The other drive is needed for something else, so one goes on alone. A part of the tape is there already.
func TestOneDriveGoesOnWithTheOrderOfVersions(t *testing.T) {
	withMoves(t, true, func(t *testing.T, m *moving) {
		tt := olderInTheSecondRound
		tt.old(m)
		m.free.Store(1e15)
		id := m.start()
		m.serve(id, func(*job.Job) bool { return m.moved(id) != nil && m.moved(id).Tapes[0].Round == 1 })
		m.other.PowerOff()
		m.done(id)
		if !strings.Contains(m.says(id), "The other drive is not free") {
			t.Errorf("the job does not go on alone: %s", m.says(id))
		}
		m.wantVersions(m.last(id), tt.want...)
	})
}

// The computer stops while the new tape gets the files of the old one, and then only one drive is there. The
// newer version is on the new tape by then, and perhaps the older one too, of which the catalog knows nothing.
func TestOneDriveGoesOnInTheMiddleOfVersions(t *testing.T) {
	t.Parallel()
	for n := 3; n <= 24; n++ { // what is there without the catalog is so after one of them only
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			withMoves(t, true, func(t *testing.T, m *moving) {
				m.volume(1, nth(1, "v2"), one("a/2"), nth(2, "v1"), one("a/3"))
				m.scanAs("a/1", []byte("v2")) // it is as it was before
				m.free.Store(1e15)
				held, release := m.drive.HoldAfter(n)
				id := m.start()
				if j := m.serve(id, until(held)); j.State.Finished() {
					t.Fatalf("the job has only %d operations", len(m.drive.Operations()))
				}
				restart := m.crash(func() {
					m.other.PowerOff()
					m.other.PowerOn()
				})
				go release()
				restart()
				m.other.PowerOff()
				waits := time.Now()
				m.serve(id, func(*job.Job) bool { return time.Since(waits) > 10*time.Second }) // the tape is in the other drive now
				m.wait(20 * time.Minute)
				m.done(id)
				m.wantVersions(m.last(id), "1 v1", "2 v2")
			})
		})
	}
}
