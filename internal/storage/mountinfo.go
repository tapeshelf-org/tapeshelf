package storage

import (
	"fmt"
	"io"
	"path"
	"slices"
	"strconv"
	"strings"
)

// mountPoint is one line of /proc/self/mountinfo, see proc_pid_mountinfo(5).
type mountPoint struct {
	id, parent int
	// root is the folder of the file system that is mounted. It is "/" unless it is
	// a bind mount of a folder or a subvolume of btrfs.
	root       string
	path       string // where it is mounted
	readOnly   bool
	filesystem string // such as nfs4 or fuse.rclone
	source     string // such as 192.168.1.20:/Games or /dev/sda1
	subvolume  string // only for btrfs
	// device is the number of the file system, such as 8:1. Two mounts with the same one show
	// parts of the same file system, whatever their paths are.
	device string
}

// table has everything that is mounted.
type table []mountPoint

func parseMountinfo(r io.Reader) (table, error) {
	content, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	var t table
	for line := range strings.Lines(string(content)) {
		m, err := parseMount(strings.TrimSuffix(line, "\n"))
		if err != nil {
			return nil, fmt.Errorf("mountinfo: %w in the line %q", err, line)
		}
		t = append(t, m)
	}
	return t, nil
}

// parseMount reads a line such as
//
//	36 35 98:0 /projects /storage/projects ro,noatime shared:1 master:2 - btrfs /dev/sda1 rw,subvol=/projects
//
// where any number of optional fields comes before the hyphen.
func parseMount(line string) (m mountPoint, err error) {
	// Spaces inside a field are escaped, and the source can be empty, so one space
	// always separates two fields.
	fields := strings.Split(line, " ")
	if len(fields) < 6 {
		return m, fmt.Errorf("%d fields", len(fields))
	}
	hyphen := slices.Index(fields[6:], "-") + 6
	if hyphen < 6 || len(fields) < hyphen+4 {
		return m, fmt.Errorf("no file system")
	}
	if m.id, err = strconv.Atoi(fields[0]); err != nil {
		return m, err
	}
	if m.parent, err = strconv.Atoi(fields[1]); err != nil {
		return m, err
	}
	options := fields[hyphen+3]
	m.device, m.root, m.path = fields[2], unescape(fields[3]), unescape(fields[4])
	m.filesystem, m.source = unescape(fields[hyphen+1]), withoutPassword(unescape(fields[hyphen+2]))
	// The first options belong to this mount, the others to the file system. It can
	// be written to only if both allow it.
	m.readOnly = isReadOnly(fields[5]) || isReadOnly(options)
	if m.filesystem == "btrfs" {
		// It is the last option, and its name can have commas.
		if _, name, ok := strings.Cut(options, ",subvol="); ok {
			m.subvolume = unescape(name)
		}
	}
	return m, nil
}

func isReadOnly(options string) bool { return slices.Contains(strings.Split(options, ","), "ro") }

// unescape replaces the octal numbers that the kernel writes for spaces, tabs,
// line breaks and backslashes, such as \040.
func unescape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// withoutPassword removes the password from a source such as
// ftp://user:password@host/, which some FUSE programs show.
func withoutPassword(source string) string {
	scheme, rest, isURL := strings.Cut(source, "://")
	if !isURL {
		return source
	}
	host, _, _ := strings.Cut(rest, "/")
	at := strings.LastIndexByte(host, '@')
	user, _, hasPassword := strings.Cut(host[:max(at, 0)], ":")
	if !hasPassword {
		return source
	}
	return scheme + "://" + user + rest[at:]
}

// at returns the mount on which a path is. The path must be absolute and without
// symbolic links. It follows the path as the kernel does, because a later mount can
// hide others: those at the same place, and those below it.
func (t table) at(p string) (mountPoint, bool) {
	type place struct {
		parent int
		path   string
	}
	mounted := map[place]mountPoint{}
	ids := map[int]bool{}
	for _, m := range t {
		ids[m.id] = true
		mounted[place{m.parent, m.path}] = m
	}
	var current mountPoint
	found := false
	for _, m := range t {
		if m.path == "/" && (!ids[m.parent] || m.parent == m.id) {
			current, found = m, true
		}
	}
	if !found {
		return current, false
	}
	for _, step := range steps(p) {
		// Several can be on top of each other at the same place. A table with a
		// circle is impossible, but must not hang the program.
		for range t {
			above, ok := mounted[place{current.id, step}]
			if !ok || above.id == current.id {
				break
			}
			current = above
		}
	}
	return current, true
}

// steps returns "/", "/a" and "/a/b" for "/a/b".
func steps(p string) []string {
	list := []string{p}
	for p != "/" && p != "." {
		p = path.Dir(p)
		list = append(list, p)
	}
	slices.Reverse(list)
	return list
}

// below returns what is mounted at a folder and below it, without what is hidden,
// in the order of the paths.
func (t table) below(folder string) []mountPoint {
	var list []mountPoint
	for _, m := range t {
		if _, inside := within(folder, m.path); !inside {
			continue
		}
		if visible, ok := t.at(m.path); ok && visible.id == m.id {
			list = append(list, m)
		}
	}
	slices.SortFunc(list, func(a, b mountPoint) int { return strings.Compare(a.path, b.path) })
	return list
}

// within returns a path relative to a folder, "" for the folder itself, and
// whether it is in there. Both must be clean.
func within(folder, p string) (rest string, inside bool) {
	if p == folder {
		return "", true
	}
	return strings.CutPrefix(p, strings.TrimSuffix(folder, "/")+"/")
}

// Kind says where the files of a mount really come from.
type Kind string

const (
	Network Kind = "network"
	Local   Kind = "local"
	Cloud   Kind = "cloud"
)

// kinds has the file systems that are not local. Everything else is, also FUSE
// programs that combine disks, such as mergerfs and the user shares of Unraid.
var kinds = map[string]Kind{
	"nfs": Network, "nfs4": Network, "cifs": Network, "smb3": Network, "smbfs": Network,
	"afs": Network, "ceph": Network, "lustre": Network, "glusterfs": Network,
	"fuse.sshfs": Network, "fuse.smbnetfs": Network, "fuse.glusterfs": Network, "fuse.ceph": Network,
	"fuse.ceph-fuse": Network, "fuse.mfs": Network, "fuse.curlftpfs": Network,
	// A share that is mounted when somebody opens it.
	"autofs": Network,

	"fuse.rclone": Cloud, "fuse.s3fs": Cloud, "fuse.gcsfuse": Cloud, "fuse.goofys": Cloud,
	"fuse.google-drive-ocamlfuse": Cloud, "fuse.onedriver": Cloud, "fuse.juicefs": Cloud, "fuse.blobfuse2": Cloud,
}

func kindOf(filesystem string) Kind {
	if kind, ok := kinds[filesystem]; ok {
		return kind
	}
	return Local
}

// freezeOf returns the file system that can make a snapshot of itself, so that
// nothing changes while a tape is written, or "".
func freezeOf(filesystem string) string {
	if filesystem == "btrfs" || filesystem == "zfs" {
		return filesystem
	}
	return ""
}
