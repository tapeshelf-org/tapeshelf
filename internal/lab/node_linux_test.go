package lab

import (
	"path/filepath"
	"testing"
	"unsafe"
)

// The kernel reads these structures from memory.
func TestHeaderLayout(t *testing.T) {
	var sg sgHeader
	var bsg bsgHeader
	for name, tt := range map[string]struct{ got, want uintptr }{
		"struct mtop":                {unsafe.Sizeof(mtOp{}), 8},
		"struct sg_io_hdr":           {unsafe.Sizeof(sg), 88},
		"sg_io_hdr.timeout":          {unsafe.Offsetof(sg.timeout), 40},
		"sg_io_hdr.status":           {unsafe.Offsetof(sg.status), 64},
		"sg_io_hdr.resid":            {unsafe.Offsetof(sg.resid), 72},
		"struct sg_io_v4":            {unsafe.Sizeof(bsg), 160},
		"sg_io_v4.request":           {unsafe.Offsetof(bsg.request), 16},
		"sg_io_v4.response":          {unsafe.Offsetof(bsg.response), 48},
		"sg_io_v4.din_xfer_len":      {unsafe.Offsetof(bsg.dinLen), 68},
		"sg_io_v4.din_xferp":         {unsafe.Offsetof(bsg.dinp), 80},
		"sg_io_v4.timeout":           {unsafe.Offsetof(bsg.timeout), 88},
		"sg_io_v4.driver_status":     {unsafe.Offsetof(bsg.driverStatus), 108},
		"sg_io_v4.device_status":     {unsafe.Offsetof(bsg.deviceStatus), 116},
		"sg_io_v4.response_len":      {unsafe.Offsetof(bsg.responseLen), 132},
		"sg_io_v4.din_resid":         {unsafe.Offsetof(bsg.dinResid), 136},
		"sg_io_v4.generated_tag":     {unsafe.Offsetof(bsg.generatedTag), 144},
		"sg_io_v4.dout_resid":        {unsafe.Offsetof(bsg.doutResid), 140},
		"sg_io_v4.max_response_len":  {unsafe.Offsetof(bsg.maxResponseLen), 44},
		"sg_io_v4.dout_iovec_count":  {unsafe.Offsetof(bsg.doutIovecCount), 56},
		"sg_io_v4.request_attribute": {unsafe.Offsetof(bsg.requestAttr), 32},
	} {
		if tt.got != tt.want {
			t.Errorf("%s is %d, want %d", name, tt.got, tt.want)
		}
	}
}

// Nothing but a character device of the right driver is opened.
func TestOnlyTapeNodes(t *testing.T) {
	for _, path := range []string{"/dev/null", "/dev/zero", t.TempDir(), filepath.Join(t.TempDir(), "missing")} {
		if n, err := openTapeNode(path, true); err == nil {
			n.close()
			t.Errorf("openTapeNode(%s) = nil", path)
		}
		if d, err := openRoute("nst", path); err == nil {
			d.Close()
			t.Errorf("openRoute(nst, %s) = nil", path)
		}
	}
}

func TestFilesystem(t *testing.T) {
	if got := filesystem("/proc"); got == "" || got == "overlay" || got == "tmpfs" {
		t.Errorf("filesystem(/proc) = %q", got)
	}
	if kernelRelease() == "" {
		t.Error("no kernel release")
	}
}
