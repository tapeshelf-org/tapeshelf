package jobs

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// VolumeState is how a volume and its copies are.
type VolumeState struct {
	Title   string // "Vol. 2"
	Planned bool   // nothing of it is on a tape, and Copies is empty
	Tape    string // of the first copy that counts, or "" if it is planned
	Used    string // "1.46 TB", or "" if nothing on it counts
	Is      string // "full"
	Long    string // Is for a page with more room: "full · closed"
	Pct     int
	Fill    ui.Fill

	// Have is how many copies protect the volume, and Want how many there should be.
	Have, Want int
	Copies     []CopyState
}

// CopyState is what becomes of a copy that a volume lacks.
type CopyState struct {
	Text string // "copy 2 queued", or with the reason "copy 2 needs a blank tape"
	Tape string // of a copy in the queue
	// Tone is Bad if the copy does not come by itself, Warn if it does, and Muted if it is not time.
	Tone ui.Tone
	URL  string // where somebody can add the job, or "" if no job is missing
	// news is false if the state of the volume or of its job says so already.
	news bool
}

// CopyTone is the colour for the number of copies.
func (v VolumeState) CopyTone() ui.Tone {
	switch {
	case len(v.Copies) > 0:
		return v.Copies[0].Tone
	case v.Have > 1:
		return ui.Ok
	}
	return ui.Muted
}

// CopyText is what the volume lacks: "copy 2 queued · T106", or "".
func (v VolumeState) CopyText() string {
	var all []string
	for _, c := range v.Copies {
		all = append(all, format.Dots(c.Text, c.Tape))
	}
	return strings.Join(all, " · ")
}

// CopyURL is where somebody can add the job for the first copy that needs one, or "".
func (v VolumeState) CopyURL() string {
	for _, c := range v.Copies {
		if c.URL != "" {
			return c.URL
		}
	}
	return ""
}

// Volume says how a volume of c is.
func (k Known) Volume(c collection.Collection, v library.Volume) VolumeState {
	s := VolumeState{Title: copy.CollectionVolumeName(v.Numbers())}
	if v.State == library.VolumePlanned {
		s.Planned, s.Is = true, copy.CollectionVolumeQueued
		if i := slices.IndexFunc(v.Copies, func(one library.Copy) bool { return one.Tape != "" }); i >= 0 {
			s.Is, s.Long = copy.CollectionVolumeQueuedFor(v.Copies[i].Tape), copy.CollectionVolumeQueuedOn(v.Copies[i].Tape)
		}
		s.Long = cmp.Or(s.Long, s.Is)
		return s
	}
	s.Have, s.Want = v.GoodCopies(), len(v.Copies)+v.OlderSets
	if v.Chains {
		s.Want = max(s.Have, c.Copies)
	}
	// The tape whose Usage the volume has. A lost one is only named if there is no other.
	if i := slices.IndexFunc(v.Copies, func(one library.Copy) bool { return one.State == library.CopyWritten }); i >= 0 {
		s.Tape = v.Copies[i].Tape
	} else if v.OnlyOlder {
		s.Tape = v.Older[0].Tape
	} else if len(v.Copies) > 0 {
		s.Tape = v.Copies[0].Tape
	}
	if empty := v.Empty(); empty != nil {
		s.Is = copy.CollectionVolumeEmpty
		if empty.Works {
			s.Is, s.Long = copy.CollectionVolumeBeing, copy.CollectionVolumeWritten
		}
		s.Long = cmp.Or(s.Long, s.Is)
		return s
	}
	s.Used, s.Pct, s.Fill = format.Bytes(v.Usage.Used()), format.Percent(v.Usage.Used(), v.Usage.Capacity), ui.FillGrey
	switch {
	case v.State == library.VolumeReplaced:
		s.Is, s.Long = copy.CollectionVolumeReplaced, copy.CollectionVolumeReplaced
		return s // its files are in another volume, whose copies count
	case v.OnlyOlder:
		s.Is = copy.CollectionVolumeLeft
	case s.Have == 0:
		s.Is, s.Used, s.Pct, s.Fill = copy.CollectionVolumeLost, "", 0, ui.FillRed
	case v.State == library.VolumeOpen:
		s.Is, s.Fill = copy.CollectionVolumeOpen, ui.FillAccent
	default: // library.VolumeClosed
		s.Is, s.Long = copy.CollectionVolumeFull, copy.CollectionVolumeClosed
	}
	s.Long = cmp.Or(s.Long, s.Is)
	s.Copies = k.copies(c, v)
	return s
}

// copies says what becomes of each copy that a volume lacks, the most urgent first.
func (k Known) copies(c collection.Collection, v library.Volume) (all []CopyState) {
	if v.State == library.VolumePlanned || v.State == library.VolumeReplaced {
		return nil
	}
	have := v.GoodCopies()
	source := slices.ContainsFunc(v.Copies, func(one library.Copy) bool { return one.State == library.CopyWritten })
	var numbers []int // of the copies that all has
	for _, one := range v.Copies {
		n := strconv.Itoa(one.Number)
		s := CopyState{Tone: ui.Warn, news: true}
		switch {
		case one.Complete(), one.State == library.CopyWritten && one.Number == 1:
			continue
		case one.Queued():
			s.Text, s.Tape = copy.CollectionVolumeCopyQueued(n), one.Tape
		case one.Works:
			s.Text, s.news = copy.CollectionVolumeCopyMaking(n), false
		case one.Incomplete && one.Job != 0:
			s.Text, s.news = copy.CollectionVolumeCopyRests(n), false
		case one.Incomplete:
			s = k.without(c, v, one.Number, copy.CollectionVolumeCopyBegun(n))
		case one.State == library.CopyLost:
			if v.Chains && have > 0 {
				continue // no copy replaces this tape; the next snapshot begins another one
			}
			s = k.without(c, v, one.Number, copy.CollectionVolumeCopyLost(n))
		case v.Chains || !source || have >= c.Copies || one.Number > c.Copies:
			continue // nothing can be copied, or nobody wants it
		case v.State == library.VolumeOpen:
			s = CopyState{Text: copy.CollectionVolumeCopyLater(n), Tone: ui.Muted}
		default:
			s = k.without(c, v, one.Number, "")
		}
		all, numbers = append(all, s), append(numbers, one.Number)
	}
	if v.Chains && have > 0 && v.Empty() == nil && newest(c, v) {
		all = append(all, k.chains(c, v, c.Copies-have-len(numbers), numbers)...)
	}
	urgent := []ui.Tone{ui.Bad, ui.Warn, ui.Muted}
	slices.SortStableFunc(all, func(a, b CopyState) int { return slices.Index(urgent, a.Tone) - slices.Index(urgent, b.Tone) })
	return all
}

// newest says whether v has the last snapshots of c. Only the newest snapshot still goes on another
// tape, so the older volumes stay as they are.
func newest(c collection.Collection, v library.Volume) bool {
	return !slices.ContainsFunc(c.Volumes, func(other library.Volume) bool {
		return other.Number > v.Number && other.State != library.VolumePlanned && other.State != library.VolumeReplaced
	})
}

// chains says what becomes of the missing chains of snapshots. besides are the numbers of those of
// which something is said already.
func (k Known) chains(c collection.Collection, v library.Volume, missing int, besides []int) (all []CopyState) {
	for number := 1; number <= c.Copies && len(all) < missing; number++ {
		if slices.Contains(besides, number) || slices.ContainsFunc(v.Good(), func(one library.Copy) bool { return one.Number == number }) {
			continue
		}
		s := CopyState{Text: copy.CollectionVolumeCopyNextSnap(strconv.Itoa(number)), Tone: ui.Muted}
		if i := slices.IndexFunc(k.Chains, func(due app.ChainDue) bool { return due.Collection == c.ID && due.Copy == number }); i >= 0 {
			s = because(number, "", k.Chains[i].Reason, WhyNoChain(k.Chains[i]))
			s.Tone = ui.Warn // the next snapshot goes there in any case
		}
		all = append(all, s)
	}
	return all
}

// without is about a copy that no job makes. is says what has become of it, "copy 2 lost", or is ""
// if there never was one.
func (k Known) without(c collection.Collection, v library.Volume, number int, is string) CopyState {
	i := slices.IndexFunc(k.Copies, func(due app.CopyDue) bool {
		return due.Collection == c.ID && due.Copy == number && due.From.ID != "" &&
			slices.ContainsFunc(v.Copies, func(one library.Copy) bool { return one.Tape == due.From.ID })
	})
	if i < 0 {
		return CopyState{Text: cmp.Or(is, copy.CollectionVolumeCopyMissing(strconv.Itoa(number))), Tone: ui.Bad, news: true}
	}
	return because(number, is, k.Copies[i].Reason, WhyNoCopy(k.Copies[i]))
}

func because(number int, is string, reason collection.WhyNot, why Why) CopyState {
	s, n := CopyState{Tone: ui.Bad, URL: routes.Jobs() + "#" + notQueuedID, news: true}, strconv.Itoa(number)
	short := why.Short
	switch reason {
	case collection.NotYet:
		short = copy.CollectionVolumeCopySoon
		if is == "" {
			s.Tone = ui.Warn
		}
	case copying.NotChecked:
		short = copy.CollectionVolumeCopyCheck
	case collection.NotBlank, collection.NotDrivable, copying.NotStaged:
	default: // these words do not go on with a sentence about the copy
		is = cmp.Or(is, copy.CollectionVolumeCopyMissing(n))
	}
	if is == "" {
		s.Text = copy.CollectionVolumeCopy(n, short)
	} else {
		s.Text = copy.CollectionVolumeCopyWhy(is, short)
	}
	return s
}

// CopyNote says what volumes lack.
type CopyNote struct {
	Volumes string // "Vol. 2", or "5 volumes"
	Copy    string // "copy 2 needs a blank tape"
	Tone    ui.Tone
	URL     string // that of CopyState
}

// shownVolumes is how many volumes a CopyNote names.
const shownVolumes = 4

// CopyNotes says which volumes of a collection lack a copy, the most urgent first. Volumes of which
// the same is true share a note. With news, what comes by itself later is left out, and what a job is
// doing.
func (k Known) CopyNotes(c collection.Collection, news bool) []CopyNote {
	var notes []CopyNote
	names := map[string][]string{}
	for _, v := range c.Volumes {
		for _, s := range k.copies(c, v) {
			if news && !s.news {
				continue
			}
			if names[s.Text] == nil {
				notes = append(notes, CopyNote{Copy: s.Text, Tone: s.Tone, URL: s.URL})
			}
			names[s.Text] = append(names[s.Text], copy.CollectionVolumeName(v.Numbers()))
		}
	}
	urgent := []ui.Tone{ui.Bad, ui.Warn, ui.Muted}
	slices.SortStableFunc(notes, func(a, b CopyNote) int { return slices.Index(urgent, a.Tone) - slices.Index(urgent, b.Tone) })
	for i, note := range notes {
		notes[i].Volumes = strings.Join(names[note.Copy], ", ")
		if n := len(names[note.Copy]); n > shownVolumes {
			notes[i].Volumes = copy.CollectionSettingsVolumes(format.Count(n))
		}
	}
	return notes
}

// NextVolume is the volume after the last one.
type NextVolume struct {
	Title, Note string
	// ByAmount means that it begins as soon as enough is waiting, and something waits.
	ByAmount bool
}

// NextVolume says when the next volume begins. It says nothing if that is planned already, or if no
// tape is planned for the collection.
func (k Known) NextVolume(c collection.Collection) (NextVolume, bool) {
	a := c.Settings.Archive
	if a == nil || c.State != collection.Active || len(c.Folders) == 0 {
		return NextVolume{}, false
	}
	var open *library.Volume
	last := 0
	for i, v := range c.Volumes {
		last = max(last, v.Number)
		if v.State == library.VolumePlanned {
			return NextVolume{}, false
		}
		if v.GetsMore() && open == nil {
			open = &c.Volumes[i]
		}
	}
	next := NextVolume{Title: copy.CollectionVolumeName(strconv.Itoa(last + 1))}
	switch waits := c.Statistics.WaitingBytes; {
	case open != nil:
		next.Note = copy.CollectionVolumeAfter(copy.CollectionVolumeName(open.Numbers()))
	case waits == 0 && a.NewItems == collection.ItemsLater:
		next.Note = copy.CollectionVolumeNextTick
	case waits < a.StartVolumeAt:
		next.Note, next.ByAmount = copy.CollectionVolumeAt(format.Bytes(a.StartVolumeAt)), waits > 0
	case waits > 0:
		next.Note = copy.CollectionVolumeEnough
	default:
		next.Note = copy.CollectionVolumeNextItem
	}
	return next, true
}
