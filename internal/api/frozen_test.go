package api

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
)

// frozenFile has everything that a script can rely on, one fact in each line, and marked with
// isBurden what it has to put up with. `make contract-update` writes it, and "The frozen contract"
// in AGENTS.md has the rules.
const (
	frozenFile = "testdata/v1.txt"
	isBurden   = " !"
)

// facts are what openapi.yaml says to a script. Each is a place, ": " and what is so there.
type facts struct {
	spec *contract
	// promises stay for ever.
	promises map[string]bool
	// burdens are what a script has to do or to expect. Each has the place that was there before
	// if a new burden breaks a script: a new endpoint can ask for what it wants.
	burdens map[string]string
	// optional are fields of answers that can be missing.
	optional []string
	walked   map[string]bool
}

func (c *contract) facts() *facts {
	f := &facts{spec: c, promises: map[string]bool{}, burdens: map[string]string{}, walked: map[string]bool{}}
	for _, pattern := range c.operations() {
		f.operation(pattern)
	}
	return f
}

func (f *facts) promise(at, fact string, args ...any) {
	f.promises[at+": "+fmt.Sprintf(fact, args...)] = true
}

// burden adds one that breaks a script if the place before has been there already.
func (f *facts) burden(before, at, fact string, args ...any) {
	f.burdens[at+": "+fmt.Sprintf(fact, args...)+isBurden] = before
}

func (f *facts) operation(pattern string) {
	operation := f.spec.operation(pattern)
	f.promise(pattern, "scope %s", f.spec.scope(operation))

	_, path, _ := strings.Cut(pattern, " ")
	for _, owner := range []node{f.spec.at(node{f.spec.doc, "#"}, "paths", path), operation} {
		list, _ := f.spec.at(owner, "parameters").value.([]any)
		for i, entry := range list {
			parameter := f.spec.at(node{entry, fmt.Sprintf("%s/parameters/%d", owner.pointer, i)})
			at := fmt.Sprintf("%s %v %v", pattern, parameter.child("in").value, parameter.child("name").value)
			f.sent(pattern, at, parameter.child("required").value == true)
			f.schema(at, parameter.child("schema"), true)
		}
	}
	if body := f.spec.at(operation, "requestBody"); body.value != nil {
		at := pattern + " body"
		f.sent(pattern, at, body.child("required").value == true)
		f.content(at, body, true)
	}
	answers := f.spec.at(operation, "responses")
	for _, status := range answers.keys() {
		at := pattern + " answers " + status
		f.promise(at, "possible")
		f.content(at, f.spec.at(answers, status), false)
	}
}

func (f *facts) content(at string, of node, request bool) {
	types := of.child("content")
	for _, mediaType := range types.keys() {
		f.promise(at, "%s", mediaType)
		f.schema(at, types.child(mediaType).child("schema"), request)
	}
}

// sent says whether a request can go without something.
func (f *facts) sent(owner, at string, required bool) {
	if required {
		f.burden(owner, at, "has to be sent")
	} else {
		f.promise(at, "can be left out")
	}
}

// limits are the keywords that refuse some values.
var limits = []string{"format", "pattern", "minimum", "maximum", "minLength", "maxLength", "minItems", "maxItems", "minProperties"}

func (f *facts) schema(at string, schema node, request bool) {
	if schema.value == nil {
		return
	}
	if ref, ok := schema.child("$ref").value.(string); ok {
		name := ref[strings.LastIndex(ref, "/")+1:]
		f.promise(at, "%s", name)
		in := "answer " + name
		if request {
			in = "request " + name
		}
		if !f.walked[in] {
			f.walked[in] = true
			f.schema(in, f.spec.at(schema), request)
		}
		return
	}
	for _, key := range []string{"anyOf", "oneOf"} {
		choices, _ := schema.child(key).value.([]any)
		for i, choice := range choices {
			f.schema(at, node{choice, fmt.Sprintf("%s/%s/%d", schema.pointer, key, i)}, request)
		}
	}

	types, _ := schema.child("type").value.([]any)
	if types == nil && schema.child("type").value != nil {
		types = []any{schema.child("type").value}
	}
	for _, kind := range types {
		if kind == "null" && !request {
			f.burden(at, at, "can be null")
		} else {
			f.promise(at, "%v", kind)
		}
	}
	values, listed := schema.child("enum").value.([]any)
	if value := schema.child("const").value; value != nil {
		values, listed = []any{value}, true
	}
	for _, value := range values {
		f.promise(at, "value %v", value)
	}
	if listed && request {
		f.burden(at, at, "only some values")
	}
	for _, key := range limits {
		switch value := schema.child(key).value; {
		case value == nil:
		case request:
			f.burden(at, at, "%s %v", key, value)
		case key == "format":
			f.promise(at, "%s %v", key, value)
		}
	}

	required, _ := schema.child("required").value.([]any)
	properties := schema.child("properties")
	for _, name := range properties.keys() {
		field := at + "." + name
		always := slices.Contains(required, any(name))
		switch {
		case request:
			f.sent(at, field, always)
		case always:
			f.promise(field, "always there")
		default:
			f.optional = append(f.optional, field)
		}
		f.schema(field, properties.child(name), request)
	}
	f.schema(at+"[]", schema.child("items"), request)
	if values := schema.child("additionalProperties"); values.child("type").value != nil || values.child("$ref").value != nil {
		f.schema(at+"{}", values, request)
	}
}

func (f *facts) lines() []string {
	var lines []string
	for line := range f.promises {
		lines = append(lines, line)
	}
	for line := range f.burdens {
		lines = append(lines, line)
	}
	slices.Sort(lines)
	return lines
}

// broken returns how the facts break a script that relies on the frozen lines.
func (f *facts) broken(frozen []string) (problems []string) {
	places, known := map[string]bool{}, map[string]bool{}
	for _, line := range frozen {
		place, _, _ := strings.Cut(line, ": ")
		places[place], known[line] = true, true
	}
	now := f.lines()
	for line, before := range f.burdens {
		if !known[line] && places[before] {
			problems = append(problems, "+ "+line)
		}
	}
	for _, line := range frozen {
		// A burden may go, because then more is possible than before.
		if !slices.Contains(now, line) && !strings.HasSuffix(line, isBurden) {
			problems = append(problems, "- "+line)
		}
	}
	slices.Sort(problems)
	return problems
}

// addNames adds what openapi.yaml has no list of: the events in docs/api.md, and the error codes
// with their status.
func (f *facts) addNames(document string) {
	_, section, _ := strings.Cut(document, "\n### Event stream\n")
	section, _, _ = strings.Cut(section, "\n## ")
	for line := range strings.Lines(section) {
		if strings.HasPrefix(line, "| `") {
			for _, name := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(strings.Split(line, "|")[1], -1) {
				f.promise("event "+name[1], "possible")
			}
		}
	}
	for _, code := range fault.Codes() {
		f.promise("error "+string(code), "status %d", code.Status())
	}
}

// TestNothingFrozenChanges fails when a change could break a script that works with v1.
func TestNothingFrozenChanges(t *testing.T) {
	t.Parallel()
	spec, err := published()
	if err != nil {
		t.Fatal(err)
	}
	document, err := os.ReadFile("../../docs/api.md")
	if err != nil {
		t.Fatal(err)
	}
	now := spec.facts()
	now.addNames(string(document))
	for _, field := range now.optional {
		t.Errorf("%s is not under required in openapi.yaml, but every field of an answer is always there", field)
	}

	content, err := os.ReadFile(frozenFile)
	if err != nil {
		t.Fatal(err)
	}
	frozen := strings.FieldsFunc(string(content), func(r rune) bool { return r == '\n' })
	if broken := now.broken(frozen); len(broken) > 0 {
		t.Fatalf("this breaks scripts that work with v1 (-: gone, +: new). Read \"The frozen contract\" in AGENTS.md:\n%s", strings.Join(broken, "\n"))
	}
	lines := now.lines()
	if slices.Equal(lines, frozen) {
		return
	}
	if os.Getenv("UPDATE_CONTRACT") == "" {
		var added []string
		for _, line := range lines {
			if !slices.Contains(frozen, line) {
				added = append(added, line)
			}
		}
		t.Fatalf("the contract has more than %s, and breaks nothing. Run `make contract-update`, and commit the file. New:\n%s", frozenFile, strings.Join(added, "\n"))
	}
	if err := os.WriteFile(frozenFile, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestWhatBreaksScriptsIsFound(t *testing.T) {
	t.Parallel()
	const before = `
openapi: 3.1.1
info: { title: test, version: "1" }
paths:
  /tapes:
    get:
      operationId: listTapes
      security: [{ token: [read] }]
      parameters:
        - { name: q, in: query, schema: { type: string } }
      responses:
        "200": { description: All., content: { application/json: { schema: { $ref: "#/components/schemas/Tape" } } } }
    patch:
      operationId: changeTape
      security: [{ token: [read] }]
      requestBody:
        content:
          application/json:
            schema:
              type: object
              required: [version]
              properties:
                version: { type: integer }
                note: { type: string, maxLength: 100 }
      responses:
        "200": { description: The tape., content: { application/json: { schema: { $ref: "#/components/schemas/Tape" } } } }
components:
  schemas:
    Tape:
      type: object
      required: [id, state, at]
      properties:
        id: { type: string }
        state: { type: string, enum: [open, full] }
        at: { type: [string, "null"], format: date-time }
`
	read := func(document string) *facts {
		spec, err := newContract([]byte(document))
		if err != nil {
			t.Fatal(err)
		}
		return spec.facts()
	}
	frozen := read(before).lines()
	for _, tt := range []struct{ name, old, new, want string }{
		{"nothing", "", "", ""},
		{"a new value", "[open, full]", "[open, full, lost]", ""},
		{"a new field", "required: [id, state, at]\n      properties:\n", "required: [id, state, at, place]\n      properties:\n        place: { type: [string, \"null\"] }\n", ""},
		{"a new field that a request can have", "properties:\n                version:", "properties:\n                place: { type: string }\n                version:", ""},
		{"a new parameter", "parameters:\n", "parameters:\n        - { name: place, in: query, schema: { type: string } }\n", ""},
		{"a limit less", ", maxLength: 100", "", ""},
		{"never null any more", `type: [string, "null"]`, "type: string", ""},

		{"a value less", "[open, full]", "[open]", "- answer Tape.state: value full"},
		{"another type", "id: { type: string }", "id: { type: integer }", "- answer Tape.id: string"},
		{"null", "id: { type: string }", `id: { type: [string, "null"] }`, "+ answer Tape.id: can be null !"},
		{"another format", ", format: date-time", "", "- answer Tape.at: format date-time"},
		{"a field less", "        id: { type: string }\n", "", "- answer Tape.id: always there; - answer Tape.id: string"},
		{"a field that can be missing", "[id, state, at]", "[id, state]", "- answer Tape.at: always there"},
		{"a parameter less", "        - { name: q, in: query, schema: { type: string } }\n", "        []\n", "- GET /tapes query q: can be left out; - GET /tapes query q: string"},
		{"a larger scope", "listTapes\n      security: [{ token: [read] }]", "listTapes\n      security: [{ token: [admin] }]", "- GET /tapes: scope read"},
		{"a smaller limit", "maxLength: 100", "maxLength: 50", "+ PATCH /tapes body.note: maxLength 50 !"},
		{"a field that a request needs", "required: [version]", "required: [version, note]", "+ PATCH /tapes body.note: has to be sent !; - PATCH /tapes body.note: can be left out"},
		{"a new field that a request needs", "required: [version]\n              properties:\n", "required: [version, place]\n              properties:\n                place: { type: string }\n", "+ PATCH /tapes body.place: has to be sent !"},
		{"another status", `"200": { description: All.`, `"202": { description: All.`, "- GET /tapes answers 200: Tape; - GET /tapes answers 200: application/json; - GET /tapes answers 200: possible"},
	} {
		if !strings.Contains(before, tt.old) {
			t.Fatalf("%s: the document has no %q", tt.name, tt.old)
		}
		after := read(strings.Replace(before, tt.old, tt.new, 1))
		if got := strings.Join(after.broken(frozen), "; "); got != tt.want {
			t.Errorf("%s: %s\nwant %s", tt.name, got, tt.want)
		}
	}
}
