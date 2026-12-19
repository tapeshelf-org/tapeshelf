package lab

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// testCase is one measurement of throughput.
type testCase struct {
	Number int     `json:"number"`
	Rate   float64 `json:"source_limit_mb_s"` // 0 means as fast as it can
	Buffer int64   `json:"buffer_bytes"`
	Block  int64   `json:"write_bytes"`
	File   int64   `json:"file_bytes"`
	Bytes  int64   `json:"case_bytes"`
	Refill bool    `json:"refill"`
	// Quiet leaves the counters of the drive alone while it writes, to see whether
	// reading them costs anything.
	Quiet bool `json:"quiet"`
}

func (c testCase) String() string {
	source := "unlimited"
	if c.Rate > 0 {
		source = fmt.Sprintf("%g MB/s", c.Rate)
	}
	text := fmt.Sprintf("source %-9s buffer %-6s writes %-6s", source, formatSize(c.Buffer), formatSize(c.Block))
	if c.File < c.Bytes {
		text += fmt.Sprintf(" files of %s", formatSize(c.File))
	}
	if c.Refill {
		text += " refill"
	}
	if c.Quiet {
		text += " without counters"
	}
	return strings.TrimRight(text, " ")
}

// What an LTO-5 drive does at most ([HP5] p. 89) is the base of all estimates.
const driveRate = 140.0

const (
	// caseTime is how long a case lasts at least. The drive reports repositions per
	// 100 MB, and its own buffer hides the first seconds.
	caseTime = 5 * time.Minute
	// afterEmpty is how long the tape has to live with the bare speed of the
	// source, after the buffer ran empty.
	afterEmpty = time.Minute
	// overhead is the sync, the index and the position at the end of a case.
	overhead = 20 * time.Second
)

// bytesFor returns how much a case must write to show something.
func bytesFor(rate float64, buffer int64) int64 {
	if rate == 0 || rate > driveRate {
		rate = driveRate
	}
	mb, full := rate*caseTime.Seconds(), float64(buffer)/1e6
	if rate < driveRate {
		mb = max(mb, full+rate*(full/(driveRate-rate)+afterEmpty.Seconds()))
	}
	mb = max(mb, 3*full)
	return int64(math.Ceil(mb/1000)) * 1e9
}

// duration estimates a case. The source reads during the whole case, and the
// tape waits for a full buffer first.
func (c testCase) duration() time.Duration {
	mb, wait := float64(c.Bytes)/1e6, 0.0
	tape := mb / driveRate
	if c.Rate > 0 {
		wait = min(mb, float64(c.Buffer)/1e6) / c.Rate
		tape = max(tape, mb/c.Rate-wait)
	}
	return time.Duration((wait+tape)*float64(time.Second)) + overhead
}

type matrix []testCase

func (m matrix) duration() (total time.Duration) {
	for _, c := range m {
		total += c.duration()
	}
	return total
}

func (m matrix) bytes() (total int64) {
	for _, c := range m {
		total += c.Bytes
	}
	return total
}

const gb = int64(1e9)

// defaultWrite is the write size of the plan.
const defaultWrite = int64(1 << 20)

// matrices are the prepared measurements. quick has what decides about the write
// path: the speed, and the slowest source that keeps the tape moving. standard
// adds what the defaults of the application depend on.
func prepared(name string) (matrix, error) {
	var m matrix
	add := func(rate float64, buffer, block int64, change func(*testCase)) {
		c := testCase{Rate: rate, Buffer: buffer, Block: block, Bytes: bytesFor(rate, buffer)}
		c.File = c.Bytes // one file that is much larger than the buffer, the hardest case
		if change != nil {
			change(&c)
		}
		m = append(m, c)
	}
	refill := func(c *testCase) { c.Refill = true }
	small := func(c *testCase) { c.File = 1e8 }
	quick := func() {
		for _, rate := range []float64{0, 120, 80, 60, 40, 20} {
			add(rate, 2*gb, defaultWrite, nil)
		}
	}
	switch name {
	case "quick":
		quick()
	case "standard":
		quick()
		add(0, 2*gb, defaultWrite, func(c *testCase) { c.Quiet = true })
		add(100, 2*gb, defaultWrite, nil)
		add(30, 2*gb, defaultWrite, nil)
		for _, rate := range []float64{60, 40, 20} {
			add(rate, 1*gb, defaultWrite, nil)
			add(rate, 4*gb, defaultWrite, nil)
		}
		for _, rate := range []float64{40, 20} {
			add(rate, 2*gb, defaultWrite, refill)
			add(rate, 4*gb, defaultWrite, refill)
		}
		add(0, 2*gb, 256<<10, nil)
		add(0, 2*gb, 4<<20, nil)
		add(0, 2*gb, defaultWrite, small)
		add(40, 2*gb, defaultWrite, small)
	case "source":
		for _, buffer := range []int64{2 * gb, 1 * gb, 4 * gb} {
			add(0, buffer, defaultWrite, nil)
		}
		add(0, 2*gb, defaultWrite, refill)
	case "raw":
		for _, rate := range []float64{0, 60, 40, 20} {
			add(rate, 2*gb, largestBlock, nil)
		}
	case "tiny": // only shows that the command works
		for _, rate := range []float64{0, 50} {
			add(rate, 32e6, defaultWrite, func(c *testCase) { c.Bytes, c.File = 1e8, 1e8 })
		}
	default:
		return nil, fmt.Errorf("unknown matrix %q; use quick, standard, source, raw or tiny", name)
	}
	return m, nil
}

// dimensions are the options for a matrix of one's own.
type dimensions struct {
	rates, buffers, blocks string
	fileSize, caseSize     size
	refill                 bool
}

func (d dimensions) given() bool {
	return d.rates != "" || d.buffers != "" || d.blocks != ""
}

// cases combines every rate with every buffer and every write size.
func (d dimensions) cases() (matrix, error) {
	orElse := func(text, or string) string {
		if text == "" {
			return or
		}
		return text
	}
	rates, err := list(orElse(d.rates, "0"), func(s string) (float64, error) {
		if s == "0" || s == "unlimited" {
			return 0, nil
		}
		n, err := parseSize(s + "MB")
		return float64(n) / 1e6, err
	})
	if err != nil {
		return nil, fmt.Errorf("--rates: %w", err)
	}
	buffers, err := list(orElse(d.buffers, "2GB"), parseSize)
	if err != nil {
		return nil, fmt.Errorf("--buffers: %w", err)
	}
	blocks, err := list(orElse(d.blocks, "1MiB"), parseSize)
	if err != nil {
		return nil, fmt.Errorf("--writes: %w", err)
	}
	var m matrix
	for _, rate := range rates {
		for _, buffer := range buffers {
			for _, block := range blocks {
				m = append(m, testCase{Rate: rate, Buffer: buffer, Block: block, Bytes: bytesFor(rate, buffer)})
			}
		}
	}
	return m, nil
}

// finish applies the other options and numbers the cases.
func (m matrix) finish(d dimensions) error {
	for i := range m {
		c := &m[i]
		c.Number = i + 1
		if d.caseSize > 0 {
			c.Bytes = int64(d.caseSize)
			c.File = min(c.File, c.Bytes)
		}
		if d.fileSize > 0 {
			c.File = min(int64(d.fileSize), c.Bytes)
		}
		if c.File == 0 {
			c.File = c.Bytes
		}
		c.Refill = c.Refill || d.refill
		c.Bytes = (c.Bytes + c.File - 1) / c.File * c.File // whole files
		if c.Buffer < 2*c.Block || c.Block > 1<<26 {
			return fmt.Errorf("case %d: a buffer of %s does not go with writes of %s", c.Number, formatSize(c.Buffer), formatSize(c.Block))
		}
	}
	return nil
}

// fit shrinks or drops what does not fit, and says so. tape is the free space
// for all cases together, or with raw, where every case starts at the beginning,
// for each one. memory is what the machine can spare; 0 means unknown.
func (m matrix) fit(tape, memory int64, raw bool) (fitting matrix, notes []string) {
	left := tape
	for _, c := range m {
		if memory > 0 && c.Buffer > memory {
			notes = append(notes, fmt.Sprintf("Case %d is left out: its buffer of %s needs more memory than the %s that the machine can spare.", c.Number, formatSize(c.Buffer), formatSize(memory/1e8*1e8)))
			continue
		}
		if raw && c.Bytes > tape {
			notes = append(notes, fmt.Sprintf("Case %d writes only %s instead of %s, which is what fits into the first partition of the tape.", c.Number, formatSize(tape/1e8*1e8), formatSize(c.Bytes)))
			c.Bytes, c.File = tape, min(c.File, tape)
		}
		if !raw {
			if c.Bytes > left {
				notes = append(notes, fmt.Sprintf("Case %d is left out: it writes %s, and only %s are left for it on the tape.", c.Number, formatSize(c.Bytes), formatSize(max(0, left)/1e8*1e8)))
				continue
			}
			left -= c.Bytes
		}
		fitting = append(fitting, c)
	}
	return fitting, notes
}

// plan shows what a matrix will do.
func (m matrix) plan(raw bool) string {
	var b strings.Builder
	for _, c := range m {
		fmt.Fprintf(&b, "  %2d  %s  %7s  about %s\n", c.Number, c, formatSize(c.Bytes), about(c.duration()))
	}
	used := fmt.Sprintf("%s on the tape", formatSize(m.bytes()))
	if raw {
		used = "the beginning of the tape, again in every case"
	}
	fmt.Fprintf(&b, "Together about %s, and %s. This assumes a drive that writes %g MB/s.\n", about(m.duration()), used, driveRate)
	return b.String()
}

func about(d time.Duration) string {
	if d < time.Hour {
		return fmt.Sprintf("%d min", int(math.Ceil(d.Minutes())))
	}
	return fmt.Sprintf("%d h %02d min", int(d.Hours()), int(d.Minutes())%60)
}
