package copy

import "strings"

// How many tapes a chain of snapshots may take, and what that means in numbers.
const (
	CollectionFieldChain = "Tapes for a chain" // in a message; the form has the sentence below

	ChainMayTake = "A chain may take"
	ChainTape    = "tape"
	ChainTapes   = "tapes"
	ChainIs      = "A chain is one full copy and the snapshots after it, which add only what changed."

	ChainNumbers     = "What the number of tapes means"
	ChainColumnTapes = "Tapes"
	ChainColumnFull  = "New full copy"
	ChainColumnLost  = "One lost tape damages"
	ChainColumnRoom  = "Room for changes"
	ChainColumnNew   = "New tapes"
	ChainNow         = "now" // the number that is stored
	ChainMeans       = "More tapes: a full copy less often, and more snapshots that depend on each tape. Today's files stay on your NAS."
	ChainNotKnown    = "How often that is a new full copy, and how many snapshots one lost tape damages, is known after the first snapshots."
	ChainUnscanned   = "The numbers are here after a scan of all folders."
	ChainEverything  = "Every snapshot is a full copy, so a chain never goes on on another tape. The number counts only for snapshots of what changed."

	ChainHow       = "How this is counted"
	ChainOneYear   = "every year"
	ChainOneMonth  = "every month"
	ChainSnapshot  = "snapshot"
	ChainSnapshots = "snapshots"

	ChainContinues = "continues the chain on a new tape:"
	ChainBegins    = "The next snapshot begins a new chain"
)

func ChainYears(n string) string  { return "every " + n + " years" }
func ChainMonths(n string) string { return "every " + n + " months" }

// ChainLonger is for a time that is longer than the numbers go: "less often than every 25 years".
func ChainLonger(every string) string { return "less often than " + every }

func ChainDamaged(snapshots string) string     { return "up to " + snapshots }
func ChainDamagedMore(snapshots string) string { return "more than " + snapshots }

// ChainNewTapes is how many tapes all copies together take: "1 every 6 years".
func ChainNewTapes(copies, every string) string { return copies + " " + every }

// What the numbers follow from.

func ChainFull(size string) string { return "A full copy is " + size + "." }
func ChainFullAndEach(size, each string) string {
	return "A full copy is " + size + ", and the last snapshots added about " + each + " each."
}
func ChainFullAndSoFar(size, each string) string {
	return "A full copy is " + size + ". By what has changed since the only snapshot, the next ones add about " + each + " each."
}
func ChainCounted(generation, copies string) string {
	return "Counted with " + generation + " tapes and " + copies + "."
}

// ChainAssumed is for tapeshelf without a drive that writes new tapes. size is on the box of the tape.
func ChainAssumed(generation, size, copies string) string {
	return "No drive writes new tapes yet, so this is counted with " + generation + " tapes of " + size + ", and " + copies + "."
}

// The next snapshot, with a number that is not saved yet.

func ChainNext(date string) string {
	if date == "" {
		return "The next snapshot"
	}
	return "The next snapshot, on " + date + ","
}
func ChainInstead(each, full string) string { return "about " + each + " instead of " + full + "." }

// ChainBeginsWith has the size of a full copy, and the tapes of the chain that ends.
func ChainBeginsWith(size, tapes string) string {
	return "with a full copy, about " + size + ", on a new tape. The snapshots on " + tapes + " stay as they are."
}

// ChainGoesOn is for a chain whose last tape still has room.
func ChainGoesOn(tape string) string {
	return "The chain on " + tape + " goes on on a new tape when " + tape + " is full."
}

// ChainAnd joins the numbers of tapes: "T009, T010 and T011".
func ChainAnd(names []string) string { return listed(names, "and") }

// A full copy that no tape has room for, or that fills most of one.
const (
	ChainTooLarge  = "A full copy doesn't fit on one tape, so no snapshot can be taken."
	ChainFillsTape = "A full copy fills most of a tape."
	ChainShort     = "A chain is full after a few snapshots."

	ChainHelpsTapes    = "more tapes for a chain"
	ChainHelpsTapesIn  = ChainHelpsTapes + " (in “" + FoldersMoreOptions + "”)"
	ChainHelpsInterval = "a longer time between snapshots"
	ChainHelpsFolders  = "fewer folders"
	ChainHelpsTwo      = "two collections"
	ChainHelpsArchive  = "the kind Archive"
	ChainHelpsLarger   = "a larger tape"
)

// ChainTooLargeBy gets orMore if a folder was not counted yet.
func ChainTooLargeBy(size string, orMore bool, generation, room string) string {
	if orMore {
		size = "at least " + size
	}
	return "It is " + size + ", and one " + generation + " tape has room for about " + room + "."
}
func ChainNoDrive(generation string) string {
	return "No drive writes new tapes yet, so this is counted with " + generation + "."
}
func ChainLeaves(size, room, generation string) string {
	return "It is " + size + " and leaves about " + room + " for changes on one " + generation + " tape."
}

// ChainEnds says after how many snapshots a full copy is written again.
func ChainEnds(snapshots string) string {
	return "After " + snapshots + ", the next one is a full copy on a new tape."
}
func ChainHelpsFrom(generation string) string {
	return ChainHelpsLarger + ", from " + generation + " on"
}
func ChainHelps(what []string) string { return "What helps: " + listed(what, "or") + "." }

func listed(all []string, last string) string {
	if len(all) < 2 {
		return strings.Join(all, "")
	}
	return strings.Join(all[:len(all)-1], ", ") + " " + last + " " + all[len(all)-1]
}
