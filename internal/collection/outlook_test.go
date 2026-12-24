package collection_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

func (l *library) outlook(set collection.SnapshotChanges, tapes collection.Tapes) *collection.ChainOutlook {
	l.t.Helper()
	o, err := l.ChainOutlook(l.t.Context(), "docs", collection.Changes{Snapshot: &set}, catalog.Amount{}, tapes)
	l.must(err)
	return o
}

// choices has a line for each number of tapes: "2: 1535 GB, 51 snapshots, 153 and 76 months".
func choices(o *collection.ChainOutlook) string {
	var all []string
	for _, c := range o.Choices {
		text := fmt.Sprintf("%d: ", c.Tapes)
		switch {
		case !c.Fits:
			text += fmt.Sprintf("a full copy needs %d", o.FullTapes)
		case c.Snapshots == 0:
			text += fmt.Sprintf("%d GB", c.Room/gb)
		default:
			more, longer := "", ""
			if c.More {
				more = "more than "
			}
			if c.Longer {
				longer = "more than "
			}
			text += fmt.Sprintf("%d GB, %s%d snapshots, %d and %s%d months", c.Room/gb, more, c.Snapshots, c.Months, longer, c.TapeMonths)
		}
		all = append(all, text)
	}
	return strings.Join(all, "; ")
}

// edited returns a collection of 1,300 GB in which 30 GB change before each snapshot, and takes the first
// one of them.
func edited(t *testing.T, chainTapes int) (c *chains, edit func()) {
	c = newDocs(t, chainTapes)
	clear(c.files)
	for i := range 43 {
		c.files[fmt.Sprintf("docs/%02d/f", i)] = docFile{fmt.Sprint("first ", i), 30}
	}
	c.files["docs/rest/f"] = docFile{"rest", 10}
	n := 0
	edit = func() {
		n++
		c.files[fmt.Sprintf("docs/%02d/f", n)] = docFile{fmt.Sprint("edited ", n), 30}
	}
	c.takes("Vol. 1, tape 1 of " + fmt.Sprint(chainTapes) + ", 1300 GB, new, full copy")
	return c, edit
}

// The case that the owner asked about. The snapshots are taken, so the test also shows that as many fit on a
// tape as the numbers say.
func TestChainOutlook(t *testing.T) {
	t.Parallel()
	c, edit := edited(t, 1)
	unknown := "1: 117 GB; 2: 1535 GB; 3: 2953 GB"
	o := c.outlook(collection.SnapshotChanges{}, lto5)
	if got := choices(o); got != unknown || o.Each != nil || !o.Tight || o.Chosen.Tapes != 1 || o.Stored != 1 || fmt.Sprint(o.Tapes) != "[T001]" {
		t.Errorf("with only a full copy: %s, %+v", got, o)
	}
	for range 3 {
		edit()
		c.takes("Vol. 1, tape 1 of 1, 30 GB")
	}
	const known = "1: 117 GB, 4 snapshots, 12 and 12 months; 2: 1535 GB, 51 snapshots, 153 and 76 months; 3: 2953 GB, 98 snapshots, 294 and 98 months"
	o = c.outlook(collection.SnapshotChanges{}, lto5)
	if got := choices(o); got != known || o.Full.Bytes != 1300*gb || o.Each.Bytes != 30*gb || o.SoFar || !o.Tight || o.TooLarge || o.FitsFrom != 5 || o.Assumed {
		t.Errorf("after 4 snapshots: %s, %+v", got, o)
	}
	next := func(o *collection.ChainOutlook) string {
		one := func(n *collection.ChainNext) string {
			if n == nil {
				return "unknown"
			}
			return fmt.Sprintf("%d GB, new tape %t, new chain %t", n.Amount.Bytes/gb, n.NewTape, n.NewChain)
		}
		return one(o.NextStored) + " / " + one(o.Next)
	}
	// Nothing has changed since the last scan, so the next snapshot is judged by the ones before.
	two := c.outlook(collection.SnapshotChanges{ChainTapes: new(2)}, lto5)
	if got, want := next(two), "1300 GB, new tape true, new chain true / 30 GB, new tape true, new chain false"; got != want || two.Tight || two.Chosen != two.Choices[1] || two.Stored != 1 {
		t.Errorf("with 2 tapes, the next snapshot is %s, want %s: %+v", got, want, two)
	}
	edit()
	c.takes("Vol. 2, tape 1 of 1, 1300 GB, new, full copy")

	// The other settings.
	for _, tt := range []struct {
		when string
		set  collection.SnapshotChanges
		want string
	}{
		{"every month", collection.SnapshotChanges{EveryMonths: new(1)}, "1: 117 GB, 4 snapshots, 4 and 4 months; 2: 1535 GB, 51 snapshots, 51 and 25 months; 3: 2953 GB, 98 snapshots, 98 and 32 months"},
		{"32 tapes", collection.SnapshotChanges{ChainTapes: new(32)}, known + "; 32: 44071 GB, more than 100 snapshots, 300 and 136 months"},
		// The number of tapes does not matter then.
		{"everything", collection.SnapshotChanges{Mode: new(collection.SnapshotFull)}, "1: 117 GB, 1 snapshots, 3 and 3 months; 2: 1535 GB, 1 snapshots, 3 and 3 months; 3: 2953 GB, 1 snapshots, 3 and 3 months"},
	} {
		if got := choices(c.outlook(tt.set, lto5)); got != tt.want {
			t.Errorf("%s: %s, want %s", tt.when, got, tt.want)
		}
	}

	// The tapes decide everything.
	lto7 := collection.Tapes{New: 7, Append: tape.Generation(7).Writes}
	if o := c.outlook(collection.SnapshotChanges{}, lto7); o.Generation != 7 || o.Chosen.Room/gb != 4402 || !o.Chosen.More || o.Tight {
		t.Errorf("with an LTO-7 drive: %+v", o)
	}
	o = c.outlook(collection.SnapshotChanges{}, collection.Tapes{})
	if !o.Assumed || o.Generation != 5 || choices(o) != known || o.Next != nil {
		t.Errorf("without a drive: %s, %+v", choices(o), o)
	}

	c.must(c.Stop(t.Context(), "docs"))
	if o := c.outlook(collection.SnapshotChanges{}, lto5); o.Next != nil || o.NextStored != nil {
		t.Errorf("a stopped collection has a next snapshot: %+v", o)
	}
}

// A lower number ends a chain that has more tapes.
func TestChainOutlookOfALowerNumber(t *testing.T) {
	t.Parallel()
	c, edit := edited(t, 2)
	for range 3 {
		edit()
		c.takes("Vol. 1, tape 1 of 2, 30 GB")
	}
	edit()
	c.takes("Vol. 2, tape 2 of 2, 30 GB, new")
	o := c.outlook(collection.SnapshotChanges{ChainTapes: new(1)}, lto5)
	if fmt.Sprint(o.Tapes) != "[T001 T002]" || o.Stored != 2 || !o.Next.NewChain || o.Next.Amount.Bytes != 1300*gb || o.NextStored.NewTape || o.NextStored.Amount.Bytes != 30*gb {
		t.Errorf("with 1 tape instead of 2: %+v, then %+v, before %+v", o, o.Next, o.NextStored)
	}
	each := catalog.Amount{Files: 1, Bytes: 30 * gb}
	room, goesOn, err := c.RoomInChain(t.Context(), "docs", each)
	c.must(err)
	if on, err := c.RoomForSnapshots(t.Context(), "docs", each); err != nil || on != 46 || room != 46 || goesOn {
		t.Errorf("there is room for %d on the last tape and %d in the chain, which goes on: %v, %v", on, room, goesOn, err)
	}
	c.chainTapes(4)
	if room, goesOn, err := c.RoomInChain(t.Context(), "docs", each); err != nil || room != 46+2*47 || !goesOn {
		t.Errorf("with two more tapes, there is room for %d, and it goes on: %v, %v", room, goesOn, err)
	}
	if room, goesOn, err := c.RoomInChain(t.Context(), "docs", catalog.Amount{}); err != nil || room != 0 || !goesOn {
		t.Errorf("without a size, there is room for %d, and it goes on: %v, %v", room, goesOn, err)
	}
}

// Without snapshots of changes, only a long enough time says how much changes.
func TestChainOutlookBeforeTheChanges(t *testing.T) {
	t.Parallel()
	c, edit := edited(t, 1)
	scanned := func(after time.Duration) *collection.ChainOutlook {
		c.freeze()
		at := catalogtest.Now.Add(after)
		scan, err := c.catalog.StartScan(t.Context(), at)
		c.must(err)
		c.must(c.catalog.FinishScan(t.Context(), scan, at, []int64{1}))
		return c.outlook(collection.SnapshotChanges{}, lto5)
	}
	edit()
	const day = 24 * time.Hour
	if o := scanned(10 * day); o.Each != nil || o.Chosen.Snapshots != 0 {
		t.Errorf("10 days say nothing about 3 months: %+v", o)
	}
	if o := scanned(45 * day); o.Each == nil || !o.SoFar || o.Each.Bytes/gb != 60 || o.Chosen.Snapshots != 2 {
		t.Errorf("30 GB in half of the time: %+v", o)
	}
	if o := scanned(200 * day); o.Each.Bytes/gb != 30 || o.Chosen.Snapshots != 4 {
		t.Errorf("30 GB in more than the time: %+v", o)
	}
}

func TestChainOutlookOfOtherSizes(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "docs")
	l.create("Docs", collection.Snapshot, "docs")
	if o := l.outlook(collection.SnapshotChanges{}, lto5); o.Each != nil || o.Chosen.Snapshots != 0 || o.Tight || o.Full.Bytes != 0 {
		t.Errorf("without a scan: %+v", o)
	}
	l.sizes("docs", 1000, 50)
	if o := l.outlook(collection.SnapshotChanges{}, lto5); o.Tight || o.Chosen.Snapshots != 0 || o.Next != nil {
		t.Errorf("1,050 GB leave more than a quarter of a tape: %+v", o)
	}
	l.sizes("docs", 1000, 100)
	if o := l.outlook(collection.SnapshotChanges{}, lto5); !o.Tight {
		t.Errorf("1,100 GB leave less than a quarter of a tape: %+v", o)
	}
	if o := l.outlook(collection.SnapshotChanges{ChainTapes: new(2)}, lto5); o.Tight {
		t.Errorf("a second tape is room for changes: %+v", o)
	}
	l.sizes("docs", 1000, 1000, 1000)
	o := l.outlook(collection.SnapshotChanges{}, lto5)
	if got, want := choices(o), "1: a full copy needs 3; 2: a full copy needs 3; 3: 1253 GB"; got != want || !o.TooLarge || o.FitsFrom != 7 {
		t.Errorf("3 TB: %s, want %s; %+v", got, want, o)
	}
	_, err := l.ChainOutlook(t.Context(), "docs", collection.Changes{Snapshot: &collection.SnapshotChanges{ChainTapes: new(33)}}, catalog.Amount{}, lto5)
	wantFault(t, err, fault.BadRequest, "snapshot.chain_tapes")
	l.create("Games", collection.Archive)
	_, err = l.ChainOutlook(t.Context(), "games", collection.Changes{}, catalog.Amount{}, lto5)
	wantFault(t, err, fault.BadRequest, "kind")
	if o, err := l.ChainOutlook(t.Context(), "games", collection.Changes{Kind: new(collection.Snapshot)}, catalog.Amount{}, lto5); err != nil || o.Stored != 0 {
		t.Errorf("a collection that is going to be one of snapshots: %+v, %v", o, err)
	}
}

// What the dialog of the folders asks before anything is stored: a collection that does not exist yet, and one
// that gets more folders. OutlookOf says the same without a catalog.
func TestChainOutlookBeforehand(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "docs")
	l.create("Docs", collection.Snapshot, "docs")
	l.sizes("docs", 1000)
	l.complete("docs")
	snapshot := collection.Changes{Kind: new(collection.Snapshot)}
	for _, tt := range []struct {
		id    string
		set   collection.Changes
		more  int64
		tapes collection.Tapes
		want  string
	}{
		{"", snapshot, 1300, lto5, "1300 GB, tight; 1: 117 GB; 2: 1535 GB; 3: 2953 GB"},
		{"", snapshot, 5000, lto5, "5000 GB, too large; 1: a full copy needs 4; 2: a full copy needs 4; 3: a full copy needs 4"},
		{"", snapshot, 1000, collection.Tapes{}, "1000 GB; 1: 417 GB; 2: 1835 GB; 3: 3253 GB"},
		{"docs", collection.Changes{}, 300, lto5, "1300 GB, tight; 1: 117 GB; 2: 1535 GB; 3: 2953 GB"},
		{"docs", collection.Changes{}, 500, lto5, "1500 GB, too large; 1: a full copy needs 2; 2: 1335 GB; 3: 2753 GB"},
	} {
		more := catalog.Amount{Files: tt.more / 100, Bytes: tt.more * gb}
		o, err := l.ChainOutlook(t.Context(), tt.id, tt.set, more, tt.tapes)
		l.must(err)
		say := func(o *collection.ChainOutlook) string {
			text := fmt.Sprintf("%d GB", o.Full.Bytes/gb)
			if o.Tight {
				text += ", tight"
			}
			if o.TooLarge {
				text += ", too large"
			}
			return text + "; " + choices(o)
		}
		if got := say(o); got != tt.want || o.Assumed != (tt.tapes.New == 0) || o.TooLarge != (o.Full.Bytes > o.TapeRoom) {
			t.Errorf("%q with %d GB more: %s, want %s; %+v", tt.id, tt.more, got, tt.want, o)
		}
		set := collection.SnapshotSettings{EveryMonths: 3, Mode: "incremental", ChainTapes: 1}
		bare, err := collection.OutlookOf(set, 1, tt.set, tt.tapes.New, o.Full, nil)
		l.must(err)
		if got := say(bare); got != tt.want {
			t.Errorf("%d GB without a catalog: %s, want %s", o.Full.Bytes/gb, got, tt.want)
		}
		set.ChainTapes = 33
		_, err = collection.OutlookOf(set, 1, collection.Changes{Snapshot: &collection.SnapshotChanges{}}, 5, o.Full, nil)
		wantFault(t, err, fault.BadRequest, "snapshot.chain_tapes")
	}
}

// Snapshots without any change divide by nothing.
func TestChainOutlookWithoutChanges(t *testing.T) {
	t.Parallel()
	c, _ := edited(t, 1)
	for range 2 {
		c.takes("Vol. 1, tape 1 of 1, 0 GB")
	}
	o := c.outlook(collection.SnapshotChanges{}, lto5)
	if first := o.Chosen; o.Each == nil || o.Each.Bytes != 0 || !first.More || first.Snapshots != 100 || first.Months != 300 || !first.Longer || first.TapeMonths != 300 || o.Tight {
		t.Errorf("without changes: %+v", o)
	}
}

// The preview has the same numbers, also for a collection that does not exist yet.
func TestPreviewOfAChain(t *testing.T) {
	t.Parallel()
	l := newLibrary(t, "docs", "new")
	l.create("Docs", collection.Snapshot, "docs")
	l.sizes("docs", 1300)
	l.complete("docs")
	p := l.preview(collection.PreviewRequest{Collection: "docs", Snapshot: &collection.SnapshotChanges{ChainTapes: new(2)}, Copies: new(2), Tapes: lto5})
	if *p.TapesNeeded != 1 || p.Chain.Chosen.Tapes != 2 || p.Chain.Chosen.Room/gb != 1535 || p.Chain.Copies != 2 {
		t.Errorf("1,300 GB: %+v, %+v", p, p.Chain)
	}
	kind, folders := collection.Snapshot, []collection.NewFolder{{Path: l.path("new"), IncludeSubfolders: true}}
	request := collection.PreviewRequest{Kind: &kind, Folders: &folders, Tapes: lto5}
	if p := l.preview(request); p.Chain != nil {
		t.Errorf("a folder that nobody has scanned: %+v", p.Chain)
	}
	l.seen([]catalog.FolderStats{{Path: "new", Amount: catalog.Amount{Files: 100, Bytes: 5000 * gb}}})
	// The totals are enough to see that it cannot work.
	if p := l.preview(request); *p.TapesNeeded != 4 || p.TooLarge != nil || !p.Chain.TooLarge || p.Chain.FullTapes != 4 || p.Chain.FitsFrom != 7 {
		t.Errorf("5 TB: %d tapes, %+v", *p.TapesNeeded, p.Chain)
	}
	request.Tapes = collection.Tapes{}
	if p := l.preview(request); p.TapesNeeded != nil || !p.Chain.Assumed || !p.Chain.TooLarge {
		t.Errorf("5 TB without a drive: %+v", p.Chain)
	}
	kind = collection.Archive
	if p := l.preview(request); p.Chain != nil {
		t.Errorf("an archive has no chain: %+v", p.Chain)
	}
	if room := plan.Capacity(5); room != 1425*gb {
		t.Errorf("the numbers of this file are for tapes of 1,425 GB, not %d", room)
	}
}
