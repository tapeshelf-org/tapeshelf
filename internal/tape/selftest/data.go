package selftest

import (
	"crypto/sha256"
	"hash"
	"math/rand/v2"
)

const (
	maxChunk = 1 << 20
	// chunks is how many are in use at once, so the test needs 8 MiB of memory.
	chunks = 8
)

// chunkFor returns how much is written at once. The small data on a simulated
// tape is cut into a hundred pieces, so that its progress can be seen.
func chunkFor(size int64) int64 { return max(1, min(maxChunk, size/100)) }

// belt carries chunks of the test data between the tape and a goroutine that
// computes, so that the drive does not wait for the processor. The channels have
// room for all chunks, so putting one back never waits.
type belt struct {
	full, empty chan []byte
	hash        hash.Hash
	done        chan struct{} // closed when the goroutine has ended
}

func newBelt(chunk int64) *belt {
	b := &belt{
		full: make(chan []byte, chunks), empty: make(chan []byte, chunks),
		hash: sha256.New(), done: make(chan struct{}),
	}
	for range chunks {
		b.empty <- make([]byte, chunk)
	}
	return b
}

func (b *belt) giveBack(chunk []byte) { b.empty <- chunk[:cap(chunk)] }

type generator struct {
	*belt
	quit chan struct{}
}

// generate makes size bytes of test data and puts them into full, which it closes
// at the end. The same seed gives the same data. A drive cannot compress it,
// because it looks random: otherwise the test would say nothing about the speed
// or about the amount of tape that was used.
func generate(seed [32]byte, size, chunk int64) *generator {
	g := &generator{newBelt(chunk), make(chan struct{})}
	go func() {
		defer close(g.done)
		defer close(g.full)
		random := rand.NewChaCha8(seed)
		for left := size; left > 0; {
			select {
			case <-g.quit:
				return
			case c := <-g.empty:
				c = c[:min(left, chunk)]
				random.Read(c) // never fails
				g.hash.Write(c)
				left -= int64(len(c))
				g.full <- c
			}
		}
	}()
	return g
}

// stop ends the goroutine, also before the end of the data.
func (g *generator) stop() {
	close(g.quit)
	<-g.done
}

// sum is the checksum of the data, once full was read to its end.
func (g *generator) sum() []byte {
	<-g.done
	return g.hash.Sum(nil)
}

type consumer struct {
	*belt
	ended bool
}

// consume computes the checksum of the chunks that it gets in full.
func consume(chunk int64) *consumer {
	c := &consumer{belt: newBelt(chunk)}
	go func() {
		defer close(c.done)
		for data := range c.full {
			c.hash.Write(data)
			c.giveBack(data)
		}
	}()
	return c
}

// stop ends the data and the goroutine.
func (c *consumer) stop() {
	if !c.ended {
		c.ended = true
		close(c.full)
	}
	<-c.done
}

// sum stops and returns the checksum.
func (c *consumer) sum() []byte {
	c.stop()
	return c.hash.Sum(nil)
}
