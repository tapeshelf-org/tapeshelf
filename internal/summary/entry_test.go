package summary

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func quoted(n int) string { return `"` + strings.Repeat("x", n) + `"` }

func list(n int, of string) string {
	return "[" + strings.TrimSuffix(strings.Repeat(of+",", n), ",") + "]"
}

// object returns {"<before>0":<value>, …} with n keys.
func keys(n int, before, value string) string {
	var all []string
	for i := range n {
		all = append(all, fmt.Sprintf(`"%s%d":%s`, before, i, value))
	}
	return "{" + strings.Join(all, ",") + "}"
}

// Each rule for a value, with one that just keeps to it and one that does not.
func TestEntryRules(t *testing.T) {
	address := func(n int) string { return `{"a":"https://a.example/` + strings.Repeat("x", n-18) + `"}` }
	for _, c := range []struct{ key, good, bad, want string }{
		{"path", `"` + strings.Repeat("a/", 2047) + `bc"`, `"` + strings.Repeat("a/", 2047) + `bcd"`, "4097 bytes"},
		{"path", quoted(255), quoted(256), "a part with more than 255 bytes"},
		{"path", `"a/..b/c..."`, `"a/../b"`, "empty part"},
		{"path", `"a"`, `"/a"`, `begins with "/"`},
		{"path", `"a"`, `"a/"`, "empty part"},
		{"path", `"a"`, `"a//b"`, "empty part"},
		{"path", `"a"`, `"./a"`, "empty part"},
		{"path", `"a"`, `"."`, "empty part"},
		{"path", `"a"`, `""`, "is empty"},
		{"path", `"a"`, `"a\\b"`, "backslash"},
		{"path", `"a\nb"`, `"a\u0000b"`, "zero byte"},
		{"path", `"a"`, `null`, "path is missing"},
		{"path", `"a"`, `7`, "path is not a text"},
		{"title", quoted(300), quoted(301), "title has 301 bytes, and 300 are allowed"},
		{"title", `"` + strings.Repeat("ż", 150) + `"`, `"` + strings.Repeat("ż", 151) + `"`, "title has 302 bytes"},
		{"title", `""`, `["a"]`, "title is not a text"},
		{"subtitle", quoted(300), quoted(301), "subtitle has 301 bytes"},
		{"group", quoted(300), quoted(301), "group has 301 bytes"},
		{"group", `""`, `7`, "group is not a text"},
		{"edition", quoted(300), quoted(301), "edition has 301 bytes"},
		{"edition", `null`, `["a"]`, "edition is not a text"},
		{"description", quoted(8000), quoted(8001), "description has 8001 bytes"},
		{"year", `1`, `0`, "year is not a whole number from 1 to 9999"},
		{"year", `9999`, `10000`, "year is not a whole number"},
		{"year", `2.001e3`, `2001.5`, "year is not a whole number"},
		{"year", `2001.0`, `"2001"`, "year is not a number"},
		{"year", `null`, `1e999`, "year is not a number"},
		{"year", `1`, `NaN`, "not a JSON object"},
		{"picture", `"pictures/` + strings.Repeat("a", 246) + `"`, `"pictures/` + strings.Repeat("a", 247) + `"`, "picture is not the name"},
		{"picture", `"pictures/ż .png"`, `"1.png"`, "picture is not the name"},
		{"picture", `""`, `"pictures/"`, "picture is not the name"},
		{"picture", `null`, `"pictures/../x"`, "picture is not the name"},
		{"picture", `"pictures/a"`, `"pictures/a/b"`, "picture is not the name"},
		{"picture", `"pictures/a"`, `"https://a.example/1.png"`, "picture is not the name"},
		{"tags", list(32, `"a"`), list(33, `"a"`), "tags has 33 texts, and 32 are allowed"},
		{"tags", list(1, quoted(100)), list(1, quoted(101)), "tags has a text of 101 bytes"},
		{"tags", `[]`, `"a"`, "tags is not a list of texts"},
		{"tags", `[null]`, `[1]`, "tags is not a list of texts"},
		{"fields", keys(32, "a", "1"), keys(33, "a", "1"), "fields has 33 of them"},
		{"fields", `{"a":` + quoted(500) + `}`, `{"a":` + quoted(501) + `}`, "fields: a has 501 bytes"},
		{"fields", `{"a":` + list(32, `"x"`) + `}`, `{"a":` + list(33, `"x"`) + `}`, "fields: a has 33 texts"},
		{"fields", `{"a":` + list(1, quoted(500)) + `}`, `{"a":` + list(1, quoted(501)) + `}`, "fields: a has a text of 501 bytes"},
		{"fields", `{"a":-1.5e300}`, `{"a":1e999}`, "fields: a is not a number"},
		{"fields", `{"a":null}`, `{"a":true}`, "fields: a is not a text, a number or a list"},
		{"fields", `{"a":""}`, `{"a":{"b":"c"}}`, "fields: a is not a text"},
		{"fields", `{"a":[]}`, `{"a":[1]}`, "fields: a is not a list of texts"},
		{"fields", `{"a` + strings.Repeat("0", 31) + `":1}`, `{"a` + strings.Repeat("0", 32) + `":1}`, "is not a name of a field"},
		{"fields", `{"a_1":1}`, `{"_a":1}`, "is not a name of a field"},
		{"fields", `{}`, `{"A":1}`, "is not a name of a field"},
		{"fields", `{"a":1}`, `{"a\n":1}`, "is not a name of a field"},
		{"fields", `null`, `[]`, "fields is not an object"},
		{"links", keys(8, "a", `"http://a.example"`), keys(9, "a", `"http://a.example"`), "links has 9 of them"},
		{"links", address(2000), address(2001), "at most 2000 bytes"},
		{"links", `{` + quoted(100) + `:"http://a.example"}`, `{` + quoted(101) + `:"http://a.example"}`, "a label is empty or has more"},
		{"links", `{"a":null}`, `{" ":"http://a.example"}`, "a label is empty or has more"},
		{"links", `{"a":"https://a.example/ż"}`, `{"a":"javascript:alert(1)"}`, "not an address with http"},
		{"links", `{"a":"http://a.example"}`, `{"a":"HTTP://a.example"}`, "not an address with http"},
		{"links", `{"a":"http://a.example"}`, `{"a":"http://"}`, "not an address with http"},
		{"links", `{"a":"http://a.example"}`, `{"a":"//a.example"}`, "not an address with http"},
		{"links", `{"a":"http://a.example"}`, `{"a":"http://a.example/\u202e"}`, "not an address with http"},
		{"links", `{"a":"http://a.example"}`, `{"a":"http://a.example/ x"}`, "not an address with http"},
		{"links", `{"a":"http://a.example"}`, `{"a":""}`, "not an address with http"},
	} {
		line := func(value string) []byte {
			if c.key == "path" {
				return []byte(`{"path":` + value + `}`)
			}
			return []byte(`{"path":"a","` + c.key + `":` + value + `}`)
		}
		if _, err := parseEntry(line(c.good)); err != nil {
			t.Errorf("%s: %.60s = %v, want no error", c.key, c.good, err)
		}
		if _, err := parseEntry(line(c.bad)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %.60s = %v, want %q", c.key, c.bad, err, c.want)
		}
	}
}

func TestEntryLines(t *testing.T) {
	for line, want := range map[string]string{
		`{"path":"a"`:                   "not a JSON object",
		`{"path":"a"} {}`:               "not a JSON object",
		`["a"]`:                         "not a JSON object",
		`null`:                          "not a JSON object",
		`"a"`:                           "not a JSON object",
		"{\"path\":\"a\xff\"}":          "not UTF-8",
		"{\"path\":\"a\tb\"}":           "not a JSON object",
		`{"Path":"a"}`:                  "path is missing",
		strings.Repeat("[", 60_000):     "not a JSON object",
		strings.Repeat(`{"a":`, 12_000): "not a JSON object",
	} {
		if _, err := parseEntry([]byte(line)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.40q = %v, want %q", line, err, want)
		}
	}
	// The last one of two keys counts, and only the keys exactly as they are written.
	for line, want := range map[string]Entry{
		`{"path":"a","title":"1","Title":"2"}`:                                               {Path: "a", Title: "1"},
		`{"path":"b","path":"a","title":"1","title":"2"}`:                                    {Path: "a", Title: "2"},
		`{"path":"a","fields":{"x":1,"y":2},"fields":{"y":3,"y":4}}`:                         {Path: "a", Title: "a", Fields: map[string]any{"y": 4.0}},
		`{"path":"a","other":` + strings.Repeat("[", 5000) + strings.Repeat("]", 5000) + `}`: {Path: "a", Title: "a"},
		`{"path":"x/\ud800"}`: {Path: "x/\ufffd", Title: "\ufffd"},
		`{"path":"x/\u0001"}`: {Path: "x/\x01", Title: "?"},
	} {
		if got, err := parseEntry([]byte(line)); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%.80s = %+v, %v, want %+v", line, got, err, want)
		}
	}
}

func TestTexts(t *testing.T) {
	for in, want := range map[string][2]string{ // in one line, and with line breaks
		" a ":                           {"a", "a"},
		"a\r\nb\rc\u2028d\u2029e\nf\tg": {"a b c d e f g", "a\nb\nc\nd\ne\nf g"},
		"a\x00b\x1b[31mc\x7fd\u0085e":   {"ab[31mcde", "ab[31mcde"},
		"\u202a\u202b\u202c\u202d\u202ecod.exe\u2066\u2067\u2068\u2069x": {"cod.exex", "cod.exex"},
		"\u200fשלום\u200e":    {"\u200fשלום\u200e", "\u200fשלום\u200e"},
		"<b>&amp; \\n żółć 🎮": {"<b>&amp; \\n żółć 🎮", "<b>&amp; \\n żółć 🎮"},
		"e\u0301":             {"e\u0301", "e\u0301"},
		"\x01\n":              {"", ""},
	} {
		text, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		line := fmt.Sprintf(`{"path":"p","title":%s,"subtitle":%[1]s,"group":%[1]s,"edition":%[1]s,"description":%[1]s,"tags":[%[1]s],"fields":{"a":%[1]s,"b":[%[1]s]}}`, text)
		e, err := parseEntry([]byte(line))
		if err != nil {
			t.Errorf("%q: %v", in, err)
			continue
		}
		wanted := Entry{Path: "p", Title: want[0], Subtitle: want[0], Group: want[0], Edition: want[0], Description: want[1], Tags: []string{want[0]}, Fields: map[string]any{"a": want[0], "b": []string{want[0]}}}
		if want[0] == "" {
			wanted = Entry{Path: "p", Title: "p"}
		}
		if !reflect.DeepEqual(e, wanted) {
			t.Errorf("%q = %+v, want %+v", in, e, wanted)
		}
	}
}

// The path decides which file it is, so nothing about it changes. An "é" from a Mac stays
// two characters, and the catalog compares it.
func TestThePathIsNeverChanged(t *testing.T) {
	for _, path := range []string{"caf\u0065\u0301/a", "caf\u00e9/a", " a ", "a\nb", "a\u202eb", "a\tb"} {
		text, _ := json.Marshal(path)
		if e, err := parseEntry([]byte(`{"path":` + string(text) + `}`)); err != nil || e.Path != path {
			t.Errorf("%q = %q, %v", path, e.Path, err)
		}
	}
}

func TestPictureType(t *testing.T) {
	for first, want := range map[string]string{
		"\xff\xd8\xff\xe0":             "image/jpeg",
		"\x89PNG\r\n\x1a\n...":         "image/png",
		"RIFF\x10\x00\x00\x00WEBPVP8 ": "image/webp",
		"RIFF\x10\x00\x00\x00WAVE":     "",
		"RIFF":                         "",
		"<svg xmlns=":                  "",
		"GIF89a":                       "",
		"":                             "",
	} {
		if got := PictureType([]byte(first)); got != want {
			t.Errorf("PictureType(%q) = %q, want %q", first, got, want)
		}
	}
}
