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
// checkpoint has it. So after an interruption the job finds the same files again.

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
func namesOn(ctx context.Context, v tape.Volume) (naming, error) {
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

// withChosen is a volume on which every chosen name is in use.
type withChosen struct {
	tape.Volume
	chosen map[string]bool
}

// Stat implements tape.Volume.
func (v withChosen) Stat(name string) (tape.File, error) {
	if v.chosen[name] {
		return tape.File{Path: name}, nil
	}
	return v.Volume.Stat(name)
}

// joined returns the function that names the files in the folder. An empty file that the new tape has
// already stays that one, because the catalog has an empty file only once for each path on a tape.
func (w *Work) joined(ctx context.Context, v volume, names naming) (func(*File) string, error) {
	empty, err := empties(ctx, v)
	return func(f *File) string { return namedAfter(names, empty, f.Name, f.Size) }, err
}

type volume interface {
	List(context.Context) ([]tape.File, error)
}

// empties returns the names of the empty files on a volume by their original paths.
func empties(ctx context.Context, v volume) (map[string]string, error) {
	files, err := v.List(ctx)
	if err != nil {
		return nil, err
	}
	empty := map[string]string{}
	for _, f := range files {
		if f.Size == 0 && !ontape.Own(f.Path) {
			empty[ontape.Original(f.Path)] = f.Path
		}
	}
	return empty, nil
}

func namedAfter(names naming, empty map[string]string, name string, size int64) string {
	if size > 0 {
		return nextName(names, name)
	}
	was := ontape.Original(name)
	if empty[was] == "" {
		empty[was] = names.File(was)
	}
	return empty[was]
}

// nameAll chooses the names for everything on the old tape.
func (w *Work) nameAll(ctx context.Context, v tape.Volume, files []tape.File) error {
	names, err := namesOn(ctx, v)
	if err != nil {
		return err
	}
	empty, err := empties(ctx, v)
	if err != nil {
		return err
	}
	files = slices.DeleteFunc(slices.Clone(files), func(f tape.File) bool { return ontape.Own(f.Path) })
	// In the order in which they were written, so that the number of a newer version is larger.
	slices.SortFunc(files, func(a, b tape.File) int {
		return cmp.Or(cmp.Compare(a.Position.Partition, b.Position.Partition), cmp.Compare(a.Position.Block, b.Position.Block), cmp.Compare(a.Path, b.Path))
	})
	w.State.Names = map[string]string{}
	for _, f := range files {
		if name := namedAfter(names, empty, f.Path, f.Size); name != f.Path {
			w.State.Names[f.Path] = name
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

// left says whether a file on the new tape is one of the old tape that came before an interruption, so
// that nobody needs it in this place: it comes again. Everything on this tape is from the job. But if
// somebody else has written something there, it stays.
func (w *Work) left(ctx context.Context, name string) bool {
	if w.Joins == nil {
		return false
	}
	was := ontape.Original(name)
	if pack.IsName(path.Base(was)) {
		return true
	}
	from, err := w.Library.Tape(ctx, w.From)
	if err != nil {
		return false
	}
	for after := (catalog.Recorded{}); ; {
		page, err := w.Catalog.ToCheck(ctx, from.Row, after, atOnce)
		if err != nil || len(page) == 0 {
			return false
		}
		for _, f := range page {
			if after = f.Recorded; f.Path == was {
				return true
			}
			if file, _, part := ontape.CutPart(was); part && f.Part() && file == f.Path {
				return true
			}
		}
	}
}
