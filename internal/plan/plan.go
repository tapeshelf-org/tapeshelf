// Package plan decides what goes on which volume: which volumes get more files, which
// items fill the gaps, when a new volume begins and when one is closed for good. Every job
// and every screen that says what would happen use the same function, Make.
//
// The package is pure: it knows no database, no clock and no chance, and the same items in
// another order give the same plan. capacity.go says how much fits on a tape.
//
// # Rules
//
// Each rule comes from "Items" or "Filling tapes" in docs/product.md, which is quoted.
//
//   - "What waits of an item always goes to one tape together."
//   - "It goes to the same tape if there is room, and otherwise together to the next one."
//     An item of which an open volume has something goes there before all others. What a
//     job has written there before it was cancelled takes no room a second time; see
//     Begun.Left. That tape gets the rest of it also if it has less free by now than keeps a
//     volume open.
//   - "The oldest item comes first". An item is as old as its row in the catalog.
//   - "If the next item doesn't fit, smaller items of the same collection fill the gap
//     first", which is a setting. "The gap gets the next items in this order that fit, and
//     not the largest ones."
//   - "An item that did not fit is the oldest the next time. It is the first one on the next
//     new volume, so smaller items cannot pass it for ever."
//   - "If several volumes are open, the one with the smallest number is filled first."
//   - "Without filling gaps, a volume ends at the first item that does not fit, and is closed
//     when the next volume begins."
//   - "A volume stays open while it has more than a threshold free". See Closes.
//   - "A new volume starts when a threshold has piled up", or with Input.Force. "Each new
//     volume needs the amount for itself."
//   - "The same amount has to wait before tapeshelf adds to an open volume by itself."
//   - "The only thing ever split is a single file bigger than a whole tape". Such a file
//     "begins on a new tape and fills it. It continues on the next volume at once, whatever
//     the threshold says. Other items follow its last part". It is written in pieces, see
//     Piece. "What a job has written of it before it was cancelled is read back first, also
//     if nothing more of it fits there."
//   - "An item that is larger than an empty tape, and not a single file, is never written as
//     it is. It is reported, does not count as waiting for the threshold, and everything else
//     is written." See Plan.TooLarge.
package plan

import (
	"cmp"
	"math"
	"slices"
	"time"
)

// Item is what waits of an item. It is small, because there can be a million of them.
type Item struct {
	ID    int64 // in the catalog. A smaller one is older
	Bytes int64 // the content of the files that wait
	// Extra is what the files take besides it, such as the headers in a pack.
	Extra int64
	Files int32 // how many wait
	// Entries is how many files that makes on the tape, with each pack as one.
	Entries int32
	// Single says that the item is one file that is written under its own name. Only such
	// an item can be split.
	Single bool
}

// Begun is what open volumes already have of an item.
type Begun struct {
	Volume int // the number of the newest volume that has something of it
	// From is where a file that is larger than a tape goes on, or 0.
	From int64
	// Unread means that Volume has a part before From that nobody has read back yet.
	Unread bool
	// Left is what the item still takes on that volume, if the volume has a part of what
	// waits: it was written and not read back yet. Nothing is left if it has all of it. nil
	// means that the item takes what it would take anywhere.
	Left *Item
}

// Open is a volume that is not closed yet, and whose tape can be written now.
type Open struct {
	Number   int
	First    int // if the tape has several volumes, from this one to Number
	Capacity int64
	Free     int64 // as the volume says
	Files    int64 // that it has
	// Empty means that it is as good as new. It was formatted for what waits now, so it gets
	// that however small its tape is, and a file that is larger than a tape can begin on it.
	Empty bool
	// Leaving means that somebody has chosen to begin the next volume instead. Like one that has to be
	// closed, it gets only the rest of what was begun there.
	Leaving bool
}

// Rules are the settings of a collection.
type Rules struct {
	StartAt       int64 // what must wait before a new volume begins
	KeepOpenAbove int64 // the free space with which a volume stays open
	FillGaps      bool
}

// Input is everything on which a plan depends.
type Input struct {
	Rules Rules
	Items []Item
	// Begun has an entry only for items of which an open volume has something, or of which
	// a part was written.
	Begun map[int64]Begun
	Open  []Open
	// Taken are the numbers of all volumes that have a tape.
	Taken []int
	// Capacity is that of a new tape; see Capacity. 0 means that no drive writes one.
	Capacity int64
	// CatalogFiles is how many files the whole catalog has, because each tape gets a copy.
	CatalogFiles int64
	// SummaryBytes is how long the texts of all summaries in that copy are, with what the tape
	// has besides of the one of its own collection.
	SummaryBytes int64
	// SummaryPictures is what the pictures of that one take.
	SummaryPictures int64
	// PreviewBytes is the size of the preview that each file has on the tape, or 0.
	PreviewBytes int64
	// Force begins every volume, however little waits: "Start now anyway".
	Force bool
}

// Reason says why something starts or not.
type Reason string

const (
	Enough    Reason = "enough"     // the threshold has piled up
	Forced    Reason = "forced"     // it has not, but the user does not want to wait
	Continues Reason = "continues"  // a large file has to go on
	TooLittle Reason = "too_little" // more must wait; see Decision.Missing
	Nothing   Reason = "nothing"    // waits
	NoDrive   Reason = "no_drive"   // writes a new tape, and the open ones have no room
)

// Decision says whether something is written without anybody asking for it.
type Decision struct {
	Starts bool
	Reason Reason
	// Waiting is the content that was compared with the threshold, and Missing is how much
	// more it takes, or 0.
	Waiting, Missing int64
}

// Plan says where everything goes that waits.
//
// It always has a place for everything, also for what does not start yet: those volumes
// have Starts = false. So a screen can show them, and say what they wait for.
type Plan struct {
	// Decision is whether a job for the collection should begin by itself. If so, it
	// writes the volumes that start.
	Decision
	// Volumes are the open ones, also those that get nothing, then the new ones, each by
	// number.
	Volumes []Volume
	// TooLarge are items that no tape has room for, and that cannot be split.
	TooLarge []TooLarge
	// Homeless are the items without a place because Input.Capacity is 0, by age.
	Homeless []int64
}

// Volume is what a volume gets.
type Volume struct {
	Number int
	First  int  // that of Open
	New    bool // its tape has to be formatted
	Decision
	// Part is the part of a file that is larger than a tape, or nil. It comes before Items.
	// Only the last one lets others follow than those of which the volume has something.
	Part *Part
	// Items are written as a whole, in this order.
	Items []int64
	Bytes int64 // the content that is added
	// Size is what it takes on the tape, with everything that capacity.go counts except
	// the reserve.
	Size           int64
	Capacity, Free int64 // of the tape, afterwards
	// Keeps is what has to stay free when the last file is written: for /_tapeshelf/ and
	// for the end of the tape, which nobody knows exactly.
	Keeps int64
	// Closes says that nothing more is added afterwards. It can be true without any item,
	// for example after the threshold was changed.
	Closes bool
}

// Used says whether the volume gets anything.
func (v *Volume) Used() bool { return v.Part != nil || len(v.Items) > 0 }

// Part is the part of a file that is larger than a tape which goes on one volume. Its Length
// is 0 if the volume has no room for more of the file, but something of it that has to be read
// back; see Begun.Unread.
type Part struct {
	Item         int64
	From, Length int64
	Last         bool
}

// TooLarge is an item that cannot be written.
type TooLarge struct {
	Item int64
	Size int64 // what it would take on a tape
	Room int64 // what an empty tape has
}

// NewTapes returns how many new tapes the plan takes: those that start, and all.
func (p *Plan) NewTapes() (starting, all int) {
	for _, v := range p.Volumes {
		if v.New {
			all++
			if v.Starts {
				starting++
			}
		}
	}
	return starting, all
}

// Times estimates how long it takes to write what a volume gets and to read it back, at
// speeds in bytes per second. The one for writing is that of the drive or of the source,
// whichever is slower. Formatting, mounting and winding come on top, some minutes for each
// tape. The result is 0 for a speed that is not known.
func (v *Volume) Times(write, read int64) (writing, reading time.Duration) {
	return duration(v.Size, write), duration(v.Size, read)
}

func duration(bytes, perSecond int64) time.Duration {
	if perSecond <= 0 {
		return 0
	}
	return time.Duration(float64(bytes) / float64(perSecond) * float64(time.Second))
}

// Make makes the plan. It takes about as many steps as there are items, once for each
// volume, and some 20 bytes of memory for each besides the input.
//
// Make the plan again before each volume that is written: the files on the NAS, the space
// that is really left and what came of the last volume may have changed.
func Make(in Input) Plan {
	p := planner{Input: in, rest: make([]int32, len(in.Items)), from: map[int64]int64{}}
	byAge := func(a, b int32) int { return cmp.Compare(in.Items[a].ID, in.Items[b].ID) }
	for i, item := range in.Items {
		p.rest[i] = int32(i)
		p.waiting += item.Bytes
	}
	if !slices.IsSortedFunc(p.rest, byAge) {
		slices.SortFunc(p.rest, byAge)
	}
	if len(in.Begun) > 0 {
		for _, item := range in.Items {
			// A file that is smaller now was changed, and begins again.
			if from := in.Begun[item.ID].From; item.Single && from > 0 && from < item.Bytes {
				p.from[item.ID] = from
				p.waiting -= from
			}
		}
	}
	total, continues := p.waiting, len(p.from) > 0

	open := p.openSpaces()
	if in.Capacity > 0 {
		// Before anything has a place, because without gap filling nothing passes the first
		// item that does not fit.
		total -= p.dropTooLarge(open)
	}
	p.fillOpen(open)
	if in.Capacity > 0 {
		total -= p.dropTooLarge(nil)
	}
	p.Decision = p.decide(total, len(in.Items)-len(p.TooLarge), continues)
	if in.Capacity > 0 {
		p.fillNew()
	} else {
		for _, i := range p.rest {
			p.Homeless = append(p.Homeless, in.Items[i].ID)
		}
	}

	if p.Starts && len(p.Homeless) > 0 && !slices.ContainsFunc(p.Volumes, func(v Volume) bool { return v.Used() }) {
		p.Decision.Starts, p.Decision.Reason = false, NoDrive
	}
	for i := range p.Volumes {
		if !p.Volumes[i].New {
			p.Volumes[i].Decision = p.Decision
		}
	}
	return p.Plan
}

// Empty says whether a volume is as good as new: it has no files, and what was taken off it
// again has not cost more than half of the tape.
func Empty(capacity, free, files int64) bool { return files == 0 && free > capacity/2 }

// Closes says whether a volume is closed for good when it has that much free space after a
// write. One that is Empty stays open all the same.
func Closes(capacity, free, keepOpenAbove int64) bool {
	return free <= keepOpenAbove || free <= endReserve(capacity)
}

type planner struct {
	Input
	Plan
	rest    []int32         // the items without a place, as indexes, the oldest first
	waiting int64           // the content of rest
	from    map[int64]int64 // where files go on of which a part has a place
}

func (p *planner) decide(waiting int64, items int, continues bool) Decision {
	d := Decision{Starts: true, Waiting: waiting}
	switch {
	case items == 0:
		d.Starts, d.Reason = false, Nothing
	case waiting >= p.Rules.StartAt:
		d.Reason = Enough
	case continues:
		d.Reason = Continues
	case p.Force:
		d.Reason = Forced
	default:
		d.Starts, d.Reason, d.Missing = false, TooLittle, p.Rules.StartAt-waiting
	}
	return d
}

// openSpaces returns the open volumes, the oldest first. Some may have to be closed.
func (p *planner) openSpaces() []*space {
	open := slices.SortedFunc(slices.Values(p.Open), func(a, b Open) int { return cmp.Compare(a.Number, b.Number) })
	spaces := make([]*space, 0, len(open))
	for i, o := range open {
		s := p.space(Volume{Number: o.Number, First: o.First, Capacity: o.Capacity, Free: o.Free}, o.Files, o.Empty)
		// Nothing can fill the gaps before the newest volume any more.
		s.Closes = o.Leaving || !o.Empty && Closes(o.Capacity, o.Free, p.Rules.KeepOpenAbove) || !p.Rules.FillGaps && i < len(open)-1
		s.empty = o.Empty
		spaces = append(spaces, s)
	}
	return spaces
}

// fillOpen gives the open volumes what fits.
func (p *planner) fillOpen(spaces []*space) {
	for _, s := range spaces {
		if len(p.Begun) > 0 {
			p.fillBegun(s)
		}
	}
	for _, s := range spaces {
		if s.empty && !s.Closes && !s.Used() && len(p.rest) > 0 && !p.before(s, spaces) {
			p.begin(s)
		}
		if !s.Closes && (s.Part == nil || s.Part.Last) {
			p.fill(s)
		}
		p.finish(s)
	}
}

// before says whether a volume comes before one that gets the part of a file, or has to read one
// back, after which the file goes on. The volumes are written in this order, so the next part
// cannot be on this one.
func (p *planner) before(s *space, all []*space) bool {
	first := p.Items[p.rest[p.first()]].ID
	return slices.ContainsFunc(all, func(o *space) bool { return o.Number > s.Number && o.Part != nil && o.Part.Item == first })
}

// fillBegun gives a volume the rest of the items of which it has something, and first of all
// that of a file that is larger than a tape.
func (p *planner) fillBegun(s *space) {
	for _, split := range []bool{true, false} {
		p.rest = slices.DeleteFunc(p.rest, func(i int32) bool {
			item := &p.Items[i]
			begun := p.Begun[item.ID]
			from := p.from[item.ID]
			switch {
			case begun.Volume != s.Number || split != (from > 0):
				return false
			case !split:
				return p.place(s, item)
			case s.Part != nil:
				return false
			case (!s.Closes || p.writing(s, item)) && p.placePart(s, item, from):
				return true
			}
			if s.Part == nil && begun.Unread {
				s.Part = &Part{Item: item.ID, From: from}
			}
			return false
		})
	}
}

// begin gives an empty volume the part of a file that is larger than a tape, if it is the
// turn of one. One that was begun goes on before anything else, so that its parts follow each
// other. Otherwise the oldest item is the first one, and it is split if it does not fit as a
// whole.
func (p *planner) begin(s *space) {
	first := p.first()
	item := &p.Items[p.rest[first]]
	from := p.from[item.ID]
	if from > 0 || item.Single && s.cost(item) > s.room {
		if p.placePart(s, item, from) {
			p.rest = slices.Delete(p.rest, first, first+1)
		}
	}
}

// first returns the place in rest of what an empty volume gets first.
func (p *planner) first() int {
	if len(p.from) > 0 {
		return slices.IndexFunc(p.rest, func(i int32) bool { return p.from[p.Items[i].ID] > 0 })
	}
	return 0
}

// fill gives a volume the items that fit, the oldest first.
func (p *planner) fill(s *space) {
	ended := false
	p.rest = slices.DeleteFunc(p.rest, func(i int32) bool {
		if ended {
			return false
		}
		item := &p.Items[i]
		if len(p.from) == 0 || p.from[item.ID] == 0 {
			if p.place(s, item) {
				return true
			}
		}
		ended = !p.Rules.FillGaps
		return false
	})
}

// dropTooLarge takes out what can neither be written to a new tape nor to an open volume,
// and returns the size of its content. An open volume can be on a larger tape.
func (p *planner) dropTooLarge(open []*space) (bytes int64) {
	empty := p.newSpace(0)
	p.rest = slices.DeleteFunc(p.rest, func(i int32) bool {
		item := &p.Items[i]
		size := empty.cost(item)
		if size <= empty.room || item.Single && empty.longest() > 0 {
			return false
		}
		if slices.ContainsFunc(open, func(s *space) bool { return p.fits(s, item, p.costOn(s, item)) }) {
			return false
		}
		p.TooLarge = append(p.TooLarge, TooLarge{Item: item.ID, Size: size, Room: max(empty.room, 0)})
		left := item.Bytes - p.from[item.ID]
		delete(p.from, item.ID)
		bytes += left
		return true
	})
	p.waiting -= bytes
	return bytes
}

// fillNew begins new volumes until everything has a place. None of them starts if the job does
// not, also not one on which a file goes on: it has not begun on the open volume before either.
func (p *planner) fillNew() {
	starting := p.Starts
	for number := 0; len(p.rest) > 0; {
		for number++; slices.Contains(p.Taken, number); number++ {
		}
		s := p.newSpace(number)

		continues := p.from[p.Items[p.rest[p.first()]].ID] > 0
		s.Decision = p.decide(p.waiting, len(p.rest), continues && starting)
		starting = s.Starts
		if len(p.Volumes) > 0 && starting && !p.Rules.FillGaps {
			p.Volumes[len(p.Volumes)-1].Closes = true
		}

		p.begin(s)
		if s.Part == nil || s.Part.Last {
			p.fill(s)
		}
		p.finish(s)
	}
}

// place puts a whole item onto a volume if there is room.
func (p *planner) place(s *space, item *Item) bool {
	size := p.costOn(s, item)
	if !p.fits(s, item, size) {
		return false
	}
	s.Items = append(s.Items, item.ID)
	s.add(item.Bytes, size)
	p.waiting -= item.Bytes
	return true
}

// costOn is what an item takes on a volume, which can have a part of it already.
func (p *planner) costOn(s *space, item *Item) int64 {
	if b := p.Begun[item.ID]; b.Left != nil && b.Volume == s.Number {
		return s.cost(b.Left)
	}
	return s.cost(item)
}

// fits says whether a volume has room. What takes none only has to be read back, so it does
// not matter that the volume is full. An item that a job has begun to write there is
// completed there also if the volume has less free by now than keeps it open.
func (p *planner) fits(s *space, item *Item, size int64) bool {
	return size == 0 || size <= s.room && (!s.Closes || p.writing(s, item))
}

// writing says whether a volume has something of an item that nobody has read back yet, so
// a job was cancelled while it wrote that.
func (p *planner) writing(s *space, item *Item) bool {
	b := p.Begun[item.ID]
	return b.Volume == s.Number && (b.Left != nil || b.Unread)
}

// placePart puts as much of a file as fits onto a volume. It returns true if that was the
// last part.
func (p *planner) placePart(s *space, item *Item, from int64) (last bool) {
	length := min(item.Bytes-from, s.longest())
	if length <= 0 {
		return false
	}
	last = from+length == item.Bytes
	s.Part = &Part{Item: item.ID, From: from, Length: length, Last: last}
	s.add(length, s.costOfPart(length))
	p.waiting -= length
	if last {
		delete(p.from, item.ID)
	} else {
		p.from[item.ID] = from + length
	}
	return last
}

func (p *planner) finish(s *space) {
	if s.Used() {
		s.Size += s.fixed
		s.Free = max(s.Free-s.Size, 0) // less than the description takes, if the tape is full already
		s.Closes = Closes(s.Capacity, s.Free, p.Rules.KeepOpenAbove)
	}
	s.Items = slices.Clip(s.Items)
	p.Volumes = append(p.Volumes, s.Volume)
}

// space is a volume that is being filled.
type space struct {
	Volume
	room              int64 // for items, with what comes on top of their content
	fixed             int64 // see newOverhead
	perFile, perEntry int64
	piece             int64 // see Piece
	empty             bool  // see Open
}

func (p *planner) newSpace(number int) *space {
	return p.space(Volume{Number: number, New: true, Capacity: p.Capacity, Free: p.Capacity}, 0, false)
}

func (p *planner) space(v Volume, files int64, empty bool) *space {
	o := newOverhead(v.Capacity, files, p.CatalogFiles, p.SummaryBytes, p.SummaryPictures, p.PreviewBytes)
	if empty {
		// It got its first description with the format, and has that much less free. If that
		// counted twice, an item that has just enough room on a new tape would not fit any more
		// as soon as the tape is formatted for it, and the same on every other tape.
		o.fixed -= o.description
	}
	v.Keeps = endReserve(v.Capacity) + o.fixed
	return &space{
		Volume: v, room: v.Free - endReserve(v.Capacity) - o.fixed, fixed: o.fixed, perFile: o.perFile, perEntry: o.perEntry,
		piece: Piece(v.Capacity),
	}
}

// cost is what an item takes on the tape.
func (s *space) cost(item *Item) int64 {
	extra := item.Extra + int64(item.Files)*s.perFile + int64(item.Entries)*s.perEntry
	if item.Bytes > math.MaxInt64-extra {
		return math.MaxInt64
	}
	return item.Bytes + extra
}

// costOfPart is what a part of a file takes, in its pieces.
func (s *space) costOfPart(length int64) int64 {
	return length + (length+s.piece-1)/s.piece*(s.perFile+s.perEntry)
}

// longest is how much of a file that is split fits.
func (s *space) longest() int64 {
	each := s.perFile + s.perEntry
	return s.room - (s.room+s.piece+each-1)/(s.piece+each)*each
}

func (s *space) add(bytes, size int64) {
	s.Bytes += bytes
	s.Size += size
	s.room -= size
}
