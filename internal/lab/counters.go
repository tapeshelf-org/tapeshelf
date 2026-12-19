package lab

import (
	"encoding/binary"
	"errors"
	"fmt"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/scsi"
)

// Log pages, from "Supported Log Pages page" in the HP manual that package scsi
// cites as [HP5], p. 66 to 90.
const (
	pageSupported   = 0x00
	pageWriteErrors = 0x02
	pageSequential  = 0x0C
	pageAlerts      = 0x12
	pageStatistics  = 0x14
	pageAlertsClear = 0x2E // reading it clears the flags
	pageUsage       = 0x30
	pageCapacity    = 0x31
	pageCompression = 0x32
	pagePerformance = 0x34
)

// counters are the numbers that the drive keeps about the writing. A nil field
// means that the drive did not report it. Megabytes are decimal except where the
// drive rounds to MiB itself.
type counters struct {
	// RepositionsPer100MB is log page 34h, parameter 0: "number of tape direction
	// changes per 100 MB written", updated after each 100 MB on the tape and
	// cleared when a tape is loaded. The manual does not say whether it is about
	// the last 100 MB or the average since the load.
	RepositionsPer100MB *uint64 `json:"repositions_per_100mb,omitempty"`
	// Rates from the same page, in MB/s: into the memory of the drive after its
	// compression, from the host, and what the drive can do at most.
	IntoBuffer *float64 `json:"into_buffer_mb_s,omitempty"`
	FromHost   *float64 `json:"from_host_mb_s,omitempty"`
	Native     *float64 `json:"native_mb_s,omitempty"`

	HostBytes  *uint64 `json:"host_bytes,omitempty"`  // received since the load, page 0Ch
	MediaBytes *uint64 `json:"media_bytes,omitempty"` // of these after compression, page 0Ch

	Meters          *uint64  `json:"meters_of_tape,omitempty"`    // in the life of the drive, page 14h
	DataSets        *uint64  `json:"data_sets_written,omitempty"` // since the load, page 02h
	Rewritten       *uint64  `json:"data_sets_rewritten,omitempty"`
	SuspendedWrites *uint64  `json:"suspended_writes,omitempty"`  // in the life of the tape, page 30h
	Compression     *float64 `json:"compression_ratio,omitempty"` // of writing, page 32h
}

// counterReader reads counters by a route that works at the moment: through LTFS
// while a tape is mounted, and through /dev/sg* otherwise.
type counterReader struct {
	device *scsi.Device
	pages  []byte // those that the drive has
}

// often is what is read while the tape is written. The rest costs more time and
// is read before and after.
var often = []byte{pagePerformance, pageSequential}

var atEnds = []byte{pagePerformance, pageSequential, pageWriteErrors, pageStatistics, pageUsage, pageCompression}

// read returns what the drive reports. An error is about the first page that
// failed; the other numbers are still set.
func (r *counterReader) read(pages []byte) (c counters, err error) {
	for _, page := range pages {
		if !slices.Contains(r.pages, page) {
			continue
		}
		params, pageErr := r.device.LogPage(page)
		if pageErr != nil {
			if err == nil {
				err = fmt.Errorf("log page %02Xh: %w", page, pageErr)
			}
			continue
		}
		c.take(page, params)
	}
	return c, err
}

// parameter is the place of a number in the log pages.
type parameter struct {
	page byte
	code uint16
}

// take reads the parameters of one page. Numbers: [HP5] p. 67, 68, 79, 86 to 89.
func (c *counters) take(page byte, params []scsi.LogParameter) {
	whole := func(p scsi.LogParameter) *uint64 {
		if v := p.Uint(); v.Known {
			return &v.N
		}
		return nil
	}
	tenths := func(p scsi.LogParameter) *float64 { // units of 100 KB/s
		if v := p.Uint(); v.Known {
			mb := float64(v.N) / 10
			return &mb
		}
		return nil
	}
	for _, p := range params {
		switch (parameter{page, p.Code}) {
		case parameter{pagePerformance, 0}:
			c.RepositionsPer100MB = whole(p)
		case parameter{pagePerformance, 1}:
			c.IntoBuffer = tenths(p)
		case parameter{pagePerformance, 3}:
			c.FromHost = tenths(p)
		case parameter{pagePerformance, 4}:
			c.Native = tenths(p)
		case parameter{pageSequential, 0}:
			c.HostBytes = whole(p)
		case parameter{pageSequential, 1}:
			c.MediaBytes = whole(p)
		case parameter{pageStatistics, 4}:
			c.Meters = whole(p)
		case parameter{pageWriteErrors, 3}:
			c.Rewritten = whole(p)
		case parameter{pageWriteErrors, 5}:
			c.DataSets = whole(p)
		case parameter{pageUsage, 5}:
			c.SuspendedWrites = whole(p)
		case parameter{pageCompression, 1}:
			if v := p.Uint(); v.Known {
				ratio := float64(v.N) / 100
				c.Compression = &ratio
			}
		}
	}
}

// Names of attributes that LTFS 2.4.9.0 answers for the root directory of a
// mounted volume (src/libltfs/xattr.c).
const (
	// attributeLogPage, with the numbers of a page and a subpage, sends LOG SENSE
	// and returns the answer of the drive as it is (ltfs_logpage in ltfs.c).
	attributeLogPage = "user.ltfs.vendor.IBM.logPage.%02X.00"
	// attributeMAM, with the number of a partition, sends READ ATTRIBUTE
	// (ltfs_mam in ltfs.c).
	attributeMAM = "user.ltfs.vendor.IBM.mediaMAM.%02d"
	// attributeAlerts is log page 2Eh, so reading it clears the flags. LTFS
	// remembers them and adds them to later answers (sg_get_tape_alert).
	attributeAlerts = "user.ltfs.mediaStorageAlert"
	// attributeBarcode comes from the memory of LTFS. Setting it sends WRITE
	// ATTRIBUTE (update_tape_attribute in tape.c).
	attributeBarcode     = "user.ltfs.mamBarcode"
	attributeCompression = "user.ltfs.volumeCompression"
	attributeBlockSize   = "user.ltfs.volumeBlocksize"
)

// attributeTransport sends commands through the LTFS that has the tape mounted,
// so that they come from the program that holds the drive. LTFS puts them between
// two of its own commands, and waits while it writes an index.
type attributeTransport struct {
	dir string // the mountpoint
	get func(path, name string) ([]byte, error)
}

var errOnlyThroughDevice = errors.New("LTFS has no attribute for this command")

func (t attributeTransport) Do(r scsi.Request) (scsi.Response, error) {
	if len(r.CDB) == 0 {
		return scsi.Response{}, errOnlyThroughDevice
	}
	var name string
	switch r.CDB[0] {
	case 0x4D: // LOG SENSE
		name = fmt.Sprintf(attributeLogPage, r.CDB[2]&0x3F)
	case 0x8C: // READ ATTRIBUTE
		name = fmt.Sprintf(attributeMAM, r.CDB[7])
	default:
		return scsi.Response{}, errOnlyThroughDevice
	}
	b, err := t.get(t.dir, name)
	if err != nil {
		return scsi.Response{}, fmt.Errorf("read the attribute %s: %w", name, err)
	}
	return scsi.Response{Data: b}, nil
}

func (attributeTransport) Close() error { return nil }

// supportedPages asks the drive for the log pages that it has. A page that it
// lacks must not be read through LTFS, which would report an error and, with an
// IBM drive, make the drive write a dump (_take_dump in sg_tape.c).
func supportedPages(t scsi.Transport) ([]byte, error) {
	r, err := t.Do(scsi.Request{CDB: logSense(pageSupported), In: 1 << 14})
	if err != nil {
		return nil, err
	}
	b := r.Data
	if len(b) < 4 || b[0]&0x3F != 0 || int(binary.BigEndian.Uint16(b[2:])) > len(b)-4 {
		return nil, errors.New("the drive sent a malformed list of log pages")
	}
	return slices.Clone(b[4 : 4+int(binary.BigEndian.Uint16(b[2:]))]), nil
}

func logSense(page byte) []byte {
	return []byte{0x4D, 0, 0x40 | page, 0, 0, 0, 0, 0x40, 0, 0}
}

// countersOfVolume returns a reader for the drive that has v mounted, or why
// there is none.
func (l *lab) countersOfVolume(v volume) (*counterReader, error) {
	t := attributeTransport{v.Dir(), l.getAttribute}
	pages, err := supportedPages(t)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(pages, pagePerformance) {
		return &counterReader{scsi.New(t), pages}, errors.New("the drive has no log page 34h, which counts repositions")
	}
	return &counterReader{scsi.New(t), pages}, nil
}

// everyPage is what is tried on a drive that is not asked through LTFS. It leaves
// out page 2Eh.
var everyPage = []byte{0x02, 0x03, 0x0C, 0x0D, 0x11, 0x12, 0x13, 0x14, 0x16, 0x17, 0x18, 0x1B, 0x30, 0x31, 0x32, 0x33, 0x34, 0x35, 0x37, 0x3E}

// readEveryPage returns the pages that the drive has.
func readEveryPage(d *scsi.Device) (map[byte][]scsi.LogParameter, error) {
	found := map[byte][]scsi.LogParameter{}
	var first error
	for _, page := range everyPage {
		params, err := d.LogPage(page)
		switch {
		case err == nil:
			found[page] = params
		case errors.Is(err, scsi.ErrMalformed): // some pages have another structure
			found[page] = nil
		case !errors.Is(err, scsi.ErrIllegalRequest) && first == nil:
			first = fmt.Errorf("log page %02Xh: %w", page, err)
		}
	}
	return found, first
}
