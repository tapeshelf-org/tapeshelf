package recovery

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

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
	ID      string // of Content, the only fragment
	Content templ.Component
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
	return copy.RecoveryCopyAt(t.ID, number, d.place(t.Place).Name)
}

func files(n int64) string { return format.CountOf(n, "file", "files") }

func filesOrNone(a catalog.Amount) string {
	if a.Files == 0 {
		return ""
	}
	return files(a.Files)
}

// times is "about 4 h, then about 3 h to read it back", or empty if nobody can say.
func times(p app.RecoveryPlan) string {
	if p.Write == 0 || p.Check == 0 {
		return ""
	}
	return copy.RecoveryTimes(format.About(p.Write), format.About(p.Check))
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
