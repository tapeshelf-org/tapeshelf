package api

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
)

// goBlock matches the blocks of docs/api.md that describe resources in Go.
var goBlock = regexp.MustCompile("(?ms)^ *```go\n(.*?)^ *```$")

// otherNames are the fields of docs/api.md whose names in JSON do not follow the rule at
// the start of "Resource model". A comment there says so.
var otherNames = map[string]string{
	"SMTPURL": "smtp_url", "ExtraURLs": "extra_urls", "StageBelowMBps": "stage_below_mb_s",
	"GapXMM": "gap_x_mm", "GapYMM": "gap_y_mm", "ShiftXMM": "shift_x_mm", "ShiftYMM": "shift_y_mm",
}

var wordInName = regexp.MustCompile(`[A-Z]+[0-9]*(?:s\b)?(?:[a-z][a-z0-9]*)?`)

// jsonName returns the name in JSON of a field in docs/api.md: SizeBytes is size_bytes.
func jsonName(field string) string {
	if name, ok := otherNames[field]; ok {
		return name
	}
	var words []string
	for _, word := range wordInName.FindAllString(field, -1) {
		// In NASStatus, the last capital letter begins the next word.
		capitals := len(word) - len(strings.TrimLeft(word, "ABCDEFGHIJKLMNOPQRSTUVWXYZ"))
		if capitals > 1 && capitals < len(word) && word[capitals] >= 'a' {
			words = append(words, word[:capitals-1], word[capitals-1:])
		} else {
			words = append(words, word)
		}
	}
	return strings.ToLower(strings.Join(words, "_"))
}

// described are the types in the Go blocks of docs/api.md by their names.
func described(document string) (map[string]*ast.TypeSpec, error) {
	types := map[string]*ast.TypeSpec{}
	for _, block := range goBlock.FindAllStringSubmatch(document, -1) {
		file, err := parser.ParseFile(token.NewFileSet(), "api.md", "package api\n"+block[1], parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		for _, decl := range file.Decls {
			for _, spec := range decl.(*ast.GenDecl).Specs {
				spec := spec.(*ast.TypeSpec)
				if types[spec.Name.Name] != nil {
					return nil, fmt.Errorf("%s is there twice", spec.Name.Name)
				}
				types[spec.Name.Name] = spec
			}
		}
	}
	return types, nil
}

// comparison compares the Go blocks of docs/api.md with the schemas.
type comparison struct {
	spec     *contract
	types    map[string]*ast.TypeSpec
	compared map[string]bool
	problems []string
}

func (c *comparison) report(format string, args ...any) {
	c.problems = append(c.problems, fmt.Sprintf(format, args...))
}

// fields returns the fields of a struct by their names in JSON, with those of embedded ones.
func (c *comparison) fields(of ast.Expr) map[string]ast.Expr {
	fields := map[string]ast.Expr{}
	for _, field := range of.(*ast.StructType).Fields.List {
		for _, name := range field.Names {
			fields[jsonName(name.Name)] = field.Type
		}
		if field.Names == nil {
			embedded, parameter := field.Type, ast.Expr(nil)
			if generic, ok := embedded.(*ast.IndexExpr); ok {
				embedded, parameter = generic.X, generic.Index
			}
			name := embedded.(*ast.Ident).Name
			c.compared[name] = true
			for name, t := range c.fields(c.types[name].Type) {
				if id, ok := t.(*ast.Ident); ok && id.Name == "T" {
					t = parameter
				}
				fields[name] = t
			}
		}
	}
	return fields
}

// compare compares a type in the document with a schema. where names the place for the reader.
func (c *comparison) compare(where string, t ast.Expr, schema node) {
	schema = c.spec.at(schema)
	pointer, nullable := t.(*ast.StarExpr)
	if nullable {
		t = pointer.X
	}
	kinds, schema := c.kinds(schema)
	if null := slices.Contains(kinds, "null"); null != nullable {
		c.report("%s: null is possible: %v in openapi.yaml, %v in docs/api.md", where, null, nullable)
	}
	kinds = slices.DeleteFunc(kinds, func(kind string) bool { return kind == "null" })

	want, name := "object", ""
	switch t := t.(type) {
	case *ast.ArrayType:
		want = "array"
		defer c.compare(where+"[]", t.Elt, schema.child("items"))
	case *ast.SelectorExpr: // time.Time
		want = "string"
		if format := schema.child("format").value; format != "date-time" {
			c.report("%s is a time in docs/api.md, but has the format %v in openapi.yaml", where, format)
		}
	case *ast.StructType:
		defer c.compareFields(where, t, schema)
	case *ast.IndexExpr: // Setting[string]
		setting := c.types[t.X.(*ast.Ident).Name]
		c.compared[setting.Name.Name] = true
		defer c.compareFields(where, &ast.StructType{Fields: &ast.FieldList{List: []*ast.Field{{Type: t}}}}, schema)
	case *ast.Ident:
		name = t.Name
		switch name {
		case "string":
			want = "string"
		case "bool":
			want = "boolean"
		case "int", "int64":
			want = "integer"
		case "float64":
			want = "number"
		default:
			if spec := c.types[name]; spec != nil && !c.compared[name] {
				c.compared[name] = true
				defer c.compareFields(name, spec.Type, schema)
			}
		}
	}
	if !slices.Equal(kinds, []string{want}) {
		c.report("%s is %q in openapi.yaml, but %q in docs/api.md", where, kinds, want)
	}
}

// kinds returns the JSON types that a schema allows, and the schema without null.
func (c *comparison) kinds(schema node) ([]string, node) {
	for _, key := range []string{"anyOf", "oneOf"} {
		choices, ok := schema.child(key).value.([]any)
		if !ok {
			continue
		}
		var kinds []string
		result := schema
		for i, choice := range choices {
			of, inner := c.kinds(c.spec.at(node{choice, fmt.Sprintf("%s/%s/%d", schema.pointer, key, i)}))
			kinds = append(kinds, of...)
			if !slices.Equal(of, []string{"null"}) {
				result = inner
			}
		}
		return kinds, result
	}
	switch kind := schema.child("type").value.(type) {
	case string:
		return []string{kind}, schema
	case []any:
		var kinds []string
		for _, k := range kind {
			kinds = append(kinds, k.(string))
		}
		return kinds, schema
	}
	return nil, schema
}

func (c *comparison) compareFields(where string, t ast.Expr, schema node) {
	_, schema = c.kinds(c.spec.at(schema))
	fields, properties := c.fields(t), c.spec.at(schema, "properties")
	for name, t := range fields {
		if property := properties.child(name); property.value == nil {
			c.report("%s.%s is in docs/api.md, but not in openapi.yaml", where, name)
		} else {
			c.compare(where+"."+name, t, property)
		}
	}
	for _, name := range properties.keys() {
		if fields[name] == nil {
			c.report("%s.%s is in openapi.yaml, but not in docs/api.md", where, name)
		}
	}
}

// TestResourcesMatchTheDocument compares the fields of the Go blocks in docs/api.md with the
// schemas: their names, their types and whether they can be null.
func TestResourcesMatchTheDocument(t *testing.T) {
	t.Parallel()
	document, err := os.ReadFile("../../docs/api.md")
	if err != nil {
		t.Fatal(err)
	}
	types, err := described(string(document))
	if err != nil {
		t.Fatal(err)
	}
	c := &comparison{spec: newClient(t, app.Versions{}).spec, types: types, compared: map[string]bool{}}
	schemas := c.spec.at(node{c.spec.doc, "#"}, "components", "schemas")
	for _, name := range schemas.keys() {
		if spec := types[name]; spec != nil && !c.compared[name] {
			c.compared[name] = true
			c.compareFields(name, spec.Type, schemas.child(name))
		}
	}
	for name := range types {
		if !c.compared[name] {
			c.report("%s is in docs/api.md, but belongs to no schema", name)
		}
	}
	slices.Sort(c.problems)
	for _, problem := range c.problems {
		t.Error(problem)
	}
}
