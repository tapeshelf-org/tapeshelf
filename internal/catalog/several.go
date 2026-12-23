package catalog

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// OneOfSeveral is a single file on a tape, or a part of one, whose path has had several contents.
type OneOfSeveral struct {
	Tape int64 // that has it, or lacks it
	// Lacks means that the tape is known to lack it, or that a job still looks for it. Then the rest is as an
	// older tape has it.
	Lacks bool
	Recorded
	Path string // under which it was written
	// N is the number of the version. If the file was the same again later, it is that of the last time, as in
	// the manifest of a tape.
	N int64
	// Part says that it is only a part of the file, which begins at PartOffset.
	Part       bool
	PartOffset int64
	content    int64
}

// ContentOnTape is what a tape has of a content.
type ContentOnTape struct{ content, offset, size int64 }

// Content is the same for two of them that have the same content.
func (o OneOfSeveral) Content() ContentOnTape { return ContentOnTape{o.content, o.PartOffset, o.Size} }

// SeveralVersions returns what some tapes have or lack of the files of which there were several versions. Files
// in packs are left out, because a pack has another name than any file. It looks at every file of these tapes.
func (c *Catalog) SeveralVersions(ctx context.Context, tapes ...int64) ([]OneOfSeveral, error) {
	return In(ctx, c.store.Read()).severalVersions(tapes)
}

func (t Tx) severalVersions(tapes []int64) ([]OneOfSeveral, error) {
	list, err := json.Marshal(slices.Concat([]int64{}, tapes))
	if err != nil {
		return nil, err
	}
	rows, err := t.q.ListSeveralVersions(t.ctx, string(list))
	if err != nil {
		return nil, err
	}
	all := make([]OneOfSeveral, 0, len(rows))
	for some := range slices.Chunk(rows, recordedPage) {
		ids := make([]int64, len(some))
		for i, r := range some {
			ids[i] = value(r.TapeFile.FileID)
		}
		paths, err := filePaths(t.ctx, t.q, ids)
		if err != nil {
			return nil, err
		}
		for i, r := range some {
			all = append(all, oneOfSeveral(r, paths[ids[i]]))
		}
	}
	return all, nil
}

func oneOfSeveral(r gen.ListSeveralVersionsRow, path string) OneOfSeveral {
	return OneOfSeveral{
		Tape: r.OnTape, Lacks: r.Lacks != 0, Recorded: toRecorded(r.TapeFile), Path: path, N: r.N,
		Part: r.TapeFile.Size < r.Whole, PartOffset: r.TapeFile.PartOffset, content: value(r.TapeFile.ContentID),
	}
}
