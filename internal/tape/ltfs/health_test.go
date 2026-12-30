package ltfs

import (
	"errors"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

// asked returns the log pages that were read through LTFS since the last call.
func (r *rig) asked() []string {
	r.ltfs.mu.Lock()
	defer r.ltfs.mu.Unlock()
	var pages []string
	for _, call := range r.ltfs.calls {
		if page, ok := strings.CutPrefix(call, "log "); ok {
			pages = append(pages, page)
		}
	}
	r.ltfs.calls = nil
	return pages
}

func (r *rig) wantAsked(when string, want ...string) {
	r.t.Helper()
	if got := r.asked(); !slices.Equal(got, want) {
		r.t.Errorf("%s: LTFS was asked for the pages %q, want %q", when, got, want)
	}
}

func (r *rig) wantCelsius(when string, want int) {
	r.t.Helper()
	if got := r.status().Temperature; got == nil || got.Celsius != want {
		r.t.Errorf("%s: %+v, want %d degrees", when, got, want)
	}
}

func TestTemperature(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		if got := r.status().Temperature; got == nil || got.Celsius != 31 || got.Limit != nil || !got.ReadAt.Equal(time.Now()) {
			t.Errorf("a drive without a limit: %+v", got)
		}
		r.scsi.set(func() { r.scsi.limit = 60 })
		time.Sleep(refreshEvery)
		if got := r.status().Temperature; got == nil || got.Limit == nil || *got.Limit != 60 {
			t.Errorf("a drive with a limit: %+v", got)
		}
		r.scsi.set(func() { r.scsi.celsius = 0xFF })
		time.Sleep(refreshEvery)
		if got := r.status().Temperature; got != nil {
			t.Errorf("a drive that does not know it: %+v", got)
		}
	})
}

// TestHealthWhileMounted reads the temperature and the alerts through LTFS, and not often.
func TestHealthWhileMounted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, v := mountedRig(t)
		opened := r.scsi.opened
		r.scsi.set(func() { r.scsi.celsius, r.scsi.alerts = 52, []int{20, 36} })
		r.wantCelsius("right after the mount", 31)
		r.wantAsked("right after the mount")

		time.Sleep(healthEvery)
		st := r.status()
		if got := st.Temperature; got == nil || got.Celsius != 52 || !got.ReadAt.Equal(time.Now()) {
			t.Errorf("temperature = %+v", got)
		}
		if want := []tape.Alert{tape.AlertCleanNow, tape.AlertTemperature}; !st.AlertsKnown || !slices.Equal(st.Alerts, want) {
			t.Errorf("alerts = %v, want %v", st.Alerts, want)
		}
		r.wantAsked("later", "00", "0D", "12")
		r.status()
		r.wantAsked("at once again")

		// An alert stays until the next tape, as it does without a volume.
		r.scsi.set(func() { r.scsi.celsius, r.scsi.alerts = 50, nil })
		time.Sleep(healthEvery)
		r.wantCelsius("the next time", 50)
		if st := r.status(); len(st.Alerts) != 2 {
			t.Errorf("alerts = %v, want both still", st.Alerts)
		}
		r.wantAsked("the next time", "0D", "12")
		if r.scsi.opened != opened {
			t.Error("the device was opened while LTFS had it")
		}
		r.must(v.Unmount())
	})
}

// TestPagesThatTheDriveLacks: LTFS would report an error for each.
func TestPagesThatTheDriveLacks(t *testing.T) {
	for page, want := range map[byte][]string{0x0D: {"00", "12"}, 0x12: {"00", "0D"}} {
		synctest.Test(t, func(t *testing.T) {
			r, v := mountedRig(t)
			r.scsi.set(func() { r.scsi.unknown = page })
			r.asked()
			time.Sleep(healthEvery)
			r.status()
			r.wantAsked("without a page", want...)
			r.must(v.Unmount())
		})
	}
}

// TestHealthThatFails is an LTFS that does not pass on log pages. The job must not notice.
func TestHealthThatFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, v := mountedRig(t)
		r.fault("log", syscall.ENODATA)
		for range 3 {
			time.Sleep(healthEvery)
			r.wantCelsius("after a failure", 31)
		}
		r.wantAsked("three times", "00")
		r.write(v, "a", "x")
		r.must(v.Sync())
		r.must(v.Unmount())

		// The next tape gets another try.
		r.ltfs.on(nil)
		v = r.mountTape(tape.ReadOnly)
		time.Sleep(healthEvery)
		r.status()
		r.wantAsked("with the next mount", "00", "0D", "12")
		r.must(v.Unmount())
	})
}

// TestHealthWhileLTFSIsBusy asks while LTFS writes an index.
func TestHealthWhileLTFSIsBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, v := mountedRig(t)
		goOn := r.hang("log")
		time.Sleep(healthEvery)
		for range 3 {
			begun := time.Now()
			r.wantCelsius("while LTFS is busy", 31)
			if took := time.Since(begun); took != usageWait {
				t.Errorf("Status took %v, want %v", took, usageWait)
			}
		}
		r.wantAsked("one question at a time", "00")
		// An open question would keep the tape mounted.
		time.AfterFunc(time.Minute, func() {
			r.wantCalls()
			goOn()
		})
		r.must(v.Unmount())
		r.wantCalls("unmount")
	})
}

func TestNoQuestionWithoutAMount(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, v := mountedRig(t)
		r.slowUnmount()
		r.asked()
		time.AfterFunc(10*time.Second, func() { r.status() }) // in the middle of the unmount
		time.Sleep(healthEvery - 5*time.Second)
		r.must(v.Unmount())
		r.status()
		r.wantAsked("during and after the unmount")

		v = r.mountTape(tape.ReadWrite)
		r.asked()
		r.ltfs.session.kill()
		if _, err := v.Usage(); !errors.Is(err, tape.ErrProgramEnded) {
			t.Errorf("Usage = %v", err)
		}
		time.Sleep(healthEvery)
		r.Status(t.Context())
		r.wantAsked("after LTFS has ended")
		r.want("Unmount", v.Unmount(), tape.ErrProgramEnded)
	})
}

// TestLogPageThroughAMount reads the attribute of LTFS, and only while our volume is there.
func TestLogPageThroughAMount(t *testing.T) {
	d, k := install(t, mounted("mount"))
	m := mountTape(t, d, k, MountOptions{})
	k.attributes["vendor.IBM.logPage.0D.00"] = "\x0D\x00\x00\x0C\x00\x00\x40\x02\x00\x31\x00\x01\x40\x02\x00\xFF"
	dev := scsi.New(m.logs())
	want := scsi.Temperature{Now: scsi.Count{N: 49, Known: true}}
	if got, err := dev.Temperature(); err != nil || got != want {
		t.Errorf("temperature = %+v, %v, want %+v", got, err, want)
	}
	if _, err := dev.TapeAlerts(); err == nil {
		t.Error("a page without an attribute has an answer")
	}
	if err := dev.TestUnitReady(); !errors.Is(err, errOnlyLogPages) {
		t.Errorf("TEST UNIT READY = %v, want %v", err, errOnlyLogPages)
	}
	k.attributes["volumeUUID"] = "another"
	if got, err := dev.Temperature(); err == nil {
		t.Errorf("with another volume at the mountpoint: %+v", got)
	}
	k.attributes["volumeUUID"] = m.uuid
	if err := m.Unmount(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, err := dev.Temperature(); err == nil {
		t.Errorf("after the unmount: %+v", got)
	}
}
