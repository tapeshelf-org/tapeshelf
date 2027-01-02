package storetest

import (
	"bytes"
	"sync"
	"testing"
	"unsafe"

	"modernc.org/libc"
)

// Every piece of memory keeps its content until it is freed, also when it grows and when
// another connection frees it than the one that asked for it.
func TestMemoryOfSQLite(t *testing.T) {
	type piece struct {
		at      uintptr
		content []byte
	}
	memoryOf := func(p piece) []byte {
		return unsafe.Slice(*(**byte)(unsafe.Pointer(&p.at)), len(p.content))
	}
	passed := make(chan piece, 1000)
	var asking, freeing sync.WaitGroup
	for n := range 8 {
		asking.Go(func() {
			tls := libc.NewTLS()
			defer tls.Close()
			for i := range 500 {
				size := 1 + (i*7919+n)%20_000 // pages of the database have 4096, and above 16 KB there are no lists
				p := piece{allocate(tls, int32(size)), bytes.Repeat([]byte{byte(n + i)}, size)}
				copy(memoryOf(p), p.content)
				if i%3 == 0 {
					p.at = reallocate(tls, p.at, int32(size*2))
					if got := sizeOf(tls, p.at); int(got) < size*2 {
						t.Errorf("a piece has %d bytes, want %d", got, size*2)
					}
				}
				if p.at%header != 0 {
					t.Errorf("the address %x is not aligned", p.at)
				}
				passed <- p
			}
		})
		freeing.Go(func() {
			tls := libc.NewTLS()
			defer tls.Close()
			for p := range passed {
				if !bytes.Equal(memoryOf(p), p.content) {
					t.Error("the memory was changed")
				}
				free(tls, p.at)
			}
		})
	}
	asking.Wait()
	close(passed)
	freeing.Wait()
	free(nil, 0) // allowed, as in C
}

// A piece from a list is the next one of its size after it was freed, and never one of another
// size. All have the room that SQLite has asked for, also at the limits of the lists.
func TestFreedMemoryIsUsedAgain(t *testing.T) {
	tls := libc.NewTLS()
	defer tls.Close()
	for _, size := range []int32{1, 16, 17, 1200, 1<<largest - header, 1<<largest - header + 1, 100_000} {
		p := allocate(tls, size)
		if got := sizeOf(tls, p); got < size {
			t.Errorf("a piece has %d bytes, want %d", got, size)
		}
		free(tls, p)
		other := allocate(tls, 3*size+header)
		again := allocate(tls, size)
		if inList := size <= 1<<largest-header; inList && (other == p || again != p) {
			t.Errorf("after the piece %x with %d bytes was freed, a larger one is at %x and the next at %x", p, size, other, again)
		}
		free(tls, other)
		free(tls, again)
	}
}
