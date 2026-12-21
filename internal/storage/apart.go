package storage

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
)

// Apart returns an error if the data folder or the staging folder is not apart from the
// storage folder: if it is the same folder, is inside it, or has it or a part of it inside.
// tapeshelf writes and deletes files in its own folders, and changes nothing in the storage
// folder but what it restores; a scan would also see its files there.
//
// It compares the paths without links. On Linux it also compares where each folder comes from,
// because in a container /staging can be a folder of the same disk of which /storage/photos
// shows a part, although the paths differ. What it cannot tell, such as a share that is mounted
// twice by different means, passes.
func (f *Folders) Apart(ctx context.Context) error {
	t, err := f.table()
	if err != nil {
		t = nil // only the paths are compared then
	}
	storage := f.places(ctx, t, f.Root)
	var problems []error
	for _, own := range []struct{ name, path string }{{"data", f.Data}, {"staging", f.Staging}} {
		if own.path == "" {
			continue
		}
		if why := entangled(own.name, own.path, f.places(ctx, t, own.path), f.Root, storage); why != "" {
			problems = append(problems, errors.New(why))
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("%w; tapeshelf writes and deletes files in its own folders, and never changes the storage folder", errors.Join(problems...))
	}
	return nil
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

// entangled says how a folder of tapeshelf's own and the storage folder overlap, or returns "".
func entangled(name, configured string, own []shown, storageFolder string, storage []shown) string {
	mine, theirs := "the "+name+" folder "+configured, "the storage folder "+storageFolder
	links := ""
	if own[0].path != configured || storage[0].path != storageFolder {
		links = " (without links, " + own[0].path + " and " + storage[0].path + ")"
	}
	if own[0].path == storage[0].path {
		return mine + " is " + theirs + links
	}
	if _, inside := within(storage[0].path, own[0].path); inside {
		return mine + " is inside " + theirs + links
	}
	if _, inside := within(own[0].path, storage[0].path); inside {
		return theirs + " is inside " + mine + links
	}
	// The paths are those of this computer, except for the first ones, which are as configured.
	for i, a := range own {
		here, where := a.path, a.path+" in "+mine
		if i == 0 {
			here, where = configured, mine
		}
		for j, b := range storage {
			if a.device == "" || a.device != b.device {
				continue
			}
			there := b.path
			if j == 0 {
				there = storageFolder
			}
			if rest, inside := within(b.origin, a.origin); inside {
				return where + " is also at " + path.Join(there, rest) + ", in " + theirs
			}
			if rest, inside := within(a.origin, b.origin); inside {
				return there + " in " + theirs + " is also at " + path.Join(here, rest) + ", in " + mine
			}
		}
	}
	return ""
}
