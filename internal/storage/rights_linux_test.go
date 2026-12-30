package storage

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
)

// person is the user of the NAS, and family the group of the share.
const person, family = 1000, 1234

// forEveryone makes a folder that other users can reach.
func forEveryone(t *testing.T) string {
	t.Helper()
	root := tree(t, "to/")
	must(t, os.Chmod(filepath.Dir(root), 0o755))
	return root
}

// tidiesUp opens the file as the person, and deletes everything.
func tidiesUp(t *testing.T, root string) {
	t.Helper()
	c := exec.Command("sh", "-c", "cat to/a/b/file && rm -r to/a")
	c.Dir = root
	c.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: person, Gid: person, Groups: []uint32{family}}}
	if out, err := c.CombinedOutput(); err != nil {
		t.Errorf("the person cannot open or delete what came back: %v\n%s", err, out)
	}
}

// As root, folders go to the person and the group of the folder above, with setgid also if the
// process may not set it for that group.
func TestRightsAsRoot(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("only root can give a folder away")
	}
	root := forEveryone(t)
	f, at := realFolders(t, root)
	for _, above := range []uint32{0o755, 0o2770} {
		must(t, os.Chown(root+"/to", person, family))
		must(t, unix.Chmod(root+"/to", above))
		if refused := comesBack(t, f, at, "to/a/b/file", &filemeta.Owner{UID: person, GID: person, Mode: 0o600}, true); len(refused) > 0 {
			t.Errorf("the system refuses %v", refused)
		}
		for _, folder := range []string{"/to/a", "/to/a/b"} {
			if got := rightsOf(t, root+folder); got != (filemeta.Owner{UID: person, GID: family, Mode: uint16(above) | 0o2000}) {
				t.Errorf("below %#o, %s has %s %s", above, folder, got.Numbers(), got.Octal())
			}
		}
		if got := rightsOf(t, root+"/to/a/b/file"); got != (filemeta.Owner{UID: person, GID: person, Mode: 0o600}) {
			t.Errorf("the file has %s %s", got.Numbers(), got.Octal())
		}
		tidiesUp(t, root)
	}
}

// inContainer is set in the process that TestRightsWithoutPower starts.
const inContainer = "TAPESHELF_TEST_WITHOUT_POWER"

// In a container without power on the computer, root is a user who does not know the person and
// the group of the share. The folder of a restore belongs to that user and to the group.
func TestRightsWithoutPower(t *testing.T) {
	if root := os.Getenv(inContainer); root != "" {
		f, at := realFolders(t, root)
		// This is how the person looks from here, and nobody may get the file by that number.
		if refused := comesBack(t, f, at, "to/a/b/file", &filemeta.Owner{UID: 65534, GID: 65534, Mode: 0o600}, true); len(refused) > 0 {
			t.Errorf("the system refuses %v", refused)
		}
		// A folder of a group that this user does not know, without setgid.
		if refused := comesBack(t, f, at, "to/plain/new/file", nil, true); refused["group"] != 1 {
			t.Errorf("the system refuses %v, want the group once", refused)
		}
		return
	}
	if os.Getuid() != 0 {
		t.Skip("only root can prepare the folder")
	}
	const outside = 100000
	root := forEveryone(t)
	must(t, os.Mkdir(root+"/to/plain", 0o755))
	for folder, mode := range map[string]uint32{"/to": 0o2770, "/to/plain": 0o770} {
		must(t, os.Chown(root+folder, outside, family))
		must(t, unix.Chmod(root+folder, mode))
	}
	c := exec.Command("/proc/self/exe", "-test.run=^TestRightsWithoutPower$", "-test.v")
	c.Env = append(os.Environ(), inContainer+"="+root)
	c.Dir = "/"
	all := []syscall.SysProcIDMap{{ContainerID: 0, HostID: outside, Size: 65536}}
	c.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWUSER, UidMappings: all, GidMappings: all, GidMappingsEnableSetgroups: true, Credential: &syscall.Credential{}}
	out, err := c.CombinedOutput()
	if errors.Is(err, unix.EPERM) || errors.Is(err, unix.ENOSPC) {
		t.Skip("a user namespace is not allowed here:", err)
	}
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for name, want := range map[string]filemeta.Owner{
		"/to/a":         {UID: outside, GID: family, Mode: 0o2770},
		"/to/a/b":       {UID: outside, GID: family, Mode: 0o2770},
		"/to/a/b/file":  {UID: outside, GID: family, Mode: 0o660},
		"/to/plain/new": {UID: outside, GID: outside, Mode: 0o2770},
	} {
		if got := rightsOf(t, root+name); got != want {
			t.Errorf("%s has %s %s, want %s %s", name, got.Numbers(), got.Octal(), want.Numbers(), want.Octal())
		}
	}
	tidiesUp(t, root)
}
