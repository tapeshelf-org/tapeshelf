package copy

// A scan that runs, on every page that has numbers from it.
const (
	ScanBox      = "Scan of the storage folder" // read out by screen readers
	ScanRuns     = "A scan is running."
	ScanBar      = "Files found"
	ScanReads    = "Files read"
	ScanFolder   = "Looking into"
	ScanReading  = "Reading a file in"
	ScanAgain    = "Trying once more"
	ScanAgainHow = "A share or disk did not answer before, so the scan tries it once more. If it answers now, its files are counted from the beginning, and nothing counts twice."
	ScanGrows    = "The numbers on this page grow until it ends, and then the page fills in by itself."

	ScanCounting = "Counting…" // in place of a number that nobody knows yet
	BeingScanned = "Being scanned"
	// FolderBeingScanned is behind a folder whose size nobody knows yet.
	FolderBeingScanned = "being scanned"
	// ScanFirst is when what is new goes on tape.
	ScanFirst = "after the scan"

	CollectionPartlyUnscanned = "Not all scanned yet"
)

// ScanStarted says when the scan began. at is such as "at 21:05".
func ScanStarted(at string) string { return "started " + at }

// ScanFoundOf is for a scan after another one: "41,200 of about 46,120 files · 1.2 TB so far".
func ScanFoundOf(count, before, size string) string {
	return count + " of about " + before + " files · " + size + " so far"
}

// ScanFoundMore is for a scan that has found more than the one before.
func ScanFoundMore(files, size, before string) string {
	return files + " · " + size + " so far, more than the " + before + " of the last scan"
}

// ScanFound is for the first scan, of which nobody knows the end.
func ScanFound(files, size string) string { return files + " · " + size + " so far" }

func ScanReadOf(read, all string) string { return read + " of " + all }

// ScanQuiet is about the folder that the scan looks into. since is such as "21:05".
func ScanQuiet(since string) string {
	return "Nothing has come from there since " + since + ". The folder is very large, or its disk or share is slow or does not answer. The scan goes on as soon as something comes."
}

// ScanCompletes says what is missing in the numbers. names are those of collections.
func ScanCompletes(names string) string {
	return "It looks into folders of " + names + " for the first time."
}

// SomeUnscanned stands beside a sum, or in its place, that lacks the files of a folder. AtLeast is that sum.
const SomeUnscanned = "some folders were not scanned yet"

func AtLeast(amount string) string { return "at least " + amount }

// ScanSoFar is an amount that still grows.
func ScanSoFar(amount string) string { return amount + " so far" }

// The step Plan while a scan is missing.
const (
	PlanWhileScanning = "The scan is still counting, so this can still grow."
	PlanNotScanned    = "Not known yet"
	PlanScanFirst     = "a scan has to look into all folders first"
	PlanBuyLater      = "How many tapes to buy is here when a scan has gone through all folders."

	FirstTapeScanning = "Your collections are there, and a scan is counting their files now. The first tape is here when it has ended."
)
