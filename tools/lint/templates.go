package main

import (
	"cmp"
	"errors"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"regexp"
	"strconv"
	"strings"

	"github.com/a-h/parse"
	templ "github.com/a-h/templ/parser/v2"
)

// template is a parsed .templ file.
type template struct {
	path        string
	packageLine int
	imports     []goImport
	elements    []element
	code        []snippet
	cssBlocks   []int // the lines of `css name() { … }`
}

// element is an HTML element in a component.
type element struct {
	tag       string
	line      int
	component string
	// root is true for an element that is not inside another element or
	// component, except in an if or a switch. With an id it is a fragment root.
	root       bool
	attributes []attribute // also those in an if
}

type attribute struct {
	key   string // in lower case; "" if it is an expression
	name  string // as it is written
	line  int
	value string   // of a constant attribute
	expr  ast.Expr // of an attribute in braces, if it is one expression
}

// snippet is Go code in a template.
type snippet struct {
	firstLine int // the line in the template of the first line of the snippet
	fset      *token.FileSet
	ast       *ast.File
}

func (s snippet) line(pos token.Pos) int { return s.firstLine + s.fset.Position(pos).Line - 1 }

// parseTemplate returns the number of the line together with an error.
func parseTemplate(path, text string) (template, int, error) {
	file, err := templ.ParseString(text)
	if err != nil {
		var parseError parse.ParseError
		if errors.As(err, &parseError) {
			return template{}, parseError.Pos.Line + 1, errors.New(parseError.Msg)
		}
		return template{}, 1, err
	}

	r := reader{template: template{path: path, packageLine: line(file.Package.Expression.Range)}}
	for _, n := range file.Nodes {
		switch n := n.(type) {
		case *templ.TemplateFileGoExpression:
			r.declarations(n.Expression)
		case *templ.CSSTemplate:
			r.cssBlocks = append(r.cssBlocks, line(n.Range))
		case *templ.HTMLTemplate:
			r.component = componentName.FindStringSubmatch(n.Expression.Value)[1]
			r.nodes(n.Children, true)
		}
	}
	return r.template, r.errorLine, r.err
}

// componentName finds the name in `(receiver Type) Name(arguments)`.
var componentName = regexp.MustCompile(`^\s*(?:\([^)]*\)\s*)?(\w*)`)

// line returns the number of the first line of a range.
func line(r templ.Range) int { return int(r.From.Line) + 1 }

// reader collects the content of a template.
type reader struct {
	template
	component string
	err       error // the first one
	errorLine int
}

func (r *reader) nodes(nodes []templ.Node, root bool) {
	for _, n := range nodes {
		switch n := n.(type) {
		case *templ.Element:
			r.element(n.Name, line(n.NameRange), root, n.Attributes)
			r.nodes(n.Children, false)
		case *templ.RawElement:
			r.element(n.Name, line(n.NameRange), root, n.Attributes)
		case *templ.ScriptElement:
			r.element("script", line(n.Range), root, n.Attributes)
		case *templ.TemplElementExpression:
			r.values(n.Expression)
			r.nodes(n.Children, false)
		case *templ.CallTemplateExpression:
			r.values(n.Expression)
		case *templ.StringExpression:
			r.values(n.Expression)
		case *templ.GoCode:
			r.parse(n.Expression, "package p; func _() { ", "\n}")
		case *templ.ForExpression:
			r.nodes(n.Children, false)
		case templ.CompositeNode: // if and switch
			r.nodes(n.ChildNodes(), root)
		}
	}
}

func (r *reader) element(tag string, line int, root bool, attributes []templ.Attribute) {
	e := element{tag: strings.ToLower(tag), line: line, component: r.component, root: root}
	r.attributes(&e, attributes)
	r.elements = append(r.elements, e)
}

func (r *reader) attributes(e *element, attributes []templ.Attribute) {
	add := func(key templ.AttributeKey, rng templ.Range, value string, expr ast.Expr) {
		a := attribute{line: line(rng), value: value, expr: expr}
		if k, ok := key.(templ.ExpressionAttributeKey); ok {
			r.values(k.Expression)
		} else {
			a.name, a.key = key.String(), strings.ToLower(key.String())
		}
		e.attributes = append(e.attributes, a)
	}
	for _, a := range attributes {
		switch a := a.(type) {
		case *templ.ConstantAttribute:
			add(a.Key, a.Range, a.Value, nil)
		case *templ.BoolConstantAttribute:
			add(a.Key, a.Range, "", nil)
		case *templ.BoolExpressionAttribute:
			r.values(a.Expression)
			add(a.Key, a.Range, "", nil)
		case *templ.ExpressionAttribute:
			var expr ast.Expr
			if values := r.values(a.Expression); len(values) == 1 {
				expr = values[0]
			}
			add(a.Key, a.Range, "", expr)
		case *templ.SpreadAttributes:
			r.values(a.Expression)
		case *templ.ConditionalAttribute:
			r.attributes(e, a.Then)
			r.attributes(e, a.Else)
		}
	}
}

// values reads the Go expressions in braces, which may be several.
func (r *reader) values(e templ.Expression) []ast.Expr {
	const name = "values"
	// The last two are for a comment at the end, after a comma or without one.
	file := r.parse(e, "package p; var _ = "+name+"(", ")", "\n)", ",\n)")
	if file == nil {
		return nil
	}
	var args []ast.Expr
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if ok {
			args = call.Args // the outermost call is the one above
		}
		return !ok
	})
	return args
}

func (r *reader) declarations(e templ.Expression) {
	file := r.parse(e, "package p; ", "\n")
	if file == nil {
		return
	}
	s := r.code[len(r.code)-1]
	imports := goFile{fset: s.fset, ast: file}.imports()
	for _, imp := range imports {
		imp.line += s.firstLine - 1
		r.imports = append(r.imports, imp)
	}
}

// parse reads Go code with the first of the endings that makes it complete. The
// code before it must be on one line, so that the lines can be counted.
func (r *reader) parse(e templ.Expression, before string, endings ...string) *ast.File {
	var firstErr error
	for _, after := range endings {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, "", before+e.Value+after, parser.SkipObjectResolution)
		if err == nil {
			r.code = append(r.code, snippet{line(e.Range), fset, file})
			return file
		}
		firstErr = cmp.Or(firstErr, err)
	}
	if r.err == nil {
		lineInCode, message := syntaxError(firstErr)
		r.err, r.errorLine = errors.New(message), line(e.Range)+lineInCode-1
	}
	return nil
}

// syntaxError returns the line and the text of an error from go/parser.
func syntaxError(err error) (int, string) {
	var list scanner.ErrorList
	if errors.As(err, &list) && len(list) > 0 {
		return list[0].Pos.Line, list[0].Msg
	}
	return 1, err.Error()
}

// goCode is Go code of the user interface: a file, or a snippet in a template.
type goCode struct {
	path string
	line func(token.Pos) int
	ast  *ast.File
}

// webCode returns all Go code under internal/web except tests.
func (t *tree) webCode() []goCode {
	var all []goCode
	for _, f := range t.goFiles {
		if under(f.path, "internal/web") && !f.isTest() {
			all = append(all, goCode{f.path, f.line, f.ast})
		}
	}
	for _, tmpl := range t.templates {
		for _, s := range tmpl.code {
			all = append(all, goCode{tmpl.path, s.line, s.ast})
		}
	}
	return all
}

// eachString calls f for every string literal. isKey is true for a key in a
// composite literal, such as templ.Attributes{"title": …}.
func (c goCode) eachString(f func(line int, value string, isKey bool)) {
	keys := map[ast.Node]bool{}
	ast.Inspect(c.ast, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.ImportSpec:
			return false
		case *ast.KeyValueExpr:
			keys[n.Key] = true
		case *ast.BasicLit:
			if value, ok := stringValue(n); ok {
				f(c.line(n.Pos()), value, keys[n])
			}
		}
		return true
	})
}

func stringValue(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	value, err := strconv.Unquote(lit.Value)
	return value, err == nil
}
