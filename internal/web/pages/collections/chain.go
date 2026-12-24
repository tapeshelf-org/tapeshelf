package collections

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// How many tapes a chain of snapshots may take, and what that means. All numbers are those of
// collection.ChainOutlook; here they only get their words.

// chainID begins the id of the part of the form with the number of tapes. It loads itself again
// after each change of a field that the numbers follow from.
const chainID = "collections-chain"

// ChainVM is the number of tapes with what it means.
type ChainVM struct {
	ID string
	// URL, Include and Trigger are for the settings. Everything in the dialog for a new collection comes
	// anew with each change.
	URL, Include, Trigger string

	Tapes FieldVM
	After string // "tape" or "tapes"

	Text string // instead of the numbers
	Rows []ChainRowVM
	// RoomOnly means that nobody knows yet how much changes, so there is only room for it.
	RoomOnly bool
	Warning  *ChainNoteVM // a full copy that is too large, or nearly
	Next     *ChainNoteVM // what the next snapshot does with a number that is not saved
	Counted  string
}

// ChainRowVM is one number of tapes.
type ChainRowVM struct {
	Tapes                 string
	Chosen, Stored        bool
	Full, Lost, Room, New string
}

// ChainNoteVM is a sentence or two, with a part in bold.
type ChainNoteVM struct {
	Warn                  bool
	Before, Strong, After string
}

func (n ChainNoteVM) kind() ui.BoxKind {
	if n.Warn {
		return ui.BoxWarn
	}
	return ui.BoxInset
}

// chainFacts is what the page knows about a collection besides its outlook.
type chainFacts struct {
	outlook   *collection.ChainOutlook // nil if a field is wrong
	uncounted bool                     // a folder has no size yet
	next      *time.Time               // when the next snapshot begins by itself
	apart     bool                     // the number of tapes is behind "More settings"
	fixed     bool                     // the kind cannot change any more
	now       time.Time
}

func newChain(id string, tapes FieldVM, k chainFacts) ChainVM {
	vm := ChainVM{ID: id, Tapes: tapes, After: copy.ChainTapes}
	if tapes.Value == "1" {
		vm.After = copy.ChainTape
	}
	o := k.outlook
	if o == nil {
		return vm
	}
	vm.Warning, vm.Next = chainWarning(k), chainNext(k)
	if vm.Next != nil && vm.Next.Warn {
		vm.Warning = nil // the other one says more about what comes now
	}
	switch {
	case o.TooLarge:
		return vm
	case k.uncounted || o.Full.Files == 0:
		vm.Text = copy.ChainUnscanned
		return vm
	case o.Everything:
		vm.Text = copy.ChainEverything
		return vm
	}
	vm.RoomOnly = o.Each == nil
	for _, c := range o.Choices {
		vm.Rows = append(vm.Rows, newChainRow(c, o))
	}
	switch full := format.Bytes(o.Full.Bytes); {
	case o.Each == nil:
		vm.Counted = copy.ChainFull(full)
	case o.SoFar:
		vm.Counted = copy.ChainFullAndSoFar(full, format.Roughly(o.Each.Bytes))
	default:
		vm.Counted = copy.ChainFullAndEach(full, format.Roughly(o.Each.Bytes))
	}
	copies := copy.CollectionCopies(format.Count(o.Copies), o.Copies == 1)
	if o.Assumed {
		onBox, _ := o.Generation.Native()
		vm.Counted += " " + copy.ChainAssumed(format.Generation(o.Generation), format.Boxed(onBox), copies)
	} else {
		vm.Counted += " " + copy.ChainCounted(format.Generation(o.Generation), copies)
	}
	return vm
}

func newChainRow(c collection.ChainChoice, o *collection.ChainOutlook) ChainRowVM {
	row := ChainRowVM{Tapes: chainTapes(c.Tapes), Chosen: c.Tapes == o.Chosen.Tapes, Stored: c.Tapes == o.Stored, Room: format.Roughly(c.Room)}
	if o.Each == nil {
		return row
	}
	row.Full, row.New = every(c.Months), every(c.TapeMonths)
	if c.More {
		row.Full = copy.ChainLonger(row.Full)
	}
	if c.Longer {
		row.New = copy.ChainLonger(row.New)
	} else {
		row.New = copy.ChainNewTapes(format.Count(o.Copies), row.New)
	}
	switch snapshots := chainSnapshots(c.Snapshots); {
	case c.More:
		row.Lost = copy.ChainDamagedMore(snapshots)
	case c.Snapshots == 1:
		row.Lost = snapshots
	default:
		row.Lost = copy.ChainDamaged(snapshots)
	}
	return row
}

func chainTapes(n int) string     { return format.CountOf(n, copy.ChainTape, copy.ChainTapes) }
func chainSnapshots(n int) string { return format.CountOf(n, copy.ChainSnapshot, copy.ChainSnapshots) }

// every writes a time in whole years, and one below two years in months if it is not a whole
// number of years. It rounds down, so that no time is longer than it will be.
func every(months int) string {
	switch years := months / 12; {
	case months == 1:
		return copy.ChainOneMonth
	case months < 24 && months%12 != 0:
		return copy.ChainMonths(format.Count(months))
	case years == 1:
		return copy.ChainOneYear
	default:
		return copy.ChainYears(format.Count(years))
	}
}

// chainWarning says before anything is stored that a full copy fits on no tape, or that it leaves little
// room for changes, and what helps.
func chainWarning(k chainFacts) *ChainNoteVM {
	o := k.outlook
	generation := format.Generation(o.Generation)
	note := &ChainNoteVM{Warn: o.TooLarge}
	var says, helps []string
	switch {
	case o.TooLarge:
		note.Strong = copy.ChainTooLarge
		says = append(says, copy.ChainTooLargeBy(format.Bytes(o.Full.Bytes), k.uncounted, generation, format.Bytes(o.TapeRoom)))
		helps = append(helps, copy.ChainHelpsFolders, copy.ChainHelpsTwo)
		if !k.fixed {
			helps = append(helps, copy.ChainHelpsArchive)
		}
		if o.FitsFrom > 0 && !k.uncounted {
			helps = append(helps, copy.ChainHelpsFrom(format.Generation(o.FitsFrom)))
		}
	case o.Tight && !k.uncounted:
		note.Strong = copy.ChainShort
		if o.Full.Bytes > o.TapeRoom/2 {
			note.Strong = copy.ChainFillsTape
			says = append(says, copy.ChainLeaves(format.Bytes(o.Full.Bytes), format.Roughly(o.Choices[0].Room), generation))
		}
		if n := o.Chosen.Snapshots; n > 0 {
			says = append(says, copy.ChainEnds(chainSnapshots(n)))
		}
		if k.apart {
			helps = append(helps, copy.ChainHelpsTapesIn)
		} else {
			helps = append(helps, copy.ChainHelpsTapes)
		}
		if o.EveryMonths < longestInterval {
			helps = append(helps, copy.ChainHelpsInterval)
		}
		helps = append(helps, copy.ChainHelpsTwo, copy.ChainHelpsLarger)
	default:
		return nil
	}
	if o.Assumed {
		says = append(says, copy.ChainNoDrive(generation))
	}
	note.After = strings.Join(append(says, copy.ChainHelps(helps)), " ")
	return note
}

// longestInterval is the longest one that a collection can have, in months.
const longestInterval = 6

// chainNext compares the next snapshot with what it does as the settings are stored.
func chainNext(k chainFacts) *ChainNoteVM {
	o := k.outlook
	if o.Next == nil || o.NextStored == nil || o.Everything || o.TooLarge || len(o.Tapes) == 0 {
		return nil
	}
	date := ""
	if k.next != nil {
		date = format.Day(*k.next, k.now)
	}
	full := format.Bytes(o.Full.Bytes)
	switch now, then, more := o.NextStored, o.Next, o.Chosen.Tapes > o.Stored; {
	case then.NewChain && !now.NewChain:
		return &ChainNoteVM{Warn: true, Strong: copy.ChainBegins, After: copy.ChainBeginsWith(full, copy.ChainAnd(o.Tapes))}
	case more && then.NewTape && !then.NewChain && now.NewChain:
		return &ChainNoteVM{Before: copy.ChainNext(date) + " " + copy.ChainContinues, Strong: copy.ChainInstead(format.Roughly(then.Amount.Bytes), full)}
	case more && !then.NewTape:
		return &ChainNoteVM{Before: copy.ChainGoesOn(o.Tapes[len(o.Tapes)-1])}
	}
	return nil
}

// Chain answers with the number of tapes and what it means, as the form is now. It stores nothing.
func (h *SettingsHandler) Chain(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	r.ParseForm() // what cannot be read is missing, and stays as it is stored
	k, err := h.load(r.Context(), id)
	if err != nil {
		h.render.FailAction(w, r, sse.ID(chainID, id), err)
		return
	}
	v := valuesOfCollection(k)
	for _, field := range chainFields {
		if r.Form.Has(field) {
			v[field] = r.Form[field]
		}
	}
	err = h.countChain(r.Context(), &k, v)
	wrong, ok := problemOf(err, nil)
	if err != nil && !ok {
		h.render.FailAction(w, r, sse.ID(chainID, id), err)
		return
	}
	vm := k.newChain(newFields(sse.ID(settingsID, id), v, around{}, wrong))
	if err != nil {
		h.render.FailPage(w, r, err, func(string) templ.Component { return Chain(vm) })
		return
	}
	h.render.OK(w, r, Chain(vm))
}

// chainFields are the fields from which the numbers follow.
var chainFields = []string{fieldChain, fieldEvery, fieldMode, fieldCopies}

// countChain fills in what the page knows about the chains, with the settings in v. There is nothing to know
// for a kind that cannot change to Snapshot. An error can belong to a field.
func (h *SettingsHandler) countChain(ctx context.Context, k *known, v url.Values) (err error) {
	c := k.collection
	if c.HasTape() && c.Kind != collection.Snapshot {
		return nil
	}
	k.chain = chainFacts{fixed: c.HasTape(), now: k.now, uncounted: slices.ContainsFunc(c.Folders, func(f collection.Folder) bool { return f.Size == nil })}
	kind := collection.Snapshot
	set := changes(v, kind)
	if k.chain.outlook, err = h.app.ChainOutlook(ctx, c.ID, collection.Changes{Kind: &kind, Snapshot: set.Snapshot, Copies: set.Copies}, catalog.Amount{}); err != nil {
		return err
	}
	if c.Kind == collection.Snapshot {
		all, err := h.app.Snapshots(ctx, c.ID)
		if err != nil {
			return err
		}
		if all.Next != nil {
			k.chain.next = &all.Next.At
		}
	}
	return nil
}

func (k known) newChain(f FieldsVM) ChainVM {
	vm := newChain(sse.ID(chainID, k.collection.ID), f.Tapes, k.chain)
	vm.URL = routes.CollectionChain(k.collection.ID)
	var ids []string
	for _, field := range []FieldVM{f.Every, f.Mode, f.Copies} {
		ids = append(ids, "#"+field.ID)
	}
	vm.Trigger = "change, input delay:500ms, change from:" + strings.Join(ids, ", change from:")
	vm.Include = strings.Join(append(ids, "#"+f.Tapes.ID), ", ")
	return vm
}

// chainOfNew says what the settings of a collection mean that does not exist yet, or what more folders mean for
// one that does. Another kind has nothing of it.
func (h *Chooser) chainOfNew(ctx context.Context, vm *ChosenVM, k knownFolders) error {
	facts := chainFacts{now: k.now, apart: vm.New != nil}
	var more catalog.Amount
	for _, f := range k.info.Folders {
		if f.Amount == nil {
			facts.uncounted = true
		} else {
			more.Add(*f.Amount)
		}
	}
	id, set := vm.to, collection.Changes{}
	if vm.New != nil {
		kind := collection.Snapshot
		set = changes(vm.New.values, kind)
		id, set = "", collection.Changes{Kind: &kind, Snapshot: set.Snapshot, Copies: set.Copies}
		vm.New.Chain = newChain("collections-new-chain", vm.New.Fields.Tapes, facts)
		if kindOf(vm.New.values) != kind || len(k.info.Folders) == 0 {
			return nil
		}
	} else {
		i := slices.IndexFunc(k.all, func(c collection.Collection) bool { return c.ID == id })
		if i < 0 || k.all[i].Kind != collection.Snapshot || len(k.info.Folders) == 0 || vm.Wrong != "" {
			return nil
		}
		facts.fixed = k.all[i].HasTape()
	}
	var err error
	if facts.outlook, err = h.app.ChainOutlook(ctx, id, set, more); err != nil {
		if app.Explain(err).Code == fault.BadRequest { // what was typed; the action says it at the field
			return nil
		}
		return err
	}
	if vm.New == nil {
		vm.Warning = chainWarning(facts)
		return nil
	}
	vm.New.Chain = newChain(vm.New.Chain.ID, vm.New.Fields.Tapes, facts)
	// It is above the fields, which are behind "More settings".
	vm.Warning, vm.New.Chain.Warning = vm.New.Chain.Warning, nil
	return nil
}
