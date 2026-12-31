package relay

import (
	"cmp"
	"context"
	"fmt"
	"path"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file is for a new tape that gets the files of several old ones. The job goes through Straight
// or a Folder once for each old tape, and what came before stays on the new one. What an old tape
// cannot give does not end the job, because it looks elsewhere afterwards.
//
// Two old tapes can have the same name: an older and a newer version of a file, or the first pack of a
// folder. The second one gets the name that a write job would give it, such as
// _tapeshelf/versions/2/a/b. It is chosen once, before anything of the old tape is written, and the
// checkpoint has it. So after an interruption the job finds the same files again. An older version can come
// after a newer one; see versions.go.

// Joining is what Work needs besides for such a tape.
type Joining struct {
	// All are the old tapes in a sentence, such as "T001 and T002".
	All string
	// Only is the generation of the new tape.
	Only tape.Generation
	// Open means that the tape is not closed in the end, because more is going to be added to it.
	Open bool
	// Rest says what becomes of the files if the new tape turns out to be of no use.
	Rest string
	// Later are the numbers of the old tapes that come after this one.
	Later []string
	// Manifests are those of the old tapes.
	Manifests ontape.Manifests
}

// all is what the new tape gets, for a sentence.
func (w *Work) all() string {
	if w.Joins != nil {
		return w.Joins.All
	}
	return w.From
}

// unfit says why a drive or a blank tape is not the right one, or is "".
func (w *Work) unfit(drive tape.Generation, in *tape.Tape) string {
	switch {
	case w.Joins == nil:
	case in == nil && !drive.Writes(w.Joins.Only):
		return fmt.Sprintf("The new tape is of the generation %s, which this drive cannot write.", w.Joins.Only.Printed())
	case in != nil && in.Generation != w.Joins.Only:
		return fmt.Sprintf("This is an %s tape, and the collection moves to %s.", in.Generation.Printed(), w.Joins.Only.Printed())
	}
	return ""
}

// named returns the name on the new tape for a file of the old one.
func (w *Work) named(name string) string { return cmp.Or(w.State.Names[name], name) }

// naming chooses the names for many files before the first of them is written.
type naming struct {
	*ontape.Names
	chosen map[string]bool
}

// namesOn returns the names for more files on a volume. Two versions of a file can come together, and the
// second one must not get the name of the first one, although that is not on the volume yet.
func namesOn(ctx context.Context, v view) (naming, error) {
	chosen := map[string]bool{}
	names, err := ontape.NamesAfter(ctx, withChosen{v, chosen})
	return naming{names, chosen}, err
}

// File is that of ontape.Names.
func (n naming) File(file string) string {
	name := n.Names.File(file)
	n.chosen[name] = true
	return name
}

// After is that of ontape.Names.
func (n naming) After(file string, number int) (name string, next int) {
	name, next = n.Names.After(file, number)
	n.chosen[name] = true
	return name, next
}

// view is what names depend on: a volume, or a folder that goes on one.
type view interface {
	Stat(name string) (tape.File, error)
	List(context.Context) ([]tape.File, error)
}

// withChosen is a volume on which every chosen name is in use.
type withChosen struct {
	view
	chosen map[string]bool
}

// Stat implements view.
func (v withChosen) Stat(name string) (tape.File, error) {
	if v.chosen[name] {
		return tape.File{Path: name}, nil
	}
	return v.view.Stat(name)
}

// nameAll chooses the names for everything on the old tape.
func (w *Work) nameAll(ctx context.Context, v tape.Volume, files []tape.File) error {
	files = slices.DeleteFunc(slices.Clone(files), func(f tape.File) bool { return ontape.Own(f.Path) })
	// In the order in which they were written, for those of which the catalog does not know the age.
	slices.SortFunc(files, func(a, b tape.File) int {
		return cmp.Or(cmp.Compare(a.Position.Partition, b.Position.Partition), cmp.Compare(a.Position.Block, b.Position.Block), cmp.Compare(a.Path, b.Path))
	})
	k, err := w.versions(ctx)
	if err != nil {
		return err
	}
	all := make([]unnamed, len(files))
	for i, f := range files {
		all[i] = unnamed{path: ontape.Original(f.Path), empty: f.Size == 0}
		if id, ok := k.on[k.old][placeOn(f)]; ok {
			all[i].ids = []int64{id}
		}
	}
	names, err := w.namesFor(ctx, v, k, all, true)
	if err != nil {
		return err
	}
	w.State.Names = map[string]string{}
	for i, f := range files {
		if names[i] != f.Path {
			w.State.Names[f.Path] = names[i]
		}
	}
	w.State.Named = true
	return w.Save(nil)
}

// NextTape ends the work with an old tape: everything that came from it is on the new one and in the
// catalog. The caller stores the checkpoint.
func (w *Work) NextTape() {
	// What the folder has had is not there any more, so the check compares with the catalog.
	w.State.Direct, w.State.Named, w.State.Names, w.State.Files = true, false, nil, 0
}

// left says which files on the new tape are of the old tape and came before an interruption, so
// that nobody needs them in this place: they come again. Everything on this tape is from the job. But if
// somebody else has written something there, it stays.
func (w *Work) left(ctx context.Context, names []string) (map[string]bool, error) {
	left := map[string]bool{}
	if w.Joins == nil {
		return left, nil
	}
	// The others by the path that the catalog has for them, and the parts of large files by that of the file.
	whole, parts := map[string][]string{}, map[string][]string{}
	for _, name := range names {
		was := ontape.Original(name)
		if pack.IsName(path.Base(was)) {
			left[name] = true
			continue
		}
		whole[was] = append(whole[was], name)
		if file, _, part := ontape.CutPart(was); part {
			parts[file] = append(parts[file], name)
		}
	}
	if len(whole) == 0 {
		return left, nil
	}
	from, err := w.Library.Tape(ctx, w.From)
	if err != nil {
		return nil, StoreError{err}
	}
	for after := (catalog.Recorded{}); len(left) < len(names); {
		page, err := w.Catalog.ToCheck(ctx, from.Row, after, atOnce)
		if err != nil {
			return nil, StoreError{err}
		}
		if len(page) == 0 {
			break
		}
		for _, f := range page {
			after = f.Recorded
			for _, name := range whole[f.Path] {
				left[name] = true
			}
			if f.Part() {
				for _, name := range parts[f.Path] {
					left[name] = true
				}
			}
		}
	}
	return left, nil
}
