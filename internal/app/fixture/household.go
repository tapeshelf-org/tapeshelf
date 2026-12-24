package fixture

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/label"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/notify"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
)

const (
	gb = int64(1e9)
	// lto5 is the capacity of an LTO-5 tape.
	lto5 = 1500 * gb
	// user is who has added the jobs that tapeshelf did not add by itself.
	user = "mikolaj"
)

// The ids of the collections and places.
const (
	ps5    = "ps5"
	ps4    = "ps4"
	retro  = "retro-games"
	photos = "photos"
	family = "family-archive"
	docs   = "projects-docs"

	home        = "home"
	familyHouse = "family-house"
)

// household has the facts of a scenario. Its methods compute everything else.
type household struct {
	collections []collected
	tapes       []library.Tape // by number
	jobs        []job.Job      // in the order of app.App.Jobs
	promised    []promise
	drives      []drives.Drive
	places      []library.Place
	trips       []library.Trip
	// contents is what each tape has. A copy has the same as its original and is not
	// here.
	contents map[string]contents
	details  map[string]onTape       // see tapeDetails
	gone     map[string][]run        // see goneFrom
	setbacks map[int64][]app.Setback // what has held up jobs, by their numbers
	blank    int                     // tapes on the shelf, as the user has counted them
	scan     scan.Status
	backupAt *time.Time     // the last backup of the catalog, or nil
	tested   notify.Channel // through which a test message got during the setup
	// undecided are the folders that belong to no collection and were not left out
	// either.
	undecided []storage.Node
	// summaries are what the exporters of some collections have said.
	summaries map[string]*catalog.Summary
	// cloudUnseen means that no scan has looked into the cloud mount, so that nobody knows
	// what is in it.
	cloudUnseen bool
	noStaging   bool // nothing is mounted at the staging folder
	// agents are the computers with drives that are connected, and what happened last to
	// one; see another_computer.go.
	agents remote.HubState
}

// collected is a collection with the facts that its statistics come from.
type collected struct {
	collection.Collection
	waiting contents // what no tape has, also while a job writes it
	later   contents // what no tape has because the user keeps it for later
	// laterSince is when a scan found the first of later.
	laterSince *time.Time
	// gone are the files that a tape has and the NAS does not have any more.
	gone int64
	// moved and deleted are those of them that a scan found since the last tape was written.
	moved, deleted contents
	// onNAS is for a snapshot collection, whose tapes have old versions too. Of the
	// other kinds, the NAS has what is on tape and what waits.
	onNAS     contents
	snapshots []app.Snapshot // the newest first
}

type contents struct{ bytes, items, files int64 }

func (c contents) plus(o contents) contents {
	return contents{c.bytes + o.bytes, c.items + o.items, c.files + o.files}
}

// promise is a tape that a job in the queue is going to write.
type promise struct {
	job          int64
	tape         string
	collection   string
	volume, copy int
}

func at(year int, month time.Month, day, hour, minute int) time.Time {
	return time.Date(year, month, day, hour, minute, 0, 0, Now.Location())
}

// on is a time on the day of the mockups.
func on(hour, minute int) time.Time { return at(2026, time.December, 18, hour, minute) }

func (h *household) collection(id string) *collected {
	i := slices.IndexFunc(h.collections, func(c collected) bool { return c.ID == id })
	if i < 0 {
		panic("fixture: there is no collection " + id)
	}
	return &h.collections[i]
}

func (h *household) tape(id string) *library.Tape {
	i := slices.IndexFunc(h.tapes, func(t library.Tape) bool { return t.ID == id })
	if i < 0 {
		panic("fixture: there is no tape " + id)
	}
	return &h.tapes[i]
}

func (h *household) volumeName(collection string, volume int) string {
	return fmt.Sprintf("%s Vol. %d", h.collection(collection).LabelName, volume)
}

// add adds a collection with its folders. A folder without a size has everything.
func (h *household) add(id, name string, kind collection.Kind, colour label.Colour, copies int, settings collection.Settings, folders ...collection.Folder) *collected {
	for i := range folders {
		folders[i].ID = int64(10*len(h.collections) + i + 1)
		folders[i].IncludeSubfolders = true
	}
	h.collections = append(h.collections, collected{Collection: collection.Collection{
		ID: id, Name: name, LabelName: name, Colour: colour, Kind: kind, State: collection.Active, Copies: copies,
		Settings: settings, Folders: folders, Version: 1, CreatedAt: at(2025, time.December, 8, 19, 30),
	}})
	return &h.collections[len(h.collections)-1]
}

// write adds a tape that was formatted on a day. What it gets afterwards is set by
// the caller.
func (h *household) write(id, collection string, volume, copy int, place string, used int64, formatted time.Time) *library.Tape {
	number := strings.TrimPrefix(id, "T")
	t := library.Tape{
		ID: id, Row: int64(len(h.tapes) + 1), Barcode: barcode(id, 5), Generation: 5,
		Cartridge: "HP-S26" + number + "7714", UUID: "5a7e0000-0000-4000-8000-000000000" + number,
		Collection: collection, Volume: volume, Copy: copy, Name: h.volumeName(collection, volume),
		Condition: library.OK, Place: place, Usage: tape.Usage{Capacity: lto5, Free: lto5 - used},
		FormattedAt: formatted, WrittenAt: &formatted, LabelPrinted: true, Version: 1,
	}
	h.tapes = append(h.tapes, t)
	return &h.tapes[len(h.tapes)-1]
}

func barcode(id string, generation tape.Generation) string {
	return fmt.Sprintf("T%05sL%d", strings.TrimPrefix(id, "T"), generation)
}

// fill closes a tape whose last files were written and read back on a day.
func fill(t *library.Tape, day time.Time) {
	t.Full, t.WrittenAt, t.CheckedAt = true, &day, &day
}

// checkEveryMonths is the default of the setting.
const checkEveryMonths = 12

// finish derives what follows from the facts. The rules are those of the packages
// library and job.
func (h *household) finish() *household {
	for i := range h.tapes {
		t := &h.tapes[i]
		last := t.FormattedAt
		if t.CheckedAt != nil {
			last = *t.CheckedAt
		}
		next := last.AddDate(0, checkEveryMonths, 0)
		t.NextCheckAt = &next
		switch {
		case !next.After(Now):
			t.State = library.StateCheckDue
		case t.Full:
			t.State = library.StateFull
		default:
			t.State = library.StateOpen
		}
	}
	h.sizeJobs()
	for i := range h.places {
		for _, t := range h.tapes {
			if t.Place == h.places[i].ID {
				h.places[i].Tapes++
			}
		}
	}
	for i := range h.collections {
		c := &h.collections[i]
		if h.scan.Report.Result == scan.Complete {
			for j := range c.Folders {
				c.Folders[j].ScannedAt = h.scan.StartedAt
			}
		}
		var onTape contents
		for _, t := range h.tapes {
			if t.Collection == c.ID && t.Copy == 1 {
				onTape = onTape.plus(h.contents[t.ID])
				c.Statistics.OnTapeBytes += t.Usage.Used()
			}
		}
		onNAS := onTape.plus(c.waiting).plus(c.later)
		onNAS.bytes = c.Statistics.OnTapeBytes + c.waiting.bytes + c.later.bytes
		onNAS.files -= c.gone
		if c.Kind == collection.Snapshot {
			onNAS = c.onNAS
		}
		c.Statistics.ItemCounts = catalog.ItemCounts{Items: onNAS.items, WaitingItems: c.waiting.items, LaterItems: c.later.items}
		c.Statistics.Totals = catalog.Totals{
			Files: onNAS.files, Bytes: onNAS.bytes, WaitingFiles: c.waiting.files, WaitingBytes: c.waiting.bytes,
			LaterFiles: c.later.files, LaterBytes: c.later.bytes, Gone: c.gone,
		}
		for j := range c.Folders {
			if c.Folders[j].Size == nil {
				c.Folders[j].Size = &c.Statistics.Bytes
			}
		}
	}
	return h
}

// sizeJobs says how much the jobs in the queue move.
func (h *household) sizeJobs() {
	waiting := map[string]int64{} // what no job has taken yet, by collection
	for _, c := range h.collections {
		waiting[c.ID] = c.waiting.bytes
	}
	for _, j := range h.jobs {
		if j.State == job.Running {
			waiting[j.Collection] -= j.Progress.Total.Bytes
		}
	}
	for _, p := range h.promised {
		i := slices.IndexFunc(h.jobs, func(j job.Job) bool { return j.ID == p.job })
		if i < 0 {
			continue
		}
		bytes := min(waiting[p.collection], lto5)
		if p.copy > 1 {
			bytes = h.tape(h.copyOf(p.collection, p.volume, 1).Tape).Usage.Used()
		} else {
			waiting[p.collection] -= bytes
		}
		h.jobs[i].Progress = &job.Progress{Total: job.Amount{Bytes: bytes}}
	}
}

// queue adds a job that writes a new tape.
func (h *household) queue(j job.Job, p promise) {
	name := fmt.Sprintf("%s · Vol. %d", h.collection(p.collection).LabelName, p.volume)
	j.Kind, j.Title, j.Tapes = "write", name+" → new tape "+p.tape, []string{p.tape}
	if p.copy > 1 {
		original := h.copyOf(p.collection, p.volume, 1).Tape
		j.Kind, j.Tapes = "copy", []string{original, p.tape}
		j.Title = fmt.Sprintf("Copy %d of %s → new tape %s", p.copy, h.volumeName(p.collection, p.volume), p.tape)
	}
	p.job, j.Collection, j.State = j.ID, p.collection, job.Queued
	h.promised = append(h.promised, p)
	h.wait(j)
}

// wait adds a job at the end of those that wait for their turn.
func (h *household) wait(j job.Job) {
	for _, other := range h.jobs {
		if other.Position > 0 {
			j.Position = other.Position
		}
	}
	j.Position++
	if j.CreatedAt.IsZero() {
		j.CreatedAt = on(21, 5)
	}
	h.jobs = append(h.jobs, j)
}

// load puts a tape into the first drive, which works for a job.
func (h *household) load(id string, jobID int64) {
	t, d := h.tape(id), &h.drives[0]
	d.State, d.Job = drives.StateBusy, jobID
	d.Loaded = &drives.Loaded{Tape: t.ID, LTFS: true, Cartridge: tape.Tape{
		Cartridge: t.Cartridge, Generation: t.Generation, Content: tape.ContentVolume, Label: t.Name,
		Volume: tape.VolumeInfo{UUID: t.UUID, Name: t.Name, Barcode: t.Barcode},
	}}
}

// volumes returns the volumes of a collection that have a tape or a job.
func (h *household) volumes(id string) []library.Volume {
	var all []library.Volume
	for number := 1; h.copyOf(id, number, 1).State != library.CopyPlanned; number++ {
		v := library.Volume{Collection: id, Number: number, State: library.VolumePlanned, Chains: h.collection(id).Kind == collection.Snapshot}
		for c := 1; c <= h.collection(id).Copies || h.copyOf(id, number, c).State != library.CopyPlanned; c++ {
			v.Copies = append(v.Copies, h.copyOf(id, number, c))
		}
		if v.Chains {
			v.Holders = slices.DeleteFunc(slices.Clone(v.Copies), func(one library.Copy) bool { return one.State != library.CopyWritten || one.Empty })
		}
		if first := v.Copies[0]; first.State == library.CopyWritten {
			t := h.tape(first.Tape)
			v.State, v.Usage, v.Row, v.Generation = library.VolumeOpen, t.Usage, t.Row, t.Generation
			if t.Full {
				v.State = library.VolumeClosed
			}
			if t.Chain != t.ID {
				v.Continues = t.Chain
			}
		}
		all = append(all, v)
	}
	return all
}

func (h *household) copyOf(collection string, volume, number int) library.Copy {
	for _, t := range h.tapes {
		if t.Collection == collection && t.Volume == volume && t.Copy == number {
			one := library.Copy{Number: number, Tape: t.ID, Place: t.Place, State: library.CopyWritten}
			if t.WrittenAt == nil { // a job writes the first files
				one.Incomplete, one.Empty = true, true
				for _, j := range h.jobs {
					if slices.Contains(j.Tapes, t.ID) {
						one.Job, one.Works = j.ID, j.State == job.Running
					}
				}
			}
			return one
		}
	}
	for _, p := range h.promised {
		if p.collection == collection && p.volume == volume && p.copy == number {
			return library.Copy{Number: number, Tape: p.tape, Place: home, State: library.CopyQueued}
		}
	}
	return library.Copy{Number: number, State: library.CopyPlanned}
}

// Totals are the numbers that several screens show, such as the tiles of Overview.
type Totals = app.Totals

// Totals computes the numbers of the scenario.
func (a *App) Totals() Totals {
	h := a.home
	t := Totals{BlankTapes: app.BlankTapes{Blank: h.blank, Planned: len(h.promised)}}
	for _, c := range h.collections {
		t.OnTape += c.Statistics.OnTapeBytes
		t.Waiting += c.waiting.bytes
		t.Later += c.later.bytes
		if c.waiting.bytes > 0 {
			t.WaitingIn++
		}
		for _, v := range h.volumes(c.ID) {
			written, away := 0, false
			for _, one := range v.Copies {
				if one.State == library.CopyWritten {
					written++
					away = away || one.Place != home
				}
			}
			t.ForCopies += len(v.MissingCopies())
			if v.Empty() != nil {
				t.Begun++
				continue
			}
			if written == 0 {
				t.NewVolumes++
				continue
			}
			t.Volumes++
			t.Copies += written - 1
			if written == 1 {
				t.OneCopy++
				if c.Copies > 1 {
					t.ShouldHaveMore++
				}
			}
			if !away {
				t.OnlyAtHome += v.Usage.Used()
				t.OnlyAtHomeVolumes++
			}
		}
	}
	// The mockups count no tape to spare.
	t.ToBuy = app.TapesToBuy(t.Needed(), t.Blank, 0)
	return t
}
