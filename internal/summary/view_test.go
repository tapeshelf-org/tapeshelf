package summary

import (
	"bytes"
	"encoding/json"
	"errors"
	"iter"
	"regexp"
	"strings"
	"testing"
	"time"
)

func each[T any](all ...T) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		for _, one := range all {
			if !yield(one, nil) {
				return
			}
		}
	}
}

// argument returns the JSON that a script calls a function with.
func argument(t *testing.T, script, before, after string) []byte {
	t.Helper()
	inside, ok := strings.CutPrefix(script, before)
	inside, end := strings.CutSuffix(inside, after)
	if !ok || !end {
		t.Fatalf("the script is %.200s", script)
	}
	return []byte(inside)
}

// What an exporter writes is data for a script, and no text can become a part of it.
func TestViewData(t *testing.T) {
	t.Parallel()
	nasty := "</script><script>alert(1)</script><!-- \u2028\u2029 ]]> \\\" ' \x00 & \U0001f600"
	var out bytes.Buffer
	err := WriteViewData(&out, ViewHeader{
		Collection: Named{"films", nasty}, Exporter: Program{Name: nasty, Version: "1"}, GeneratedAt: time.Date(2026, 12, 18, 20, 0, 0, 5, time.FixedZone("", 3600)),
		Entry: Noun{One: "film", Many: nasty},
	}, each(
		ViewEntry{Entry: Entry{Path: "a/" + nasty, Title: nasty, Fields: map[string]any{nasty: nasty}, Links: map[string]string{nasty: "javascript:" + nasty}, Tags: []string{nasty}, Group: nasty, Edition: nasty}},
		ViewEntry{Entry: Entry{Path: "b", Title: "B"}, Picture: &ViewPicture{"pictures-001.js", "x"}, Tapes: []Named{{"T001", "One"}}, OnNAS: true, Kept: true},
	))
	if err != nil {
		t.Fatal(err)
	}
	script := out.String()
	if bad := regexp.MustCompile("[<>&\u2028\u2029\x00]").FindString(script); bad != "" {
		t.Errorf("the script has %q in it:\n%s", bad, script)
	}
	var got struct {
		Version     int
		Collection  Named
		Tape        *Named
		GeneratedAt string `json:"generated_at"`
		Fields      []Field
		Panel       *bool
		Entries     []map[string]any
	}
	if err := json.Unmarshal(argument(t, script, "tapeshelfSummary(", ")\n"), &got); err != nil {
		t.Fatalf("%v:\n%s", err, script)
	}
	if got.Version != Version || got.Collection.Name != nasty || got.Tape != nil || got.Fields == nil || got.Panel == nil || *got.Panel || got.GeneratedAt != "2026-12-18T19:00:00Z" {
		t.Errorf("the header is %+v", got)
	}
	if len(got.Entries) != 2 || got.Entries[0]["title"] != nasty || got.Entries[0]["group"] != nasty || got.Entries[0]["edition"] != nasty || got.Entries[0]["picture"] != nil || len(got.Entries[0]["tapes"].([]any)) != 0 || got.Entries[0]["on_nas"] != false {
		t.Errorf("the entries are %v", got.Entries)
	}
	if b := got.Entries[1]; b["picture"].(map[string]any)["id"] != "x" || b["tapes"].([]any)[0].(map[string]any)["id"] != "T001" || b["kept"] != true || b["group"] != nil || b["edition"] != nil {
		t.Errorf("the second entry is %v", b)
	}

	out.Reset()
	if err := WriteViewData(&out, ViewHeader{Tape: &Named{"T001", "One"}, Panel: true}, each[ViewEntry]()); err != nil ||
		!strings.Contains(out.String(), `"tape":{"id":"T001","name":"One"}`) || !strings.Contains(out.String(), `"panel":true,"entries":[`) {
		t.Errorf("for a tape, the script is %s, %v", out.String(), err)
	}
}

func TestViewPictures(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	if err := WriteViewPictures(&out, PicturesFile(12), each(SmallPicture{`a"<`, []byte("one")}, SmallPicture{"b", []byte("four")})); err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(argument(t, out.String(), `tapeshelfPictures("pictures-012.js", `, ")\n"), &got); err != nil {
		t.Fatalf("%v:\n%s", err, out.String())
	}
	if len(got) != 2 || got[`a"<`] != "data:image/jpeg;base64,b25l" || got["b"] != "data:image/jpeg;base64,Zm91cg==" || strings.Contains(out.String(), "<") {
		t.Errorf("the file has %v:\n%s", got, out.String())
	}
}

// counter stands for a file or a connection, and can break.
type counter struct {
	n, limit int
}

var errFull = errors.New("full")

func (c *counter) Write(p []byte) (int, error) {
	if c.n += len(p); c.n > c.limit {
		return 0, errFull
	}
	return len(p), nil
}

// A large summary is written while it is read, and ends with the first error.
func TestAViewIsWrittenWhileItIsRead(t *testing.T) {
	t.Parallel()
	for _, limit := range []int{1 << 30, 300_000} {
		read, out := 0, &counter{limit: limit}
		ahead := 0 // what was read and has not been written
		failed := errors.New("cannot be read")
		err := WriteViewData(out, ViewHeader{}, func(yield func(ViewEntry, error) bool) {
			for range 1000 {
				read++
				if !yield(ViewEntry{Entry: Entry{Path: "p", Description: strings.Repeat("x", 1000)}}, nil) {
					return
				}
				ahead = max(ahead, read*1000-out.n)
			}
			yield(ViewEntry{}, failed)
		})
		if ahead > 100_000 {
			t.Errorf("%d bytes were in memory", ahead)
		}
		if limit == 1<<30 && !errors.Is(err, failed) || limit != 1<<30 && (!errors.Is(err, errFull) || read > 500) {
			t.Errorf("with room for %d bytes, %d entries were read, and the error is %v", limit, read, err)
		}
	}
	if err := WriteViewPictures(&counter{limit: 100_000}, "f", func(yield func(SmallPicture, error) bool) {
		for yield(SmallPicture{"a", make([]byte, 30_000)}, nil) {
		}
	}); !errors.Is(err, errFull) {
		t.Errorf("the error of the pictures is %v", err)
	}
	if err := WriteViewPictures(&counter{limit: 1}, "f", func(yield func(SmallPicture, error) bool) { yield(SmallPicture{}, errFull) }); !errors.Is(err, errFull) {
		t.Errorf("the error of a picture is %v", err)
	}
}

func TestNamesOfViewFiles(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]bool{
		"index.html": true, "js/app.min.js": true, "A-b_c/1": true,
		"": false, ".": false, "..": false, "../a": false, "a/../b": false, "/a": false, "a/": false, "a//b": false, `a\b`: false, `..\a`: false, "a%2fb": false,
		".hidden": false, "a.": false, "a b": false, "a\x00": false, "a\n": false, "C:": false, "a:b": false, "caf\u00e9": false, "./a": false, "\uff0e\uff0e/a": false,
	} {
		if got := IsViewFile(name); got != want {
			t.Errorf("IsViewFile(%q) is %v", name, got)
		}
	}
	for name, want := range map[string]string{
		"index.html": "text/html; charset=utf-8", "A.JS": "text/javascript; charset=utf-8", "x.svg": "image/svg+xml", "x.woff2": "application/octet-stream",
		"x.xhtml": "application/octet-stream", "x": "application/octet-stream", "html": "application/octet-stream", "a.html/b": "application/octet-stream",
	} {
		if got := ViewType(name); got != want {
			t.Errorf("%s is served as %s, want %s", name, got, want)
		}
	}
}
