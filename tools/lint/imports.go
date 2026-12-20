package main

import (
	"cmp"
	"fmt"
	"go/ast"
	"path"
	"slices"
	"strconv"
	"strings"
)

// groups gives the packages of the project their places in "Import directions".
// A package that is not here belongs to the group of the directory above it,
// except directly below internal and internal/web: a new package there must be
// added, so that somebody decides what it may import.
var groups = map[string]string{
	"cmd":   "cmd",
	"test":  "test",
	"tools": "tools",

	"internal/access":      "shared",
	"internal/attachment":  "shared",
	"internal/config":      "config",
	"internal/events":      "events",
	"internal/eventstream": "shared",
	"internal/fault":       "shared",
	"internal/guard":       "shared",
	"internal/media":       "shared",
	"internal/paging":      "shared",
	"internal/requestid":   "shared",
	"internal/schedule":    "shared",
	"internal/slug":        "shared",
	"internal/summary":     "shared",

	"internal/web":              "web",
	"internal/web/copy":         "wording", // also of notifications, which app writes
	"internal/web/devcatalogue": "web",
	"internal/web/format":       "wording",
	"internal/web/layout":       "web",
	"internal/web/pages":        "web",
	"internal/web/render":       "web",
	"internal/web/routes":       "routes",
	"internal/web/sse":          "web",
	"internal/web/static":       "static",
	"internal/web/ui":           "ui",
	"internal/api":              "api",
	"internal/app":              "app",
	"internal/app/fixture":      "fixture",
	"internal/web/demo":         "demo",
	"internal/lab":              "lab",
	"internal/server":           "server",
	"internal/buffer":           "domain",
	"internal/catalog":          "domain",
	"internal/collection":       "domain",
	"internal/filemeta":         "domain",
	"internal/idempotency":      "domain",
	"internal/job":              "domain",
	"internal/label":            "domain",
	"internal/library":          "domain",
	"internal/notify":           "domain",
	"internal/ontape":           "domain",
	"internal/pack":             "domain",
	"internal/pipeline":         "domain",
	"internal/plan":             "domain",
	"internal/preview":          "domain",
	"internal/problem":          "domain",
	"internal/recovery":         "domain",
	"internal/scan":             "domain",
	"internal/storage":          "domain",
	"internal/tape":             "domain",
	"internal/token":            "domain",
	"internal/setup":            "domain",
	"internal/settings":         "settings",
	"internal/store":            "store",
	"internal/store/gen":        "gen", // the rows that sqlc generates
}

// mayImport lists what each group may import besides packages of its own group.
// cmd, test and tools may import everything that is not a program. web and api
// may use the types of a domain, because app returns them; checkDomainCalls finds
// calls.
var mayImport = map[string][]string{
	"web":      {"wording", "ui", "routes", "static", "app", "domain", "config", "events", "shared"},
	"wording":  {"domain"},
	"ui":       {},
	"routes":   {"static"},
	"static":   {},
	"api":      {"app", "domain", "config", "events", "shared"},
	"fixture":  {"app", "domain", "config", "shared"},
	"demo":     {"web", "wording", "routes", "fixture", "app", "shared"},
	"app":      {"wording", "routes", "domain", "settings", "store", "config", "events", "shared"},
	"lab":      {"domain", "config", "shared"},
	"server":   {"web", "demo", "api", "app", "domain", "settings", "store", "config", "events", "shared"},
	"domain":   {"settings", "store", "gen", "config", "events", "shared"},
	"settings": {"store", "gen", "config", "events", "shared"},
	"store":    {"gen", "config", "events", "shared"},
	"gen":      {},
	"events":   {"domain", "settings", "store", "config", "shared"},
	"shared":   {"config", "events"},
	"config":   {},
}

// narrow lists the packages that may import less than their group: only these, and
// packages below themselves.
var narrow = map[string][]string{
	"internal/pipeline": {"internal/config", "internal/tape"},
}

// testsMayImport lists what the tests of a group may import in addition. Tests
// build what they need from everything to the right, such as a store with rows.
// Only under internal/web do the rows stay forbidden.
var testsMayImport = map[string][]string{
	"web":    {"fixture", "settings", "store"},
	"ui":     forWebTests,
	"routes": forWebTests,
	"static": forWebTests,
	"api":    {"settings", "store", "gen"},
	"app":    {"gen"},
}

var forWebTests = []string{"web", "wording", "ui", "routes", "static", "app", "domain", "settings", "store", "config", "events", "shared"}

// groupOf returns the group of a package directory, or "" if it has none.
func groupOf(dir string) string {
	if group, ok := groups[dir]; ok {
		return group
	}
	switch parent := path.Dir(dir); parent {
	case ".", "internal", "internal/web":
		return ""
	default:
		return groupOf(parent)
	}
}

func checkImports(t *tree, report reporter) {
	reported := map[string]bool{} // unknown packages
	check := func(file string, line int, test bool, imports []goImport) {
		dir := path.Dir(file)
		if groupOf(dir) == "" {
			if !reported[dir] {
				reported[dir] = true
				report(file, line, "the package %s is not in the package map, so no rule says what it may import. "+
					"Use the package of the map that has this purpose. If the map really needs a new one, add it there and to `groups` in tools/lint/imports.go.", dir)
			}
			return
		}
		for _, imp := range imports {
			if to, ok := strings.CutPrefix(imp.path, module+"/"); ok {
				if problem := importProblem(dir, to, test); problem != "" {
					report(file, imp.line, "%s", problem)
				}
			}
		}
	}
	for _, f := range t.goFiles {
		check(f.path, f.line(f.ast.Package), f.isTest(), f.imports())
	}
	for _, tmpl := range t.templates {
		check(tmpl.path, tmpl.packageLine, false, tmpl.imports)
	}
	checkDomainCalls(t, report)
}

// checkDomainCalls finds functions of domain packages in web and api. A call
// looks like a conversion to a type, so it needs the declarations of the domain.
func checkDomainCalls(t *tree, report reporter) {
	names := map[string]string{} // of packages, by directory
	functions := map[string]bool{}
	for _, f := range t.goFiles {
		if groupOf(f.dir()) != "domain" || f.isTest() {
			continue
		}
		names[f.dir()] = f.ast.Name.Name
		for _, decl := range f.ast.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil {
				functions[f.dir()+"."+fn.Name.Name] = true
			}
		}
	}
	for _, f := range t.goFiles {
		if group := groupOf(f.dir()); f.isTest() || group != "web" && group != "api" {
			continue
		}
		for _, imp := range f.imports() {
			dir, _ := strings.CutPrefix(imp.path, module+"/")
			name := cmp.Or(imp.name, names[dir])
			if names[dir] == "" {
				continue
			}
			f.eachUse(name, func(line int, used string) {
				if functions[dir+"."+used] {
					report(f.path, line, "%s must not use %s.%s: web and api call only app. "+
						"Add a method to internal/app and call that; only types and constants of a domain may be used here.", f.dir(), name, used)
				}
			})
		}
	}
}

// importProblem says why the package in the directory from must not import the
// one in to, or returns "". test is true for an import in a test file.
func importProblem(from, to string, test bool) string {
	a, b := groupOf(from), groupOf(to)
	for dir, allowed := range narrow {
		if under(from, dir) && !test && !under(to, dir) && !slices.Contains(allowed, to) {
			return fmt.Sprintf("%s must not import %s: it may use only %s. Take what it needs as an argument, and leave the rest to the caller.",
				from, to, strings.Join(allowed, " and "))
		}
	}
	switch {
	case a == b, b == "": // a package without a group is reported once, where it is
		return ""
	case b == "cmd":
		return fmt.Sprintf("%s must not import %s: nothing imports cmd. Move what both need to a package under internal.", from, to)
	case a == "cmd" && b == "fixture" && !test:
		return fmt.Sprintf("%s must not import %s: the sample data must never get into the real application. Only internal/web/demo serves it; use that.", from, to)
	case a == "cmd", a == "test", a == "tools", slices.Contains(mayImport[a], b):
		return ""
	case test && (b == "test" || slices.Contains(testsMayImport[a], b)):
		return ""
	}

	var why string
	switch {
	case b == "fixture":
		why = "the sample data must never get into the real application. Only internal/web/demo, tools and tests may use it. Take the data through the interface App of the page."
	case b == "demo":
		why = "the real application knows nothing about demo mode. Only internal/server, tools and tests may use it."
	case b == "gen":
		why = "rows from store/gen stay in store, settings and the domains. Turn them into structs of the domain there, and pass those on."
	case b == "server":
		why = "server puts all packages together, so it is at the very left. Take what you need as an argument, and pass it on in server.Run."
	case b == "lab":
		why = "lab measures hardware and will be deleted. Write this for the application, and do not take it from there."
	case b == "test":
		why = "only tests may use it. Move what the application needs to a package under internal."
	case b == "tools":
		why = "tools are not part of the application. Move what the application needs to a package under internal."
	case a == "ui":
		why = "primitives import nothing of the application. Take plain values as arguments."
	case a == "routes" || a == "static":
		why = "everything below internal/web uses it, so it may import only internal/web/static. Take plain values as arguments."
	case a == "config":
		why = "config imports no other package of the application, so that every package can use its types. Move this code to the package that needs the setting."
	case a == "events":
		why = "events never imports web, api or app. Put only ids into an event, and let the subscriber load the rest."
	case b == "api" && under(from, "internal/web"), a == "api" && under(to, "internal/web"):
		why = "web and api do not import each other. Put what both need into internal/app."
	case a == "shared":
		why = "every package may use it, so it imports nothing from the chain web, api → app → domains → settings → store. Take plain values as arguments."
	case a == "web" || a == "api":
		why = "web and api call only app. Add a method or a type to internal/app and use that."
	default:
		why = "imports go only to the right in web, api → app → domains → settings → store. Move the shared code to the right, or declare an interface here that the caller implements."
	}
	return fmt.Sprintf("%s must not import %s: %s", from, to, why)
}

// checkSQL finds packages outside internal/store that open a database or run
// SQL. ErrNoRows and the Null types only describe results.
func checkSQL(t *tree, report reporter) {
	const instead = "only internal/store touches SQL. Add a query to internal/store/queries and call the generated method."
	for _, f := range t.goFiles {
		if under(f.path, "internal/store") {
			continue
		}
		for _, imp := range f.imports() {
			if strings.Contains(imp.path, "sqlite") || imp.path == "database/sql/driver" {
				report(f.path, imp.line, "%s is a database driver, and %s", imp.path, instead)
			}
			if imp.path != "database/sql" {
				continue
			}
			name := cmp.Or(imp.name, "sql")
			if name == "." {
				report(f.path, imp.line, "database/sql is imported with a dot, and %s", instead)
			}
			f.eachUse(name, func(line int, used string) {
				if used != "ErrNoRows" && !strings.HasPrefix(used, "Null") {
					report(f.path, line, "sql.%s is used here, but %s", used, instead)
				}
			})
		}
	}
	for _, f := range t.texts {
		if path.Ext(f.path) == ".sql" && !under(f.path, "internal/store") {
			report(f.path, 1, "this is SQL, but %s", instead)
		}
	}
}

func checkPackageNames(t *tree, report reporter) {
	reported := map[string]bool{}
	for _, f := range t.goFiles {
		name := strings.TrimSuffix(f.ast.Name.Name, "_test")
		for _, forbidden := range []string{"utils", "helpers"} {
			if (name == forbidden || path.Base(f.dir()) == forbidden) && !reported[f.dir()] {
				reported[f.dir()] = true
				report(f.path, f.line(f.ast.Name.Pos()), "a package named %s becomes a junk drawer. "+
					"Put each function into the package that uses it, or into one that is named after its purpose.", forbidden)
			}
		}
	}
}

// eachUse calls f for everything that the file uses from the package name.
func (f goFile) eachUse(name string, use func(line int, used string)) {
	ast.Inspect(f.ast, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == name {
				use(f.line(sel.Pos()), sel.Sel.Name)
			}
		}
		return true
	})
}

type goImport struct {
	name string // "" if the file does not rename it
	path string
	line int
}

func (f goFile) imports() []goImport {
	var imports []goImport
	for _, spec := range f.ast.Imports {
		p, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue // the parser has accepted it, so this cannot happen
		}
		imp := goImport{path: p, line: f.line(spec.Pos())}
		if spec.Name != nil {
			imp.name = spec.Name.Name
		}
		imports = append(imports, imp)
	}
	return imports
}
