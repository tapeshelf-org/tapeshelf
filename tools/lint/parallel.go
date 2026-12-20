package main

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"path"
	"slices"
	"strings"
)

// notParallel begins the line above a test that says why the test is not parallel.
const notParallel = "Not parallel:"

// checkParallelTests finds tests that are not parallel although a case of them is. Go
// starts the next test only when all cases of such a test have ended.
//
// What a test does can be in a helper, in a method of its rig or in a table. So the rule
// does not look at the text of a test: it follows every call, and notes what happens to
// each *testing.T on the way. A condition counts as true, and a loop runs once.
func checkParallelTests(t *tree, report reporter) {
	p := newProgram(t)
	for _, u := range p.tests() {
		for _, f := range u.files {
			if !f.isTest() {
				continue
			}
			for _, decl := range f.ast.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || !isTestFunc(fn) {
					continue
				}
				test := p.run(function{fn.Type, fn.Body, u.info})
				reason, excused := exceptionOf(fn)
				held := test.parallelCase()
				switch {
				case excused && test.parallel.IsValid():
					report(f.path, f.line(fn.Pos()), "%s is parallel, but the comment above it says %q. Remove one of the two.", fn.Name.Name, notParallel)
				case excused && reason == "":
					report(f.path, f.line(fn.Pos()), "%s has no reason after %q. Say what it changes that another test could notice.", fn.Name.Name, notParallel)
				case !excused && held.IsValid() && !test.parallel.IsValid():
					place := t.fset.Position(held)
					report(f.path, f.line(fn.Pos()), "%s is not parallel, but a case of it is (%s:%d), so the next test waits until all its cases have ended. "+
						"Begin it with t.Parallel(), or say above it why it cannot be parallel: \"// %s <reason>\".",
						fn.Name.Name, place.Filename, place.Line, notParallel)
				}
			}
		}
	}
}

func isTestFunc(fn *ast.FuncDecl) bool {
	return fn.Recv == nil && fn.Body != nil && strings.HasPrefix(fn.Name.Name, "Test") && fn.Name.Name != "TestMain" &&
		fn.Type.Params.NumFields() == 1
}

func exceptionOf(fn *ast.FuncDecl) (reason string, ok bool) {
	for line := range strings.Lines(fn.Doc.Text()) {
		if reason, ok := strings.CutPrefix(line, notParallel); ok {
			return strings.TrimSpace(reason), true
		}
	}
	return "", false
}

// testRun is a test or a case of one.
type testRun struct {
	parallel token.Pos // of t.Parallel(), if there is one
	cases    []*testRun
}

// parallelCase returns where a case below the test becomes parallel.
func (r *testRun) parallelCase() token.Pos {
	for _, c := range r.cases {
		if c.parallel.IsValid() {
			return c.parallel
		}
		if pos := c.parallelCase(); pos.IsValid() {
			return pos
		}
	}
	return token.NoPos
}

// program has the Go code of the project with its types. Nothing outside of it is known,
// except for package testing.
type program struct {
	groups  map[string]*group
	fset    *token.FileSet
	testing *types.Package
	base    map[string]*unit         // packages without their tests, by directory
	bodies  map[*types.Func]function // what the functions do
	values  map[types.Object]initial // what the variables of the packages have at first
	matters map[*ast.BlockStmt]bool  // the results of program.reaches
}

// group is a directory.
type group struct{ code, inside, outside []goFile }

// unit is a package with the types of its expressions.
type unit struct {
	files []goFile
	info  *types.Info
	types *types.Package
}

type function struct {
	typ  *ast.FuncType
	body *ast.BlockStmt
	info *types.Info
}

type initial struct {
	expr ast.Expr
	info *types.Info
}

func newProgram(t *tree) *program {
	p := &program{
		groups: map[string]*group{}, fset: t.fset, base: map[string]*unit{}, bodies: map[*types.Func]function{},
		values: map[types.Object]initial{}, matters: map[*ast.BlockStmt]bool{},
	}
	for _, f := range t.goFiles {
		g := p.groups[f.dir()]
		if g == nil {
			g = &group{}
			p.groups[f.dir()] = g
		}
		switch {
		case !f.isTest():
			g.code = append(g.code, f)
		case strings.HasSuffix(f.ast.Name.Name, "_test"):
			g.outside = append(g.outside, f)
		default:
			g.inside = append(g.inside, f)
		}
	}
	// Enough of package testing to recognise a *testing.T.
	const source = `package testing
type T struct{}
func (*T) Parallel() {}
func (*T) Run(name string, f func(t *T)) bool { return true }
type TB interface { Helper() }
`
	file, err := parser.ParseFile(t.fset, "testing.go", source, parser.SkipObjectResolution)
	if err != nil {
		panic(err)
	}
	p.testing, _ = new(types.Config).Check("testing", t.fset, []*ast.File{file}, nil)
	return p
}

// tests returns the packages with tests, in no particular order.
func (p *program) tests() []*unit {
	var units []*unit
	for dir, g := range p.groups {
		own := p.base[dir]
		if len(g.inside) > 0 {
			own = p.check(dir, slices.Concat(g.code, g.inside), nil)
			units = append(units, own)
		}
		if len(g.outside) > 0 {
			units = append(units, p.check(dir+"_test", g.outside, own))
		}
	}
	return units
}

// check finds the types of a package. own is the package that its imports of the same
// directory get, with what its test files add. Errors do not matter: whatever comes from
// outside the project has no type here.
func (p *program) check(dir string, files []goFile, own *unit) *unit {
	u := &unit{files: files, info: &types.Info{
		Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{},
		Uses: map[*ast.Ident]types.Object{}, Selections: map[*ast.SelectorExpr]*types.Selection{},
	}}
	var parsed []*ast.File
	for _, f := range files {
		parsed = append(parsed, f.ast)
	}
	imports := importer(func(name string) (*types.Package, error) {
		if name == "testing" {
			return p.testing, nil
		}
		from, ok := strings.CutPrefix(name, module+"/")
		if !ok || p.groups[from] == nil {
			return nil, errors.New("not needed")
		}
		if own != nil && from+"_test" == dir {
			return own.types, nil
		}
		if p.base[from] == nil {
			p.base[from] = &unit{types: types.NewPackage(name, path.Base(from))} // for an import cycle
			p.base[from] = p.check(from, p.groups[from].code, nil)
		}
		return p.base[from].types, nil
	})
	conf := types.Config{Importer: imports, Error: func(error) {}, FakeImportC: true}
	u.types, _ = conf.Check(module+"/"+dir, p.fset, parsed, u.info)

	for _, file := range parsed {
		for _, decl := range file.Decls {
			switch decl := decl.(type) {
			case *ast.FuncDecl:
				if fn, ok := u.info.Defs[decl.Name].(*types.Func); ok && decl.Body != nil {
					p.bodies[fn] = function{decl.Type, decl.Body, u.info}
				}
			case *ast.GenDecl:
				for _, spec := range decl.Specs {
					if spec, ok := spec.(*ast.ValueSpec); ok && len(spec.Names) == len(spec.Values) {
						for i, name := range spec.Names {
							p.values[u.info.Defs[name]] = initial{spec.Values[i], u.info}
						}
					}
				}
			}
		}
	}
	return u
}

type importer func(string) (*types.Package, error)

func (i importer) Import(name string) (*types.Package, error) { return i(name) }

// reaches reports whether a function can come to a t.Parallel or a t.Run, or calls a
// function that it was given. Most code does not, and is left out.
func (p *program) reaches(body *ast.BlockStmt, info *types.Info) bool {
	seen := map[*ast.BlockStmt]bool{}
	var search func(*ast.BlockStmt, *types.Info) bool
	search = func(body *ast.BlockStmt, info *types.Info) bool {
		if known, ok := p.matters[body]; ok || seen[body] {
			return known
		}
		seen[body] = true
		found := false
		ast.Inspect(body, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok || found {
				return !found
			}
			switch obj := info.Uses[id].(type) {
			case *types.Func:
				if fn, ok := p.bodies[obj.Origin()]; ok {
					found = search(fn.body, fn.info)
				} else if id.Name == "Parallel" || id.Name == "Run" {
					found = true // of package testing, or of an interface
				}
			case *types.Var:
				found = aboutTests(obj.Type())
			}
			return !found
		})
		if found {
			p.matters[body] = true
		}
		return found
	}
	if search(body, info) {
		return true
	}
	for body := range seen {
		p.matters[body] = false // everything that it can come to was looked at
	}
	return false
}

// aboutTests reports whether a value of the type is a function that gets a *testing.T.
func aboutTests(t types.Type) bool {
	signature, ok := t.Underlying().(*types.Signature)
	if !ok {
		return false
	}
	for param := range signature.Params().Variables() {
		if isT(param.Type()) {
			return true
		}
	}
	return false
}

func isT(t types.Type) bool {
	if pointer, ok := t.(*types.Pointer); ok {
		t = pointer.Elem()
	}
	named, ok := t.(*types.Named)
	return ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == "testing"
}

// value is what the rule knows about a value: whether it is the *testing.T of a test, and
// which functions it can be or, as a slice or a map, have.
type value struct {
	test  *testRun
	funcs []function
}

func (v value) and(other value) value {
	if other.test != nil {
		v.test = other.test
	}
	v.funcs = slices.Clip(v.funcs)
	for _, fn := range other.funcs {
		if !slices.ContainsFunc(v.funcs, func(f function) bool { return f.body == fn.body }) {
			v.funcs = append(v.funcs, fn)
		}
	}
	return v
}

// walker follows one test. Each variable has one value, and a field has the same one in
// all values of its type, because a test seldom has two rigs at once.
type walker struct {
	*program
	info   *types.Info // of the code that it is in
	vars   map[types.Object]value
	depth  map[*ast.BlockStmt]int
	result value // of the function that it is in
}

// run follows a test and returns what becomes of it.
func (p *program) run(test function) *testRun {
	run := &testRun{}
	w := &walker{program: p, vars: map[types.Object]value{}, depth: map[*ast.BlockStmt]int{}}
	w.call(test, []value{{test: run}})
	return run
}

// call follows a function, also if it is not known what it is called with.
func (w *walker) call(fn function, args []value) value {
	given := slices.ContainsFunc(args, func(v value) bool { return v.test != nil || len(v.funcs) > 0 })
	// A helper for groups can be in another group of itself.
	if w.depth[fn.body] == 2 || !given && !w.reaches(fn.body, fn.info) {
		return value{}
	}
	before, outer := w.info, w.result
	w.info, w.result = fn.info, value{}
	w.depth[fn.body]++

	overwritten := map[types.Object]value{}
	n := 0
	for _, field := range fn.typ.Params.List {
		_, variadic := field.Type.(*ast.Ellipsis)
		for _, name := range field.Names {
			var v value
			for ; n < len(args); n++ {
				v = v.and(args[n])
				if !variadic {
					n++
					break
				}
			}
			param := w.info.Defs[name]
			overwritten[param] = w.vars[param]
			w.vars[param] = v
		}
		if len(field.Names) == 0 {
			n++
		}
	}
	w.walk(fn.body)
	if fn.typ.Results != nil {
		for _, field := range fn.typ.Results.List {
			for _, name := range field.Names {
				w.result = w.result.and(w.vars[w.info.Defs[name]])
			}
		}
	}
	result := w.result
	if w.depth[fn.body]--; w.depth[fn.body] > 0 {
		for param, v := range overwritten {
			w.vars[param] = v
		}
	}
	w.info, w.result = before, outer
	return result
}

// walk follows statements in their order.
func (w *walker) walk(n ast.Node) {
	ast.Inspect(n, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			w.assign(n.Lhs, n.Rhs, n.Tok == token.DEFINE)
			return false
		case *ast.ValueSpec:
			var names []ast.Expr
			for _, name := range n.Names {
				names = append(names, name)
			}
			w.assign(names, n.Values, true)
			return false
		case *ast.RangeStmt:
			v := w.expr(n.X)
			for _, to := range []ast.Expr{n.Key, n.Value} {
				if to != nil {
					w.set(to, v, true)
				}
			}
			w.walk(n.Body)
			return false
		case *ast.ReturnStmt:
			for _, e := range n.Results {
				w.result = w.result.and(w.expr(e))
			}
			return false
		case ast.Expr:
			w.expr(n)
			return false
		}
		return true
	})
}

func (w *walker) assign(to, from []ast.Expr, define bool) {
	var values []value
	var all value
	for _, e := range from {
		v := w.expr(e)
		values, all = append(values, v), all.and(v)
	}
	for i, e := range to {
		v := all // of a function with several results
		if len(to) == len(from) {
			v = values[i]
		}
		w.set(e, v, define)
	}
}

// set gives a value to a variable, a field or an element. Without fresh, the functions from
// before stay, because the assignment may depend on a condition.
func (w *walker) set(to ast.Expr, v value, fresh bool) {
	var obj types.Object
	switch to := ast.Unparen(to).(type) {
	case *ast.Ident:
		if obj = w.info.Defs[to]; obj == nil {
			obj = w.info.Uses[to]
		}
	case *ast.SelectorExpr:
		w.expr(to.X)
		obj = w.info.Uses[to.Sel]
		fresh = false
	case *ast.IndexExpr:
		w.expr(to.Index)
		w.set(to.X, v, false)
		return
	case *ast.StarExpr:
		w.set(to.X, v, false)
		return
	}
	if obj = origin(obj); obj == nil {
		return
	}
	if !fresh {
		v = w.vars[obj].and(v)
	}
	w.vars[obj] = v
}

// origin returns the field of a generic type for a field of one of its instances.
func origin(obj types.Object) types.Object {
	if v, ok := obj.(*types.Var); ok {
		return v.Origin()
	}
	return obj
}

// of returns what is known about a variable, a field or a function.
func (w *walker) of(obj types.Object) value {
	obj = origin(obj)
	if fn, ok := obj.(*types.Func); ok {
		if body, ok := w.bodies[fn.Origin()]; ok {
			return value{funcs: []function{body}}
		}
		return value{}
	}
	if v, ok := w.vars[obj]; ok || obj == nil {
		return v
	}
	if first, ok := w.values[obj]; ok {
		w.vars[obj] = value{} // in case it refers to itself
		before := w.info
		w.info = first.info
		w.vars[obj] = w.expr(first.expr)
		w.info = before
	}
	return w.vars[obj]
}

// expr follows an expression and returns its value.
func (w *walker) expr(e ast.Expr) value {
	switch e := e.(type) {
	case nil:
		return value{}
	case *ast.Ident:
		return w.of(w.info.Uses[e])
	case *ast.FuncLit:
		return value{funcs: []function{{e.Type, e.Body, w.info}}}
	case *ast.ParenExpr:
		return w.expr(e.X)
	case *ast.StarExpr:
		return w.expr(e.X)
	case *ast.UnaryExpr:
		return w.expr(e.X)
	case *ast.TypeAssertExpr:
		return w.expr(e.X)
	case *ast.SliceExpr:
		return w.expr(e.X)
	case *ast.IndexExpr: // an element, or a generic function
		w.expr(e.Index)
		return w.expr(e.X)
	case *ast.IndexListExpr:
		return w.expr(e.X)
	case *ast.SelectorExpr:
		w.expr(e.X)
		return w.of(w.info.Uses[e.Sel])
	case *ast.CompositeLit:
		return w.composite(e)
	case *ast.CallExpr:
		return w.callExpr(e)
	}
	ast.Inspect(e, func(n ast.Node) bool {
		if inner, ok := n.(ast.Expr); ok && inner != e {
			w.expr(inner)
			return false
		}
		return true
	})
	return value{}
}

// composite notes the fields of a struct, and returns what a slice or a map has.
func (w *walker) composite(e *ast.CompositeLit) value {
	var structure *types.Struct
	if t := w.info.Types[e].Type; t != nil {
		if pointer, ok := t.Underlying().(*types.Pointer); ok {
			t = pointer.Elem()
		}
		structure, _ = t.Underlying().(*types.Struct)
	}
	var elements value
	for i, element := range e.Elts {
		pair, isPair := element.(*ast.KeyValueExpr)
		if isPair {
			element = pair.Value
		}
		v := w.expr(element)
		switch {
		case structure == nil:
			elements = elements.and(v)
		case isPair:
			w.set(pair.Key, v, false)
		case i < structure.NumFields():
			field := structure.Field(i).Origin()
			w.vars[field] = w.vars[field].and(v)
		}
	}
	return elements
}

func (w *walker) callExpr(e *ast.CallExpr) value {
	called := ast.Unparen(e.Fun)
	// The test comes first, because an argument can change the fields of its rig.
	var test *testRun
	if sel, ok := called.(*ast.SelectorExpr); ok && (sel.Sel.Name == "Parallel" || sel.Sel.Name == "Run") {
		test = w.receiver(sel).test
	}
	var args []value
	var all value
	for _, arg := range e.Args {
		v := w.expr(arg)
		args, all = append(args, v), all.and(v)
	}
	if test != nil && called.(*ast.SelectorExpr).Sel.Name == "Parallel" {
		test.parallel = e.Pos()
		return value{}
	}
	if test != nil {
		for _, fn := range all.funcs {
			c := &testRun{}
			test.cases = append(test.cases, c)
			w.call(fn, []value{{test: c}})
		}
		return value{}
	}

	if known := w.info.Types[e.Fun]; known.IsType() || known.IsBuiltin() {
		return all // a conversion, or append
	}
	fns := w.expr(called).funcs
	if len(fns) == 0 {
		// Somebody outside the project may call what it is given. That includes the bubbles of
		// synctest, whose *testing.T has no cases and cannot be parallel.
		for _, fn := range all.funcs {
			w.call(fn, nil)
		}
	}
	var result value
	for _, fn := range fns {
		result = result.and(w.call(fn, args))
	}
	return result
}

// receiver returns the value whose method is called. It can be in an embedded field.
func (w *walker) receiver(sel *ast.SelectorExpr) value {
	v := w.expr(sel.X)
	selection := w.info.Selections[sel]
	if selection == nil {
		return v
	}
	t := selection.Recv()
	for _, i := range selection.Index()[:len(selection.Index())-1] {
		if pointer, ok := t.Underlying().(*types.Pointer); ok {
			t = pointer.Elem()
		}
		structure, ok := t.Underlying().(*types.Struct)
		if !ok {
			return value{}
		}
		v, t = w.of(structure.Field(i)), structure.Field(i).Type()
	}
	return v
}
