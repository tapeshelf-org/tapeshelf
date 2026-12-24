package collection

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// Suggestions are made anew for every request from what the last complete scan has stored,
// so there is nothing to keep current. Only those that somebody has accepted are stored,
// next to their collection.

// Suggestions say what could go on tape in which way. Nothing happens by itself.
type Suggestions struct {
	// ScannedAt is when the newest scan began that went to its end. Before the first one it
	// is nil, and there are no suggestions.
	ScannedAt *time.Time
	// New are collections that do not exist, the largest first.
	New []Suggestion
	// Accepted are those that became a collection, the oldest first.
	Accepted []AcceptedSuggestion
	// Folders are guesses for the folders without a collection, also for those in New.
	Folders []FolderGuess
}

// Suggestion is a collection that tapeshelf suggests, with everything that it would have.
type Suggestion struct {
	// ID is another one as soon as something of the collection would be different. So who
	// accepts it gets what was shown. The reason and the facts do not count.
	ID       string
	Name     string
	Kind     Kind
	Settings Settings
	Folders  []string // absolute
	Reason   Reason
	Facts    Facts // of all folders together, without what others have in them
	// Apart are the large folders in this one that call for something else.
	Apart []Apart
}

// Small says that all folders together are too small for tapes of their own.
func (s Suggestion) Small() bool { return s.Facts.Bytes < ownTape }

// Apart is a folder inside that of a suggestion. As long as nobody has decided about it, the
// collection gets it too.
type Apart struct {
	Path  string // absolute
	Bytes int64
	Kind  Kind // of the suggestion that it has of its own, or "" for one to leave out
}

// AcceptedSuggestion is a suggestion that somebody has accepted, with the name, the
// settings and the folders that its collection has now. The facts are from that day.
type AcceptedSuggestion struct {
	Suggestion
	Collection string // its id
	// CanUndo says that nothing has used or changed the collection since.
	CanUndo bool
}

// FolderGuess says what a folder looks like, and what follows.
type FolderGuess struct {
	Path   string // absolute
	Reason Reason
	Facts  Facts
	Action GuessAction
	Kind   Kind   // for GuessNew
	To     string // for GuessAdd: the id of the collection
	// Suggestion is the id of the one in New that has the folder, or "".
	Suggestion string
	// With is the folder of which this one is a part, if the action is about all of that, or "".
	With string
	// Cloud says that nothing is suggested because everything would have to be downloaded.
	Cloud bool
}

// Suggestions returns what the last complete scan suggests. It does not look at the NAS.
func (c *Collections) Suggestions(ctx context.Context) (*Suggestions, error) {
	places, err := c.folders.Places(ctx)
	if err != nil {
		return nil, err
	}
	var all *Suggestions
	err = c.store.ReadTx(ctx, func(q *gen.Queries) error {
		s, err := c.load(ctx, q)
		if err != nil {
			return err
		}
		all, err = s.suggestions(places)
		return err
	})
	return all, err
}

var errOutdated = fault.New(fault.Conflict, "This suggestion does not fit any more, because the folders or the collections have changed. Nothing was created. Look at the suggestions as they are now.")

// AcceptSuggestion creates the collection of a suggestion, exactly as it was shown. If
// that is not possible any more, it is a conflict. A suggestion that is accepted already
// returns its collection, as it is now, and created is false.
func (c *Collections) AcceptSuggestion(ctx context.Context, id string) (result *Collection, created bool, err error) {
	if decoded, err := hex.DecodeString(id); err != nil || len(decoded) != idBytes {
		return nil, false, fault.New(fault.NotFound, "There is no suggestion %s.", id)
	}
	// Whether the folders are still there is seen before the transaction.
	now, err := c.Suggestions(ctx)
	if err != nil {
		return nil, false, err
	}
	if i := slices.IndexFunc(now.New, func(s Suggestion) bool { return s.ID == id }); i >= 0 {
		if _, err := c.find(ctx, withAllInside(now.New[i].Folders)); err != nil {
			if f, ok := errors.AsType[*fault.Error](err); ok {
				err = &fault.Error{Code: fault.Conflict, Message: f.Message + " Nothing was created.", Cause: f}
			}
			return nil, false, err
		}
	}
	places, err := c.folders.Places(ctx)
	if err != nil {
		return nil, false, err
	}
	var changed []string
	err = c.store.WriteTx(ctx, func(q *gen.Queries) error {
		s, err := c.load(ctx, q)
		if err != nil {
			return err
		}
		accepted, err := s.tx.Accepted()
		if err != nil {
			return err
		}
		if i := slices.IndexFunc(accepted, func(a catalog.Accepted) bool { return a.Suggestion == id }); i >= 0 {
			result, err = s.view(s.row(accepted[i].Collection))
			return err
		}
		all, err := s.suggestions(places)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(all.New, func(s Suggestion) bool { return s.ID == id })
		if i < 0 {
			return errOutdated
		}
		one := all.New[i]
		row, err := s.insert(catalog.Collection{Name: one.Name, LabelName: one.Name, Kind: string(one.Kind), Settings: one.Settings.encode()}, nil, withAllInside(s.relative(one.Folders)))
		if err != nil {
			return err
		}
		details, err := json.Marshal(acceptedDetails{one.Reason, one.Facts, s.relative(one.Folders)})
		if err != nil {
			return err
		}
		if err := s.tx.Accept(catalog.Accepted{Collection: row.ID, Suggestion: id, Details: string(details)}); err != nil {
			return err
		}
		created, changed = true, append(s.changed, row.Slug)
		result, err = s.view(row)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	c.publish(changed...)
	return result, created, c.withKinds(ctx, result.Folders)
}

// UndoSuggestion removes the collection that came from a suggestion, as long as nothing has
// used it and nobody has changed it. Otherwise the conflict says what. There is nothing
// to undo twice, so the second time it is not found.
func (c *Collections) UndoSuggestion(ctx context.Context, id string) error {
	var slug string
	err := c.store.WriteTx(ctx, func(q *gen.Queries) error {
		s, err := c.load(ctx, q)
		if err != nil {
			return err
		}
		accepted, err := s.tx.Accepted()
		if err != nil {
			return err
		}
		i := slices.IndexFunc(accepted, func(a catalog.Accepted) bool { return a.Suggestion == id })
		if i < 0 {
			return fault.New(fault.NotFound, "There is no collection from this suggestion any more, so there is nothing to undo.")
		}
		row := s.row(accepted[i].Collection)
		var details acceptedDetails
		if err := json.Unmarshal([]byte(accepted[i].Details), &details); err != nil {
			return err
		}
		if err := s.mayUndo(row, details); err != nil {
			return err
		}
		slug = row.Slug
		return s.tx.Delete(row.ID)
	})
	if err == nil {
		c.publish(slug)
	}
	return err
}

// acceptedDetails is what the catalog keeps of an accepted suggestion. The names are in
// catalogs that exist.
type acceptedDetails struct {
	Reason  Reason   `json:"reason"`
	Facts   Facts    `json:"facts"`
	Folders []string `json:"folders"` // relative to the storage folder
}

// mayUndo returns the conflict that says what stands in the way, or nil.
func (s *state) mayUndo(row catalog.Collection, details acceptedDetails) error {
	if s.hasTape(row) {
		return fault.New(fault.Conflict, "%s has a tape, so the suggestion cannot be undone. Stop the collection instead.", row.Name)
	}
	if err := s.withoutJobs(row, false, "undo the suggestion"); err != nil {
		return err
	}
	var folders []string
	for _, f := range s.sources {
		if f.Collection == row.ID && f.IncludeSubfolders {
			folders = append(folders, f.Path)
		} else if f.Collection == row.ID {
			folders = append(folders, "") // only a part of one that was accepted
		}
	}
	slices.Sort(folders)
	what := ""
	switch {
	case row.Version != 1:
		what = "settings or the choice of items"
	case !slices.Equal(folders, slices.Sorted(slices.Values(details.Folders))):
		what = "folders"
	default:
		return nil
	}
	return fault.New(fault.Conflict, "Somebody has changed the %s of %s since the suggestion was accepted. If you do not want the collection, delete it.", what, row.Name)
}

// suggestions is Suggestions within a transaction.
func (s *state) suggestions(places []storage.Place) (*Suggestions, error) {
	stats, err := s.tx.FolderStats()
	if err != nil {
		return nil, err
	}
	all := &Suggestions{ScannedAt: s.lastScan(stats)}
	accepted, err := s.tx.Accepted()
	if err != nil {
		return nil, err
	}
	for _, a := range accepted {
		one, err := s.accepted(a)
		if err != nil {
			return nil, err
		}
		all.Accepted = append(all.Accepted, *one)
	}
	if all.ScannedAt == nil {
		return all, nil
	}
	free, err := s.unassigned(stats, places)
	if err != nil {
		return nil, err
	}

	if err := s.suggest(all, treeOf(stats), free.Folders, places); err != nil {
		return nil, err
	}
	return all, nil
}

func (s *state) accepted(a catalog.Accepted) (*AcceptedSuggestion, error) {
	var details acceptedDetails
	if err := json.Unmarshal([]byte(a.Details), &details); err != nil {
		return nil, err
	}
	row := s.row(a.Collection)
	settings, err := decode(Kind(row.Kind), row.Settings)
	if err != nil {
		return nil, err
	}
	result := &AcceptedSuggestion{Collection: row.Slug, Suggestion: Suggestion{
		ID: a.Suggestion, Name: row.Name, Kind: Kind(row.Kind), Settings: settings, Reason: details.Reason, Facts: details.Facts,
	}}
	for _, f := range s.sources {
		if f.Collection == row.ID {
			result.Folders = append(result.Folders, s.absolute(f.Path))
		}
	}
	err = s.mayUndo(row, details)
	if _, refused := errors.AsType[*fault.Error](err); err != nil && !refused {
		return nil, err
	}
	result.CanUndo = err == nil
	return result, nil
}

// treeOf puts the folders into those above them, by path. A folder that the same scan has
// not seen is not in the sums of the one above, so it stays out.
func treeOf(stats []catalog.FolderStats) map[string]*measured {
	tree := make(map[string]*measured, len(stats))
	for _, f := range stats {
		tree[f.Path] = &measured{FolderStats: f}
	}
	for _, f := range stats {
		if up := tree[above(f.Path)]; f.Path != "" && up != nil && up.ScannedAt.Equal(f.ScannedAt) {
			up.inside = append(up.inside, tree[f.Path])
		}
	}
	return tree
}

// judged is a folder with the rule that it fits.
type judged struct {
	*measured
	reason Reason
	facts  Facts
	// apart are the large folders inside that call for something else.
	apart []judged
}

func look(m *measured) judged {
	one := judged{measured: m}
	one.reason, one.facts = judge(m)
	return one
}

// differs says that a folder inside one clearly calls for something else. Old folders among
// those that people work in are none of that: a snapshot has them too.
func (j judged) differs(in judged) bool {
	mine, other := conclusions[j.reason], conclusions[in.reason]
	return other.clear && (other.action != mine.action || other.kind != mine.kind) && !(mine.kind == Snapshot && other.kind == Archive)
}

// findApart returns the large folders inside that differ, always the highest ones. What lies
// in them is not looked at again.
func (j judged) findApart(folders []*measured) (found []judged) {
	for _, m := range folders {
		if m.Bytes < ownTape {
			continue
		}
		if in := look(m); j.differs(in) {
			found = append(found, in)
		} else {
			found = append(found, j.findApart(m.inside)...)
		}
	}
	return found
}

// tops returns the folders that people have sorted their files into: those directly in the
// storage folder, or those one level further down where a folder only wraps all others.
func (s *state) tops(folders []*measured) []*measured {
	folders = slices.DeleteFunc(slices.Clone(folders), func(m *measured) bool { return m.Files == 0 || s.LeftOut(m.Path) })
	var tops []*measured
	for _, m := range folders {
		if f := s.at(m.Path); f != nil && !f.IncludeSubfolders {
			tops = append(tops, s.tops(m.inside)...) // somebody has only the files directly in it
			continue
		}
		core := m
		for i := 0; i >= 0; {
			if i = slices.IndexFunc(core.inside, func(in *measured) bool { return in.Files == core.Files }); i >= 0 {
				core = core.inside[i]
			}
		}
		if (core != m || len(folders) == 1) && wraps(core, len(folders) == 1) {
			tops = append(tops, s.tops(core.inside)...)
		} else {
			tops = append(tops, m)
		}
	}
	return tops
}

// wraps says that the folders in a folder say more than all of it together: one with at least
// a quarter of the files or bytes calls for something else, or, if it has everything that there
// is, two are large enough for tapes of their own. A folder of photos or of work stays whole.
func wraps(m *measured, everything bool) bool {
	one, large := look(m), 0
	if conclusions[one.reason].kind != Archive {
		return false
	}
	for _, in := range m.inside {
		if (in.Files*4 >= m.Files || in.Bytes*4 >= m.Bytes) && one.differs(look(in)) {
			return true
		}
		if in.Bytes >= ownTape {
			large++
		}
	}
	return everything && large >= 2
}

// rest is a folder without what collections have in it and what is left out, as far down as
// folders have numbers of their own. It is nil if nothing is left.
func (s *state) rest(m *measured) *measured {
	left, same := &measured{FolderStats: m.FolderStats}, true
	left.Kinds = maps.Clone(m.Kinds)
	for _, in := range m.inside {
		var kept *measured
		switch f := s.at(in.Path); {
		case s.LeftOut(in.Path), f != nil && f.IncludeSubfolders:
		case f != nil:
			// Only the files directly in it belong to somebody.
			for _, deeper := range in.inside {
				if one := s.rest(deeper); one != nil {
					left.inside = append(left.inside, one)
					left.count(one, 1)
				}
			}
		default:
			kept = s.rest(in)
		}
		if kept == in {
			left.inside = append(left.inside, in)
			continue
		}
		same = false
		left.count(in, -1)
		if kept != nil {
			left.count(kept, 1)
			left.inside = append(left.inside, kept)
		}
	}
	switch {
	case same:
		return m
	case left.Files <= 0:
		return nil
	}
	return left
}

// count adds the numbers of a folder, or takes them away.
func (m *measured) count(in *measured, times int64) {
	add := func(to *catalog.Amount, a catalog.Amount) {
		to.Files, to.Bytes = max(to.Files+times*a.Files, 0), max(to.Bytes+times*a.Bytes, 0)
	}
	add(&m.Amount, in.Amount)
	for i := range m.Ages {
		add(&m.Ages[i], in.Ages[i])
	}
	for i := range m.Sizes {
		add(&m.Sizes[i], in.Sizes[i])
	}
	for kind, a := range in.Kinds {
		if _, ok := m.Kinds[kind]; !ok {
			kind = "" // it was not among the most frequent ones
		}
		sum := m.Kinds[kind]
		add(&sum, a)
		m.Kinds[kind] = sum
	}
}

// suggest makes the new collections, and a guess for each folder in free.
func (s *state) suggest(all *Suggestions, tree map[string]*measured, free []UnassignedFolder, places []storage.Place) error {
	homes, err := s.homes(tree)
	if err != nil {
		return err
	}
	var first []*measured
	for _, m := range tree {
		if levels(m.Path) == 1 {
			first = append(first, m)
		}
	}
	slices.SortFunc(first, func(a, b *measured) int { return strings.Compare(a.Path, b.Path) })

	var wishes [][]judged // the folders of each new collection
	small := map[Kind][]judged{}
	about := map[string]FolderGuess{} // by the relative path
	guess := func(j judged) FolderGuess {
		c := conclusions[j.reason]
		g := FolderGuess{Path: s.absolute(j.Path), Reason: j.reason, Facts: j.facts, Action: cmp.Or(c.action, GuessNothing), Kind: c.kind}
		g.Cloud = onCloud(places, j.Path)
		return g
	}
	apart := func(j judged) (open []judged) {
		for _, in := range j.findApart(j.inside) {
			about[in.Path] = guess(in)
			if conclusions[in.reason].action == GuessNew && !onCloud(places, in.Path) {
				wishes = append(wishes, []judged{in})
			}
			open = append(open, in)
		}
		return open
	}
	for _, m := range s.tops(first) {
		if owner := s.nearest(m.Path); owner != nil {
			// Somebody has just taken the suggestion with this folder. What it said about a
			// folder inside is still an offer.
			if left := s.rest(m); left != nil && owner.Path == m.Path && owner.IncludeSubfolders && slices.ContainsFunc(all.Accepted, func(a AcceptedSuggestion) bool {
				return a.CanUndo && a.Collection == s.row(owner.Collection).Slug
			}) {
				one := look(left)
				one.apart = apart(one)
			}
			continue
		}
		left := s.rest(m)
		if left == nil {
			continue
		}
		one := look(left)
		one.apart = apart(one)
		g := guess(one)
		home, fits := homes[g.Kind]
		// Everything on a cloud mount has to be downloaded, so nobody gets that suggested.
		switch {
		case g.Action != GuessNew:
		case one.Bytes < ownTape && fits && (g.Kind != Snapshot || home.bytes+one.Bytes <= oneChain):
			g.Action, g.To, g.Kind = GuessAdd, home.id, ""
		case g.Cloud:
		case one.Bytes >= ownTape:
			wishes = append(wishes, []judged{one})
		default:
			small[g.Kind] = append(small[g.Kind], one)
		}
		about[one.Path] = g
	}
	larger := func(a, b judged) int { return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), strings.Compare(a.Path, b.Path)) }
	for _, kind := range kinds {
		slices.SortFunc(small[kind], larger)
		wishes = append(wishes, shared(kind, small[kind])...)
	}
	total := func(wish []judged) (sum int64) {
		for _, j := range wish {
			sum += j.Bytes
		}
		return sum
	}
	slices.SortStableFunc(wishes, func(a, b []judged) int { return cmp.Or(cmp.Compare(total(b), total(a)), larger(a[0], b[0])) })

	names := s.names()
	for _, wish := range wishes {
		one := s.suggestion(wish, names)
		if slices.ContainsFunc(all.Accepted, func(a AcceptedSuggestion) bool { return a.ID == one.ID }) {
			continue
		}
		names, all.New = append(names, one.Name), append(all.New, one)
		for _, j := range wish {
			g := about[j.Path]
			g.Suggestion = one.ID
			about[j.Path] = g
		}
	}

	around := map[string]bool{} // the folders above those in about
	guessed := func(rel string) {
		for up := above(rel); up != "" && !around[up]; up = above(up) {
			around[up] = true
		}
	}
	for rel := range about {
		guessed(rel)
	}
	listed := map[string]bool{} // those in free
	for _, f := range free {
		rel := strings.TrimPrefix(f.Path, s.storage+"/")
		listed[rel] = true
		if _, ok := about[rel]; ok {
			continue // it comes below
		}
		switch m := tree[rel]; {
		case f.Amount == nil:
			about[rel] = FolderGuess{Path: f.Path, Reason: NotScanned, Action: GuessNothing}
		case m != nil:
			about[rel] = part(guess(look(m)), rel, about, around[rel])
		default:
			continue
		}
		guessed(rel)
	}
	// First those of the list of folders, in its order, and then the ones inside them.
	add := func(rel string) {
		if g, ok := about[rel]; ok {
			all.Folders = append(all.Folders, g)
			delete(about, rel)
		}
	}
	sorted := slices.Sorted(maps.Keys(about))
	for _, f := range free {
		rel := strings.TrimPrefix(f.Path, s.storage+"/")
		add(rel)
		// All folders in one follow each other.
		from, _ := slices.BinarySearch(sorted, rel+"/")
		for _, in := range sorted[from:] {
			if !below(in, rel) {
				break
			}
			if !listed[in] {
				add(in)
			}
		}
	}
	for _, rel := range sorted {
		add(rel)
	}
	return nil
}

// part is the guess for a folder that is none of the tops: it only wraps some of them, or it
// is a part of one that belongs to somebody in part. wraps says that a folder in about lies
// in it.
func part(g FolderGuess, rel string, about map[string]FolderGuess, wraps bool) FolderGuess {
	if wraps {
		g.Reason, g.Action, g.Kind = Mixed, GuessNothing, ""
		return g
	}
	if g.Action == GuessLeaveOut {
		return g
	}
	for up := above(rel); up != ""; up = above(up) {
		if of, ok := about[up]; ok && of.With == "" {
			g.Action, g.Kind, g.To, g.Suggestion, g.With = of.Action, of.Kind, of.To, of.Suggestion, of.Path
			return g
		}
	}
	return g
}

// shared puts small folders of one kind into one collection, or into more if a snapshot of
// all of them would not fit on a tape.
func shared(kind Kind, small []judged) (wishes [][]judged) {
	for len(small) > 0 {
		var one, left []judged
		var bytes int64
		for _, j := range small {
			if kind == Snapshot && bytes+j.Bytes > oneChain {
				left = append(left, j)
				continue
			}
			one, bytes = append(one, j), bytes+j.Bytes
		}
		wishes, small = append(wishes, one), left
	}
	return wishes
}

// home is a collection for small folders.
type home struct {
	id    string
	bytes int64
}

// homes returns for each kind the smallest collection whose folders all are too small for
// a tape of their own. One more of them belongs there, and not on another tape.
func (s *state) homes(tree map[string]*measured) (map[Kind]home, error) {
	homes := map[Kind]home{}
	for _, row := range s.rows {
		one, small := home{id: row.Slug}, false
		for _, f := range s.sources {
			if f.Collection != row.ID {
				continue
			}
			bytes := int64(ownTape) // if nobody knows, it could be large
			if f.ScannedAt != nil {
				totals, err := s.tx.FolderTotals(row.ID, f.Path)
				if err != nil {
					return nil, err
				}
				bytes = totals.Bytes
			} else if m := tree[f.Path]; m != nil {
				bytes = m.Bytes
			}
			one.bytes += bytes
			if small = bytes < ownTape; !small {
				break
			}
		}
		before, taken := homes[Kind(row.Kind)]
		if small && State(row.State) != Stopped && (!taken || one.bytes < before.bytes) {
			homes[Kind(row.Kind)] = one
		}
	}
	return homes, nil
}

// onCloud says whether a folder is on a cloud mount or has one in it.
func onCloud(places []storage.Place, folder string) bool {
	in := func(path, of string) bool { return of == "" || path == of || below(path, of) }
	on := storage.Place{}
	for _, p := range places {
		if p.Kind == storage.Cloud && in(p.Path, folder) {
			return true
		}
		if in(folder, p.Path) && len(p.Path) >= len(on.Path) {
			on = p
		}
	}
	return on.Kind == storage.Cloud
}

// suggestion describes the collection for some folders that fit together.
func (s *state) suggestion(wish []judged, names []string) Suggestion {
	one := Suggestion{Reason: wish[0].reason, Kind: conclusions[wish[0].reason].kind}
	if len(wish) > 1 {
		one.Reason = SmallFolders
	}
	folders, paths := make([]*measured, len(wish)), make([]string, len(wish))
	for i, j := range wish {
		folders[i], paths[i] = j.measured, j.Path
		one.Facts.add(j.facts)
		one.Folders = append(one.Folders, s.absolute(j.Path))
		for _, in := range j.apart {
			one.Apart = append(one.Apart, Apart{Path: s.absolute(in.Path), Bytes: in.Bytes, Kind: conclusions[in.reason].kind})
		}
	}
	one.Settings = suggestedSettings(one.Kind, folders)
	one.Name = suggestedName(one.Kind, paths, names)

	content, err := json.Marshal([]any{one.Name, one.Kind, one.Settings, slices.Sorted(slices.Values(paths))})
	if err != nil {
		panic(err) // it has only numbers, strings and booleans
	}
	sum := sha256.Sum256(content)
	one.ID = hex.EncodeToString(sum[:idBytes])
	return one
}

const idBytes = 8

// names are those that the collections have.
func (s *state) names() []string {
	names := make([]string, len(s.rows))
	for i, row := range s.rows {
		names[i] = row.Name
	}
	return names
}

// suggestedName makes a name from those of the folders: "Scans", "Docs & projects",
// "Docs, notes & scans". Where they are too long together, it is a plain one, such as "Small
// archives", and never a part of the names. taken are the names that others have. The result
// is always one that nameFree accepts, or nobody could accept the suggestion.
func suggestedName(kind Kind, paths, taken []string) string {
	free := func(name string) bool {
		return name != "" && !slices.ContainsFunc(taken, func(t string) bool { return sameName(t, name) })
	}
	name := folderName(paths[0])
	if last := len(paths) - 1; last > 0 {
		for _, p := range paths[1:last] {
			if len(name) > maxFolderName {
				break // the names do not count any more, and there can be thousands
			}
			name += ", " + lowerFirst(folderName(p))
		}
		name += " & " + lowerFirst(folderName(paths[last]))
		if len(name) > maxFolderName {
			name = smallOnes[kind]
		}
	} else if !free(name) && above(paths[0]) != "" {
		name = folderName(above(paths[0])) + " " + lowerFirst(name)
	}
	first := name
	for n := 2; !free(name); n++ {
		name = first + " " + strconv.Itoa(n)
	}
	return name
}

// smallOnes are the names for many small folders.
var smallOnes = map[Kind]string{Archive: "Small archives", Snapshot: "Small snapshots", Photos: "Small photo folders"}

// maxFolderName leaves room for the name of the folder above and a number in maxName.
const maxFolderName = 48

// folderName is the name of a folder as a name of a collection can have it.
func folderName(folder string) string {
	name := strings.Map(func(r rune) rune {
		if r == utf8.RuneError || !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, path.Base(folder))
	if len(name) > maxFolderName {
		for len(name) > maxFolderName {
			_, size := utf8.DecodeLastRuneInString(name)
			name = name[:len(name)-size]
		}
		if space := strings.LastIndexByte(name, ' '); space > maxFolderName/2 {
			name = name[:space]
		}
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return "Folder"
	}
	first, size := utf8.DecodeRuneInString(name)
	return string(unicode.ToUpper(first)) + name[size:]
}

// lowerFirst is for a name in the middle of another one. "PS4" stays as it is.
func lowerFirst(name string) string {
	first, size := utf8.DecodeRuneInString(name)
	if second, _ := utf8.DecodeRuneInString(name[size:]); unicode.IsUpper(second) || unicode.IsDigit(second) {
		return name
	}
	return string(unicode.ToLower(first)) + name[size:]
}

func withAllInside(folders []string) []NewFolder {
	all := make([]NewFolder, len(folders))
	for i, folder := range folders {
		all[i] = NewFolder{Path: folder, IncludeSubfolders: true}
	}
	return all
}

// relative turns paths of s.absolute back.
func (s *state) relative(folders []string) []string {
	all := make([]string, len(folders))
	for i, folder := range folders {
		all[i] = strings.TrimPrefix(folder, s.storage+"/")
	}
	return all
}
