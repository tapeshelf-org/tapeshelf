package copy

// Words about the question whether a job may add to a tape with files that exist nowhere else; see problem.OnlyCopy.

// ProblemOnlyCopy is the title. certain is false if the catalog has no such file, and may only lack some.
func ProblemOnlyCopy(tape string, certain bool) string {
	if !certain {
		return tape + " may have files that exist nowhere else"
	}
	return tape + " has files that exist nowhere else"
}

// ProblemOnlyCopyFiles has such as "1,204 files" and "82 GB".
func ProblemOnlyCopyFiles(files, bytes, tape string, one bool) string {
	exist := " exist"
	if one {
		exist = " exists"
	}
	return files + ", " + bytes + "," + exist + " only on " + tape + ", and the job would add to this tape."
}

// ProblemOnlyCopyUnsure is about files of that number. n is such as "12", or "" if it is all of them.
func ProblemOnlyCopyUnsure(n string) string {
	of := "For all of them"
	if n != "" {
		of = "For " + n + " of them"
	}
	return of + ", the NAS or another tape should have a copy, but that is not certain: the last scan could not look there, or the other tape must be checked itself."
}

const (
	ProblemOnlyCopyUnknown     = "The catalog does not know everything that is on this tape, so nobody can say whether that exists somewhere else, and the job would add to the tape."
	ProblemOnlyCopyUnknownToo  = "The tape can also have files that the catalog does not know."
	ProblemOnlyCopyRisk        = "If the power is cut while something is added, the tape can be lost as a copy, with everything that was on it before. Then what exists only there comes back only through tapeshelf, with a restore of hours, and you need another tape."
	ProblemOnlyCopyAdd         = "Add to this tape"
	ProblemOnlyCopyBlank       = "Use a blank tape"
	ProblemOnlyCopyOtherwise   = "When another tape that counts has these files, such as a second copy, nobody is asked."
	problemOnlyCopyKept        = "“" + ProblemOnlyCopyAdd + "” is kept: nobody asks about "
	problemOnlyCopyBlankOpens  = "“" + ProblemOnlyCopyBlank + "” costs a blank tape: "
	problemOnlyCopyCancelsAdds = " If you do not want that, cancel the job. Then the tape stays as it is, without the files that it lacks."
)

// ProblemOnlyCopyChoice says what each answer costs. chain is for a tape with snapshots, and adds for a full tape that
// gets what it lacks, for which there is no blank one.
func ProblemOnlyCopyChoice(tape string, chain, adds bool) string {
	text := problemOnlyCopyKept + tape + " again."
	switch {
	case adds:
		return text + problemOnlyCopyCancelsAdds
	case chain:
		return text + " " + problemOnlyCopyBlankOpens + tape + " gets nothing more, its chain of snapshots ends, and this snapshot is a full copy on the new tape."
	}
	return text + " " + problemOnlyCopyBlankOpens + tape + " gets nothing more, and the room that is left on it stays empty."
}
