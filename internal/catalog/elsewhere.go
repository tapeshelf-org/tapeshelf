package catalog

import (
	"cmp"
	"slices"
)

// Elsewhere says where else the files on a tape exist. It does not matter whether the
// tape itself counts. A part of a file that is larger than a tape is a file here, and so
// is each version of a file.
type Elsewhere struct {
	Files Amount // on the tape
	// Each file is in one of these, in this order. The NAS has a file if it had the same
	// content at the last scan, at whatever path.
	OnNAS, OnTapes, Nowhere Amount
	// Tapes are the other tapes that count, with the files in OnTapes. If several have
	// the same file, it is here for the one that was made first.
	Tapes []FolderOnTape
	// Folders are those of the files in Nowhere, the one with the most files first.
	Folders []ElsewhereFolder
}

// ElsewhereFolder is a folder of the NAS, in which files were when they were written.
type ElsewhereFolder struct {
	Path string // below the storage folder
	Amount
}

// Elsewhere looks for the files of a tape on the NAS and on the other tapes.
func (t Tx) Elsewhere(tape int64) (Elsewhere, error) {
	var e Elsewhere
	rows, err := t.q.SumElsewhere(t.ctx, tape)
	if err != nil {
		return e, err
	}
	var dirs []int64
	for _, r := range rows { // by tape
		n := Amount{r.Files, r.Bytes}
		e.Files.Add(n)
		switch r.Found {
		case -1:
			e.OnNAS.Add(n)
		case 0:
			e.Nowhere.Add(n)
			dirs = append(dirs, r.OnlyIn)
		default:
			e.OnTapes.Add(n)
			e.Tapes = append(e.Tapes, FolderOnTape{Tape: r.Found, Amount: n})
		}
	}
	paths, err := folderPaths(t.ctx, t.q, dirs)
	if err != nil {
		return e, err
	}
	for _, r := range rows {
		if r.Found == 0 {
			e.Folders = append(e.Folders, ElsewhereFolder{paths[r.OnlyIn], Amount{r.Files, r.Bytes}})
		}
	}
	slices.SortFunc(e.Folders, func(a, b ElsewhereFolder) int {
		return cmp.Or(cmp.Compare(b.Files, a.Files), cmp.Compare(a.Path, b.Path))
	})
	return e, nil
}

// NowhereElse is a file of Elsewhere.Nowhere.
type NowhereElse struct {
	Path string // below the storage folder, as it was when the file was written
	Size int64
}

// NowhereElse returns the files that only this tape has, by their path.
func (t Tx) NowhereElse(tape int64) ([]NowhereElse, error) {
	rows, err := t.q.ListNowhereElse(t.ctx, tape)
	if err != nil {
		return nil, err
	}
	files := make([]NowhereElse, 0, len(rows))
	for part := range slices.Chunk(rows, 1000) {
		ids := make([]int64, len(part))
		for i, r := range part {
			ids[i] = r.FileID
		}
		paths, err := filePaths(t.ctx, t.q, ids)
		if err != nil {
			return nil, err
		}
		for _, r := range part {
			files = append(files, NowhereElse{paths[r.FileID], r.Length})
		}
	}
	slices.SortFunc(files, func(a, b NowhereElse) int { return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Size, b.Size)) })
	return files, nil
}
