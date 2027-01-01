package worktape

import (
	"context"
	"fmt"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/words"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// This file is about a tape with files that exist nowhere else. A power cut while something is added to it can take
// it away as a copy, with everything that was on it before. So a job does not add to it before the owner has agreed;
// see "Before something is added to the only copy" in docs/product.md. The answer is kept with the tape.

// Only is what a job that adds to a tape which it has not formatted itself needs for the question whether it may.
type Only struct {
	// StorageDir is the folder of the NAS.
	StorageDir string
	// Chain means that the job takes a snapshot, so a blank tape ends the chain of the one that it adds to.
	Chain bool
}

// mayAdd returns nil if the job may add to its tape, and otherwise the question for the owner. The job stops with it.
func (j *Job) mayAdd(ctx context.Context) (*job.Outcome, error) {
	known, err := j.Library.Tape(ctx, j.Own.Tape)
	if err != nil || known.AddingAgreedAt != nil {
		return nil, err
	}
	before := j.Run.Said()
	j.Run.Detail("Looking whether " + known.ID + " has files that exist nowhere else.")
	only, err := scan.OnlyOn(ctx, j.Catalog, j.Only.StorageDir, known.Row)
	if err != nil {
		return nil, err
	}
	if only.Files == 0 && !known.Unlisted {
		j.Run.Detail(before)
		return nil, nil
	}
	p := problem.New{
		Kind: problem.OnlyCopy, Tape: known.ID, Drive: j.Run.Drive().Info().Serial, Message: question(known.ID, only, known.Unlisted, j.Only.Chain, j.Adds),
		Facts: problem.OnlyCopyFacts{Files: only.Files, Bytes: only.Bytes, Unsure: only.Elsewhere, Unknown: known.Unlisted, Chain: j.Only.Chain, Adds: j.Adds},
	}
	return new(job.Stop(p.Message, 0).Opening(p)), nil
}

// question is the text of the problem.
func question(tape string, only catalog.OnlyOn, unknown, chain, adds bool) string {
	text := fmt.Sprintf("%s has %s, %s, that exist nowhere else.", tape, words.Count(only.Files, "file"), words.Size(only.Bytes))
	switch {
	case only.Files == 0:
		text = tape + " can have files that the catalog does not know, and nobody can say whether they exist anywhere else."
	case only.Files == 1:
		text = fmt.Sprintf("%s has 1 file, %s, that exists nowhere else.", tape, words.Size(only.Bytes))
	}
	if only.Files > 0 && only.Elsewhere > 0 {
		text += fmt.Sprintf(" The NAS or another tape should have %s of these, but that is not certain.", words.Count(only.Elsewhere, "file"))
	}
	if only.Files > 0 && unknown {
		text += " It can also have files that the catalog does not know."
	}
	text += " If the power is cut while the job adds to the tape, the tape can be lost as a copy, and its files come back only through tapeshelf, with a restore of hours."
	switch {
	case adds:
		text += " The job can add to it, or you cancel the job, and the tape goes on without the files that it lacks."
	case chain:
		text += " The job can add to it, or take a blank tape. Then " + tape + " gets nothing more, its chain ends, and the snapshot is a full copy."
	default:
		text += " The job can add to it, or go on with a blank tape. Then " + tape + " gets nothing more, and the room that is left on it stays empty."
	}
	return text + " Nobody is asked when another tape that counts has these files."
}

// Answered returns what the owner has answered to the question of Mount about the tape of a job, or "". With
// problem.Continue, the tape keeps in the transaction that nobody is asked about it again. Call it at the beginning
// of Step, because a kind gets an answer only once, and the other answers mean something else for other problems.
func Answered(ctx context.Context, q *gen.Queries, tx *library.Tx, run *job.Run, own *Own) (action string, err error) {
	a := run.Wait
	if !HasAnswer(run) {
		return "", nil
	}
	p, err := problem.Get(ctx, q, a.Problem)
	if err != nil || p.Kind != problem.OnlyCopy || p.Tape != own.Tape {
		return "", err
	}
	if a.Answer == problem.Continue {
		err = tx.AgreeToAdd(own.Tape)
	}
	return a.Answer, err
}

// HasAnswer says whether Answered has to look.
func HasAnswer(run *job.Run) bool {
	a := run.Wait
	return a != nil && a.Problem != 0 && (a.Answer == problem.Continue || a.Answer == problem.UseBlankTape)
}
