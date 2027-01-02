package selftest

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// The power cut takes the end of the data from the tape of the test, in the middle of an operation or after one. The
// test ends and says that this is no fault of the drive. Nothing writes to the tape before somebody has typed ERASE.
func TestTheTapeLosesItsEnd(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name          string
		silent, keeps bool
		onlyLabel     bool // the cut takes every index too
		driveAlone    bool
		says          string
	}{
		{name: "the drive says it", says: "the tape has no end of data since then."},
		{name: "only the drive has lost its power", driveAlone: true, says: "the tape has no end of data since then."},
		{name: "only the label is left", onlyLabel: true, says: "the tape has no end of data since then."},
		{name: "the drive cannot say it, and LTFS does", silent: true, says: "the tape has no end of data since then."},
		{name: "the drive cannot say that the end is there", silent: true, keeps: true, says: "the drive cannot tell whether the tape still has its end of data."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			test := func(t *testing.T, r *rig) {
				for _, after := range []string{"load format mount", "load format mount write", "load format mount write sync"} {
					for _, hold := range []bool{false, true} {
						r.loses(len(strings.Fields(after)), hold, tt.keeps, tt.driveAlone, tt.onlyLabel, tt.says)
					}
				}
			}
			synctest.Test(t, func(t *testing.T) {
				inBubble(t, fake.DriveOptions{Serial: serial, Generation: 5, Speed: 60, EndUnknown: tt.silent}, test)
			})
		})
	}
}

// loses cuts the power in the nth operation of a test, or after it with hold.
func (r *rig) loses(n int, hold, keeps, driveAlone, onlyLabel bool, says string) {
	t := r.t
	t.Helper()
	tp := r.insertNext()
	release := func() {}
	var moment <-chan struct{}
	if hold {
		moment, release = r.watch.HoldAfter(n)
		defer func() { release() }()
	} else {
		// The mount has not ended in its own operation.
		moment = r.watch.Begins(n + 1)
	}
	id := r.queue()
	r.await(id, moment)
	if !keeps {
		r.drive.LoseEnd()
	}
	found := r.store
	r.drive.OnPowerOff(func() { found = storetest.AfterCrash(t, r.store) })
	r.drive.PowerOff()
	r.drive.OnPowerOff(nil)
	release()
	if !driveAlone {
		r.stop()
		r.boot += "x"
	}
	r.wait(15 * time.Second)
	if is := tp.State(); is.NoEnd == keeps || keeps != is.Mounted {
		t.Fatalf("the tape was not mounted for writing: %v", r.watch.Operations())
	}
	if onlyLabel {
		r.must(tp.LoseIndex())
	}
	r.watch.Spare(t, tp)
	r.drive.PowerOn()
	if !driveAlone {
		r.start(found)
	}
	j := r.follow(id, func(j *job.Job) bool { return j.State.Finished() })
	detail := current(j).Detail
	if j.State != job.Failed || !strings.Contains(detail, says) || !strings.Contains(detail, "That does not mean that the drive has failed") || !strings.Contains(detail, "ERASE") {
		t.Errorf("after operation %d, %v: the job is %s", n, hold, summary(j))
	}
	if content := tp.State().Content; content == tape.ContentBlank {
		t.Error("the tape counts as a blank one")
	}
	r.must(r.drive.Eject())
}
