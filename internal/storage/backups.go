package storage

import (
	"context"
	"path"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/tapeshelf-org/tapeshelf/internal/guard"
)

// FindBackups fills in Mount.BackupsAt: where a mount shows the folder for the backups of the
// catalog by another path than its own. That happens when a share is mounted as a source, and
// a folder in it once more for the backups. Whoever archives the share would archive the
// backups with it, a new one every night, and the paths do not tell.
//
// It says only what is certain. The table of the mounts has to show that one folder is inside
// the other: on the same file system, or in the same share of a server with the same name. Then
// both paths are opened, and must be the same folder, because a server can have another disk
// there. What it cannot see are two names of one server, a share that is mounted by NFS and by
// SMB, a cloud, and a pool such as mergerfs beside one of its disks. Where there is no table,
// nothing is known.
func (f *Folders) FindBackups(ctx context.Context, mounts []Mount, backups string) {
	if backups == "" {
		return
	}
	v, err := f.view(ctx)
	if err != nil {
		return
	}
	backups = f.real(ctx, v.table, backups)
	on, ok := v.at(backups)
	if !ok {
		return
	}
	rest, _ := within(on.path, backups)
	_, origin := originOf(on, rest)
	for i := range mounts {
		if mounts[i].State != Available {
			continue
		}
		below, _ := within(f.Root, mounts[i].Path)
		folder := path.Join(v.root, below)
		m, ok := v.at(folder)
		if !ok || !sameFiles(m, on) {
			continue
		}
		rest, _ := within(m.path, folder)
		_, start := originOf(m, rest)
		inside, ok := within(start, origin)
		if !ok || start == "" {
			continue
		}
		there := path.Join(folder, inside)
		if there == backups {
			continue // that is its own path
		}
		if top, _ := v.at(there); top.id != m.id {
			continue // something else is mounted there
		}
		if f.same(ctx, folder, inside, backups) {
			mounts[i].BackupsAt = path.Join(mounts[i].Path, inside)
		}
	}
}

// sameFiles says whether two mounts can show the same files: they are of one file system, or of
// one server. A share that is mounted twice, once to read and once to write, has two numbers.
func sameFiles(a, b mountPoint) bool {
	if a.device != "" && a.device == b.device {
		return true
	}
	server := serverOf(a)
	return server != "" && server == serverOf(b)
}

// serverOf returns the protocol and the name of the server of a share, or "".
func serverOf(m mountPoint) string {
	if kindOf(m.filesystem) != Network {
		return ""
	}
	if rest, ok := strings.CutPrefix(m.source, "//"); ok {
		server, _, _ := strings.Cut(rest, "/")
		return "smb " + strings.ToLower(server)
	}
	if server, _, ok := strings.Cut(m.source, ":/"); ok {
		return m.filesystem + " " + strings.ToLower(server)
	}
	return ""
}

// sameFolder opens a folder inside root, without following a link in it, and another one, and
// says whether they are the same. It compares the numbers that the file system or the server
// has given them, and not that of the mount, which can differ.
func sameFolder(root, rel, other string) (bool, error) {
	folder, err := openFolder(root, rel)
	if err != nil {
		return false, err
	}
	defer folder.Close()
	var a, b unix.Stat_t
	if err := unix.Fstat(int(folder.Fd()), &a); err != nil {
		return false, err
	}
	if err := unix.Stat(other, &b); err != nil {
		return false, err
	}
	return a.Ino == b.Ino && a.Ino != 0, nil
}

func (f *Folders) same(ctx context.Context, root, rel, other string) bool {
	same, err := guard.Within(ctx, &f.guard, "same "+path.Join(root, rel), answerLimit, func(context.Context) (bool, error) { return sameFolder(root, rel, other) })
	return err == nil && same
}
