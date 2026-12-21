package recovery

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// PageVM is a page about one tape.
type PageVM struct {
	Shell   layout.ShellVM
	Header  ui.HeaderProps
	Content ui.LazyProps // Lost or Rebuild
	Loading string       // until it is there
}

// NoticeVM is a box that says what is so.
type NoticeVM struct {
	Kind        ui.BoxKind
	Title, Text string
	Pill        string
	Tone        ui.Tone
	Links       []ui.Link
	Actions     []ui.Action
}

// SourceVM is a place where files of the tape are, or are not.
type SourceVM struct {
	Number      string
	Title, Note string
	Link        ui.Link // below the note
	Amount      string
	Tone        ui.Tone // the colour of Amount
}

// data is what the pages about a tape need.
type data struct {
	plan       app.RecoveryPlan
	collection collection.Collection
	places     []library.Place
	trips      []library.Trip
	second     *app.SecondCopies // what follows if the collection keeps two copies; nil if it does not have the choice
	cannotRead bool              // no drive here can read the tape
}

// snapshots says whether the tape has snapshots, which nothing rebuilds.
func (d data) snapshots() bool {
	return d.collection.Kind == collection.Snapshot && d.plan.Snapshots != nil
}

// goesTo returns the name of the place to which somebody has packed a tape, or "".
func (d data) goesTo(t library.Tape) string {
	for _, trip := range d.trips {
		if t.Trip != 0 && trip.ID == t.Trip {
			return d.place(trip.To).Name
		}
	}
	return ""
}

func (d data) place(id string) library.Place {
	if i := slices.IndexFunc(d.places, func(p library.Place) bool { return p.ID == id }); i >= 0 {
		return d.places[i]
	}
	return library.Place{ID: id, Name: id}
}

// others are the other tapes from which the new one gets files. What still reads on the old one
// does not have to come from there.
func (d data) others() []library.OtherTape {
	if d.plan.Damage != nil {
		return d.plan.Damage.Others
	}
	return d.plan.Others
}

// copyAt is "T101, copy 2 at Family house".
func (d data) copyAt(t library.Tape) string {
	number := ""
	if t.Collection == d.plan.Tape.Collection && t.Volume == d.plan.Tape.Volume {
		number = copy.TapesCopyNumber(strconv.Itoa(t.Copy))
	}
	if to := d.goesTo(t); to != "" {
		return copy.RecoveryCopyAt(t.ID, number, to, true)
	}
	return copy.RecoveryCopyAt(t.ID, number, d.place(t.Place).Name, false)
}

// onNAS says what is known about the files on the NAS.
func (d data) onNAS(now time.Time) string {
	return join2(copy.RecoveryOnNAS(d.plan.Tape.ID, seen(d.plan, now)), d.notSeen())
}

// notSeen is empty if the last scan has seen all folders of the collection.
func (d data) notSeen() string {
	if d.plan.OnNAS.Files == 0 || len(d.plan.NotSeen) == 0 {
		return ""
	}
	return copy.RecoveryNotSeen(d.plan.NotSeen[0], len(d.plan.NotSeen)-1)
}

// join2 puts two sentences after each other. The second one can be empty.
func join2(a, b string) string { return strings.TrimSpace(a + " " + b) }

func files(n int64) string { return format.CountOf(n, "file", "files") }

func filesOrNone(a catalog.Amount) string {
	if a.Files == 0 {
		return ""
	}
	return files(a.Files)
}

// times is "about 2 h to read T001 and the NAS, then about 4 h to write, then about 3 h to read it
// back", or empty if nobody can say. One drive does one after the other.
func times(p app.RecoveryPlan) string {
	if p.Write == 0 || p.Check == 0 {
		return ""
	}
	var from []string
	for _, r := range p.Read {
		if !r.Away {
			from = append(from, cmp.Or(r.Tape, copy.RecoveryTheNAS))
		}
	}
	if len(from) == 0 {
		return copy.RecoveryTimes("", "", format.About(p.Write), format.About(p.Check))
	}
	read := p.ReadTime()
	if read == 0 {
		return ""
	}
	return copy.RecoveryTimes(format.About(read), copy.And(from...), format.About(p.Write), format.About(p.Check))
}

// timesWithWait is times with what waiting for the tapes that are away adds, which only the plan of
// the rebuild offers.
func timesWithWait(p app.RecoveryPlan) string {
	text := times(p)
	var away []string
	var more time.Duration
	for _, r := range p.Read {
		if r.Away {
			away, more = append(away, r.Tape), more+r.Takes
		}
		if r.Away && r.Takes == 0 {
			return text
		}
	}
	if text == "" || len(away) == 0 {
		return text
	}
	return text + ". " + copy.RecoveryWaitTime(copy.And(away...), format.About(more))
}

func day(t *time.Time, now time.Time) string {
	if t == nil {
		return ""
	}
	return format.Date(*t, now)
}

func seen(p app.RecoveryPlan, now time.Time) string {
	if p.ScannedAt == nil {
		return ""
	}
	return format.DateTime(*p.ScannedAt, now)
}

// nowhere is the source for the files that exist nowhere else.
func nowhere(p app.RecoveryPlan, title, note string, n catalog.Amount) SourceVM {
	s := SourceVM{Title: title, Note: note, Amount: files(n.Files) + " · " + format.Bytes(n.Bytes), Tone: ui.Bad}
	if p.Nowhere.Files > 0 {
		s.Link = ui.Link{Label: copy.RecoverySeeFiles(files(p.Nowhere.Files)), Href: routes.TapeLostFiles(p.Tape.ID)}
	}
	return s
}

func join(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), " · ")
}

func show(id string) string { return routes.TapesWith(routes.TapesView{Tape: id}) }

func number(id int64) string { return strconv.FormatInt(id, 10) }
