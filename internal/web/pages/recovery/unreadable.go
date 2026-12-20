package recovery

import (
	"net/http"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/ui"
)

// UnreadableVM is the list of the files that the last check of a tape could not read, or of those
// that a rebuilt tape lacks.
type UnreadableVM struct {
	Shell  layout.ShellVM
	Header ui.HeaderProps
	Tabs   []ui.Tab // none for a rebuilt tape
	Rows   []UnreadableRowVM
	None   string // what to say without any row
	Next   string // the address of the next page, or ""
}

type UnreadableRowVM struct {
	Path, Size string
	// Where has each other place with the file. It is empty if there is none.
	Where []string
}

const unreadableLimit = 100

// Unreadable is the page with that list. It does not change while somebody looks at it.
func (h *Handler) Unreadable(w http.ResponseWriter, r *http.Request) {
	live, id, q := h.live.Page(r), r.PathValue("id"), r.URL.Query()
	lost := q.Get("lost") == "true"
	page, err := h.app.UnreadableFiles(r.Context(), id, lost, paging.Request{Limit: unreadableLimit, Cursor: q.Get("after")})
	if err != nil {
		live.Fail(w, layout.Tapes, err)
		return
	}
	vm := newUnreadable(id, lost, q.Get("after") == "", page, h.now())
	vm.Shell = live.Shell(copy.UnreadableTitle(id), layout.Tapes)
	h.render.OK(w, r, Unreadable(vm))
}

// Missing is the page with what a rebuilt tape lacks.
func (h *Handler) Missing(w http.ResponseWriter, r *http.Request) {
	live, id, after := h.live.Page(r), r.PathValue("id"), r.URL.Query().Get("after")
	page, err := h.app.MissingFiles(r.Context(), id, paging.Request{Limit: unreadableLimit, Cursor: after})
	if err != nil {
		live.Fail(w, layout.Tapes, err)
		return
	}
	vm := UnreadableVM{
		Shell:  live.Shell(copy.MissingTitle(id), layout.Tapes),
		Header: ui.HeaderProps{Back: ui.Link{Label: copy.Tapes, Href: show(id)}, Title: copy.MissingTitle(id), Sub: copy.MissingSub},
		None:   copy.MissingNone, Rows: newUnreadableRows(page.Items, h.now()),
	}
	if page.Next != "" {
		vm.Next = routes.TapeMissing(id, page.Next)
	}
	h.render.OK(w, r, Unreadable(vm))
}

func newUnreadable(id string, lost, first bool, page paging.Page[app.UnreadableFile], now time.Time) UnreadableVM {
	vm := UnreadableVM{
		Header: ui.HeaderProps{Back: ui.Link{Label: copy.Problems, Href: routes.Problems()}, Title: copy.UnreadableTitle(id), Sub: copy.UnreadableSub},
		Tabs: []ui.Tab{
			{Link: ui.Link{Label: copy.UnreadableAll, Href: routes.TapeUnreadable(id, false, "")}, Current: !lost},
			{Link: ui.Link{Label: copy.UnreadableLost, Href: routes.TapeUnreadable(id, true, "")}, Current: lost},
		},
		None: copy.UnreadableNone, Rows: newUnreadableRows(page.Items, now),
	}
	if lost {
		vm.None = copy.UnreadableNoneLost
	}
	if page.Next != "" || !first {
		vm.None = copy.UnreadableNoneHere
	}
	if page.Next != "" {
		vm.Next = routes.TapeUnreadable(id, lost, page.Next)
	}
	return vm
}

func newUnreadableRows(files []app.UnreadableFile, now time.Time) (rows []UnreadableRowVM) {
	for _, f := range files {
		row := UnreadableRowVM{Path: f.Path, Size: format.Bytes(f.Size)}
		if f.PartSize < f.Size {
			row.Size = copy.UnreadablePart(format.Bytes(f.PartSize), format.Bytes(f.Size))
		}
		if f.OnNAS {
			row.Where = append(row.Where, copy.RecoveryNAS)
		}
		for _, t := range f.Tapes {
			where := copy.RecoveryCopyAt(t.Tape, "", t.Place, false)
			if t.Verified != nil {
				where = copy.UnreadableRead(where, format.Date(*t.Verified, now))
			}
			if t.Suspect {
				where = copy.UnreadableSuspect(where)
			}
			row.Where = append(row.Where, where)
		}
		rows = append(rows, row)
	}
	return rows
}
