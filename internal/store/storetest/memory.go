package storetest

import (
	"fmt"
	"math/bits"
	"runtime"
	"sync/atomic"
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
//
// The race detector makes every step of an allocator expensive, and most of all the locks. So a
// piece that is freed waits in a list for the next one of its size, the lock is a single word, and
// the few functions that SQLite calls for each piece are hidden from the detector (go:norace). It
// still sees the lock, and everything else that uses the memory.

// heaps is how many there are. Every connection uses one of them.
const heaps = 64

// The pieces in the lists have the sizes 32, 64 and so on up to 16 KB, with their header. These are the
// powers of 2. What is larger goes back to the allocator.
const (
	smallest = 5
	largest  = 14
)

var memories [heaps]struct {
	lock lock
	heap memory.Allocator
	// freed has the first piece of each list. The second word of a piece is the address of the next one.
	freed [largest + 1]uintptr
	_     [64]byte // keeps the locks in different cache lines
}

// lock is a mutex for a few instructions. Almost always nobody else has it, because there are more
// heaps than connections that work at the same time. With the race detector, a sync.Mutex takes
// more than twice as long.
type lock struct{ taken atomic.Bool }

func (l *lock) take() {
	for !l.taken.CompareAndSwap(false, true) {
		runtime.Gosched()
	}
}

func (l *lock) release() { l.taken.Store(false) }

// header is in front of every piece of memory. Its first word has the number of the heap,
// because another connection may free the piece, and above it the power of 2 of the size, or 0
// for a larger piece. It keeps the alignment of the allocator.
const header = 16

// word returns the word at an address. The race detector brings a check of such pointers, which
// takes longer than everything else here; the allocator is compiled without it too.
//
//go:nocheckptr
//go:norace
func word(p uintptr) *uintptr { return *(**uintptr)(unsafe.Pointer(&p)) }

// kind returns the heap and the power of 2 from a header.
//
//go:norace
func kind(p uintptr) (heap, power uintptr) {
	first := *word(p)
	return first & 0xff, first >> 8
}

//go:norace
func allocate(tls *libc.TLS, size int32) uintptr {
	n := uintptr(uint32(tls.ID) % heaps)
	m := &memories[n]
	all, power := int(size)+header, 0
	if all <= 1<<largest {
		power = max(smallest, bits.Len(uint(all-1)))
		all = 1 << power
	}
	m.lock.take()
	defer m.lock.release()
	if p := m.freed[power]; p != 0 {
		m.freed[power] = *word(p + 8)
		return p + header // the first word is still right
	}
	p, err := m.heap.UintptrMalloc(all)
	if err != nil {
		return 0 // SQLite reports that there is no memory
	}
	*word(p) = n | uintptr(power)<<8
	return p + header
}

//go:norace
func free(_ *libc.TLS, p uintptr) {
	if p == 0 {
		return
	}
	p -= header
	heap, power := kind(p)
	m := &memories[heap]
	m.lock.take()
	defer m.lock.release()
	if power != 0 {
		*word(p + 8), m.freed[power] = m.freed[power], p
		return
	}
	if err := m.heap.UintptrFree(p); err != nil {
		panic(fmt.Sprintf("storetest: free the memory of SQLite: %v", err))
	}
}

func reallocate(tls *libc.TLS, p uintptr, size int32) uintptr {
	old := sizeOf(tls, p)
	if size <= old {
		return p
	}
	moved := allocate(tls, size)
	if moved == 0 {
		return 0
	}
	libc.Xmemcpy(tls, moved, p, types.Size_t(old))
	free(tls, p)
	return moved
}

func sizeOf(_ *libc.TLS, p uintptr) int32 {
	if p == 0 {
		return 0
	}
	if _, power := kind(p - header); power != 0 {
		return 1<<power - header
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
