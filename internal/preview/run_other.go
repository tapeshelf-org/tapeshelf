//go:build !linux

package preview

import "golang.org/x/sys/unix"

// restrain lets everything else go first. Only Linux can limit the memory of another
// process, so on a Mac, which is for development, there is no such limit.
func restrain(pid int) { unix.Setpriority(unix.PRIO_PGRP, pid, 19) }
