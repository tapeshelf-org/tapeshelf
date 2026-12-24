package copy

// The button "Nobody needs it" in the details of an old tape, and the question behind it. What the question says
// about the files is in LostAllSafe and the texts after it, as on the page about a lost tape.
const (
	GiveUp     = "Nobody needs it"
	GiveUpNo   = "Keep the tape"
	GiveUpThen = "What happens"

	GiveUpCartridge = "Its cartridge can be used as a blank tape. Nothing is erased now: that happens only when a job needs a blank tape, you insert this one, and you type ERASE."
	GiveUpChecks    = "Its regular checks end."
	GiveUpNoChecks  = "It is not checked, as before."
	GiveUpFinal     = "Nothing can undo this. The files stay on the tape until it is erased, but tapeshelf does not restore from it any more."
)

func GiveUpTitle(tape string) string { return "Does nobody need " + tape + " any more?" }

// GiveUpScanned says how old the number of files on the NAS is.
func GiveUpScanned(at string) string { return "What is on the NAS is as of the scan on " + at + "." }

// GiveUpLoses is about files that exist nowhere else.
func GiveUpLoses(one bool) string {
	if one {
		return "It is not on your NAS, and no other tape that counts has it, or a check could not read it there. When the cartridge is erased, nobody can bring it back."
	}
	return "They are not on your NAS, and no other tape that counts has them, or a check could not read them there. When the cartridge is erased, nobody can bring them back."
}

// GiveUpUnknown is the title about a tape of which the catalog knows no files, although something is on it.
func GiveUpUnknown(tape string) string { return "Nobody knows what is on " + tape }

const GiveUpUnknownNote = "The catalog has no list of the files on it, so tapeshelf cannot tell whether they exist somewhere else."

// GiveUpFiles is the button in the question if files exist nowhere else. files is "3 files".
func GiveUpFiles(files string) string { return "Give up " + files }

func GiveUpFilesAsk(tape, files string) string {
	return "Give up " + tape + ", and with it " + files + " that nothing else has? Nothing can undo this."
}

func GiveUpUnknownAsk(tape string) string {
	return "Give up " + tape + ", although nobody knows what is on it? Nothing can undo this."
}

// GiveUpCounts is about a tape that is copy 2 or 3 of a newer one, or that was kept beside it. copy is "" then.
func GiveUpCounts(tape, copy, newer string) string {
	as := "beside " + newer
	if copy != "" {
		as = "as copy " + copy + " of " + newer
	}
	return tape + " becomes retired. It stops counting " + as + "."
}

func GiveUpReplaced(tape, newer string) string {
	return tape + " becomes retired. It already does not count, because " + newer + " has its place."
}

func GiveUpDamaged(tape string) string {
	return tape + " becomes retired. It already does not count, because it is damaged."
}

// GiveUpCopies has the copies that a collection keeps, such as "2 copies".
func GiveUpCopies(collection, copies string) string {
	return collection + " keeps " + copies + ". If a volume has fewer then, a new copy is due, and that takes a blank tape."
}

// Why nobody can give up a tape now.

func GiveUpLeft(tape, volume string) string {
	return "No newer tape with " + volume + " counts any more, so " + tape + " may be all that is left. Make a new tape before you give this one up."
}

func GiveUpSnapshots(tape string) string {
	return tape + " has snapshots that are on no other tape that counts, so nobody can give it up."
}

// GiveUpNeededBySnapshots is about later tapes of the same chain, such as "T010 and T011".
func GiveUpNeededBySnapshots(tape, others string) string {
	return "The snapshots on " + others + " need files that are on " + tape + ", so nobody can give it up."
}

func GiveUpNeeded(tape, job string) string {
	return "Job #" + job + " needs " + tape + ". When it is done or cancelled, you can say here that nobody needs the tape."
}

func GiveUpNotOld(tape string) string {
	return "No newer tape has the place of " + tape + ", so there is nothing to decide."
}
