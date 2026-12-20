package fixture

import (
	"context"
	"fmt"
	"path"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/copying"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
)

// unreadable is how many files of T001 could not be read, in the example of a failed check.
const unreadable = 2_140

// checkFacts are those of that example: the NAS has all of these files, except for the games
// that were deleted there, which are on copy 2.
func (h *household) checkFacts(t library.Tape) problem.CheckFacts {
	f := problem.CheckFacts{Files: h.contents[t.ID].files, Unreadable: unreadable}
	for _, r := range goneFrom[t.ID] {
		f.OnTapes += r.files
	}
	f.OnNAS = f.Unreadable - f.OnTapes
	for _, p := range h.places {
		if p.ID == h.copyOf(t.Collection, t.Volume, 2).Place {
			f.CopyPlace = p.Name
		}
	}
	return f
}

// UnreadableFiles returns the files of that example. The other tapes have none.
func (a *App) UnreadableFiles(ctx context.Context, id string, lost bool, page paging.Request) (paging.Page[app.UnreadableFile], error) {
	var none paging.Page[app.UnreadableFile]
	t, err := a.Tape(ctx, id)
	if err != nil {
		return none, err
	}
	var from struct{ N int64 }
	if err := page.After(&from); err != nil || a.scenario == FreshInstall || t.ID != "T001" || lost {
		return none, err
	}
	h := a.home
	file := func(folder, name string, size int64) app.UnreadableFile {
		return app.UnreadableFile{Unreadable: catalog.Unreadable{Path: path.Join(folder, name), Size: size, PartSize: size, OnNAS: true}}
	}
	var all []app.UnreadableFile
	for _, r := range goneFrom[t.ID] {
		other := h.otherCopy(t)
		for n := range r.files {
			f := file(r.folder, fmt.Sprintf(r.name, n+1), r.size)
			f.OnNAS = false
			for _, p := range h.places {
				if p.ID == other.Place {
					f.Tapes = []app.OtherCopy{{Tape: other.ID, Place: p.Name, Verified: other.CheckedAt}}
				}
			}
			all = append(all, f)
		}
	}
	for n := 0; len(all) < unreadable; n++ {
		all = append(all, file(fmt.Sprintf("/storage/games/ps5/Title %03d", 60+n/30), fmt.Sprintf("part-%02d.pkg", n%30+1), 1_100_000_000))
	}
	type entry struct {
		app.UnreadableFile
		n int64
	}
	var rest []entry
	for i, f := range all[from.N:] {
		if i > page.Limit {
			break
		}
		rest = append(rest, entry{f, from.N + int64(i) + 1})
	}
	cut := paging.Cut(rest, page.Limit, func(e entry) any { return struct{ N int64 }{e.n} })
	none.Next = cut.Next
	for _, e := range cut.Items {
		none.Items = append(none.Items, e.UnreadableFile)
	}
	return none, nil
}

// CheckTape is refused, as every other action.
func (a *App) CheckTape(context.Context, string) (*job.Job, error) { return nil, Refused() }

// CopyTape is refused, too.
func (a *App) CopyTape(context.Context, copying.Request) (*job.Job, error) { return nil, Refused() }

// RebuildTape is refused, too.
func (a *App) RebuildTape(context.Context, string, bool) (*job.Job, error) { return nil, Refused() }

// MissingFiles returns nothing, because no tape of the sample data was rebuilt.
func (a *App) MissingFiles(ctx context.Context, id string, _ paging.Request) (paging.Page[app.UnreadableFile], error) {
	_, err := a.Tape(ctx, id)
	return paging.Page[app.UnreadableFile]{}, err
}
