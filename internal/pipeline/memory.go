package pipeline

import (
	"bufio"
	"bytes"
	"io/fs"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// memory provides the blocks. Tests count them.
type memory interface {
	get(size int) ([]byte, error)
	put([]byte)
}

// system takes blocks directly from the operating system. In the heap of Go, 4 GB
// would double the garbage that may pile up before the collector runs, and the
// memory would not go back at once.
type system struct{}

func (system) get(size int) ([]byte, error) {
	return unix.Mmap(-1, 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_ANON|unix.MAP_PRIVATE)
}

func (system) put(b []byte) {
	if err := unix.Munmap(b); err != nil {
		panic("release a block: " + err.Error()) // b is not from get
	}
}

// leastBlocks is the buffer that is used even if the memory is short.
const leastBlocks = 16

// blocks returns how many blocks of a size the buffer may have. available is the
// free memory, or 0 if it is unknown.
func blocks(buffer int64, size int, available int64) int {
	n := buffer / int64(size)
	if available > 0 {
		n = min(n, max(available/2/int64(size), leastBlocks))
	}
	return int(n)
}

func freeMemory() int64 { return freeMemoryIn(os.DirFS("/")) }

// freeMemoryIn returns how much memory the process can still get: of the machine,
// and of its container in version 1 or 2 of control groups. It returns 0 when
// nothing is known, as on a Mac. A file that is missing sets no limit.
func freeMemoryIn(root fs.FS) int64 {
	var free int64
	limit := func(n int64) {
		if n = max(n, 1); free == 0 || n < free {
			free = n
		}
	}
	if kilobytes, ok := valueOf(root, "proc/meminfo", "MemAvailable:"); ok {
		limit(kilobytes * 1024)
	}
	for _, group := range []struct{ dir, limit, used, inactive, active string }{
		{"sys/fs/cgroup/", "memory.max", "memory.current", "inactive_file", "active_file"},
		{"sys/fs/cgroup/memory/", "memory.limit_in_bytes", "memory.usage_in_bytes", "total_inactive_file", "total_active_file"},
	} {
		most, ok := number(root, group.dir+group.limit) // "max" is no number
		used, known := number(root, group.dir+group.used)
		if !ok || !known {
			continue
		}
		// The kernel drops cached files when it needs memory.
		inactive, _ := valueOf(root, group.dir+"memory.stat", group.inactive)
		active, _ := valueOf(root, group.dir+"memory.stat", group.active)
		limit(most - used + inactive + active)
	}
	return free
}

func number(root fs.FS, name string) (int64, bool) {
	content, err := fs.ReadFile(root, name)
	if err != nil {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(content)), 10, 64)
	return n, err == nil
}

// valueOf returns the number after a word at the beginning of a line.
func valueOf(root fs.FS, name, word string) (int64, bool) {
	content, err := fs.ReadFile(root, name)
	if err != nil {
		return 0, false
	}
	lines := bufio.NewScanner(bytes.NewReader(content))
	for lines.Scan() {
		if fields := strings.Fields(lines.Text()); len(fields) > 1 && fields[0] == word {
			n, err := strconv.ParseInt(fields[1], 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}
