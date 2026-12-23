package storage

import (
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
)

// A mount shows the folder for the backups by another path only if the table of the mounts says
// so, and both paths lead to the same folder.
func TestFindBackups(t *testing.T) {
	// The folder of a computer. Its share media has the folder for the backups in it, and other
	// has a folder with the same name. A link stands for a mount, as only root can make one.
	root := tree(t, "nas/media/films/", "nas/media/tapeshelf/", "nas/other/tapeshelf/", "nas/links/", "storage/", "backup/")
	storage, backups := root+"/storage", root+"/backup/tapeshelf"
	for name, to := range map[string]string{"media": "media", "disk": "media", "other": "other", "links": "links", "films": "media/films"} {
		must(t, os.Symlink(root+"/nas/"+to, storage+"/"+name))
	}
	must(t, os.Symlink(root+"/nas/media/tapeshelf", backups))
	must(t, os.Symlink(root+"/nas/media/tapeshelf", root+"/nas/links/tapeshelf"))

	overlay := mountPoint{id: 1, path: "/", root: "/", filesystem: "overlay", source: "overlay", device: "0:50"}
	at := func(id int, path, filesystem, source, folder, device string) mountPoint {
		return mountPoint{id: id, parent: 1, path: path, root: folder, filesystem: filesystem, source: source, device: device}
	}
	nfs := func(id int, path, export, device string) mountPoint {
		return at(id, path, "nfs4", "nas:"+export, "/", device)
	}
	disk := func(id int, path, folder string) mountPoint { return at(id, path, "ext4", "/dev/sda1", folder, "8:1") }
	own := nfs(9, backups, "/media/tapeshelf", "0:59")
	for _, tt := range []struct {
		name   string
		mounts table // of the storage folder, and that of the backups
		want   string
	}{
		{"the share around it", table{nfs(2, storage+"/media", "/media", "0:59"), own}, "media/tapeshelf"},
		{"one mount to read, one to write", table{nfs(2, storage+"/media", "/media", "0:60"), own}, "media/tapeshelf"},
		{"the name of the server in capital letters", table{at(2, storage+"/media", "nfs4", "NAS:/media", "/", "0:60"), own}, "media/tapeshelf"},
		{"a share of SMB", table{at(2, storage+"/media", "cifs", "//nas/media", "/", "0:60"), at(9, backups, "cifs", "//nas/media/tapeshelf", "/", "0:61")}, "media/tapeshelf"},
		{"a share of SMB with a folder of it", table{at(2, storage+"/media", "cifs", "//nas/media", "/", "0:60"), at(9, backups, "cifs", "//nas/media", "/tapeshelf", "0:60")}, "media/tapeshelf"},
		{"folders of one disk", table{disk(2, storage+"/disk", "/volume1/media"), disk(9, backups, "/volume1/media/tapeshelf")}, "disk/tapeshelf"},
		{"another share", table{nfs(2, storage+"/other", "/other", "0:59"), own}, ""},
		{"a folder beside it", table{nfs(2, storage+"/films", "/media/films", "0:59"), own}, ""},
		{"a name that only begins in the same way", table{nfs(2, storage+"/media", "/med", "0:59"), own}, ""},
		// The table says yes, and the folders say no: the server has another disk there.
		{"another folder at the same path", table{nfs(2, storage+"/other", "/media", "0:59"), own}, ""},
		{"a link at the same path", table{nfs(2, storage+"/links", "/media", "0:59"), own}, ""},
		// What the table does not tell.
		{"another name of the server", table{at(2, storage+"/media", "nfs4", "192.168.1.20:/media", "/", "0:60"), own}, ""},
		{"NFS and SMB", table{at(2, storage+"/media", "cifs", "//nas/media", "/", "0:60"), own}, ""},
		{"a cloud", table{at(2, storage+"/media", "fuse.rclone", "cloud:", "/", "0:62"), at(9, backups, "fuse.rclone", "cloud:", "/", "0:63")}, ""},
		{"another disk", table{at(2, storage+"/disk", "ext4", "/dev/sdb1", "/volume1/media", "8:17"), disk(9, backups, "/volume1/media/tapeshelf")}, ""},
	} {
		f := New(Config{Root: storage})
		f.table = func() (table, error) { return append(table{overlay}, tt.mounts...), nil }
		f.resolve = func(p string) (string, error) { return p, nil } // the links are mounts
		mounts, err := f.Mounts(t.Context())
		must(t, err)
		// The other links are files in the storage folder itself.
		mounts = slices.DeleteFunc(mounts, func(m Mount) bool { return m.Path == storage })
		if len(mounts) != 1 {
			t.Fatalf("%s: the mounts are %+v", tt.name, mounts)
		}
		f.FindBackups(t.Context(), mounts, backups)
		if got := strings.TrimPrefix(mounts[0].BackupsAt, storage+"/"); got != tt.want {
			t.Errorf("%s: the backups are at %q, want %q", tt.name, got, tt.want)
		}
		Advise(mounts, Limits{BackupDir: backups})
		if got := slices.Contains(mounts[0].Advice, HasBackups); got != (tt.want != "") {
			t.Errorf("%s: the advice is %v", tt.name, mounts[0].Advice)
		}
	}
}

// The folder for the backups in the storage folder is no other path to itself, and neither is a
// place of a share where something else is mounted.
func TestFindBackupsAtTheirOwnPath(t *testing.T) {
	root := tree(t, "storage/media/tapeshelf/", "storage/copy/tapeshelf/")
	overlay := mountPoint{id: 1, path: "/", root: "/", filesystem: "overlay", source: "overlay", device: "0:50"}
	media := mountPoint{id: 2, parent: 1, path: root + "/storage/media", root: "/", filesystem: "nfs4", source: "nas:/media", device: "0:59"}
	inside := mountPoint{id: 3, parent: 2, path: media.path + "/tapeshelf", root: "/", filesystem: "nfs4", source: "nas:/media/tapeshelf", device: "0:60"}
	for name, all := range map[string]table{"a folder of the share": {overlay, media}, "a mount in the share": {overlay, media, inside}} {
		f := New(Config{Root: root + "/storage"})
		f.table = func() (table, error) { return all, nil }
		f.resolve = func(p string) (string, error) { return p, nil }
		mounts, err := f.Mounts(t.Context())
		must(t, err)
		for _, backups := range []string{inside.path, "", root + "/storage/none"} {
			f.FindBackups(t.Context(), mounts, backups)
			for _, m := range mounts {
				if m.BackupsAt != "" {
					t.Errorf("%s: with the backups in %q, %s has them at %s", name, backups, m.Path, m.BackupsAt)
				}
			}
		}
	}

	// Mounted in the share and for the backups: the place belongs to the mount that is on top.
	backups := root + "/backup"
	must(t, os.Symlink(inside.path, backups))
	f := New(Config{Root: root + "/storage"})
	f.table = func() (table, error) {
		return table{overlay, media, inside, {id: 4, parent: 1, path: backups, root: "/", filesystem: "nfs4", source: inside.source, device: inside.device}}, nil
	}
	f.resolve = func(p string) (string, error) { return p, nil }
	mounts, err := f.Mounts(t.Context())
	must(t, err)
	f.FindBackups(t.Context(), mounts, backups)
	found := map[string]string{}
	for _, m := range mounts {
		if m.BackupsAt != "" {
			found[m.Path] = m.BackupsAt
		}
	}
	if want := map[string]string{inside.path: inside.path}; !maps.Equal(found, want) {
		t.Errorf("the backups are at %v, want %v", found, want)
	}
}
