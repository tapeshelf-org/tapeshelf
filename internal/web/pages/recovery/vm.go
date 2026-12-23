package recovery

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/layout"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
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
	unread     []rebuilding.Unread
}

// snapshots says whether the tape has snapshots, which nothing rebuilds.
func (d data) snapshots() bool {
	return d.collection.Kind == collection.Snapshot && d.plan.Snapshots != nil
}

// alone says whether nothing makes a new tape in the place of this one: it has snapshots, or it is an older copy.
func (d data) alone() bool {
	return d.collection.Kind == collection.Snapshot || d.plan.Tape.PartOf != ""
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

// newUnread names the tapes for which the job would not ask because of files that only they have, and offers
// to check them. fragment is the one that shows it.
func newUnread(d data, fragment string) (all []NoticeVM) {
	if d.plan.Rebuild != nil {
		return nil // the page says what the job does
	}
	for _, u := range d.unread {
		id, one := u.Tape.ID, u.Files == 1
		n := NoticeVM{Kind: ui.BoxWarn, Title: copy.UnreadLeft(files(u.Files), id, u.Without, one), Text: copy.UnreadLeftNote(id, one)}
		if id == d.plan.Tape.ID { // an older copy, which nothing rebuilds
			n.Title, n.Text = copy.UnreadHere(files(u.Files), one), copy.UnreadHereNote(one)
		}
		if u.Job != 0 {
			n.Text += " " + copy.RebuildInUse(id, number(u.Job))
			n.Links = []ui.Link{{Label: copy.RecoverySeeJob, Href: routes.Jobs()}}
		} else {
			n.Actions = []ui.Action{{Label: copy.TapeCheckNow, Of: id, URL: routes.TapeCheck(id), Target: "#" + sse.ID(fragment, d.plan.Tape.ID), Kind: ui.BtnOutline, Size: ui.Size40}}
		}
		all = append(all, n)
	}
	return all
}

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
