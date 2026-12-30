package filemeta

import (
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

// A file that could not get its owner is as open to the group of its folder as it was to its
// owner, and never more open than the folder.
func TestFollow(t *testing.T) {
	for _, c := range []struct {
		name         string
		was          *Owner // with the UID of somebody else
		folder, want uint32
	}{
		{"a private file", &Owner{Mode: 0o600}, 0o2770, 0o660},
		{"in a folder that the group only reads", &Owner{Mode: 0o600}, 0o2755, 0o640},
		{"in a folder of one person", &Owner{Mode: 0o644}, 0o700, 0o600},
		{"in a folder that is closed to others", &Owner{Mode: 0o644}, 0o2770, 0o660},
		{"a file that everybody reads", &Owner{Mode: 0o644}, 0o2775, 0o664},
		{"nobody else ever writes", &Owner{Mode: 0o666}, 0o777, 0o664},
		{"a program with setuid", &Owner{Mode: 0o6755}, 0o2775, 0o775},
		{"a file that nobody changes", &Owner{Mode: 0o400}, 0o2770, 0o440},
		{"an unknown owner", nil, 0o2770, 0o660},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, err := os.Open(newFile(t))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			var info unix.Stat_t
			if err := unix.Fstat(int(f.Fd()), &info); err != nil {
				t.Fatal(err)
			}
			if c.was != nil {
				c.was.UID = info.Uid + 1
			}
			folder := Owner{UID: info.Uid, GID: info.Gid, Mode: uint16(c.folder)}
			if refused, err := Follow(f, c.was, folder); len(refused) > 0 || err != nil {
				t.Errorf("refused %q, %v", refused, err)
			}
			if err := unix.Fstat(int(f.Fd()), &info); err != nil || uint32(info.Mode)&modeBits != c.want {
				t.Errorf("the file has %#o, want %#o, %v", info.Mode&modeBits, c.want, err)
			}
		})
	}
}

// The group of the process is not that of the folder, so it gets nothing that it did not have.
// A file that has its owner stays as it is.
func TestFollowAnotherGroup(t *testing.T) {
	f, err := os.Open(newFile(t))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var info unix.Stat_t
	look := func() Owner {
		if err := unix.Fstat(int(f.Fd()), &info); err != nil {
			t.Fatal(err)
		}
		return OwnerOf(&info)
	}
	was := look()
	folder := Owner{GID: 23456, Mode: 0o2770}
	if _, err := Follow(f, &Owner{UID: was.UID, Mode: 0o600}, folder); err != nil || look() != was {
		t.Errorf("a file with its owner has %+v, %v", look(), err)
	}
	want := was
	if os.Getuid() == 0 {
		want.GID, want.Mode = 23456, 0o660
	}
	if _, err := Follow(f, &Owner{UID: was.UID + 1, Mode: 0o600}, folder); err != nil || look() != want {
		t.Errorf("the file has %+v, want %+v, %v", look(), want, err)
	}
}

// What a number means that stands for everybody whom the container does not know.
func TestStranger(t *testing.T) {
	for _, c := range []struct {
		known, number string
		want          int
	}{
		{"         0          0 4294967295\n", "65534\n", -1},
		{"         0     100000      65536\n", "65534\n", 65534},
		{"0 100000 1000\n1000 1000 1\n1001 101001 64535\n", "65533\n", 65533},
		{"0 100000 65536\n", "", 65534},
		{"", "", -1}, // not Linux
	} {
		if got := stranger(c.known, c.number); got != c.want {
			t.Errorf("%q with %q is %d, want %d", c.known, c.number, got, c.want)
		}
	}
}
