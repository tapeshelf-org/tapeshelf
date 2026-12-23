package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"path"
	"regexp"
	"slices"
	"strings"
)

// checkTemplateImports reports only what checkImports allows, because the Go
// files next to a template may import more than the template itself.
func checkTemplateImports(t *tree, report reporter) {
	for _, tmpl := range t.templates {
		for _, imp := range tmpl.imports {
			to, ok := strings.CutPrefix(imp.path, module+"/")
			switch {
			case !ok:
			case to == "internal/web/format":
				report(tmpl.path, imp.line, "a template must not import %s, because templates do not format. "+
					"Call format while the view model is built, and give the template the finished text.", to)
			case slices.Contains([]string{"app", "domain", "config", "events", "shared"}, groupOf(to)):
				report(tmpl.path, imp.line, "a template must not import %s, because templates get view models only. "+
					"Read the value while the view model is built, and add a field for it.", to)
			}
		}
	}
}

func checkStyles(t *tree, report reporter) {
	const instead = "Use a primitive from internal/web/ui, or a class in internal/web/static/app.css."
	for _, tmpl := range t.templates {
		for _, e := range tmpl.elements {
			if e.tag == "style" {
				report(tmpl.path, e.line, "a template must not contain a <style> element. %s", instead)
			}
			for _, a := range e.attributes {
				if a.key == "style" {
					report(tmpl.path, a.line, "a template must not contain style= (here on <%s>). %s", e.tag, instead)
				}
			}
		}
		for _, line := range tmpl.cssBlocks {
			report(tmpl.path, line, "a template must not contain a css block. %s", instead)
		}
	}
	for _, c := range t.webCode() {
		c.eachString(func(line int, value string, isKey bool) {
			if isKey && strings.EqualFold(value, "style") && strings.HasSuffix(c.path, ".templ") {
				report(c.path, line, "a template must not set the attribute style. %s", instead)
			}
		})
	}
	// The view of summaries goes onto tapes and into a frame that has nothing else, so it has a
	// style sheet of its own.
	sheets := []string{"internal/web/static/app.css", "internal/web/static/tokens.css", "internal/web/static/summaryview/summaryview.css"}
	for _, f := range t.texts {
		if path.Ext(f.path) == ".css" && under(f.path, "internal") && !slices.Contains(sheets, f.path) {
			report(f.path, 1, "a page has only the style sheets tokens.css and app.css. Put this into internal/web/static/app.css.")
		}
	}
}

const hexDigits = `#(?:[0-9a-fA-F]{8}|[0-9a-fA-F]{6}|[0-9a-fA-F]{3,4})`

var (
	hexColour = regexp.MustCompile(`^\s*` + hexDigits + `\s*$`)
	cssColour = regexp.MustCompile(hexDigits + `\b|\b(?:rgba?|hsla?|hwb|lab|lch|oklab|oklch|color)\(`)
	// A quoted text in JavaScript that is nothing but a colour.
	jsColour = regexp.MustCompile(`"` + hexDigits + `"|'` + hexDigits + `'|` + "`" + hexDigits + "`")
)

// colourAttributes are the attributes that can hold a colour. Others can hold
// something that only looks like one, such as href="#add".
var colourAttributes = []string{
	"bgcolor", "color", "content", "fill", "flood-color", "lighting-color", "stop-color", "stroke", "value",
}

func checkColours(t *tree, report reporter) {
	found := func(file string, line int, colour string) {
		report(file, line, "the colour %s is outside tokens.css. Use a token such as var(--accent) in app.css; "+
			"searching internal/web/static/tokens.css for a colour of a mockup finds its token.", strings.TrimSpace(colour))
	}
	for _, tmpl := range t.templates {
		for _, e := range tmpl.elements {
			for _, a := range e.attributes {
				if slices.Contains(colourAttributes, a.key) && hexColour.MatchString(a.value) {
					found(tmpl.path, a.line, a.value)
				}
			}
		}
	}
	for _, c := range t.webCode() {
		c.eachString(func(line int, value string, _ bool) {
			if hexColour.MatchString(value) {
				found(c.path, line, value)
			}
		})
	}
	for _, f := range t.texts {
		if !under(f.path, "internal/web") || f.path == "internal/web/static/tokens.css" {
			continue
		}
		switch {
		case path.Ext(f.path) == ".css":
			for i, values := range strings.Split(cssValues(f.text), "\n") {
				for _, colour := range cssColour.FindAllString(values, -1) {
					found(f.path, i+1, strings.TrimSuffix(colour, "("))
				}
			}
		case isOwnScript(f.path):
			for i, text := range strings.Split(f.text, "\n") {
				for _, colour := range jsColour.FindAllString(text, -1) {
					found(f.path, i+1, colour)
				}
			}
		}
	}
}

// isOwnScript leaves out the libraries, which are minified.
func isOwnScript(file string) bool {
	return path.Ext(file) == ".js" && !strings.HasSuffix(file, ".min.js") && under(file, "internal/web")
}

var (
	cssSkipped = regexp.MustCompile(`(?s)/\*.*?\*/|"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*'|url\([^)]*\)`)
	// What comes before an opening brace: a selector, which may contain #add.
	cssSelector = regexp.MustCompile(`[^{};]*\{`)
	notNewline  = regexp.MustCompile(`[^\n]+`)
)

// cssValues blanks out everything in a style sheet that is not a declaration.
// The lines stay the same.
func cssValues(css string) string {
	blank := func(s string) string { return notNewline.ReplaceAllString(s, " ") }
	return cssSelector.ReplaceAllStringFunc(cssSkipped.ReplaceAllStringFunc(css, blank), func(s string) string {
		return blank(strings.TrimSuffix(s, "{")) + "{"
	})
}

// isHX reports whether an attribute belongs to htmx.
func isHX(key string) bool {
	return strings.HasPrefix(strings.TrimPrefix(key, "data-"), "hx-")
}

func isSSEConnection(key string) bool {
	return strings.HasPrefix(strings.TrimPrefix(key, "data-"), "hx-sse:connect")
}

// triggerFilter finds the condition in hx-trigger="click[ctrlKey]".
var triggerFilter = regexp.MustCompile(`(?:^|,)\s*[\w:.-]+\[`)

// needsEval reports whether htmx runs an attribute as JavaScript.
func needsEval(key, value string) bool {
	key, value = strings.TrimPrefix(key, "data-"), strings.TrimSpace(value)
	return strings.HasPrefix(key, "hx-on") ||
		strings.HasPrefix(key, "hx-trigger") && triggerFilter.MatchString(value) ||
		strings.HasPrefix(value, "js:") || strings.HasPrefix(value, "javascript:")
}

const (
	hxHelpers = "internal/web/ui/hx.templ"
	shell     = "internal/web/layout"
)

func checkHXAttributes(t *tree, report reporter) {
	for _, tmpl := range t.templates {
		for _, e := range tmpl.elements {
			isFragment := e.root && slices.ContainsFunc(e.attributes, func(a attribute) bool { return a.key == "id" })
			allowed := isFragment || e.tag == "hx-partial" || tmpl.path == hxHelpers || under(tmpl.path, shell)
			for _, a := range e.attributes {
				if isHX(a.key) && needsEval(a.key, a.value) {
					report(tmpl.path, a.line, "%s makes htmx compile JavaScript from a string, which a content security policy forbids. "+
						"Write an event listener in internal/web/static/app.js.", a.name)
				}
				switch {
				case isSSEConnection(a.key) && !under(tmpl.path, shell):
					report(tmpl.path, a.line, "a page has one SSE connection, which is in the shell (%s). "+
						"Publish an event and let internal/web/sse send the fragment.", shell)
				case isHX(a.key) && !allowed:
					report(tmpl.path, a.line, "%s on <%s> is outside the helpers of web/ui, fragment roots and the shell. "+
						"Use ui.ActionBtn, ui.LazySection or ui.SortableList, or put it on the outermost element of a component, with the id of the fragment.", a.key, e.tag)
				}
			}
		}
	}
	for _, c := range t.webCode() {
		if c.path == hxHelpers || under(c.path, shell) {
			continue
		}
		c.eachString(func(line int, value string, isKey bool) {
			if isKey && isHX(value) {
				report(c.path, line, "%s is set through a map, outside the helpers of web/ui. "+
					"Use ui.ActionBtn, ui.LazySection or ui.SortableList.", value)
			}
		})
	}
}

// blankTapes are the files of the component for the number of blank tapes.
var blankTapes = []string{"internal/web/pages/jobs/blank.go", "internal/web/pages/jobs/blank.templ"}

// checkOneComponent is about two forms that were written more than once, and then differed.
func checkOneComponent(t *tree, report reporter) {
	for _, c := range t.webCode() {
		if slices.Contains(blankTapes, c.path) {
			continue
		}
		ast.Inspect(c.ast, func(n ast.Node) bool {
			if isSelector(n, "routes", "BlankTapes") {
				report(c.path, c.line(n.Pos()), "only jobs.BlankTapes changes the number of blank tapes. "+
					"Show that component, with the view model of jobs.NewBlank or jobs.BlankOf.")
			}
			return true
		})
	}
	for _, tmpl := range t.templates {
		if under(tmpl.path, "internal/web/ui") {
			continue
		}
		for _, e := range tmpl.elements {
			for _, a := range e.attributes {
				if a.key == "name" && (a.value == "confirm" || isSelector(a.expr, "ui", "ConfirmField") || isText(a.expr, "confirm")) {
					report(tmpl.path, a.line, "only ui.TypedWord has a field for a word that has to be typed. "+
						"Use it, so that a change of its checks is in one place.")
				}
			}
		}
	}
}

func isSelector(n ast.Node, pkg, name string) bool {
	s, ok := n.(*ast.SelectorExpr)
	if !ok || s.Sel.Name != name {
		return false
	}
	x, ok := s.X.(*ast.Ident)
	return ok && x.Name == pkg
}

func isText(n ast.Node, text string) bool {
	l, ok := n.(*ast.BasicLit)
	return ok && l.Value == `"`+text+`"`
}

// htmx 4 has names such as htmx:after:viewTransition, so only the first part
// tells the versions apart.
var htmx2Event = regexp.MustCompile(`htmx:[a-z]+[A-Z]\w*`)

var htmx2Attributes = map[string]string{
	"sse-swap":    "Updates arrive as <hx-partial> without it.",
	"sse-connect": "The shell connects with hx-sse:connect.",
	"hx-disable": "There it turns htmx off, which is hx-ignore now. In htmx 4 it disables elements during a request, " +
		"which takes the focus from the button; hx-sync=\"drop\" already ignores a second click.",
}

func checkHTMX2(t *tree, report reporter) {
	event := func(file string, line int, name string) {
		report(file, line, "%s is an event name of htmx 2. In htmx 4 the parts are separated by colons, as in htmx:after:swap.", name)
	}
	for _, tmpl := range t.templates {
		for _, e := range tmpl.elements {
			for _, a := range e.attributes {
				if instead, ok := htmx2Attributes[strings.TrimPrefix(a.key, "data-")]; ok {
					report(tmpl.path, a.line, "%s is htmx 2 syntax. %s", a.key, instead)
				}
				for _, name := range htmx2Event.FindAllString(a.value, -1) {
					event(tmpl.path, a.line, name)
				}
			}
		}
	}
	for _, c := range t.webCode() {
		c.eachString(func(line int, value string, isKey bool) {
			if instead, ok := htmx2Attributes[value]; ok && isKey {
				report(c.path, line, "%s is htmx 2 syntax. %s", value, instead)
			}
			for _, name := range htmx2Event.FindAllString(value, -1) {
				event(c.path, line, name)
			}
		})
	}
	for _, f := range t.texts {
		if !isOwnScript(f.path) {
			continue
		}
		for i, text := range strings.Split(f.text, "\n") {
			for _, name := range htmx2Event.FindAllString(text, -1) {
				event(f.path, i+1, name)
			}
		}
	}
}

// checkFragmentNames compares the ids of fragment roots. An id that is known
// only at run time is left out, and so is the id of a ui.LazySection, which has
// the name of the fragment that replaces it.
func checkFragmentNames(t *tree, report reporter) {
	constants := stringConstants(t)
	type place struct{ dir, component, where string }
	first := map[string]place{}
	for _, tmpl := range t.templates {
		dir := path.Dir(tmpl.path)
		for _, e := range tmpl.elements {
			for _, a := range e.attributes {
				if !e.root || a.key != "id" {
					continue
				}
				id := a.value
				if a.expr != nil {
					id = constants.value(dir, a.expr)
				}
				here := place{dir, e.component, fmt.Sprintf("%s:%d", tmpl.path, a.line)}
				other, taken := first[id]
				switch {
				case id == "" || taken && other.dir == here.dir && other.component == here.component:
					// The branches of an if are the same fragment.
				case taken:
					report(tmpl.path, a.line, "%s and %s (%s) are both the fragment %q, so an update could replace the wrong one. "+
						"Name this one after its area and component, or make both one component with an if.",
						e.component, other.component, other.where, id)
				default:
					first[id] = here
				}
			}
		}
	}
}

// constantsByDir has the string constants of each package.
type constantsByDir map[string]map[string]string

func stringConstants(t *tree) constantsByDir {
	all := constantsByDir{}
	for _, c := range t.webCode() {
		dir := path.Dir(c.path)
		if all[dir] == nil {
			all[dir] = map[string]string{}
		}
		for _, decl := range c.ast.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				spec := spec.(*ast.ValueSpec)
				for i := range min(len(spec.Names), len(spec.Values)) {
					if value, ok := stringValue(spec.Values[i]); ok {
						all[dir][spec.Names[i].Name] = value
					}
				}
			}
		}
	}
	return all
}

// value returns the value of a literal or a constant of the same package, or "".
func (c constantsByDir) value(dir string, e ast.Expr) string {
	if id, ok := e.(*ast.Ident); ok {
		return c[dir][id.Name]
	}
	value, _ := stringValue(e)
	return value
}
