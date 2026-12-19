package lab

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

// slowSink takes some time for each block, like a tape.
type slowSink struct {
	perBlock time.Duration
	// pauses are extra times before the block with this number, such as a
	// reposition.
	pauses map[int]time.Duration
	blocks int
	files  []string
	starts []time.Time
	open   bool
	data   bytes.Buffer
	fail   error // at the third block
}

func (s *slowSink) begin(name string) error {
	s.files, s.starts, s.open = append(s.files, name), append(s.starts, time.Now()), true
	return nil
}

func (s *slowSink) write(p []byte) error {
	time.Sleep(s.perBlock + s.pauses[s.blocks])
	s.blocks++
	s.data.Write(p)
	if s.fail != nil && s.blocks == 3 {
		return s.fail
	}
	return nil
}

func (s *slowSink) end() error { s.open = false; return nil }

const testBlock = 1000

// runFlow moves files through a buffer of ten blocks. The source delivers rate
// blocks per second.
func runFlow(t *testing.T, sizes []int64, rate float64, refill bool, dst *slowSink) (*meter, error) {
	t.Helper()
	m := newMeter(time.Second)
	f := flow{src: &sizedSource{sizes: sizes}, dst: dst, arena: make([]byte, 10*testBlock+999), block: testBlock, refill: refill, rate: rate * testBlock, meter: m}
	return m, f.run(t.Context())
}

type sizedSource struct {
	sizes  []int64
	at     int
	opened int
	failAt int // file number; 0 never fails
}

func (s *sizedSource) next() (sourceFile, error) {
	if s.at == len(s.sizes) {
		return sourceFile{}, io.EOF
	}
	s.at++
	s.opened++
	name := fmt.Sprint("file", s.at)
	var r io.Reader = contentOf(name, s.sizes[s.at-1])
	if s.at == s.failAt {
		r = io.MultiReader(io.LimitReader(r, 1500), brokenReader{})
	}
	return sourceFile{name, s.sizes[s.at-1], &countedCloser{r, &s.opened}}, nil
}

type brokenReader struct{}

var errBroken = errors.New("the share is gone")

func (brokenReader) Read([]byte) (int, error) { return 0, errBroken }

type countedCloser struct {
	io.Reader
	open *int
}

func (c *countedCloser) Close() error { *c.open--; return nil }

func TestFlowKeepsTheFiles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sizes := []int64{2500, 0, 1000, 12345, 1}
		dst := &slowSink{perBlock: time.Millisecond}
		m, err := runFlow(t, sizes, 0, false, dst)
		if err != nil {
			t.Fatal(err)
		}
		var want bytes.Buffer
		for i, size := range sizes {
			b, _ := io.ReadAll(contentOf(fmt.Sprint("file", i+1), size))
			want.Write(b)
			if sum := fmt.Sprintf("%x", sha256.Sum256(b)); m.sums[i] != sum {
				t.Errorf("file %d has the sum %s, want %s", i+1, m.sums[i], sum)
			}
		}
		if !bytes.Equal(dst.data.Bytes(), want.Bytes()) {
			t.Error("the tape has other data than the files")
		}
		if len(dst.files) != len(sizes) || dst.open {
			t.Errorf("files = %q", dst.files)
		}
	})
}

// With a source of 10 blocks per second and a buffer of 10 blocks, a file starts
// after one second, and a fast drive has the buffer empty soon.
func TestFlowPrimesTheBuffer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		begin := time.Now()
		dst := &slowSink{perBlock: 10 * time.Millisecond}
		m, err := runFlow(t, []int64{50 * testBlock}, 10, false, dst)
		if err != nil {
			t.Fatal(err)
		}
		if at := dst.starts[0].Sub(begin); at != time.Second {
			t.Errorf("the file started after %s, want 1s", at)
		}
		// 10 blocks take 100 ms, in which one more comes.
		if at := m.stalls.firstEmpty.Sub(m.first); at != 110*time.Millisecond && at != 100*time.Millisecond {
			t.Errorf("the buffer was empty after %s", at)
		}
		if got := m.last.Sub(begin); got < 5*time.Second || got > 5100*time.Millisecond {
			t.Errorf("the flow took %s, want the 5 s of the source", got)
		}
		if got := rateOf((m.written-m.atEmpty)*1000, m.last.Sub(m.stalls.firstEmpty)); got < 9.5 || got > 10.5 {
			t.Errorf("%g blocks per second after the buffer was empty, want 10", got)
		}
	})
}

// With refill the tape stops for a full buffer, and has no time to starve block
// by block.
func TestFlowRefillsTheBuffer(t *testing.T) {
	for _, refill := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			dst := &slowSink{perBlock: 30 * time.Millisecond}
			m, err := runFlow(t, []int64{100 * testBlock}, 5, refill, dst)
			if err != nil {
				t.Fatal(err)
			}
			starved := m.stalls.summary("starved")
			if refill && (starved.Count < 5 || starved.Longest < 1.5) {
				t.Errorf("with refill: %+v, want a pause of about 2 s for each buffer", starved)
			}
			if !refill && starved.Count != 0 {
				t.Errorf("without refill: %+v, want only short pauses", starved)
			}
		})
	}
}

// A slow drive must slow the reader down: the memory is bounded.
func TestFlowUsesNoMoreThanTheBuffer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dst := &slowSink{perBlock: time.Second}
		m := newMeter(time.Hour)
		f := flow{src: &sizedSource{sizes: []int64{100 * testBlock}}, dst: dst, arena: make([]byte, 10*testBlock), block: testBlock, meter: m}
		done := make(chan error)
		go func() { done <- f.run(t.Context()) }()
		for range 50 {
			time.Sleep(time.Second)
			synctest.Wait()
			if s := m.now(); s.read-s.written > 10*testBlock || s.level > 1 {
				t.Fatalf("%d bytes are in memory, want at most %d", s.read-s.written, 10*testBlock)
			}
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestFlowEndsWithItsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
		defer cancel()
		src, dst := &sizedSource{sizes: []int64{1000 * testBlock}}, &slowSink{perBlock: 10 * time.Millisecond}
		f := flow{src: src, dst: dst, arena: make([]byte, 10*testBlock), block: testBlock, rate: 10 * testBlock, meter: newMeter(time.Second)}
		begin := time.Now()
		if err := f.run(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("run = %v", err)
		}
		if took := time.Since(begin); took > 1600*time.Millisecond {
			t.Errorf("run ended after %s", took)
		}
		if src.opened != 0 || dst.open {
			t.Error("a file was left open")
		}
	})
}

func TestFlowReportsErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		full := errors.New("the tape is full")
		dst := &slowSink{fail: full}
		if _, err := runFlow(t, []int64{20 * testBlock}, 0, false, dst); !errors.Is(err, full) || dst.open {
			t.Errorf("run = %v, open = %t", err, dst.open)
		}
		src := &sizedSource{sizes: []int64{5000, 5000}, failAt: 2}
		dst = &slowSink{}
		f := flow{src: src, dst: dst, arena: make([]byte, 4*testBlock), block: testBlock, meter: newMeter(time.Second)}
		if err := f.run(t.Context()); !errors.Is(err, errBroken) || dst.open || src.opened != 0 {
			t.Errorf("run = %v, open = %t", err, dst.open)
		}
	})
}

func TestLimiter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := limiter{rate: 1000}
		begin := time.Now()
		wait := func(n int) {
			if err := l.wait(t.Context(), n); err != nil {
				t.Fatal(err)
			}
		}
		for range 100 {
			wait(10)
		}
		if took := time.Since(begin); took != time.Second {
			t.Errorf("1000 bytes took %s, want 1s", took)
		}
		// The limit holds after a pause: no burst makes up for it.
		time.Sleep(10 * time.Second)
		begin = time.Now()
		for range 10 {
			wait(100)
		}
		if took := time.Since(begin); took < 900*time.Millisecond || took > time.Second {
			t.Errorf("1000 bytes after a pause took %s, want 1s", took)
		}
		// A caller that is a little late does not lose the time.
		begin = time.Now()
		for range 100 {
			time.Sleep(5 * time.Millisecond)
			wait(10)
		}
		if took := time.Since(begin); took > 1010*time.Millisecond {
			t.Errorf("a busy reader took %s, want 1s", took)
		}

		unlimited := limiter{}
		begin = time.Now()
		if err := unlimited.wait(t.Context(), math.MaxInt32); err != nil || time.Since(begin) != 0 {
			t.Errorf("without a limit: %v after %s", err, time.Since(begin))
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := l.wait(ctx, 1e6); !errors.Is(err, context.Canceled) {
			t.Errorf("wait = %v after the end", err)
		}
	})
}

func TestStallDetector(t *testing.T) {
	begin := time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC)
	type step struct {
		what activity
		ms   int
	}
	for _, tt := range []struct {
		name  string
		steps []step
		want  []stall
	}{
		{"a steady stream", []step{{priming, 5000}, {writing, 7}, {writing, 7}, {starving, 50}, {writing, 7}}, nil},
		{"a reposition", []step{{writing, 10}, {writing, 3200}, {writing, 10}}, []stall{{"blocked", 0.01, 3.2}}},
		{"a slow source", []step{{writing, 10}, {starving, 1500}, {writing, 10}}, []stall{{"starved", 0.01, 1.5}}},
		{"just below the limit", []step{{writing, 999}, {starving, 999}}, nil},
		{"one stall in two writes", []step{{writing, 2000}, {writing, 100}, {writing, 1500}}, []stall{{"blocked", 0, 3.6}}},
		{"two stalls", []step{{writing, 2000}, {writing, 300}, {writing, 1500}}, []stall{{"blocked", 0, 2}, {"blocked", 2.3, 1.5}}},
		{"of two kinds", []step{{writing, 2000}, {starving, 1500}}, []stall{{"blocked", 0, 2}, {"starved", 2, 1.5}}},
	} {
		d, now := newStallDetector(begin, time.Second), begin
		for _, s := range tt.steps {
			end := now.Add(time.Duration(s.ms) * time.Millisecond)
			d.observe(s.what, now, end)
			now = end
		}
		if !slices.Equal(d.stalls, tt.want) {
			t.Errorf("%s: %+v, want %+v", tt.name, d.stalls, tt.want)
		}
	}

	d := newStallDetector(begin, time.Second)
	d.observe(priming, begin, begin.Add(4*time.Second))
	d.observe(writing, begin.Add(4*time.Second), begin.Add(6*time.Second))
	d.observe(starving, begin.Add(6*time.Second), begin.Add(6100*time.Millisecond))
	d.observe(writing, begin.Add(7*time.Second), begin.Add(10*time.Second))
	if s := d.summary("blocked"); s != (stallSummary{2, 5, 3}) {
		t.Errorf("summary = %+v", s)
	}
	if d.total[priming] != 4*time.Second || !d.firstEmpty.Equal(begin.Add(6*time.Second)) {
		t.Errorf("priming %s, first empty at %s", d.total[priming], d.firstEmpty)
	}
}

// A drive that repositions appears in the result of a flow, with its time.
func TestFlowFindsARepositioningDrive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dst := &slowSink{perBlock: 10 * time.Millisecond, pauses: map[int]time.Duration{20: 3 * time.Second, 60: 2 * time.Second}}
		m, err := runFlow(t, []int64{100 * testBlock}, 0, false, dst)
		if err != nil {
			t.Fatal(err)
		}
		if got := m.stalls.summary("blocked"); got != (stallSummary{2, 5.02, 3.01}) {
			t.Errorf("stalls = %+v", got)
		}
		if at := m.stalls.stalls[0].At; at != 0.2 {
			t.Errorf("the first stall is at %g s, want 0.2", at)
		}
	})
}

func TestGeneratedContent(t *testing.T) {
	a, _ := io.ReadAll(contentOf("a", 4096))
	again, _ := io.ReadAll(contentOf("a", 4096))
	b, _ := io.ReadAll(contentOf("b", 4096))
	if len(a) != 4096 || !bytes.Equal(a, again) || bytes.Equal(a, b) {
		t.Error("the content must depend on the name and on nothing else")
	}
	seen := map[byte]int{}
	for _, c := range a {
		seen[c]++
	}
	if len(seen) < 250 { // random bytes: the drive cannot compress them
		t.Errorf("only %d different bytes", len(seen))
	}
	stop := make(chan struct{})
	endless := &generated{prefix: "x", size: 1, count: -1, stop: stop}
	if _, err := endless.next(); err != nil {
		t.Error(err)
	}
	close(stop)
	if _, err := endless.next(); err != io.EOF {
		t.Errorf("next = %v after the stop", err)
	}
}
