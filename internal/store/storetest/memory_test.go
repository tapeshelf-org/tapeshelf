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
				size := 1 + (i*7919+n)%9000 // pages of the database have 4096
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
