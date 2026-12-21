package storage

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
)

// The reasons why folders must be apart, each after the folders that overlap for it.
const (
	whyStorage = "tapeshelf writes and deletes files in its own folders, and never changes the storage folder"
	whyOwn     = "the data folder has the catalog, and the staging folder only what is on its way to a tape, which tapeshelf deletes"
	whyBackup  = "a backup must not be lost together with the catalog, nor lie among what tapeshelf deletes in the staging folder"
)

// Apart returns an error if the data folder, the staging folder and the storage folder are not
// apart from one another: if two are the same folder, or one is inside another. tapeshelf
// writes and deletes files in its own folders, and changes nothing in the storage folder but
// what it restores; a scan would also see its files there. The staging folder has only what is
// on its way to a tape, and a job deletes it there, so the catalog must not be among it.
//
// It compares the paths without links. On Linux it also compares where each folder comes from,
// because in a container /staging can be a folder of the same disk of which /storage/photos
// shows a part, although the paths differ. What it cannot tell, such as a share that is mounted
// twice by different means, passes.
func (f *Folders) Apart(ctx context.Context) error {
	t := f.knownTable()
	storage := f.named(ctx, t, "storage", f.Root)
	var own []named
	for _, o := range []struct{ name, path string }{{"data", f.Data}, {"staging", f.Staging}} {
		if o.path != "" {
			own = append(own, f.named(ctx, t, o.name, o.path))
		}
	}
	var inStorage, together []error
	for _, o := range own {
		if why := entangled(o, storage); why != "" {
			inStorage = append(inStorage, errors.New(why))
		}
	}
	if len(own) == 2 {
		if why := entangled(own[0], own[1]); why != "" {
			together = append(together, errors.New(why))
		}
	}
	return because(because(nil, inStorage, whyStorage), together, whyOwn)
}

// BackupApart returns an error if the folder for the backups of the catalog is not apart from
// the data folder and the staging folder, compared as Apart does. It may be in the storage
// folder, and usually is.
func (f *Folders) BackupApart(ctx context.Context, backups string) error {
	if backups == "" {
		return nil
	}
	t := f.knownTable()
	backup := f.named(ctx, t, "backup", backups)
	var problems []error
	for _, o := range []struct{ name, path string }{{"data", f.Data}, {"staging", f.Staging}} {
		if o.path == "" {
			continue
		}
		if why := entangled(backup, f.named(ctx, t, o.name, o.path)); why != "" {
			problems = append(problems, errors.New(why))
		}
	}
	return because(nil, problems, whyBackup)
}

// because adds problems with their reason to err.
func because(err error, problems []error, reason string) error {
	if len(problems) == 0 {
		return err
	}
	return errors.Join(err, fmt.Errorf("%w; %s", errors.Join(problems...), reason))
}

// knownTable returns the mounts, or nil where there is no table; only the paths are compared then.
func (f *Folders) knownTable() table {
	t, err := f.table()
	if err != nil {
		return nil
	}
	return t
}

// named is a folder that is compared with others.
type named struct {
	name, configured string // such as "data" and the path as configured
	places           []shown
}

func (f *Folders) named(ctx context.Context, t table, name, configured string) named {
	return named{name, configured, f.places(ctx, t, configured)}
}

// shown is a folder as this computer shows it, and as its file system has it.
type shown struct {
	path string // without links
	// device and origin are the file system and the folder in it, or "" if that is unknown.
	device, origin string
}

// places returns a folder and everything that is mounted below it.
func (f *Folders) places(ctx context.Context, t table, folder string) []shown {
	real := f.real(ctx, t, folder)
	list := []shown{{path: real}}
	if m, ok := t.at(real); ok {
		rest, _ := within(m.path, real)
		list[0].device, list[0].origin = originOf(m, rest)
	}
	for _, m := range t.below(real) {
		if m.path != real {
			device, origin := originOf(m, "")
			list = append(list, shown{path: m.path, device: device, origin: origin})
		}
	}
	return list
}

// real returns a path without links. Of a path that does not exist, the part that exists is
// resolved.
func (f *Folders) real(ctx context.Context, t table, p string) string {
	resolved, err := f.withoutLinks(ctx, t, p)
	switch {
	case err == nil:
		return resolved
	case errors.Is(err, fs.ErrNotExist) && p != "/" && p != ".":
		return path.Join(f.real(ctx, t, path.Dir(p)), path.Base(p))
	}
	return p // it does not answer, so it is taken as it is
}

// originOf returns the file system of a mount and the folder in it of a path below the mount,
// or "" for both if that is unknown. A share is known by the folder of its server, because
// mounts of the same server can share the number of their file system, and each has the root
// "/" then.
func originOf(m mountPoint, rest string) (device, origin string) {
	base := m.root
	switch {
	case kindOf(m.filesystem) == Local:
	case strings.HasPrefix(m.source, "//"): // //server/share/folder
		_, share, _ := strings.Cut(m.source[2:], "/")
		base = path.Join("/", share, m.root)
	case strings.Contains(m.source, ":/"): // server:/folder
		_, folder, _ := strings.Cut(m.source, ":/")
		base = path.Join("/", folder, m.root)
	default:
		return "", ""
	}
	if m.device == "" { // only where there is no table; the paths are compared anyway
		return "", ""
	}
	return m.device, path.Join(base, rest)
}

// entangled says how two folders overlap, or returns "".
func entangled(a, b named) string {
	mine, theirs := "the "+a.name+" folder "+a.configured, "the "+b.name+" folder "+b.configured
	own, other := a.places, b.places
	links := ""
	if own[0].path != a.configured || other[0].path != b.configured {
		links = " (without links, " + own[0].path + " and " + other[0].path + ")"
	}
	if own[0].path == other[0].path {
		return mine + " is " + theirs + links
	}
	if _, inside := within(other[0].path, own[0].path); inside {
		return mine + " is inside " + theirs + links
	}
	if _, inside := within(own[0].path, other[0].path); inside {
		return theirs + " is inside " + mine + links
	}
	// The paths are those of this computer, except for the first ones, which are as configured.
	for i, x := range own {
		here, where := x.path, x.path+" in "+mine
		if i == 0 {
			here, where = a.configured, mine
		}
		for j, y := range other {
			if x.device == "" || x.device != y.device {
				continue
			}
			there := y.path
			if j == 0 {
				there = b.configured
			}
			if rest, inside := within(y.origin, x.origin); inside {
				return where + " is also at " + path.Join(there, rest) + ", in " + theirs
			}
			if rest, inside := within(x.origin, y.origin); inside {
				if j > 0 {
					theirs = there + " in " + theirs
				}
				return theirs + " is also at " + path.Join(here, rest) + ", in " + mine
			}
		}
	}
	return ""
}
