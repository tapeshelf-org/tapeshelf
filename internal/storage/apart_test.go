package storage

import (
	"errors"
	"os"
	"slices"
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
		{"the storage folder inside", data, root, storage, []string{"the storage folder " + storage + " is inside the staging folder " + root, "the data folder " + data + " is inside the staging folder " + root, whyOwn}},
		{"through a link", root + "/photos/new", staging, storage, []string{"the data folder " + root + "/photos/new is inside the storage folder " + storage, "without links"}},
		{"the storage folder through a link", data, staging, root + "/data-link/archive", []string{"the storage folder " + root + "/data-link/archive is inside the data folder " + data}},
		// The data and the staging folder against each other.
		{"the staging folder is the data folder", data, data, storage, []string{"the data folder " + data + " is the staging folder " + data, whyOwn}},
		{"the staging folder inside the data folder", data, data + "/staging", storage, []string{"the staging folder " + data + "/staging is inside the data folder " + data, whyOwn}},
		{"the data folder inside the staging folder", staging + "/data", staging, storage, []string{"the data folder " + staging + "/data is inside the staging folder " + staging, whyOwn}},
		{"the staging folder in the data folder through a link", data, root + "/data-link/tmp", storage, []string{"the staging folder " + root + "/data-link/tmp is inside the data folder " + data, "without links", whyOwn}},
		{"a name that only begins like the data folder", data, root + "/data2", storage, nil},
		{"all three", storage, storage + "/x", storage, []string{"the data folder " + storage + " is the storage folder", "the staging folder " + storage + "/x is inside the storage", "the staging folder " + storage + "/x is inside the data folder " + storage, whyOwn}},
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
		{"the staging folder in the data folder", table{overlay, photos, disk(4, "/data", "/volume1/tapeshelf"), disk(5, "/staging", "/volume1/tapeshelf/staging")},
			[]string{"the staging folder /staging is also at /data/staging, in the data folder /data", whyOwn}},
		{"the data folder in the staging folder", table{overlay, photos, disk(4, "/data", "/volume1/scratch/db"), disk(5, "/staging", "/volume1/scratch")},
			[]string{"the data folder /data is also at /staging/db, in the staging folder /staging", whyOwn}},
		{"the data and the staging folder are one", table{overlay, photos, disk(4, "/data", "/volume1/tapeshelf"), disk(5, "/staging", "/volume1/tapeshelf")},
			[]string{"the data folder /data is also at /staging, in the staging folder /staging", whyOwn}},
		{"a mount in the data folder from the staging folder", table{overlay, photos, disk(4, "/staging", "/volume1/scratch"), disk(5, "/data/previews", "/volume1/scratch/previews")},
			[]string{"/data/previews in the data folder /data is also at /staging/previews, in the staging folder /staging", whyOwn}},
		{"the data and the staging folder on one share", table{overlay, nfs(4, "/data", "/tapeshelf/data"), nfs(5, "/staging", "/tapeshelf/staging")}, nil},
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

// The backups of the catalog are compared with the data and the staging folder, and not with
// the storage folder, where they usually are.
func TestBackupApart(t *testing.T) {
	root := tree(t, "data/", "staging/", "storage/backup/", "elsewhere/")
	must(t, os.Symlink(root+"/data", root+"/data-link"))
	data, staging, storage := root+"/data", root+"/staging", root+"/storage"
	for _, tt := range []struct {
		name, backups string
		want          []string
	}{
		{"in the storage folder", storage + "/backup/tapeshelf", nil},
		{"the storage folder", storage, nil},
		{"elsewhere", root + "/elsewhere", nil},
		{"none", "", nil},
		{"a name that only begins like the data folder", root + "/data-backup", nil},
		{"the data folder", data, []string{"the backup folder " + data + " is the data folder " + data, whyBackup}},
		{"in the data folder", data + "/backup", []string{"the backup folder " + data + "/backup is inside the data folder " + data, whyBackup}},
		{"in the data folder through a link", root + "/data-link/backup", []string{"the backup folder " + root + "/data-link/backup is inside the data folder " + data, "without links", whyBackup}},
		{"in the staging folder", staging + "/backup", []string{"the backup folder " + staging + "/backup is inside the staging folder " + staging, whyBackup}},
		{"around both", root, []string{"the data folder " + data + " is inside the backup folder " + root, "the staging folder " + staging + " is inside the backup folder " + root, whyBackup}},
	} {
		f := New(Config{Root: storage, Data: data, Staging: staging})
		f.table = func() (table, error) { return nil, errors.New("there is no /proc") }
		wantApartWith(t, tt.name, f.BackupApart(t.Context(), tt.backups), tt.want)
	}

	// In a container, where /storage/backup/tapeshelf is mounted from the computer.
	overlay := mountPoint{id: 1, path: "/", root: "/", filesystem: "overlay", source: "overlay", device: "0:50"}
	disk := func(id int, at, folder string) mountPoint {
		return mountPoint{id: id, parent: 1, path: at, root: folder, filesystem: "ext4", source: "/dev/sda1", device: "8:1"}
	}
	own := table{overlay, disk(2, "/data", "/volume1/tapeshelf/data"), disk(3, "/staging", "/volume1/tapeshelf/staging")}
	for _, tt := range []struct {
		name   string
		backup mountPoint
		want   []string
	}{
		{"on the NAS", mountPoint{id: 4, parent: 1, path: "/storage/backup/tapeshelf", root: "/", filesystem: "nfs4", source: "nas:/backup/tapeshelf", device: "0:59"}, nil},
		{"on the disk of the data folder, apart", disk(4, "/storage/backup/tapeshelf", "/volume1/backup/tapeshelf"), nil},
		{"in the data folder", disk(4, "/storage/backup/tapeshelf", "/volume1/tapeshelf/data/backup"),
			[]string{"the backup folder /storage/backup/tapeshelf is also at /data/backup, in the data folder /data", whyBackup}},
		{"around the staging folder", disk(4, "/storage/backup/tapeshelf", "/volume1/tapeshelf"),
			[]string{"the data folder /data is also at /storage/backup/tapeshelf/data, in the backup folder", "the staging folder /staging is also at /storage/backup/tapeshelf/staging, in the backup folder", whyBackup}},
	} {
		f := New(Config{Root: "/storage", Data: "/data", Staging: "/staging"})
		f.table = func() (table, error) { return append(own, tt.backup), nil }
		f.resolve = func(p string) (string, error) { return p, nil }
		wantApartWith(t, "in a container, "+tt.name, f.BackupApart(t.Context(), "/storage/backup/tapeshelf"), tt.want)
	}
}

func wantApart(t *testing.T, name string, f *Folders, want []string) {
	t.Helper()
	wantApartWith(t, name, f.Apart(t.Context()), want)
}

// wantApartWith checks that err has the parts of want, and the reasons for them and no other.
// Those of the data and the staging folder and of the backups are in want; that of the storage
// folder goes with every part that names it.
func wantApartWith(t *testing.T, name string, err error, want []string) {
	t.Helper()
	if (err != nil) != (len(want) > 0) {
		t.Errorf("%s: %v, want %q", name, err, want)
		return
	}
	for _, part := range want {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("%s: %v, want %q in it", name, err, part)
		}
	}
	expected := map[string]bool{whyStorage: slices.ContainsFunc(want, func(part string) bool { return strings.Contains(part, "the storage folder") })}
	for _, why := range []string{whyOwn, whyBackup} {
		expected[why] = slices.Contains(want, why)
	}
	for why, yes := range expected {
		if err != nil && strings.Contains(err.Error(), why) != yes {
			t.Errorf("%s: %v, want the reason %q: %t", name, err, why, yes)
		}
	}
}
