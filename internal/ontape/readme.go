package ontape

import (
	_ "embed"
	"fmt"
	"path"
	"slices"
	"strings"
	"text/template"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// readmeText is for somebody who finds the tape in ten years and knows nothing about
// tapeshelf. Every command in it is tried by TestReadme, so change them together with the
// test. The commands are for any sh and for the tools of Linux and macOS, and not only for
// those of GNU.
//
//go:embed readme.txt.tmpl
var readmeText string

var readme = template.Must(template.New("README.txt").Funcs(template.FuncMap{
	"quote": quote,
	"words": wordsOf,
	"bytes": sizeText,
	"pattern": func(name string) bool {
		return strings.ContainsFunc(name, func(r rune) bool { return r > '~' || strings.ContainsRune(`*?[]\`, r) })
	},
	"sqlname": sqlName,
	"moment":  func(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }, // as in the manifest
	"blocks":  func(bytes int64) int64 { return (bytes + tarBlock - 1) / tarBlock },
}).Parse(readmeText))

// tarBlock is what every offset in a pack is a multiple of.
const tarBlock = 512

// guide is what the README says about one tape.
type guide struct {
	*Info
	Items                                []string
	More                                 bool
	Drives                               string
	Folder                               string // in which the commands put everything
	Whole                                *Line
	Packed                               *Line
	Part                                 *Line
	Copies                               bool
	Outdated, Escaped, Unknown, Versions bool
	Owners, Attributes                   bool
	Page                                 bool        // the one with the photos
	History                              bool        // manifests of older tapes
	Zips, MoreZips                       bool        // with their previews
	Newest                               []Snapshot  // the last ones
	Others                               []ChainTape // the tapes before this one that a snapshot needs
	GoesOn                               bool        // later tapes can need files of this one
}

// maxSnapshots is how many the README lists.
const maxSnapshots = 20

func newGuide(info *Info, f *facts) guide {
	g := guide{
		Info: info, More: f.more, Folder: "from-" + info.Tape,
		Whole: f.whole, Packed: f.packed, Part: f.part,
		Copies: f.copies, Outdated: f.outdated, Escaped: f.escaped, Unknown: f.unknown, Versions: f.versions,
		Owners: f.owners, Attributes: f.attributes,
	}
	g.Newest = info.Snapshots[max(0, len(info.Snapshots)-maxSnapshots):]
	for _, one := range info.Chain.before() {
		if slices.ContainsFunc(info.Snapshots, func(s Snapshot) bool { return slices.Contains(s.Needs, one.Tape) }) {
			g.Others = append(g.Others, one)
		}
	}
	g.GoesOn = info.Chain != nil && (info.Chain.MayTake > 1 || info.Chain.Unfinished)
	for _, file := range info.Files {
		g.Page = g.Page || file.Name == pageFile
		g.History = g.History || ofHistory(file.Name)
		if zipName.MatchString(file.Name) {
			g.Zips, g.MoreZips = true, g.Zips
		}
	}
	for _, item := range f.items {
		if odd(item) {
			item = escape(item)
		}
		g.Items = append(g.Items, item)
	}
	var drives []string
	for d := range tape.Generation(20) {
		if d.Reads(info.Generation) {
			if capacity, _ := d.Native(); capacity > 0 {
				drives = append(drives, fmt.Sprintf("LTO-%d", d))
			}
		}
	}
	g.Drives = strings.Join(drives, " or ")
	return g
}

// quote makes one word of a name for a shell.
func quote(name string) string { return "'" + strings.ReplaceAll(name, "'", `'\''`) + "'" }

// wordsOf makes "T001, T002 and T003" of the numbers.
func wordsOf(tapes []string) string {
	if n := len(tapes) - 1; n > 0 {
		return strings.Join(tapes[:n], ", ") + " and " + tapes[n]
	}
	return strings.Join(tapes, "")
}

// sqlName makes text for SQLite of the last part of a path, inside double quotation marks
// of a shell.
func sqlName(name string) string {
	name = strings.ReplaceAll(path.Base(name), "'", "''")
	return "'" + strings.NewReplacer(`\`, `\\`, "$", `\$`, "`", "\\`", `"`, `\"`).Replace(name) + "'"
}

func sizeText(n int64) string {
	const units = "kMGTP"
	if n < 1000 {
		return fmt.Sprintf("%d bytes", n)
	}
	value, unit := float64(n)/1000, 0
	for value >= 999.95 && unit < len(units)-1 {
		value, unit = value/1000, unit+1
	}
	return fmt.Sprintf("%.1f %cB", value, units[unit])
}
