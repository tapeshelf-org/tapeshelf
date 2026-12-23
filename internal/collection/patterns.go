package collection

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// The patterns of names that are always left out, in all collections. docs/product.md,
// "Names that are always left out", has the rules. A Layout has them, so the rule "the
// nearest folder above a file decides" knows them too: a folder that a pattern matches is
// like a folder that is left out on purpose.
const (
	// MaxPatterns is how many there can be.
	MaxPatterns = 100
	// maxPatternBytes is that of a name on most file systems.
	maxPatternBytes = 255
)

// pattern is one pattern, as it is stored.
type pattern struct {
	text   string // as the user knows it, such as "node_modules/"
	name   string // without the / at the end
	folder bool   // it matches folders, else files
}

func patternOf(text string) pattern {
	name, folder := strings.CutSuffix(text, "/")
	return pattern{text: text, name: name, folder: folder}
}

// CheckPatterns returns the patterns in their normal form, in their order: without the
// spaces at their ends, and each once. Its error names the field "patterns".
func CheckPatterns(list []string) ([]string, error) {
	checked := []string{} // not nil, so that the JSON form is a list
	for _, text := range list {
		text = strings.TrimSpace(text)
		if why := wrongPattern(text); why != "" {
			return nil, fault.Invalid("patterns", "has "+strconv.Quote(text)+", which "+why)
		}
		if !slices.Contains(checked, text) {
			checked = append(checked, text)
		}
	}
	if len(checked) > MaxPatterns {
		return nil, fault.Invalid("patterns", "has "+strconv.Itoa(len(checked))+" patterns. "+strconv.Itoa(MaxPatterns)+" is the most.")
	}
	return checked, nil
}

// wrongPattern says why a pattern cannot be one, or "".
func wrongPattern(text string) string {
	name, _ := strings.CutSuffix(text, "/")
	switch {
	case name == "":
		return "is empty. Write a name, such as *.iso, or a folder, such as cache/."
	case len(text) > maxPatternBytes:
		return "is longer than " + strconv.Itoa(maxPatternBytes) + " bytes."
	case !utf8.ValidString(text) || strings.ContainsFunc(text, func(r rune) bool { return r < ' ' || r == 0x7f }):
		return "has a character that a name cannot have here."
	case strings.Contains(name, "/"):
		return "has a /. A pattern is a name, which matches at any depth; only a / at its end makes it one for folders."
	case name == "." || name == "..":
		return "is not a name."
	case strings.Trim(name, "*?") == "":
		return "would leave out everything. It needs a character besides * and ?."
	}
	return ""
}

// matchName says whether a name matches a pattern without its /: * stands for any number
// of characters, also none, and ? for one. Everything else stands for itself.
func matchName(pattern, name string) bool {
	// The last * and the place in name after which it began, for going back. A pattern
	// has a few of them, so this takes a time that grows with the length of both.
	star, after := -1, 0
	p, n := 0, 0
	for n < len(name) {
		switch {
		case p < len(pattern) && pattern[p] == '*':
			star, after = p, n
			p++
		case p < len(pattern) && pattern[p] == '?':
			_, size := utf8.DecodeRuneInString(name[n:])
			p, n = p+1, n+size
		case p < len(pattern) && pattern[p] == name[n]:
			p, n = p+1, n+1
		case star >= 0:
			// The * takes one more character.
			_, size := utf8.DecodeRuneInString(name[after:])
			after += size
			p, n = star+1, after
		default:
			return false
		}
	}
	for p < len(pattern) && pattern[p] == '*' {
		p++
	}
	return p == len(pattern)
}

// snapshotFolders are the names under which a NAS shows how a share was before: QNAP,
// Synology and ZFS. There is the whole share in such a folder, once for each snapshot.
var snapshotFolders = []string{"@Recently-Snapshot", "#snapshot", ".zfs"}

// Skipped says whether a scan does not look into a folder at all: it is left out, because it
// is in one with the snapshots of a NAS, or is one, and nothing in it belongs to a
// collection. All other folders that are left out are listed, to count what is in them.
func (l *Layout) Skipped(folder string) bool {
	at := l.leftOutAt(folder)
	if !slices.Contains(snapshotFolders, at[strings.LastIndexByte(at, '/')+1:]) {
		return false
	}
	return !slices.ContainsFunc(l.sources, func(s catalog.Source) bool { return below(s.Path, folder) })
}

// Patterns returns the patterns of names that are always left out, in their order.
func (l *Layout) Patterns() []string {
	texts := make([]string, len(l.patterns))
	for i, p := range l.patterns {
		texts[i] = p.text
	}
	return texts
}

// FileLeftOut returns the first pattern that leaves out a file with this name, or "".
// The marker of an item is never left out.
func (l *Layout) FileLeftOut(name string) string {
	if name == catalog.Marker {
		return ""
	}
	for _, p := range l.patterns {
		if !p.folder && matchName(p.name, name) {
			return p.text
		}
	}
	return ""
}

// folderPattern returns the first pattern that matches the name of a folder, or "". The
// storage folder itself has no name.
func (l *Layout) folderPattern(folder string) string {
	if folder == "" {
		return ""
	}
	name := folder[strings.LastIndexByte(folder, '/')+1:]
	for _, p := range l.patterns {
		if p.folder && matchName(p.name, name) {
			return p.text
		}
	}
	return ""
}

// Patterns returns the patterns of names that are always left out, in their order.
func (c *Collections) Patterns(ctx context.Context) ([]string, error) {
	var patterns []string
	err := c.store.ReadTx(ctx, func(q *gen.Queries) (err error) {
		patterns, err = catalog.In(ctx, q).Patterns()
		return err
	})
	return append([]string{}, patterns...), err
}

// SetPatterns replaces the patterns of names that are always left out, and returns them as
// Patterns does. Nothing else changes now: the next scan leaves out what they match, and
// takes it out of the collections.
func (c *Collections) SetPatterns(ctx context.Context, patterns []string) ([]string, error) {
	patterns, err := CheckPatterns(patterns)
	if err != nil {
		return nil, err
	}
	err = c.store.WriteTx(ctx, func(q *gen.Queries) error {
		return catalog.In(ctx, q).SetPatterns(patterns)
	})
	if err != nil {
		return nil, err
	}
	// The pages that show the list, and what the next scan counts.
	c.bus.Publish(events.SetupUpdated{})
	return c.Patterns(ctx)
}

// LeaveOut takes out of a collection what the patterns of names leave out now and the
// catalog still has: folders by their paths in the catalog, with everything inside them,
// and single files by their numbers. A scan calls it with what it has found, and each is
// asked again here, because the patterns and the folders can have changed since. What a
// tape has stays in the catalog, as when a folder leaves the collection; see catalog.Tx.Leave.
//
// While a job writes the collection, it changes nothing and returns false, because the job
// has listed the files already. The next scan tries again.
func (c *Collections) LeaveOut(ctx context.Context, collection int64, folders []string, files []int64) (done bool, err error) {
	var changed []string
	err = c.store.WriteTx(ctx, func(q *gen.Queries) error {
		changed, done = nil, false
		s, err := c.load(ctx, q)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(s.rows, func(row catalog.Collection) bool { return row.ID == collection })
		if i < 0 {
			done = true // it was deleted meanwhile
			return nil
		}
		row := s.rows[i]
		if s.withoutJobs(row, true, "") != nil {
			return nil
		}
		taken := false
		for _, path := range folders {
			if s.folderPattern(path) == "" || s.nearest(path) != nil {
				continue // it is not left out by a pattern any more, or belongs to somebody now
			}
			lost, err := s.leaveIn(row, path)
			if err != nil {
				return err
			}
			taken = taken || lost
		}
		n, err := s.tx.LeaveFiles(row.ID, files, func(name string) bool { return s.FileLeftOut(name) != "" })
		if err != nil {
			return err
		}
		if done = true; taken || n > 0 {
			changed = []string{row.Slug}
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	c.publish(changed...)
	return done, nil
}
