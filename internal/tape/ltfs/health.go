package ltfs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

// What the drive says about itself while a volume is mounted. /dev/sg* belongs to LTFS then, but
// LTFS reads a log page for whoever asks for an extended attribute, between two of its own commands.
// That needs no more rights than a mounted volume. The cartridge memory has an attribute too, which
// is not used: reading it takes a hundred times as long, and the tape waits meanwhile.

const (
	pageTapeAlertResponse = 0x12
	pageTemperature       = 0x0D
)

// logTransport carries LOG SENSE, and no other command, through the LTFS of a mount.
type logTransport struct{ m *Mount }

var errOnlyLogPages = errors.New("LTFS passes on only LOG SENSE")

func (t logTransport) Do(r scsi.Request) (scsi.Response, error) {
	const logSense = 0x4D
	if len(r.CDB) < 3 || r.CDB[0] != logSense {
		return scsi.Response{}, errOnlyLogPages
	}
	// Without our volume at the mountpoint, there is nobody to ask.
	ctx := context.Background()
	if err := t.m.check(ctx); err != nil {
		return scsi.Response{}, err
	}
	page, err := attribute(ctx, t.m.d.kernel, t.m.dir, fmt.Sprintf("vendor.IBM.logPage.%02X.00", r.CDB[2]&0x3F))
	return scsi.Response{Data: []byte(page)}, err
}

func (logTransport) Close() error { return nil }

func (m *Mount) logs() scsi.Transport { return logTransport{m} }

// askDrive reads the temperature and the TapeAlert flags for Drive.Status, if the last time is long
// enough ago. LTFS does not answer while it writes an index. Then askDrive returns soon, and a later
// Status has the answer. After one failure it does not ask again in this mount: nothing needs the
// answer, and LTFS must have nothing to report but what happens to the files.
func (v *mountedVolume) askDrive(ctx context.Context) {
	v.mu.Lock()
	looking := v.looking
	if looking == nil && !v.leaving && !v.ended && !v.silent && v.unread == nil && time.Since(v.looked) >= healthEvery {
		looking = make(chan struct{})
		v.looking = looking
		go v.look(scsi.New(v.s.logs()))
	}
	v.mu.Unlock()
	if looking == nil {
		return
	}
	select {
	case <-looking:
	case <-ctx.Done():
	case <-time.After(usageWait):
	}
}

func (v *mountedVolume) look(dev *scsi.Device) {
	err := v.readHealth(dev)
	if err != nil {
		// Whether the volume is lost is found out by those who use the files.
		v.d.log.Info("the drive does not tell its temperature and its TapeAlert flags while this tape is mounted", "err", err)
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.looked, v.silent = time.Now(), err != nil
	close(v.looking)
	v.looking = nil
}

func (v *mountedVolume) readHealth(dev *scsi.Device) error {
	if v.pages == nil {
		pages, err := dev.LogPages()
		if err != nil {
			return err
		}
		v.pages = pages
	}
	if slices.Contains(v.pages, pageTemperature) {
		t, err := dev.Temperature()
		if err != nil {
			return err
		}
		v.d.heard(func(st *tape.Status) { st.Temperature = temperature(t) })
	}
	if slices.Contains(v.pages, pageTapeAlertResponse) {
		flags, err := dev.TapeAlerts()
		if err != nil {
			return err
		}
		v.d.heard(func(st *tape.Status) { st.Alerts, st.AlertsKnown = withFlags(st.Alerts, flags), true })
	}
	return nil
}

// heard changes what remembered returns.
func (d *Drive) heard(change func(*tape.Status)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	change(&d.last)
}

// temperature returns nil if the drive has not said one.
func temperature(t scsi.Temperature) *tape.Temperature {
	if !t.Now.Known {
		return nil
	}
	return &tape.Temperature{Celsius: int(t.Now.N), Limit: known(t.Limit), ReadAt: time.Now()}
}

// withFlags returns the alerts with those that the drive has set now, in ascending order. Of
// those before, tape.AlertLostStatistics does not stay: a drive sets it while it starts, which
// needs nobody, and an empty drive would show it until somebody inserts a tape.
func withFlags(alerts []tape.Alert, flags []scsi.TapeAlert) []tape.Alert {
	alerts = slices.DeleteFunc(slices.Clone(alerts), func(a tape.Alert) bool { return a == tape.AlertLostStatistics })
	for _, flag := range flags {
		alerts = append(alerts, tape.Alert(flag))
	}
	slices.Sort(alerts)
	return slices.Compact(alerts)
}
