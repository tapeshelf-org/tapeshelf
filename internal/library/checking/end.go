package checking

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// end stores what came of the whole check.
func (w *work) end(ctx context.Context) error {
	if n := w.c.Unknown; n > 0 {
		if err := w.log("%s on %s in all, of which the catalog knows nothing. That does no harm: a job that was interrupted can leave some.", count(n, "file is", "files are"), w.c.Tape); err != nil {
			return err
		}
	}
	if n := w.c.LeftOut; n > 0 {
		if err := w.log("%s on %s, or packs, were left out: nobody has ever read them back, so they do not count as copies.", count(n, "file", "files"), w.c.Tape); err != nil {
			return err
		}
	}
	if w.c.Unreadable == 0 && !w.c.Description {
		return w.passed()
	}
	return w.failed(ctx)
}

func (w *work) passed() error {
	var tx *library.Tx
	counts := false
	w.c.Ended = true
	err := w.store(func(ctx context.Context, q *gen.Queries) (err error) {
		if tx, err = w.Library.In(ctx, q); err != nil {
			return err
		}
		counts, err = tx.CheckPassed(w.c.Tape)
		w.c.Result = fmt.Sprintf("%s was read back, %s. Nothing is wrong.", w.c.Tape, count(w.c.Done.Files, "file", "files"))
		if !counts {
			w.c.Result += " It stays marked as damaged, because another tape has taken its place."
		}
		return err
	})
	if err != nil {
		w.c.Ended = false
		return storeError{err}
	}
	w.Library.Publish(tx)
	w.changed()
	return w.log("%s", w.c.Result)
}

func (w *work) failed(ctx context.Context) error {
	facts, err := w.facts(ctx)
	if err != nil {
		return err
	}
	w.c.Ended, w.c.Result = true, message(w.c.Tape, facts)
	what := problem.New{Kind: problem.TapeCheck, Tape: w.c.Tape, Message: w.c.Result, Facts: facts}
	var tx *library.Tx
	opened := int64(0)
	err = w.store(func(ctx context.Context, q *gen.Queries) (err error) {
		if tx, err = w.Library.In(ctx, q); err != nil {
			return err
		}
		if err := tx.CheckFailed(w.c.Tape); err != nil {
			return err
		}
		open, err := problem.OfTape(ctx, q, what.Kind, what.Tape)
		if err != nil {
			return err
		}
		if open != nil {
			return problem.Update(ctx, q, open.ID, what)
		}
		opened, err = problem.Open(ctx, q, 0, what, time.Now())
		return err
	})
	if err != nil {
		w.c.Ended = false
		return storeError{err}
	}
	w.Library.Publish(tx)
	w.changed()
	if opened != 0 {
		w.Bus.Publish(events.ProblemOpened{Problem: opened})
	}
	return nil // the warning of the step says it in the log
}

// facts counts where else the files are that cannot be read. They come from the same list that
// the user sees, so both always agree.
func (w *work) facts(ctx context.Context) (problem.CheckFacts, error) {
	f := problem.CheckFacts{Files: w.c.Total.Files, Description: w.c.Description}
	var on []int64 // tapes
	for page := (paging.Request{Limit: paging.MaxLimit}); ; {
		files, err := w.Catalog.Unreadable(ctx, w.c.Row, false, page)
		if err != nil {
			return f, storeError{err}
		}
		for _, u := range files.Items {
			f.Unreadable++
			switch {
			case u.OnNAS:
				f.OnNAS++
			case u.Lost():
				f.Lost++
			default:
				f.OnTapes++
				for _, l := range u.Others {
					if !slices.Contains(on, l.Tape) {
						on = append(on, l.Tape)
					}
				}
			}
		}
		if page.Cursor = files.Next; files.Next == "" {
			break
		}
	}
	all, err := w.Library.Tapes(ctx)
	if err != nil {
		return f, storeError{err}
	}
	for i, t := range slices.DeleteFunc(all, func(t library.Tape) bool { return !slices.Contains(on, t.Row) }) {
		name, _ := w.place(ctx, t.Place)
		if i > 0 && name != f.CopyPlace {
			name = ""
		}
		if f.CopyPlace = name; name == "" {
			break
		}
	}
	return f, nil
}

// message is for scripts and notifications; the pages have their own words.
func message(id string, f problem.CheckFacts) string {
	if f.Unreadable == 0 {
		return id + " has failed its check. Every file can be read, but the description of the tape cannot, which a rescue without tapeshelf needs."
	}
	text := fmt.Sprintf("%s has failed its check. %d of %s cannot be read.", id, f.Unreadable, count(f.Files, "file", "files"))
	for _, where := range []struct {
		n    int64
		says string
	}{{f.OnNAS, "on the NAS"}, {f.OnTapes, "on other tapes"}, {f.Lost, "nowhere else"}} {
		if where.n > 0 {
			text += fmt.Sprintf(" %d of them exist %s.", where.n, where.says)
		}
	}
	return text
}
