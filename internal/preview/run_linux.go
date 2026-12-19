package preview

import "golang.org/x/sys/unix"

// restrain limits a program that has just started, and lets everything else go first.
// It may fail when the program has ended already, which is fine.
func restrain(pid int) {
	set := func(resource int, value uint64) {
		unix.Prlimit(pid, resource, &unix.Rlimit{Cur: value, Max: value}, nil)
	}
	set(unix.RLIMIT_AS, maxMemory)
	set(unix.RLIMIT_FSIZE, 0) // everything goes through pipes
	set(unix.RLIMIT_CORE, 0)
	unix.Setpriority(unix.PRIO_PGRP, pid, 19)
	const idle, forGroup = 3 << 13, 2 // IOPRIO_CLASS_IDLE, IOPRIO_WHO_PGRP
	unix.Syscall(unix.SYS_IOPRIO_SET, forGroup, uintptr(pid), idle)
}
