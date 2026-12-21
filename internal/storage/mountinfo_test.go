package storage

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

// container.mountinfo was recorded in a container with Linux 7.0 and real mounts of
// all these kinds. Afterwards, addresses and the names of shares, devices and layers
// were replaced, and /hidden was moved below /storage.
func recorded(t *testing.T) table {
	t.Helper()
	f, err := os.Open("testdata/container.mountinfo")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	mounts, err := parseMountinfo(f)
	if err != nil {
		t.Fatal(err)
	}
	return mounts
}

func TestRecordedMounts(t *testing.T) {
	const nvme = "/dev/nvme0n1p3"
	want := []mountPoint{
		{720, 836, "/", "/storage/back\\slash\ttab", false, "tmpfs", "odd", "", "0:263"},
		{717, 836, "/", "/storage/cloud", true, "fuse.rclone", "gdrive:", "", "0:260"},
		{711, 836, "/old, docs", "/storage/docs", false, "btrfs", nvme, "/old, docs", "0:217"},
		{714, 836, "/", "/storage/games", true, "nfs4", "192.168.1.20:/Games", "", "0:259"},
		{713, 836, "/c//deleted", "/storage/gone", false, "tmpfs", "tmpfs", "", "0:216"},
		{724, 836, "/", "/storage/hidden", false, "tmpfs", "b", "", "0:267"},
		{712, 836, "/", "/storage/home", false, "cifs", "//192.168.1.20/homes share", "", "0:252"},
		{719, 718, "/", "/storage/photos", true, "tmpfs", "above", "", "0:262"},
		{709, 836, "/projects", "/storage/projects", true, "btrfs", nvme, "/projects", "0:217"},
		{716, 836, "/", "/storage/retro games", true, "nfs4", "192.168.1.20:/Games/retro", "", "0:259"},
		{721, 836, "/", "/storage/shared", false, "tmpfs", "tmpfs", "", "0:264"},
		{722, 721, "/", "/storage/shared/deep", false, "tmpfs", "tmpfs", "", "0:265"},
		// The bind mount of a folder in a subvolume.
		{725, 836, "/projects/2026", "/storage/year", true, "btrfs", nvme, "/projects", "0:217"},
	}
	got := recorded(t).below("/storage")
	if len(got) != len(want) {
		t.Errorf("found %d mounts, want %d", len(got), len(want))
	}
	for i := range min(len(got), len(want)) {
		if got[i] != want[i] {
			t.Errorf("mount %d is %+v\nwant %+v", i, got[i], want[i])
		}
	}
}

func TestParseMount(t *testing.T) {
	for _, tt := range []struct {
		name, line string
		want       mountPoint
	}{
		{"several optional fields", "1 2 8:1 / /a rw shared:1 master:2 propagate_from:3 unbindable - xfs /dev/sda1 rw",
			mountPoint{1, 2, "/", "/a", false, "xfs", "/dev/sda1", "", "8:1"}},
		{"no optional field", "1 2 8:1 /b /a rw - xfs /dev/sda1 rw", mountPoint{1, 2, "/b", "/a", false, "xfs", "/dev/sda1", "", "8:1"}},
		{"a hyphen as the source", "1 2 8:1 / /a rw - tmpfs - rw", mountPoint{1, 2, "/", "/a", false, "tmpfs", "-", "", "8:1"}},
		{"no source", "1 2 8:1 / /a rw - tmpfs  rw", mountPoint{1, 2, "/", "/a", false, "tmpfs", "", "", "8:1"}},
		{"only the mount is read-only", "1 2 8:1 / /a ro,noatime - ext4 /dev/sda1 rw", mountPoint{1, 2, "/", "/a", true, "ext4", "/dev/sda1", "", "8:1"}},
		{"only the file system is read-only", "1 2 8:1 / /a rw - ext4 /dev/sda1 ro", mountPoint{1, 2, "/", "/a", true, "ext4", "/dev/sda1", "", "8:1"}},
		{"an option that looks like ro", "1 2 8:1 / /a rw - ext4 /dev/sda1 rw,errors=remount-ro", mountPoint{1, 2, "/", "/a", false, "ext4", "/dev/sda1", "", "8:1"}},
		{"letters and a line break", `1 2 8:1 / /\303\263\012x rw - zfs tank/a#b rw,xattr`, mountPoint{1, 2, "/", "/ó\nx", false, "zfs", "tank/a#b", "", "8:1"}},
		{"a backslash at the end", `1 2 8:1 / /a\13 rw - ext4 x rw`, mountPoint{1, 2, "/", `/a\13`, false, "ext4", "x", "", "8:1"}},
		{"a comma in the subvolume, as older kernels write it", "1 2 0:1 /a,ro /a rw - btrfs /dev/sda1 rw,subvolid=5,subvol=/a,b",
			mountPoint{1, 2, "/a,ro", "/a", false, "btrfs", "/dev/sda1", "/a,b", "0:1"}},
		{"a password", "1 2 0:1 / /a rw - fuse ftp://me:pa@ss@nas/x rw", mountPoint{1, 2, "/", "/a", false, "fuse", "ftp://me@nas/x", "", "0:1"}},
		{"a URL without a password", "1 2 0:1 / /a rw - fuse https://me@nas/x:y@z rw", mountPoint{1, 2, "/", "/a", false, "fuse", "https://me@nas/x:y@z", "", "0:1"}},
	} {
		got, err := parseMount(tt.line)
		if err != nil || got != tt.want {
			t.Errorf("%s: %+v, %v\nwant %+v", tt.name, got, err, tt.want)
		}
	}
	for _, line := range []string{"", "1 2 8:1 / /a", "1 2 8:1 / /a rw", "1 2 8:1 / /a rw shared:1 -", "1 2 8:1 / /a rw - ext4 x", "x 2 8:1 / /a rw - ext4 x rw", "1 x 8:1 / /a rw - ext4 x rw"} {
		if got, err := parseMount(line); err == nil {
			t.Errorf("the line %q is accepted as %+v", line, got)
		}
	}
	if _, err := parseMountinfo(strings.NewReader("1 0 8:1 / / rw - ext4 x rw\nnonsense\n")); err == nil || !strings.Contains(err.Error(), "nonsense") {
		t.Errorf("parseMountinfo = %v, want an error with the line", err)
	}
}

func TestWhatIsMountedAt(t *testing.T) {
	mounts := recorded(t)
	for path, want := range map[string]int{
		"/":                          836,
		"/storage":                   836,
		"/storage/games":             714,
		"/storage/games/a/b":         714,
		"/storage/gamesx":            836,
		"/storage/photos/2010":       719, // on top of another one
		"/storage/hidden/x":          724, // the mount at x is covered
		"/storage/shared/deep/a":     722,
		"/storage/shared/deeper":     721,
		"/storage/projects/..hidden": 709,
	} {
		if got, ok := mounts.at(path); !ok || got.id != want {
			t.Errorf("%s is on the mount %d, want %d", path, got.id, want)
		}
	}
	if got, ok := (table{}).at("/a"); ok {
		t.Errorf("an empty table has %+v", got)
	}
	circle := table{{id: 1, parent: 9, path: "/"}, {id: 2, parent: 1, path: "/a"}, {id: 3, parent: 2, path: "/a"}, {id: 2, parent: 3, path: "/a"}}
	circle.at("/a") // must return
	if got := mounts.below("/"); len(got) != len(mounts)-2 {
		t.Errorf("below / are %d of %d mounts, want all but the two hidden ones", len(got), len(mounts))
	}
}

func TestKinds(t *testing.T) {
	for filesystem, want := range map[string]struct {
		kind   Kind
		freeze string
	}{
		"nfs": {Network, ""}, "nfs4": {Network, ""}, "cifs": {Network, ""}, "smb3": {Network, ""}, "fuse.sshfs": {Network, ""},
		"fuse.rclone": {Cloud, ""}, "fuse.s3fs": {Cloud, ""},
		"btrfs": {Local, "btrfs"}, "zfs": {Local, "zfs"}, "ext4": {Local, ""}, "xfs": {Local, ""}, "overlay": {Local, ""},
		"fuse.mergerfs": {Local, ""}, "fuse.shfs": {Local, ""}, "fuseblk": {Local, ""}, "": {Local, ""},
	} {
		if kind, freeze := kindOf(filesystem), freezeOf(filesystem); kind != want.kind || freeze != want.freeze {
			t.Errorf("%q is %s and frozen by %q, want %+v", filesystem, kind, freeze, want)
		}
	}
}

// The real table of this computer.
func TestReadTable(t *testing.T) {
	mounts, err := readTable()
	if err != nil {
		t.Fatal(err)
	}
	if on, ok := mounts.at(t.TempDir()); !ok || on.path == "" {
		t.Errorf("a temporary folder is on %+v", on)
	}
	if !reflect.DeepEqual(steps("/a/b"), []string{"/", "/a", "/a/b"}) || !reflect.DeepEqual(steps("/"), []string{"/"}) {
		t.Errorf("steps = %q and %q", steps("/a/b"), steps("/"))
	}
}
