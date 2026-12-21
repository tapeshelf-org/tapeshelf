package storage

import (
	"errors"
	"os"
	"strings"
	"testing"
)

// The folders as their paths show them, with links and folders that do not exist yet.
func TestApartOnTheDisk(t *testing.T) {
	root := tree(t, "data/", "staging/", "storage/photos/", "storage2/")
	must(t, os.Symlink(root+"/storage/photos", root+"/photos"))
	must(t, os.Symlink(root+"/data", root+"/data-link"))
	must(t, os.Symlink(root+"/storage", root+"/data/storage")) // only a link in the data folder
	data, staging, storage := root+"/data", root+"/staging", root+"/storage"
	disk := table{{id: 1, path: "/", root: "/", filesystem: "ext4", source: "/dev/sda1", device: "8:1"}}
	for _, tt := range []struct {
		name, data, staging, storage string
		want                         []string // parts of the error, or none
	}{
		{"apart", data, staging, storage, nil},
		{"a name that only begins in the same way", data, root + "/storage2", storage, nil},
		{"a link to the storage folder in the data folder", data, staging, data + "/storage/photos", nil},
		{"the same folder", data, storage, storage, []string{"the staging folder " + storage + " is the storage folder " + storage}},
		{"inside", data, storage + "/photos/tmp", storage, []string{"the staging folder " + storage + "/photos/tmp is inside the storage folder " + storage}},
		{"the storage folder inside", data, root, storage, []string{"the storage folder " + storage + " is inside the staging folder " + root}},
		{"through a link", root + "/photos/new", staging, storage, []string{"the data folder " + root + "/photos/new is inside the storage folder " + storage, "without links"}},
		{"the storage folder through a link", data, staging, root + "/data-link/archive", []string{"the storage folder " + root + "/data-link/archive is inside the data folder " + data}},
		{"both", storage, storage + "/x", storage, []string{"the data folder " + storage + " is the storage folder", "the staging folder " + storage + "/x is inside"}},
	} {
		for _, known := range []table{disk, nil} {
			f := New(Config{Root: tt.storage, Data: tt.data, Staging: tt.staging})
			f.table = func() (table, error) {
				if known == nil {
					return nil, errors.New("there is no /proc")
				}
				return known, nil
			}
			wantApart(t, tt.name, f, tt.want)
		}
	}
}

// In a container, the paths differ, but the folders of the computer behind them can be the same.
func TestApartInAContainer(t *testing.T) {
	overlay := mountPoint{id: 1, path: "/", root: "/", filesystem: "overlay", source: "overlay", device: "0:50"}
	disk := func(id int, at, folder string) mountPoint {
		return mountPoint{id: id, parent: 1, path: at, root: folder, filesystem: "ext4", source: "/dev/sda1", device: "8:1"}
	}
	nfs := func(id int, at, export string) mountPoint {
		return mountPoint{id: id, parent: 1, path: at, root: "/", filesystem: "nfs4", source: "nas:" + export, device: "0:59"}
	}
	smb := func(id int, at, share string) mountPoint {
		return mountPoint{id: id, parent: 1, path: at, root: "/", filesystem: "cifs", source: "//nas/" + share, device: "0:60"}
	}
	cloud := func(id int, at string) mountPoint {
		return mountPoint{id: id, parent: 1, path: at, root: "/", filesystem: "fuse.rclone", source: "gdrive:", device: "0:61"}
	}
	photos, games := disk(2, "/storage/photos", "/volume1/photos"), nfs(3, "/storage/games", "/Games")
	for _, tt := range []struct {
		name  string
		table table
		want  []string
	}{
		{"folders of their own", table{overlay, photos, games, disk(4, "/data", "/volume1/tapeshelf/data"), disk(5, "/staging", "/volume1/tapeshelf/staging")}, nil},
		{"nothing mounted for them", table{overlay, photos, games}, nil},
		{"in a folder of the storage folder", table{overlay, photos, disk(4, "/staging", "/volume1/photos/tmp")},
			[]string{"the staging folder /staging is also at /storage/photos/tmp, in the storage folder /storage"}},
		{"the same folder", table{overlay, photos, disk(4, "/data", "/volume1/photos")},
			[]string{"the data folder /data is also at /storage/photos, in the storage folder /storage"}},
		{"a folder of the storage folder inside", table{overlay, photos, disk(4, "/data", "/volume1")},
			[]string{"/storage/photos in the storage folder /storage is also at /data/photos, in the data folder /data"}},
		{"the storage folder is a mount", table{overlay, disk(2, "/storage", "/volume1/share"), disk(4, "/staging", "/volume1/share/.staging")},
			[]string{"the staging folder /staging is also at /storage/.staging, in the storage folder /storage"}},
		{"a mount in the staging folder", table{overlay, photos, disk(4, "/staging/fast", "/volume1/photos/2026")},
			[]string{"/staging/fast in the staging folder /staging is also at /storage/photos/2026, in the storage folder /storage"}},
		{"another export of the same server", table{overlay, games, nfs(4, "/staging", "/Staging")}, nil},
		{"an export inside one of the storage folder", table{overlay, games, nfs(4, "/staging", "/Games/tmp")},
			[]string{"the staging folder /staging is also at /storage/games/tmp, in the storage folder /storage"}},
		{"another share of the same server", table{overlay, smb(2, "/storage/home", "homes"), smb(4, "/staging", "staging")}, nil},
		{"a folder of a share of the storage folder", table{overlay, smb(2, "/storage/home", "homes"), smb(4, "/staging", "homes/tapeshelf")},
			[]string{"the staging folder /staging is also at /storage/home/tapeshelf, in the storage folder /storage"}},
		// Nobody can tell where the folders of a cloud are.
		{"a cloud", table{overlay, cloud(2, "/storage/cloud"), cloud(4, "/staging")}, nil},
	} {
		f := New(Config{Root: "/storage", Data: "/data", Staging: "/staging"})
		f.table = func() (table, error) { return tt.table, nil }
		f.resolve = func(p string) (string, error) { return p, nil }
		wantApart(t, tt.name, f, tt.want)
	}

	// What was recorded in a real container: two exports of one server have the same number, and
	// the whole file system of /storage/projects is at /mnt/pool.
	for _, tt := range []struct {
		data, staging string
		want          []string
	}{
		{"/data", "/staging", nil},
		{"/mnt/pool/tapeshelf", "/mnt/nas/tmp", []string{
			"the staging folder /mnt/nas/tmp is also at /storage/games/tmp, in the storage folder /storage",
		}},
		{"/mnt/pool", "/staging", []string{"/storage/docs in the storage folder /storage is also at /mnt/pool/old, docs, in the data folder /mnt/pool"}},
	} {
		f := New(Config{Root: "/storage", Data: tt.data, Staging: tt.staging})
		f.table = func() (table, error) { return recorded(t), nil }
		f.resolve = func(p string) (string, error) { return p, nil }
		wantApart(t, "recorded, "+tt.data+" and "+tt.staging, f, tt.want)
	}
}

func wantApart(t *testing.T, name string, f *Folders, want []string) {
	t.Helper()
	err := f.Apart(t.Context())
	if (err != nil) != (len(want) > 0) {
		t.Errorf("%s: %v, want %q", name, err, want)
		return
	}
	for _, part := range want {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("%s: %v, want %q in it", name, err, part)
		}
	}
	if err != nil && !strings.HasSuffix(err.Error(), "tapeshelf writes and deletes files in its own folders, and never changes the storage folder") {
		t.Errorf("%s: %v does not say why", name, err)
	}
}
