package storetest

import (
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
	"modernc.org/libc"
	sqlite3 "modernc.org/sqlite/lib"
)

// When another connection holds a lock of the WAL at the wrong moment, SQLite tries again
// after a sleep that begins with a microsecond. In a synctest bubble that sleep would be on
// the fake clock, which stands still while another goroutine waits for a mutex. If the one
// that sleeps has this mutex, the test never ends.
//
// So in tests such a short sleep takes real time. The longer ones, with which SQLite waits
// for another transaction to end, stay on the clock of the bubble.

// shortSleep is below the first wait for another transaction, which is a millisecond.
const shortSleep = 1000 // microseconds

// sleepLonger is how SQLite sleeps without this package.
var sleepLonger func(*libc.TLS, uintptr, int32) int32

func sleep(tls *libc.TLS, vfs uintptr, microseconds int32) int32 {
	if microseconds >= shortSleep {
		return sleepLonger(tls, vfs, microseconds)
	}
	wait := unix.NsecToTimeval(int64(microseconds) * int64(time.Microsecond))
	unix.Select(0, nil, nil, nil, &wait) // a signal can end it early, and SQLite tries again anyway
	return microseconds
}

// useSleep changes the file system that every database uses. The allocator must be there
// before, because this initializes SQLite.
func useSleep(tls *libc.TLS) {
	vfs := fileSystem(tls)
	if vfs == nil {
		panic("storetest: SQLite has no file system")
	}
	sleepLonger = sleepOf(vfs)
	vfs.FxSleep = function(sleep)
}

func fileSystem(tls *libc.TLS) *sqlite3.Tsqlite3_vfs {
	p := sqlite3.Xsqlite3_vfs_find(tls, 0)
	return *(**sqlite3.Tsqlite3_vfs)(unsafe.Pointer(&p))
}

// sleepOf is how SQLite gets the function, in _sqlite3OsSleep.
func sleepOf(vfs *sqlite3.Tsqlite3_vfs) func(*libc.TLS, uintptr, int32) int32 {
	return *(*func(*libc.TLS, uintptr, int32) int32)(unsafe.Pointer(&struct{ uintptr }{vfs.FxSleep}))
}
