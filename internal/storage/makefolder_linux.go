package storage

import (
	"fmt"
	"os"
	"os/exec"
)

// makeExactly makes a folder with exactly these permissions, whatever the umask of this process
// is, and says whether it did. The umask belongs to the whole process, and a thread may have one
// of its own only with more rights than a container without a drive has. So another process does it.
func makeExactly(above *os.File, name string, mode uint32) bool {
	c := exec.Command("sh", "-c", `umask "$1" && exec mkdir "/proc/self/fd/3/$2"`, "sh", fmt.Sprintf("%03o", 0o777&^mode), name)
	c.ExtraFiles = []*os.File{above}
	return c.Run() == nil
}
