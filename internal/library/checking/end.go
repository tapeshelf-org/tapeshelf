package checking

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// end stores what came of the whole check.
func (w *work) end(ctx context.Context) error {
	if n := w.c.Unknown; n > 0 {
		t, err := w.Library.Tape(ctx, w.c.Tape)
		if err != nil {
			return storeError{err}
		}
		says := "That does no harm: a job that was interrupted can leave some."
		if t.Unlisted {
			says = "Nobody can say whether they exist somewhere else."
		}
		if err := w.log("%s on %s in all, of which the catalog knows nothing. %s", count(n, "file is", "files are"), w.c.Tape, says); err != nil {
			return err
		}
	}
	if n := w.c.LeftOut; n > 0 {
		if err := w.log("%s on %s, or packs, were left out: nobody has ever read them back, so they do not count as copies.", count(n, "file", "files"), w.c.Tape); err != nil {
			return err
		}
	}
	if !w.c.failed() {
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
		t, one := tx.Tape(w.c.Tape)
		switch {
		case counts:
		case one == nil && t.NoEndAt != nil:
			w.c.Result = message(w.c.Tape, problem.CheckFacts{Files: w.c.Done.Files}, true)
		default:
			w.c.Result += " It stays marked as damaged, because other tapes have its place."
		}
		if one == nil && t.Unlisted { // a tape that was marked as damaged, and that a rebuild has read
			w.c.Result += " But it can have files that the catalog does not know, and these were not read. Check it once more."
			if !counts {
				w.c.Result = strings.TrimSuffix(w.c.Result, " Check it once more.")
			}
		}
		w.c.Result += w.closed()
		return err
	})
	if err != nil {
		w.c.Ended = false
		return storeError{err}
	}
	w.Library.Publish(tx)
	w.changed()
	if w.c.NoEnd && w.taker == nil {
		return nil // the warning of the step says it in the log
	}
	return w.log("%s", w.c.Result)
}

// closed is a sentence for the result of a check that has closed the tape, or "".
func (w *work) closed() string {
	if !w.c.Closed {
		return ""
	}
	return " " + w.c.Tape + " gets no more files, because it has some that a later power cut could take: nothing shows that it was unmounted properly after they were written."
}

func (w *work) failed(ctx context.Context) error {
	facts, err := w.facts(ctx)
	if err != nil {
		return err
	}
	w.c.Ended, w.c.Result = true, message(w.c.Tape, facts, w.c.NoEnd)
	what := problem.New{Kind: problem.TapeCheck, Tape: w.c.Tape, Message: w.c.Result, Facts: facts}
	w.c.Result += w.closed()
	var tx *library.Tx
	opened := int64(0)
	err = w.store(func(ctx context.Context, q *gen.Queries) (err error) {
		if tx, err = w.Library.In(ctx, q); err != nil {
			return err
		}
		if err := tx.CheckFailed(w.c.Tape); err != nil {
			return err
		}
		if w.c.NoEnd {
			return nil // the tape stays as it is, whatever somebody decides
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

// facts counts what cannot be read, and where else it is.
func (w *work) facts(ctx context.Context) (f problem.CheckFacts, err error) {
	var e catalog.Elsewhere
	if err := w.Store.ReadTx(ctx, func(q *gen.Queries) (err error) {
		e, err = catalog.In(ctx, q).UnreadableNow(w.c.Row)
		return err
	}); err != nil {
		return f, storeError{err}
	}
	tapes, err := w.Library.Tapes(ctx)
	if err != nil {
		return f, storeError{err}
	}
	places, err := w.Library.Places(ctx)
	if err != nil {
		return f, storeError{err}
	}
	f = FactsOf(e, tapes, places)
	f.Files, f.Description, f.Unlisted = w.c.Total.Files, w.c.Description, w.c.Unlisted
	return f, nil
}

// FactsOf says where the files are that cannot be read. Files and Description of the result are
// for the caller.
func FactsOf(unreadable catalog.Elsewhere, tapes []library.Tape, places []library.Place) problem.CheckFacts {
	f := problem.CheckFacts{
		Unreadable: unreadable.Files.Files, OnNAS: unreadable.OnNAS.Files, OnTapes: unreadable.OnTapes.Files, Lost: unreadable.Nowhere.Files,
	}
	at := map[string]bool{}
	for _, on := range unreadable.Tapes {
		i := slices.IndexFunc(tapes, func(t library.Tape) bool { return t.Row == on.Tape })
		name := ""
		if i >= 0 {
			for _, p := range places {
				if p.ID == tapes[i].Place {
					name = p.Name
				}
			}
		}
		at[name] = true
		f.CopyPlace = name
	}
	if len(at) > 1 {
		f.CopyPlace = ""
	}
	return f
}

// message is for scripts and notifications; the pages have their own words.
func message(id string, f problem.CheckFacts, noEnd bool) string {
	if noEnd {
		text := fmt.Sprintf("%s has no end of data. %d of %s could be read.", id, f.Files-f.Unreadable, count(f.Files, "file", "files"))
		if f.Unreadable == 0 {
			text = fmt.Sprintf("%s has no end of data. %s could be read, and nothing is wrong with what was read.", id, count(f.Files, "file", "files"))
		}
		if f.Description {
			text += " The description of the tape could not."
		}
		if f.Unlisted {
			text += " It has files that the catalog does not know, and not all of them could be read."
		}
		return text + elsewhere(f) + " It stays marked as damaged, and no check makes it count again."
	}
	unlisted := " It has files that the catalog does not know, and not all of them can be read. So nobody can say whether these exist somewhere else, and " + id + " must stay as it is."
	if f.Unreadable == 0 && f.Unlisted {
		return id + " has failed its check." + unlisted
	}
	if f.Unreadable == 0 {
		return id + " has failed its check. Every file can be read, but the description of the tape cannot, which a rescue without tapeshelf needs."
	}
	text := fmt.Sprintf("%s has failed its check. %d of %s cannot be read.", id, f.Unreadable, count(f.Files, "file", "files")) + elsewhere(f)
	if f.Unlisted {
		text += unlisted
	}
	return text
}

// elsewhere says where the files are that cannot be read, in sentences that begin with a space.
func elsewhere(f problem.CheckFacts) (text string) {
	for _, where := range []struct {
		n    int64
		says string
	}{{f.OnNAS, "on the NAS"}, {f.OnTapes, "on other tapes"}, {f.Lost, "nowhere else"}} {
		if where.n > 0 {
			text += fmt.Sprintf(" %s %s.", count(where.n, "of them exists", "of them exist"), where.says)
		}
	}
	return text
}
