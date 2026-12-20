//go:build hw

package scsi

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRealDrives reads everything from every tape drive of this machine. It
// changes nothing: it neither writes nor clears the TapeAlert flags. Do not run
// it while LTFS uses a drive.
//
// TAPESHELF_TEST_SG names one device, such as /dev/sg1. With
// TAPESHELF_TEST_SCSI_RECORD set to a directory, it saves every command and
// answer there; see Record.
func TestRealDrives(t *testing.T) {
	paths := tapeDrives(t)
	if len(paths) == 0 {
		t.Fatal("no tape drive found in /sys/class/scsi_generic; connect one, load the sg module, or set TAPESHELF_TEST_SG")
	}
	for _, path := range paths {
		t.Run(filepath.Base(path), func(t *testing.T) { testDrive(t, path) })
	}
}

// tapeDrives asks the kernel, so that no other SCSI device gets a command.
func tapeDrives(t *testing.T) []string {
	if path := os.Getenv("TAPESHELF_TEST_SG"); path != "" {
		return []string{path}
	}
	types, err := filepath.Glob("/sys/class/scsi_generic/sg*/device/type")
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range types {
		if b, err := os.ReadFile(f); err == nil && strings.TrimSpace(string(b)) == "1" {
			paths = append(paths, "/dev/"+filepath.Base(filepath.Dir(filepath.Dir(f))))
		}
	}
	return paths
}

func testDrive(t *testing.T, path string) {
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	}()
	if dir := os.Getenv("TAPESHELF_TEST_SCSI_RECORD"); dir != "" {
		if err := d.Record(dir); err != nil {
			t.Fatal(err)
		}
	}

	id, err := d.Inquiry()
	if err != nil {
		t.Fatal(err)
	}
	if !id.Tape || id.Generation == "" || id.Serial == "" {
		t.Errorf("not recognised as an LTO drive: %s %s, %q, serial number known: %v",
			id.Vendor, id.Product, id.Generation, id.Serial != "")
	}
	t.Logf("%s %s, firmware %s, %s", id.Vendor, id.Product, id.Firmware, id.Generation)

	// A new tape and a reset are reported once each.
	ready := d.TestUnitReady()
	for range 5 {
		if !errors.Is(ready, ErrUnitAttention) {
			break
		}
		t.Logf("news from the drive: %v", ready)
		ready = d.TestUnitReady()
	}

	s, err := d.Statistics()
	if err != nil || !s.PowerOnHours.Known || !s.Loads.Known {
		t.Errorf("statistics: %+v, %v", s, err)
	}
	t.Logf("statistics: %+v", s)
	dirty, err := d.CleaningRequired()
	if err != nil {
		t.Error(err)
	}
	alerts, err := d.TapeAlerts()
	if err != nil {
		t.Error(err)
	}
	// Not every drive has this page. Compare the number before and after something was read,
	// and after the next load, when it should be 0 again.
	corrected, err := d.CorrectedReads()
	t.Logf("corrected read errors since the tape went in: %v, %v", corrected, err)
	t.Logf("cleaning required: %v, TapeAlert flags: %v", dirty, alerts)

	if errors.Is(ready, ErrNoMedium) {
		t.Fatalf("insert a tape to test the cartridge memory as well: %v", ready)
	}
	if ready != nil {
		t.Fatal(ready)
	}
	m, err := d.Medium()
	if err != nil || m.Generation == "" {
		t.Errorf("medium: %+v, %v", m, err)
	}
	t.Logf("medium: %+v", m)
	c, err := d.Cartridge(0)
	if err != nil {
		t.Fatal(err)
	}
	if c.Kind == KindUnknown || c.Generation == "" || c.Serial == "" || !c.CapacityMiB.Known || !c.LoadCount.Known {
		t.Errorf("cartridge memory is incomplete: kind %q, %s, serial number known: %v, capacity %v MiB, %v loads",
			c.Kind, c.Generation, c.Serial != "", c.CapacityMiB, c.LoadCount)
	}
	t.Logf("cartridge: %s %s by %s, %v of %v MiB left, %v loads, %d attributes",
		c.Kind, c.Generation, c.Manufacturer, c.RemainingMiB, c.CapacityMiB, c.LoadCount, len(c.Attributes))
}
