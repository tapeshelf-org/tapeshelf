//go:build scale

package archiving

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

func init() { thorough = true }

// See TestInterruptedAtEveryMoment.
func TestInterruptedAtEveryMomentInEveryWay(t *testing.T) { interruptAll(t, 1) }

// See TestANewTapeLosesItsEnd, and the tests below it.
func TestANewTapeLosesItsEndAtEveryMoment(t *testing.T) { newTapeLosesItsEnd(t, 1) }

func TestAnOpenTapeLosesItsEndAtEveryMoment(t *testing.T) { openTapeLosesItsEnd(t, 1) }

func TestTheTapeOfAChainLosesItsEndAtEveryMoment(t *testing.T) { chainLosesItsEnd(t, 1) }

// See TestRandomCourses.
func TestManyRandomCourses(t *testing.T) { randomCourses(t, 1000, 1400, 0) }

// See TestRandomCoursesWithASpool.
func TestManyRandomCoursesWithASpool(t *testing.T) { randomCourses(t, 2000, 2400, spoolSizes...) }

// See TestSeveralVolumesInterrupted.
func TestSeveralVolumesInterruptedInEveryWay(t *testing.T) { interruptVolumes(t, 1) }

func TestTapeEndsAnywhereInEveryWay(t *testing.T) { endAnywhere(t, 1) }

// Each file that stands in for another one is read in a pass of its own, and the job looks at every one of them.
// That costs next to nothing, neither time of the computer nor time of the drive: 10,000 of them take about a second.
func TestThousandsOfFilesWithTheSameContentFail(t *testing.T) {
	const files = 10_000
	name := func(i int) string { return fmt.Sprintf("docs/lib/%03d/%05d", i%100, i) }
	for _, tt := range []struct {
		how   string
		spool int64
	}{{"gone", 0}, {"changed", 0}, {"gone", 5_000_000}, {"changed", 5_000_000}} {
		t.Run(fmt.Sprintf("%s with a spool of %d", tt.how, tt.spool), func(t *testing.T) {
			began := time.Now()
			withSpool(t, 1, tt.spool, func(t *testing.T, r *rig) {
				same := []byte(strings.Repeat("license ", 128))
				for i := range files {
					r.write(name(i), same)
				}
				r.put("docs/other", 100_000)
				r.docs(collection.SnapshotChanges{})
				r.scan()
				r.wait(time.Minute)
				// The list of so many files has no room on the usual tape.
				r.insert(must(r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: 50 * capacity})))
				var first time.Time
				tried := map[string]bool{}
				r.source = func(file string, real pipeline.Source) pipeline.Source {
					if len(tried) == 0 {
						first = time.Now()
						for i := range files {
							if tt.how == "gone" {
								r.must(os.Remove(r.path(name(i))))
							} else {
								r.must(os.WriteFile(r.path(name(i)), []byte("another one"), 0o600))
							}
						}
					}
					tried[file] = true
					return real
				}
				id := r.queueSnapshot()
				r.finish(id)
				if len(tried) != files+1 {
					t.Errorf("the job has tried %d files", len(tried))
				}
				if s := r.snapshots(); s[0].Files != 1 || s[0].LeftOut != files {
					t.Errorf("the snapshot has %d files and lacks %d", s[0].Files, s[0].LeftOut)
				}
				if n := strings.Count(r.lines(id), "is not in the snapshot"); n != maxTold {
					t.Errorf("the log names %d files", n)
				}
				// Without these files, the job takes a little more than five minutes on the clock of the drive.
				if took := time.Since(first); took > 7*time.Minute {
					t.Errorf("the job took %s", took)
				}
			})
			took := time.Since(began)
			t.Logf("everything took %s", took)
			if took > time.Minute {
				t.Errorf("%s is too long", took)
			}
		})
	}
}
