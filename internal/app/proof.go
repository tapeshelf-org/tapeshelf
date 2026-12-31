package app

import (
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/restoring"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/selftest"
)

// Proof is what a job has done to be sure that what it wrote is right.
type Proof int

const (
	// NoProof is also for the jobs that write no files, such as the check of a tape.
	NoProof Proof = iota
	// ReadBack means that everything that was written was read again and compared.
	ReadBack
	// ComparedOnTheWay means that each file was compared with its checksum while it was read from
	// the tape. Nobody has read again what is on the NAS now.
	ComparedOnTheWay
)

// proofs has the kinds that prove something with their step verify. A kind that is not here claims
// nothing, also if it has a step with this name.
var proofs = map[string]Proof{
	collection.WriteJob: ReadBack, collection.SnapshotJob: ReadBack, collection.SnapshotCopyJob: ReadBack,
	copying.Name: ReadBack, rebuilding.Name: ReadBack, rebuilding.MoveName: ReadBack, selftest.Name: ReadBack,
	restoring.Name: ComparedOnTheWay,
}

// ProofOf says what a job that is done has proved. A step verify with a warning proves nothing.
func ProofOf(j job.Job) Proof {
	done := false
	for _, s := range j.Steps {
		if s.Name == job.StepVerify {
			if s.Warning {
				return NoProof
			}
			done = done || s.State == job.StepDone
		}
	}
	if !done {
		return NoProof
	}
	return proofs[j.Kind]
}
