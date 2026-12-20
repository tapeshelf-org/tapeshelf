package summary

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"maps"
	"math"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// object is a JSON object with the keys that it has, exactly as they are written. The
// package json would also take "Path" for "path". If a key is there twice, the last one
// counts. Its methods read one key each, and err has the first thing that was wrong. A
// value that is null counts as missing.
type object struct {
	keys map[string]json.RawMessage
	err  error
}

func parseObject(text []byte) *object {
	o := &object{}
	switch err := json.Unmarshal(text, &o.keys); {
	case !utf8.Valid(text):
		o.err = errors.New("it is not UTF-8")
	case err != nil || o.keys == nil:
		o.err = errors.New("it is not a JSON object")
	}
	return o
}

func (o *object) wrong(key, why string, args ...any) {
	if o.err == nil {
		o.err = fmt.Errorf("%s %s", key, fmt.Sprintf(why, args...))
	}
}

// get reads the value of a key into a pointer. It returns false if there is none.
func (o *object) get(key string, into any, what string) bool {
	raw, ok := o.keys[key]
	if o.err != nil || !ok || string(raw) == "null" {
		return false
	}
	if json.Unmarshal(raw, into) != nil {
		o.wrong(key, "is not %s", what)
	}
	return o.err == nil
}

func (o *object) raw(key string, limit int, lines bool) string {
	var text string
	if o.get(key, &text, "a text") && len(text) > limit {
		o.wrong(key, "has %d bytes, and %d are allowed", len(text), limit)
	}
	return clean(text, lines)
}

// text returns a text in one line.
func (o *object) text(key string, limit int) string { return o.raw(key, limit, false) }

// number returns a whole number, also if it is written as 2001.0.
func (o *object) number(key string, least, most int) int {
	var n float64
	if o.get(key, &n, "a number") && (n != math.Trunc(n) || n < float64(least) || n > float64(most)) {
		o.wrong(key, "is not a whole number from %d to %d", least, most)
		return 0
	}
	return int(n)
}

func (o *object) object(key string) map[string]json.RawMessage {
	var inner map[string]json.RawMessage
	o.get(key, &inner, "an object")
	return inner
}

func (o *object) texts(key string, limit, most int) []string {
	var all []string
	if o.get(key, &all, "a list of texts") && len(all) > most {
		o.wrong(key, "has %d texts, and %d are allowed", len(all), most)
	}
	var texts []string
	for _, text := range all {
		if len(text) > limit {
			o.wrong(key, "has a text of %d bytes, and %d are allowed", len(text), limit)
		}
		if text = clean(text, false); text != "" {
			texts = append(texts, text)
		}
	}
	return texts
}

var fieldName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

const fieldNameRule = "is not a name of a field: a letter from a to z first, then at most 31 letters, digits and \"_\""

func parseHeader(line []byte) (Header, error) {
	o := parseObject(line)
	if o.err != nil {
		return Header{}, o.err
	}
	h := Header{Format: o.text("format", maxLabel)}
	if h.Format != format {
		return h, fmt.Errorf("format is not %q", format)
	}
	// Before everything else, because a newer version can have anything in the other keys.
	if h.Version = o.number("version", 0, math.MaxInt32); h.Version != Version {
		return h, fmt.Errorf("version is not %d, the only one that this tapeshelf knows", Version)
	}
	exporter := &object{keys: o.object("exporter")}
	h.Exporter = Program{exporter.text("name", maxLabel), exporter.text("version", maxLabel)}
	if h.Exporter.Name == "" {
		exporter.wrong("name", "is missing")
	}
	if exporter.err != nil {
		o.wrong("exporter:", "%s", exporter.err)
	}
	if at := o.text("generated_at", maxLabel); at != "" {
		t, err := time.Parse(time.RFC3339, at)
		if err != nil {
			o.wrong("generated_at", "is not a time such as 2026-12-18T19:00:00Z")
		}
		h.GeneratedAt = t.UTC()
	}
	entry := &object{keys: o.object("entry")}
	h.Entry = Noun{cmp.Or(entry.text("one", maxLabel), "entry"), cmp.Or(entry.text("many", maxLabel), "entries")}
	if entry.err != nil {
		o.wrong("entry:", "%s", entry.err)
	}
	var fields []json.RawMessage
	if o.get("fields", &fields, "a list") && len(fields) > maxFields {
		o.wrong("fields", "has %d of them, and %d are allowed", len(fields), maxFields)
	}
	for i, text := range fields {
		if o.err != nil {
			break
		}
		in := parseObject(text)
		field := Field{Name: in.text("name", maxLabel)}
		field.Label = cmp.Or(in.text("label", maxLabel), field.Name)
		in.get("filter", &field.Filter, "true or false")
		in.get("detail", &field.Detail, "true or false")
		switch {
		case !fieldName.MatchString(field.Name):
			in.wrong("name", fieldNameRule)
		case slices.ContainsFunc(h.Fields, func(f Field) bool { return f.Name == field.Name }):
			in.wrong("name", "%s is there twice", field.Name)
		}
		if in.err != nil {
			o.wrong(fmt.Sprintf("fields, number %d:", i+1), "%s", in.err)
		}
		h.Fields = append(h.Fields, field)
	}
	return h, o.err
}

func parseEntry(line []byte) (Entry, error) {
	o := parseObject(line)
	var e Entry
	// Not cleaned: it has to be that of the file.
	if !o.get("path", &e.Path, "a text") {
		o.wrong("path", "is missing")
	} else if why := badPath(e.Path); why != "" {
		o.wrong("path", "%s: %s", why, quote(e.Path))
	}
	e.Title = cmp.Or(o.text("title", maxTitle), clean(path.Base(e.Path), false), "?")
	e.Subtitle = o.text("subtitle", maxTitle)
	e.Year = o.number("year", 1, maxYear)
	e.Description = o.raw("description", maxDescription, true)
	if o.get("picture", &e.Picture, "a text") && e.Picture != "" {
		name, ok := strings.CutPrefix(e.Picture, pictures)
		if !ok || badName(e.Picture) != "" || strings.Contains(name, "/") {
			o.wrong("picture", "is not the name of a file directly in %s: %s", pictures, quote(e.Picture))
		}
	}
	e.Tags = o.texts("tags", maxTag, maxTags)
	e.Fields = o.fields()
	e.Links = o.links()
	e.Group = o.text("group", maxTitle)
	e.Edition = o.text("edition", maxTitle)
	return e, o.err
}

func (o *object) fields() map[string]any {
	in := o.object("fields")
	if len(in) > maxFields {
		o.wrong("fields", "has %d of them, and %d are allowed", len(in), maxFields)
	}
	fields := map[string]any{}
	values := &object{keys: in, err: o.err}
	for _, name := range slices.Sorted(maps.Keys(in)) { // sorted, so that the message is always the same one
		if !fieldName.MatchString(name) {
			o.wrong("fields: "+quote(name), fieldNameRule)
			return nil
		}
		// The first character of a value says what it is.
		switch c := in[name][0]; {
		case c == '"':
			if text := values.text(name, maxValue); text != "" {
				fields[name] = text
			}
		case c == '[':
			if list := values.texts(name, maxValue, maxValues); list != nil {
				fields[name] = list
			}
		case c == '-' || '0' <= c && c <= '9':
			var n float64
			values.get(name, &n, "a number that fits into 64 bits")
			fields[name] = n
		case c != 'n': // null
			values.wrong(name, "is not a text, a number or a list of texts")
		}
	}
	if values.err != nil {
		o.wrong("fields:", "%s", values.err)
	}
	if len(fields) == 0 {
		return nil
	}
	return fields
}

func (o *object) links() map[string]string {
	in := o.object("links")
	if len(in) > maxLinks {
		o.wrong("links", "has %d of them, and %d are allowed", len(in), maxLinks)
	}
	links := map[string]string{}
	values := &object{keys: in, err: o.err}
	for _, label := range slices.Sorted(maps.Keys(in)) {
		var address string
		if !values.get(label, &address, "a text") {
			continue
		}
		name := clean(label, false)
		if name == "" || len(label) > maxLabel {
			o.wrong("links:", "a label is empty or has more than %d bytes", maxLabel)
		}
		if !isWebAddress(address) {
			o.wrong("links:", "this is not an address with http:// or https:// and at most %d bytes: %s", maxURL, quote(address))
		}
		links[name] = address
	}
	if values.err != nil {
		o.wrong("links:", "%s", values.err)
	}
	if len(links) == 0 {
		return nil
	}
	return links
}

func isWebAddress(text string) bool {
	u, err := url.Parse(text)
	return err == nil && u.Host != "" && len(text) <= maxURL && clean(text, false) == text && !strings.Contains(text, " ") &&
		(strings.HasPrefix(text, "http://") || strings.HasPrefix(text, "https://"))
}

// clean makes a text safe to show. Line breaks of every kind become "\n", or a space if
// the text has one line, and so does a tab. Other control characters go, and so do those
// that change the direction of the text after them, which could be that of tapeshelf. The
// marks that Arabic and Hebrew need stay.
func clean(text string, lines bool) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\u2028' || r == '\u2029':
			if lines {
				return '\n'
			}
			return ' '
		case r == '\t':
			return ' '
		case unicode.IsControl(r), '\u202a' <= r && r <= '\u202e', '\u2066' <= r && r <= '\u2069':
			return -1
		}
		return r
	}, text)
	return strings.TrimSpace(text)
}

// badPath says why a path does not stay in the folder to which it is added, or is none of
// a file on a NAS. It returns "" if the path is good.
func badPath(p string) string {
	switch {
	case p == "":
		return "is empty"
	case len(p) > maxPath:
		return fmt.Sprintf("has %d bytes, and %d are allowed", len(p), maxPath)
	case strings.HasPrefix(p, "/"):
		return "begins with \"/\""
	case strings.ContainsAny(p, "\\\x00"):
		return "has a backslash or a zero byte"
	}
	for part := range strings.SplitSeq(p, "/") {
		if part == "" || part == "." || part == ".." {
			return "has an empty part, or one that is \".\" or \"..\""
		}
		if len(part) > maxName {
			return fmt.Sprintf("has a part with more than %d bytes", maxName)
		}
	}
	return ""
}

// badName is badPath for the name of a file in a bundle.
func badName(name string) string {
	if why := badPath(name); why != "" {
		return why
	}
	switch {
	case !utf8.ValidString(name):
		return "is not UTF-8"
	case len(name) > maxName:
		return fmt.Sprintf("has %d bytes, and %d are allowed", len(name), maxName)
	case strings.ContainsFunc(name, unicode.IsControl):
		return "has control characters"
	}
	return ""
}

// quote is for a text of somebody else in a message. It is short and printable.
func quote(text string) string {
	if len(text) > 100 {
		text = strings.ToValidUTF8(text[:100], "") + "…"
	}
	return strconv.Quote(text)
}

// WriteEntries writes a header and entries as summary.jsonl. Nothing is escaped that does
// not have to be, so that grep finds a title. It ends at the first error of entries.
func WriteEntries(w io.Writer, h Header, entries iter.Seq2[Entry, error]) error {
	h.Format, h.Version = format, Version
	out := json.NewEncoder(w)
	out.SetEscapeHTML(false)
	if err := out.Encode(h); err != nil {
		return err
	}
	for e, err := range entries {
		if err != nil {
			return err
		}
		if err := out.Encode(e); err != nil {
			return err
		}
	}
	return nil
}
