package recovery

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Folder is the folder in the data folder where everything is that was read from tapes. It is
// gone when the setup has ended.
const Folder = "recovery"

const (
	tapesFolder   = "tapes"         // a folder for each tape, see collected
	unfinished    = ".part"         // the end of the name of one that is not complete
	newerList     = ".list"         // the end of the name of a second one of the same tape; see keep
	prepareFolder = "prepared"      // the catalog that takes the place of the one in use
	preparedFile  = "prepared.json" // a prepared; it is written when the catalog is complete
	withoutFile   = "without.json"  // the tapes that were left out, by UUID
	collectedFile = "tape.json"
)

// collected is what a tape has said, in a folder of its own: the list of its files as
// ontape.Folder.Keep writes it, and of the newest tape also the copy of the catalog.
type collected struct {
	dir string

	Info ontape.Info
	// Cartridge and Usage are not in the description.
	Cartridge string
	Usage     tape.Usage
	// Partly means that the end of the list of files cannot be read, or that something in it contradicts
	// the catalog.
	Partly bool
	// NoEnd means that the tape has no end of data, so everything here is as of its last proper unmount.
	NoEnd bool `json:",omitempty"`
	// Interrupted means that nothing shows that the tape was unmounted properly, and Closed that it was so and was
	// closed in the catalog before its files were added. Then it stays closed, because a check can have closed it
	// for that; see library.Tx.CloseForGood.
	Interrupted, Closed bool `json:",omitempty"`
	// Unlisted counts the files on the tape that are not in its list, and Last is where the last of them are:
	// what tells whether a catalog knows of them. See unlisted.go.
	Unlisted int             `json:",omitempty"`
	Last     []tape.Position `json:",omitempty"`
	// Files and Bytes are how much the tape has in the folder of tapeshelf.
	Files int
	Bytes int64

	// Copy is nil if the tape has no copy of the catalog that can be used, and then the others
	// are empty too.
	Copy *Copy
	// Library is the name of the library in that catalog, catalog_backup.owner, and Names are the other names
	// that the library has had. Knows has every tape of that catalog, its number by its UUID. It is nil if an
	// earlier version of tapeshelf has read the tape. See library.go.
	Library string
	Names   []string          `json:",omitempty"`
	Knows   map[string]string `json:",omitempty"`
	// Open are the tapes to which that catalog adds files, and Incomplete those of which it
	// knows that something is missing, by UUID.
	Open, Incomplete []string
}

func (c *collected) found() Found {
	return Found{
		Kind: FoundRead, Tape: c.Info.Tape, Name: c.Info.VolumeName, Barcode: c.Info.Barcode, WrittenAt: c.Info.WrittenAt,
		Files: c.Files, Bytes: c.Bytes, Copy: c.Copy,
	}
}

func (r *Recovery) path(names ...string) string { return in(r.DataDir, names...) }

func in(dataDir string, names ...string) string {
	return filepath.Join(append([]string{dataDir, Folder}, names...)...)
}

// nameOf returns the name of the folder for a tape. What a tape gives as its UUID can be any
// text.
func nameOf(uuid string) string {
	sum := sha256.Sum256([]byte(uuid))
	return hex.EncodeToString(sum[:16])
}

// collected returns the tapes that were read, the one that was written last first. It is the
// same order whatever the order of reading was.
func (r *Recovery) collected() ([]*collected, error) { return collectedIn(r.DataDir) }

func collectedIn(dataDir string) ([]*collected, error) {
	dirs, err := os.ReadDir(in(dataDir, tapesFolder))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var all []*collected
	for _, d := range dirs {
		if strings.HasSuffix(d.Name(), unfinished) {
			continue
		}
		c := &collected{dir: in(dataDir, tapesFolder, d.Name())}
		if err := readJSON(filepath.Join(c.dir, collectedFile), c); err != nil {
			return nil, err
		}
		all = append(all, c)
	}
	slices.SortFunc(all, func(a, b *collected) int {
		if n := b.Info.WrittenAt.Compare(a.Info.WrittenAt); n != 0 {
			return n
		}
		return strings.Compare(a.Info.VolumeUUID, b.Info.VolumeUUID)
	})
	return all, err
}

// newest returns the one with the newest copy of the catalog, or nil.
func newest(all []*collected) *collected {
	i := slices.IndexFunc(all, func(c *collected) bool { return c.Copy != nil })
	if i < 0 {
		return nil
	}
	return all[i]
}

// keep gives a folder that is complete its name, and deletes the copies of the catalog that
// nobody needs any more, because there is a newer one. A tape that was read before is replaced.
//
// If it has had a copy of the catalog that cannot be read any more, that reading stays. The new
// one is kept beside it if something was written to the tape in between, and is like the list of
// another tape then: its files are added to the catalog.
func (r *Recovery) keep(c *collected) error {
	if err := writeJSON(filepath.Join(c.dir, collectedFile), c); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	to := r.path(tapesFolder, nameOf(c.Info.VolumeUUID))
	var before collected
	err := readJSON(filepath.Join(to, collectedFile), &before)
	beside := to + newerList
	if err == nil && before.Copy != nil && c.Copy == nil {
		if !c.Info.WrittenAt.After(before.Info.WrittenAt) {
			return os.RemoveAll(c.dir)
		}
		to = beside
	}
	if err := errors.Join(os.RemoveAll(to), os.Rename(c.dir, to), syncDir(filepath.Dir(to))); err != nil {
		return err
	}
	if to != beside { // only now, so that a power cut loses neither
		if err := os.RemoveAll(beside); err != nil {
			return err
		}
	}
	c.dir = to
	without, err := r.without()
	if err != nil {
		return err
	}
	if _, ok := without[c.Info.VolumeUUID]; ok {
		delete(without, c.Info.VolumeUUID)
		if err := writeJSON(r.path(withoutFile), without); err != nil {
			return err
		}
	}
	all, err := r.collected()
	if err != nil {
		return err
	}
	best := newest(all)
	for _, one := range all {
		if one != best {
			if err := os.Remove(filepath.Join(one.dir, store.FileName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

// without returns the tapes that were left out, by UUID.
func (r *Recovery) without() (map[string]Has, error) { return withoutIn(r.DataDir) }

func withoutIn(dataDir string) (map[string]Has, error) {
	all := map[string]Has{}
	err := readJSON(in(dataDir, withoutFile), &all)
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	return all, err
}

// goWithout records that a tape is left out.
func (r *Recovery) goWithout(uuid string, why Has) error {
	all, err := r.without()
	if err != nil {
		return err
	}
	all[uuid] = why
	return errors.Join(os.MkdirAll(r.path(), 0o700), writeJSON(r.path(withoutFile), all))
}

func (r *Recovery) removeAll() error { return os.RemoveAll(r.path()) }

// tidy deletes what an interrupted job has left.
func tidy(dataDir string) error {
	folder := in(dataDir, tapesFolder)
	entries, err := os.ReadDir(folder) // no pattern: the name of the data folder can have a character of one
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), unfinished) {
			err = errors.Join(err, os.RemoveAll(filepath.Join(folder, e.Name())))
		}
	}
	return err
}

func readJSON(path string, v any) error {
	content, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(content, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// writeJSON replaces a file in one step, and it is on the disk then.
func writeJSON(path string, v any) error {
	content, err := json.MarshalIndent(v, "", "\t")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path+unfinished, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(content)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return errors.Join(os.Rename(path+unfinished, path), syncDir(filepath.Dir(path)))
}

func syncDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
