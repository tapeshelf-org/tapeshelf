package lab

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

// probed is what probe reports about one drive.
type probed struct {
	Drive      drive             `json:"drive"`
	Access     map[string]string `json:"access"` // device file: "ok" or why not
	Model      string            `json:"model,omitempty"`
	Firmware   string            `json:"firmware,omitempty"`
	Generation string            `json:"generation,omitempty"`
	Serial     bool              `json:"serial_number_known"`

	Ready     string `json:"ready"` // "ok" or why not
	Density   string `json:"density,omitempty"`
	Protected bool   `json:"write_protected"`
	Beginning string `json:"beginning_of_tape,omitempty"`

	Cartridge  *cartridgeInfo   `json:"cartridge,omitempty"`
	Alerts     []string         `json:"tape_alerts"`
	Dirty      *bool            `json:"cleaning_required,omitempty"`
	Statistics *scsi.Statistics `json:"statistics,omitempty"`
	LogPages   []string         `json:"log_pages,omitempty"`
	Counters   counters         `json:"counters"`
	Problems   []string         `json:"problems,omitempty"`
	Recordings int              `json:"recordings"`
}

// cartridgeInfo is the cartridge memory without the serial number and the names.
type cartridgeInfo struct {
	Kind         string   `json:"kind"`
	Generation   string   `json:"generation"`
	Manufacturer string   `json:"manufacturer"`
	Application  string   `json:"application"`
	HasName      bool     `json:"has_volume_name"`
	HasBarcode   bool     `json:"has_barcode"`
	LabBarcode   string   `json:"lab_barcode,omitempty"` // if lab sgio has written it
	CapacityMiB  []uint64 `json:"capacity_mib"`          // by partition
	RemainingMiB []uint64 `json:"remaining_mib"`
	Loads        uint64   `json:"loads"`
	WrittenMiB   uint64   `json:"written_mib_in_life"`
	Attributes   []string `json:"attributes"` // the numbers of those that exist
}

func (l *lab) probe(ctx context.Context, args []string) (err error) {
	var o targetOptions
	fs := l.flags("probe", probeHelp)
	fs.StringVar(&o.drive, "drive", "", "only this `device`, such as /dev/sg1 (default: every tape drive)")
	fs.StringVar(&o.dir, "dir", "", "no drive: report only the environment and this `directory`")
	fs.StringVar(&o.report, "report", "", "new `directory` for the report (default: one in /data/lab, named after the time)")
	if err := parse(fs, args); err != nil {
		return err
	}
	drives := []drive{}
	if o.dir != "" {
		if err := ownDir(o.dir); err != nil {
			return err
		}
	} else if drives, err = l.findDrives(); err != nil {
		return err
	} else if o.drive != "" || len(drives) == 0 {
		one, err := l.pickDrive(o.drive)
		if err != nil {
			return err
		}
		drives = []drive{one}
	}

	results := []*probed{}
	ctx, r, err := l.newReport(ctx, "probe", o.report, &results, func() string { return probeSummary(l, results) })
	if err != nil {
		return err
	}
	defer func() { err = r.finish(ctx, err) }()
	pages, err := r.table("log-pages.csv", "drive", "page", "parameter", "bytes", "value")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, pages.close()) }()
	for _, d := range drives {
		p := &probed{Drive: d, Alerts: []string{}}
		r.change(func() { results = append(results, p) })
		l.probeDrive(ctx, r, pages, p)
		if err := r.save(); err != nil {
			return err
		}
	}
	if o.dir != "" {
		free, err := l.freeSpace(o.dir)
		if err != nil {
			return err
		}
		r.note("There is no drive in this run. The directory has %s free.", formatSize(free/1e6*1e6))
	}
	return ctx.Err()
}

// probeDrive fills p. What fails becomes a problem in the report, because the
// rest is still worth knowing.
func (l *lab) probeDrive(ctx context.Context, r *report, table *table, p *probed) {
	problem := func(what string, err error) bool {
		if err != nil {
			p.Problems = append(p.Problems, what+": "+err.Error())
		}
		return err != nil
	}
	p.Access = map[string]string{}
	for _, node := range []string{p.Drive.SG, p.Drive.NST, p.Drive.BSG} {
		if node != "" {
			p.Access[node] = access(ctx, node, r.say)
		}
	}
	dev, err := openFree(ctx, r.say, l.openSCSI, p.Drive.SG)
	if problem("open the drive", err) {
		return
	}
	// The recordings contain serial numbers until they are redacted.
	raw, err := os.MkdirTemp("", "tapeshelf-lab-")
	if !problem("record the commands", err) {
		defer os.RemoveAll(raw)
		problem("record the commands", dev.Record(raw))
	}
	defer func() {
		problem("close the drive", dev.Close())
		n, err := r.saveRecordings(raw, filepath.Join(r.dir, "scsi-"+filepath.Base(p.Drive.SG)))
		problem("save the recorded commands", err)
		p.Recordings = n
	}()

	id, err := dev.Inquiry()
	if problem("INQUIRY", err) {
		return
	}
	r.redact.add(id.Serial)
	p.Model, p.Firmware, p.Generation, p.Serial = id.Vendor+" "+id.Product, id.Firmware, string(id.Generation), id.Serial != ""
	fmt.Fprintf(l.out, "\nDrive %s: %s, firmware %s, serial number %s\n", p.Drive.SG, p.Model, p.Firmware, id.Serial)

	p.Ready = "ok"
	notReady := waitReady(ctx, dev, r.say)
	if notReady != nil {
		p.Ready = notReady.Error()
	}
	alerts, err := dev.TapeAlerts()
	if !problem("TapeAlert", err) {
		p.Alerts = alertNames(alerts)
	}
	if dirty, err := dev.CleaningRequired(); !problem("cleaning", err) {
		p.Dirty = &dirty
	}
	if s, err := dev.Statistics(); !problem("statistics", err) {
		p.Statistics = &s
	}
	found, err := readEveryPage(dev)
	problem("log pages", err)
	for _, page := range everyPage {
		params, ok := found[page]
		if !ok {
			continue
		}
		p.LogPages = append(p.LogPages, fmt.Sprintf("%02Xh", page))
		p.Counters.take(page, params)
		for _, param := range params {
			value := any(nil) // longer ones can be text
			if v := param.Uint(); v.Known {
				value = v.N
			}
			problem("write the report", table.add(p.Drive.SG, fmt.Sprintf("%02Xh", page), fmt.Sprintf("%04Xh", param.Code), len(param.Value), value))
		}
	}
	if notReady != nil {
		return
	}
	if m, err := dev.Medium(); !problem("the tape", err) {
		p.Density, p.Protected = fmt.Sprintf("%02Xh (%s)", m.Density, m.Generation), m.WriteProtected
	}
	c, err := dev.Cartridge(0)
	if problem("cartridge memory", err) {
		return
	}
	r.redact.addCartridge(c)
	second, err := dev.Attributes(1)
	if !errors.Is(err, scsi.ErrIllegalRequest) { // a tape without a second partition
		problem("cartridge memory of partition 1", err)
	}
	p.Cartridge = describeCartridge(c, second)
	p.Beginning = readBeginning(ctx, dev, r.say)
	fmt.Fprintf(l.out, "Tape in the drive:\n%s", tapeIdentity{Drive: id, Medium: scsi.Medium{WriteProtected: p.Protected}, Cartridge: c, Beginning: p.Beginning}.describe())
}

func describeCartridge(c scsi.Cartridge, second scsi.Attributes) *cartridgeInfo {
	info := &cartridgeInfo{
		Kind: string(c.Kind), Generation: string(c.Generation), Manufacturer: c.Manufacturer, Application: c.Application,
		HasName: c.VolumeName != "", HasBarcode: c.Barcode != "", Loads: c.LoadCount.N, WrittenMiB: c.WrittenMiB.N,
	}
	if strings.HasPrefix(c.Barcode, labBarcode) {
		info.LabBarcode = c.Barcode
	}
	for _, as := range []scsi.Attributes{c.Attributes, second} {
		if total := as.Uint(scsi.AttrMaximumCapacity); total.Known {
			info.CapacityMiB = append(info.CapacityMiB, total.N)
			info.RemainingMiB = append(info.RemainingMiB, as.Uint(scsi.AttrRemainingCapacity).N)
		}
	}
	for _, a := range c.Attributes {
		info.Attributes = append(info.Attributes, fmt.Sprintf("%04Xh", uint16(a.ID)))
	}
	return info
}

// access tries to open a device file without doing anything with it. A tape that
// is not rewound on close stays where it is.
func access(ctx context.Context, path string, say func(string, ...any)) string {
	info, err := os.Stat(path)
	if err != nil {
		return err.Error()
	}
	if info.Mode()&os.ModeCharDevice == 0 {
		return "not a character device"
	}
	if strings.HasPrefix(filepath.Base(path), "nst") {
		return "exists" // opening it already sends commands
	}
	err = whenFree(ctx, say, func() error {
		f, err := openCharDevice(path)
		if err != nil {
			return err
		}
		return f.Close()
	})
	if err != nil {
		return err.Error()
	}
	return "ok"
}

// saveRecordings copies recorded commands without serial numbers.
func (r *report) saveRecordings(from, to string) (int, error) {
	files, err := filepath.Glob(filepath.Join(from, "*.json"))
	if err != nil || len(files) == 0 {
		return 0, err
	}
	if err := os.Mkdir(to, 0o755); err != nil {
		return 0, err
	}
	for i, file := range files {
		info, err := os.Stat(file)
		if err != nil {
			return i, err
		}
		if err := r.space.take(info.Size()); err != nil {
			return i, err
		}
		x, err := scsi.ReadExchange(file)
		if err != nil {
			return i, err
		}
		if err := scsi.WriteExchange(filepath.Join(to, filepath.Base(file)), scsi.Redact(x)); err != nil {
			return i, err
		}
	}
	return len(files), nil
}

func alertNames(alerts []scsi.TapeAlert) []string {
	names := []string{}
	for _, a := range alerts {
		names = append(names, fmt.Sprintf("%d %s", uint8(a), a))
	}
	return names
}

func probeSummary(l *lab, results []*probed) string {
	var b strings.Builder
	if len(results) == 0 {
		b.WriteString("No drive was read.\n")
	}
	for _, p := range results {
		fmt.Fprintf(&b, "Drive at %s: %s, firmware %s\n", p.Drive.SG, p.Model, p.Firmware)
		fmt.Fprintf(&b, "  tape ready: %s\n  TapeAlert flags: %s\n", p.Ready, strings.Join(append(slices.Clone(p.Alerts), fmt.Sprintf("(%d set)", len(p.Alerts))), ", "))
		if p.Beginning != "" {
			fmt.Fprintf(&b, "  beginning of the tape: %s\n", p.Beginning)
		}
		fmt.Fprintf(&b, "  log pages: %s\n", strings.Join(p.LogPages, " "))
		if slices.Contains(p.LogPages, "34h") {
			b.WriteString("  the drive counts repositions (log page 34h)\n")
		} else {
			b.WriteString("  the drive does not count repositions (no log page 34h); throughput will have to infer them\n")
		}
		if c := p.Cartridge; c != nil && c.LabBarcode != "" {
			fmt.Fprintf(&b, "  the cartridge memory has the bar code %s of lab sgio\n", c.LabBarcode)
		}
		for node, state := range p.Access {
			if state != "ok" && state != "exists" {
				fmt.Fprintf(&b, "  %s cannot be opened: %s\n", node, state)
			}
		}
		for _, problem := range p.Problems {
			fmt.Fprintf(&b, "  problem: %s\n", problem)
		}
		if p.Drive.BSGNumber != "" {
			fmt.Fprintf(&b, "\nFor `lab sgio`, put this into a file compose.lab.yml next to compose.yml:\n\n%s\n", composeOverride(p.Drive.BSGNumber))
		}
	}
	return b.String()
}

// composeOverride grants what two routes of `lab sgio` need: the capability for
// /dev/nst* and READ ATTRIBUTE, and access to /dev/bsg/* of this drive alone.
func composeOverride(number string) string {
	return fmt.Sprintf(`services:
  tapeshelf:
    cap_add: [SYS_RAWIO]
    device_cgroup_rules: ["c %s rmw"]
`, number)
}
