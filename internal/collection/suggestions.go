package collection

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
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
	Facts    Facts // of all folders together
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
}

const (
	maxNew      = 10 // nobody reads more
	maxTogether = 10 // folders in one suggestion
)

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

	tree := treeOf(stats)
	var seen []judged
	for _, f := range free.Folders {
		rel := strings.TrimPrefix(f.Path, s.storage+"/")
		switch {
		case f.Amount == nil:
			seen = append(seen, judged{measured: &measured{FolderStats: catalog.FolderStats{Path: rel}}, reason: NotScanned})
		case f.Whole:
			seen = append(seen, look(tree[rel])...)
		}
	}
	if err := s.suggest(all, seen, places, stats); err != nil {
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
}

// look judges a folder, or the folders in it if those say more: if no rule is clear about
// the whole, or if an important part is something else.
func look(m *measured) []judged {
	one := judged{measured: m}
	one.reason, one.facts = judge(m)
	if conclusions[one.reason].clear && !one.contradicted() {
		return []judged{one}
	}
	var inside []judged
	clear := false
	for _, in := range m.inside {
		for _, part := range look(in) {
			if c := conclusions[part.reason]; c.action != "" {
				inside = append(inside, part)
				clear = clear || c.clear
			}
		}
	}
	if !clear {
		return []judged{one}
	}
	one.reason = Mixed
	return append([]judged{one}, inside...)
}

// contradicted says that a folder inside, with at least a quarter of the files or bytes,
// calls for something else. Old folders among those that people work in are none of that: a
// snapshot has them too.
func (j judged) contradicted() bool {
	mine := conclusions[j.reason]
	return slices.ContainsFunc(j.inside, func(in *measured) bool {
		if in.Files*4 < j.Files && in.Bytes*4 < j.Bytes {
			return false
		}
		reason, _ := judge(in)
		other := conclusions[reason]
		return other.clear && (other.action != mine.action || other.kind != mine.kind) && !(mine.kind == Snapshot && other.kind == Archive)
	})
}

// suggest turns what was seen into guesses and new collections.
func (s *state) suggest(all *Suggestions, seen []judged, places []storage.Place, stats []catalog.FolderStats) error {
	homes, err := s.homes(stats)
	if err != nil {
		return err
	}
	small := map[Kind][]judged{}
	var wishes [][]judged // the folders of each new collection
	for _, j := range seen {
		c := conclusions[j.reason]
		guess := FolderGuess{Path: s.absolute(j.Path), Reason: j.reason, Facts: j.facts, Action: cmp.Or(c.action, GuessNothing), Kind: c.kind}
		home, fits := homes[c.kind]
		// Everything on a cloud mount has to be downloaded, so nobody gets that suggested.
		clear := c.clear && !onCloud(places, j.Path)
		switch {
		case c.action != GuessNew:
		case j.Bytes < ownTape && fits && (c.kind != Snapshot || home.bytes+j.Bytes <= oneChain):
			guess.Action, guess.To, guess.Kind = GuessAdd, home.id, ""
		case !clear:
		case j.Bytes >= ownTape:
			wishes = append(wishes, []judged{j})
		default:
			small[c.kind] = append(small[c.kind], j)
		}
		all.Folders = append(all.Folders, guess)
	}
	larger := func(a, b judged) int { return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), strings.Compare(a.Path, b.Path)) }
	for _, kind := range kinds {
		var together []judged
		var bytes int64
		slices.SortFunc(small[kind], larger)
		for _, j := range small[kind] {
			if len(together) < maxTogether && (kind != Snapshot || bytes+j.Bytes <= oneChain) {
				together, bytes = append(together, j), bytes+j.Bytes
			}
		}
		if len(together) > 0 {
			wishes = append(wishes, together)
		}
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
		known := slices.ContainsFunc(all.Accepted, func(a AcceptedSuggestion) bool { return a.ID == one.ID })
		if known || len(all.New) == maxNew {
			continue
		}
		names, all.New = append(names, one.Name), append(all.New, one)
		for i, g := range all.Folders {
			if slices.Contains(one.Folders, g.Path) {
				all.Folders[i].Suggestion = one.ID
			}
		}
	}
	return nil
}

// home is a collection for small folders.
type home struct {
	id    string
	bytes int64
}

// homes returns for each kind the smallest collection whose folders all are too small for
// a tape of their own. One more of them belongs there, and not on another tape.
func (s *state) homes(stats []catalog.FolderStats) (map[Kind]home, error) {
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
			} else if i := slices.IndexFunc(stats, func(o catalog.FolderStats) bool { return o.Path == f.Path }); i >= 0 {
				bytes = stats[i].Bytes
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
	}
	one.Settings = suggestedSettings(one.Kind, folders)
	one.Name = suggestedName(paths, names)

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
// "Docs, notes & more". taken are the names that others have. The result is always one that
// nameFree accepts, or nobody could accept the suggestion.
func suggestedName(paths, taken []string) string {
	free := func(name string) bool {
		return name != "" && !slices.ContainsFunc(taken, func(t string) bool { return sameName(t, name) })
	}
	name := folderName(paths[0])
	switch {
	case len(paths) == 2:
		name += " & " + lowerFirst(folderName(paths[1]))
	case len(paths) > 2:
		name += ", " + lowerFirst(folderName(paths[1])) + " & more"
	case !free(name) && above(paths[0]) != "":
		name = folderName(above(paths[0])) + " " + lowerFirst(name)
	}
	first := name
	for n := 2; !free(name); n++ {
		name = first + " " + strconv.Itoa(n)
	}
	return name
}

// maxFolderName leaves room for two names and a number in maxName.
const maxFolderName = 48

// folderName is the name of a folder as a name of a collection can have it.
func folderName(folder string) string {
	name := strings.Map(func(r rune) rune {
		if r == utf8.RuneError || !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, path.Base(folder))
	for len(name) > maxFolderName {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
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
