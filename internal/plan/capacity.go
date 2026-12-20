package plan

import "github.com/mikolajmikolajczyk/tapeshelf/internal/tape"

// This file says how much fits on a tape. A tape holds less than its data sheet says, and
// not only files. Everything that is assumed here is a constant with its reason. What a
// measurement or a document confirms says so, and the rest are guesses on the safe side,
// until the runs of docs/hardware-runs.md replace them.
//
// Compression in the drive is not counted, because photos, videos and games are compressed
// already.

// dataPartition is what LTFS leaves of a tape for files, in bytes: the other partition is
// for the index, and some tracks between them are lost. It is from table 2-1, "LTFS data
// partition size", in IBM Spectrum Archive Enterprise Edition V1.3.2.2, SG24-8333. A volume
// that exists says by itself how large it is.
//
// The table ends at LTO-9, so LTO-10 is calculated, on the safe side. mkltfs asks for a partition
// of 1 GB, which the drive rounds up to the smallest one it makes (tape_format in
// libltfs/tape.c). That is at least two wraps, the passes of the head along the tape, and
// four are assumed here (LTO SCSI Reference, GA32-0928-06, 4.4.2 "Wrap-wise
// partitioning"). Between two partitions, 32 wraps are lost, which are "around 2.7 TB" on the
// tape with 40 TB (IBM LTO 10 Tape Drive Full Height Model, Performance Position Paper, LA
// media vs. PA media, p. 6), and so 2.0 TB of 30. So 36 wraps of 40 TB are 3.04 TB, and of
// 30 TB 2.28.
var dataPartition = map[tape.Generation]int64{
	5:  1_425e9,
	6:  2_408e9,
	7:  5_731e9,
	8:  11_711e9,
	9:  17_549e9,
	10: 27_700e9,
}

// largeLTO10 is dataPartition for tape.VariantP.
const largeLTO10 = 36_900e9

// Capacity returns how many bytes the volume on a new tape has, or 0 for a generation that
// is not known here. It is that of an ordinary tape: nobody knows before the tape is in the
// drive whether it will be a larger one.
func Capacity(g tape.Generation) int64 { return dataPartition[g] }

// CapacityOf returns the same for a tape that is in a drive.
func CapacityOf(t *tape.Tape) int64 {
	if t.Generation == 10 && t.Variant == tape.VariantP {
		return largeLTO10
	}
	return Capacity(t.Generation)
}

const (
	// endReserveShare is the part of a tape that is never planned: one in 200, which is
	// 7 GB on LTO-5. Two things need it. The drive reports the end of the tape some way
	// before it, and what it writes again because of bad spots takes space that nobody
	// counts. After the end not even /_tapeshelf/ could be written.
	//
	// A guess. A run that fills a tape shows how far Usage.Free is from the truth.
	endReserveShare = 200

	// indexEntry is what a file takes in an index of LTFS, which is XML with the name, five
	// times, and the place on the tape. The LTFS format gives 600 to 900 bytes for that,
	// and long names more.
	//
	// Calculated, not measured.
	indexEntry = 1024
	// Every sync writes the whole index again behind the files, and the old ones are never
	// freed. SyncEvery says how often the write job does that: at most 100 times on a tape.
	// Then an entry is in half of them, on the average.
	//
	// The interval is a guess.
	maxIndexes = 100
	// minIndexes keeps the interval from being longer than what one wants to lose.
	minIndexes    = 20
	directoryBase = 64 << 10 // README.txt, tape.json and an empty catalog are 30 kB
	// pageBase is for the page on a tape with photos: its style sheet and its scripts are
	// 145 kB.
	pageBase = 192 << 10

	// catalogRow is what a file takes in the compressed copy of the catalog. Measured:
	// 43 MB for 300,000 files; see "Backups of the catalog" in docs/product.md.
	catalogRow = 150
	// The texts of summaries count in full, although zstd makes less than half of most. They
	// are so little of a tape that nothing is gained by a guess: 50,000 descriptions of 600
	// bytes are 30 MB.

	// manifestLine is what a file takes in manifest.csv.zst. Measured: 75 bytes for each of
	// 100,000 files, of which 32 are the hash, which cannot be compressed. The rest is for
	// longer names, and for the lines of files that have the same content as another one.
	manifestLine = 100
	// photoLine is what a photo takes in the page and in previews.csv.zst, without its
	// preview. Measured: 142 bytes for each of 300,000 photos with paths of 50 characters.
	photoLine = 200
	// pictureTimes is how many times the size of a preview it takes on the tape, in tenths:
	// once in a zip file and once as text in a script. See "Tapes with photos" in
	// docs/tape-format.md.
	pictureTimes = 24
	// descriptions is how often a write leaves /_tapeshelf/ on the tape: a new tape gets it
	// right after it was formatted and again with its files. And one that was interrupted
	// takes its space too.
	descriptions = 2
)

// endReserve is the space at the end of a tape that stays free.
func endReserve(capacity int64) int64 { return capacity / endReserveShare }

// SyncEvery returns after how many bytes the write job syncs a tape with a capacity, for a
// setting in bytes. A whole tape gets between 20 and 100 syncs whatever the setting says:
// more would cost space and time for the indexes, and with fewer a power cut would cost
// hours.
func SyncEvery(capacity, setting int64) int64 {
	return max(min(max(setting, capacity/maxIndexes), capacity/minIndexes), 1)
}

// Piece returns in pieces of how many bytes the part of a file that is larger than a tape is
// written to one with a capacity. Each is a file of its own there, and one that meets the end
// of the tape is lost as a whole. So this is how much of a tape that can cost: one in 50,
// which is 28 GB on LTO-5, or four minutes of writing.
func Piece(capacity int64) int64 { return max(capacity/50, 1) }

// overhead is what a tape needs besides the files.
type overhead struct {
	// fixed is for a write, whatever it adds: /_tapeshelf/ is written again as a whole,
	// with what it says about the files that the tape has already, and the old one stays
	// on the tape until a format; see descriptions.
	fixed int64
	// description is one of them, which a volume that is Empty has already.
	description       int64
	perFile, perEntry int64 // see Item
}

func newOverhead(capacity, files, catalogFiles, summaryBytes, summaryPictures, previewBytes int64) overhead {
	// What a tape says about a file is written again each time, but no picture is.
	base, line := int64(directoryBase), int64(manifestLine)
	if previewBytes > 0 {
		base, line = base+pageBase, line+photoLine
	}
	// A real tape gets maxIndexes of them with the setting that syncs most often. On a
	// simulated one of some megabytes, an index does not grow with the files.
	indexes := min(max(capacity/10e9, 1), maxIndexes)
	description := base + catalogFiles*catalogRow + summaryBytes + files*line
	return overhead{
		fixed:       descriptions*description + summaryPictures,
		description: description,
		perFile:     line + previewBytes*pictureTimes/10,
		perEntry:    indexEntry * (indexes + 1) / 2,
	}
}

// TapesFor returns how many new tapes a content takes by its size alone, for an estimate
// when nobody knows the items.
func (in *Input) TapesFor(bytes int64) int64 {
	room := in.Room()
	if room == 0 {
		return 0
	}
	return (bytes + room - 1) / room
}

// Room returns how much content a new tape takes, without what depends on the items.
func (in *Input) Room() int64 {
	return max(in.Capacity-endReserve(in.Capacity)-newOverhead(in.Capacity, 0, in.CatalogFiles, in.SummaryBytes, in.SummaryPictures, 0).fixed, 0)
}
