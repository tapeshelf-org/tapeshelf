package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// dependencyList has the version and the licence of everything that comes from
// others.
const dependencyList = "docs/dependencies.md"

// manifest is a file that pins the versions of packages: a go.mod or a
// package.json.
type manifest struct {
	path     string
	packages []pinned
}

type pinned struct {
	name, version string
	line          int
}

// copiedFile is a file of another project in this repository: a font, a minified
// script, or the licence of one.
type copiedFile struct {
	path, sum string
}

var (
	moduleLine  = regexp.MustCompile(`^(?:require\s+)?([^\s()]+)\s+(v[^\s()]+)$`)
	markdownURL = regexp.MustCompile(`^\[(.*)\]\(.*\)$`)
	quoted      = regexp.MustCompile("`([^`]+)`")
)

// parseGoMod returns the modules that a go.mod requires. Since Go 1.17 these are
// all that any package is compiled from, also the indirect ones.
func parseGoMod(text string) []pinned {
	var modules []pinned
	block := ""
	for i, line := range strings.Split(text, "\n") {
		line, _, _ = strings.Cut(line, "//")
		line = strings.TrimSpace(line)
		if directive, ok := strings.CutSuffix(line, "("); ok {
			block = strings.TrimSpace(directive)
			continue
		}
		if line == ")" {
			block = ""
			continue
		}
		if block != "require" && !strings.HasPrefix(line, "require ") {
			continue
		}
		if m := moduleLine.FindStringSubmatch(line); m != nil {
			modules = append(modules, pinned{m[1], m[2], i + 1})
		}
	}
	return modules
}

// parsePackageJSON returns the direct dependencies. The lock file has the others.
func parsePackageJSON(text string) ([]pinned, error) {
	var file struct{ Dependencies, DevDependencies, OptionalDependencies map[string]string }
	if err := json.Unmarshal([]byte(text), &file); err != nil {
		return nil, err
	}
	var packages []pinned
	for _, group := range []map[string]string{file.Dependencies, file.DevDependencies, file.OptionalDependencies} {
		for _, name := range slices.Sorted(maps.Keys(group)) {
			key, _ := json.Marshal(name)
			before, _, _ := strings.Cut(text, string(key)+":")
			packages = append(packages, pinned{name, group[name], strings.Count(before, "\n") + 1})
		}
	}
	return packages, nil
}

// loadDependencies reads what checkDependencies compares.
func loadDependencies(root string, t *tree, report reporter) error {
	for _, ext := range []string{".mod", ".json"} {
		files, err := listFiles(root, ext, false)
		if err != nil {
			return err
		}
		for _, file := range files {
			if base := path.Base(file); base != "go.mod" && base != "package.json" {
				continue
			}
			text, err := os.ReadFile(filepath.Join(root, file))
			if err != nil {
				return err
			}
			m := manifest{path: file}
			if ext == ".mod" {
				m.packages = parseGoMod(string(text))
			} else if m.packages, err = parsePackageJSON(string(text)); err != nil {
				report(file, 1, "%v", err)
				continue
			}
			t.manifests = append(t.manifests, m)
		}
	}
	for _, ext := range []string{".woff", ".woff2", ".ttf", ".otf", ".js", ".css", ".txt"} {
		files, err := listFiles(root, ext, false)
		if err != nil {
			return err
		}
		for _, file := range files {
			if (ext == ".js" || ext == ".css") && !strings.HasSuffix(file, ".min"+ext) ||
				ext == ".txt" && !strings.HasSuffix(file, "-LICENSE.txt") {
				continue
			}
			content, err := os.ReadFile(filepath.Join(root, file))
			if err != nil {
				return err
			}
			sum := sha256.Sum256(content)
			t.copied = append(t.copied, copiedFile{file, hex.EncodeToString(sum[:])})
		}
	}
	list, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(dependencyList)))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	t.dependencies = string(list)
	return nil
}

// listed is one row of a table in the list. cells has the cells by the name of
// their column, and name is the first one.
type listed struct {
	heading string
	name    string
	cells   map[string]string
	line    int
}

// parseList returns the rows of all tables.
func parseList(text string) []listed {
	var rows []listed
	heading := ""
	var columns []string
	for i, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "#") {
			heading = line
		}
		if !strings.HasPrefix(line, "|") {
			columns = nil
			continue
		}
		cells := strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|")
		for c := range cells {
			cells[c] = strings.TrimSpace(cells[c])
		}
		if columns == nil {
			columns = cells
			continue
		}
		if strings.Trim(cells[0], "-: ") == "" {
			continue
		}
		row := listed{heading, plain(cells[0]), map[string]string{}, i + 1}
		for c := range min(len(cells), len(columns)) {
			row.cells[columns[c]] = cells[c]
		}
		rows = append(rows, row)
	}
	return rows
}

// plain returns the text of a cell without a link or backticks.
func plain(cell string) string {
	if m := markdownURL.FindStringSubmatch(cell); m != nil {
		cell = m[1]
	}
	return strings.Trim(cell, "`")
}

// checkDependencies compares the list with what is really used, in both
// directions. The heading above a table names the manifest that it is about.
func checkDependencies(t *tree, report reporter) {
	rows := parseList(t.dependencies)
	today := time.Now().Format(time.DateOnly)
	var paths []string
	for _, m := range t.manifests {
		paths = append(paths, m.path)
		have := map[string]listed{}
		for _, row := range rows {
			if !names(row.heading, m.path) {
				continue
			}
			if _, twice := have[row.name]; twice {
				report(dependencyList, row.line, "%s is listed twice for `%s`. Remove one of the rows.", row.name, m.path)
				continue
			}
			have[row.name] = row
			if _, err := time.Parse(time.DateOnly, row.cells["Checked"]); err != nil || row.cells["Licence"] == "" {
				report(dependencyList, row.line, "the row of %s needs its licence and, under \"Checked\", the day on which you read the licence, such as %s.", row.name, today)
			}
		}
		for _, p := range m.packages {
			row, ok := have[p.name]
			delete(have, p.name)
			switch {
			case !ok:
				report(m.path, p.line, "%s is missing in %s. Read its licence%s and add a row to a table whose heading names `%s`, with %s, %s, the licence and the day %s.",
					p.name, dependencyList, whereLicence(m.path, p.name), m.path, p.name, p.version, today)
			case plain(row.cells["Version"]) != p.version:
				report(dependencyList, row.line, "%s is %s in `%s`, not %s. Read the licence of that version%s, then change the version and the day in this row.",
					p.name, p.version, m.path, plain(row.cells["Version"]), whereLicence(m.path, p.name))
			}
		}
		for _, name := range slices.Sorted(maps.Keys(have)) {
			report(dependencyList, have[name].line, "%s is not in `%s` any more. Remove the row.", name, m.path)
		}
	}
	for _, row := range rows {
		for _, m := range quoted.FindAllStringSubmatch(row.heading, -1) {
			if base := path.Base(m[1]); (base == "go.mod" || base == "package.json") && !slices.Contains(paths, m[1]) {
				report(dependencyList, row.line, "%s is listed for `%s`, which does not exist. Remove the row.", row.name, m[1])
			}
		}
	}

	files := map[string]listed{}
	for _, row := range rows {
		if _, ok := row.cells["SHA-256"]; ok {
			files[row.name] = row
		}
	}
	for _, f := range t.copied {
		row, ok := files[f.path]
		delete(files, f.path)
		switch {
		case !ok:
			report(f.path, 1, "this file comes from another project and is missing in %s. Add a row to the table of files with its path, its origin and the SHA-256 %s, and the project to the table of its kind.", dependencyList, f.sum)
		case plain(row.cells["SHA-256"]) != f.sum:
			report(dependencyList, row.line, "%s has another content: its SHA-256 is %s. If this is an upgrade, change the version, the licence and the day of the project too.", f.path, f.sum)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		report(dependencyList, files[name].line, "the file %s does not exist. Remove the row.", name)
	}
}

// names reports whether a heading has the path in backticks.
func names(heading, path string) bool { return strings.Contains(heading, "`"+path+"`") }

// whereLicence returns how to find the licence text of a Go module.
func whereLicence(manifest, name string) string {
	if path.Base(manifest) != "go.mod" {
		return ""
	}
	in := ""
	if dir := path.Dir(manifest); dir != "." {
		in = "-C " + dir + " "
	}
	return fmt.Sprintf(" in the folder that `go %slist -m -f '{{.Dir}}' %s` prints", in, name)
}
