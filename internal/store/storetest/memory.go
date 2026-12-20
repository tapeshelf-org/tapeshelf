package storetest

import (
	"fmt"
	"sync"
	"unsafe"

	"modernc.org/libc"
	"modernc.org/libc/sys/types"
	"modernc.org/memory"
	sqlite3 "modernc.org/sqlite/lib"
)

// The memory of SQLite comes from modernc.org/libc, which has one lock for the whole
// process. One server does not notice that. But a test binary has as many of them as there
// are tests at once, and SQLite allocates memory for every word of a statement, so they
// spent most of their time waiting for each other: internal/collection/archiving took 68
// seconds instead of 14.
//
// So in tests SQLite gets its memory from several allocators, each with its own lock. They
// are the same allocator that libc uses. This also helps the race detector: a lock that
// everybody takes puts everything that the goroutines do in an order, and so hides races
// between them.

// heaps is how many there are. Every connection uses one of them.
const heaps = 64

var memories [heaps]struct {
	mu   sync.Mutex
	heap memory.Allocator
	_    [64]byte // keeps the locks in different cache lines
}

// header is in front of every piece of memory and has the number of its heap, because
// another connection may free it. It keeps the alignment of the allocator.
const header = 16

// word is the first word of a header.
func word(p uintptr) *uintptr { return *(**uintptr)(unsafe.Pointer(&p)) }

func allocate(tls *libc.TLS, size int32) uintptr {
	n := uintptr(uint32(tls.ID) % heaps)
	m := &memories[n]
	m.mu.Lock()
	defer m.mu.Unlock()
	p, err := m.heap.UintptrMalloc(int(size) + header)
	if err != nil {
		return 0 // SQLite reports that there is no memory
	}
	*word(p) = n
	return p + header
}

func free(_ *libc.TLS, p uintptr) {
	if p == 0 {
		return
	}
	m := &memories[*word(p - header)]
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.heap.UintptrFree(p - header); err != nil {
		panic(fmt.Sprintf("storetest: free the memory of SQLite: %v", err))
	}
}

func reallocate(_ *libc.TLS, p uintptr, size int32) uintptr {
	m := &memories[*word(p - header)]
	m.mu.Lock()
	defer m.mu.Unlock()
	moved, err := m.heap.UintptrRealloc(p-header, int(size)+header)
	if err != nil {
		return 0
	}
	return moved + header
}

func sizeOf(_ *libc.TLS, p uintptr) int32 {
	if p == 0 {
		return 0
	}
	return int32(memory.UintptrUsableSize(p-header)) - header
}

func roundUp(_ *libc.TLS, size int32) int32 { return (size + 7) &^ 7 }

func begin(*libc.TLS, uintptr) int32 { return sqlite3.SQLITE_OK }

func end(*libc.TLS, uintptr) {}

// methods is a variable of the package because SQLite gets its address as a number, and Go
// can move what is on a stack.
var methods = sqlite3.Tsqlite3_mem_methods{
	FxMalloc: function(allocate), FxFree: function(free), FxRealloc: function(reallocate),
	FxSize: function(sizeOf), FxRoundup: function(roundUp), FxInit: function(begin), FxShutdown: function(end),
}

// init is early enough: SQLite takes another allocator until the first database is opened.
func init() {
	tls := libc.NewTLS()
	defer tls.Close()
	arguments := libc.Xmalloc(tls, types.Size_t(unsafe.Sizeof(uintptr(0))))
	defer libc.Xfree(tls, arguments)
	if code := sqlite3.Xsqlite3_config(tls, sqlite3.SQLITE_CONFIG_MALLOC, libc.VaList(arguments, uintptr(unsafe.Pointer(&methods)))); code != sqlite3.SQLITE_OK {
		panic(fmt.Sprintf("storetest: SQLite does not accept the allocator: %d", code))
	}
	useSleep(tls)
}

// function returns the pointer to a function in the form in which the engine, C that was
// translated to Go, calls it. The driver has the same in its cFuncPointer.
func function[F any](f F) uintptr { return *(*uintptr)(unsafe.Pointer(&f)) }
