package summary

import (
	"fmt"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// specification returns the sections of docs/exporters.md by their headings.
func specification(t *testing.T) map[string]string {
	t.Helper()
	text, err := os.ReadFile("../../docs/exporters.md")
	if err != nil {
		t.Fatal(err)
	}
	sections := map[string]string{}
	for part := range strings.SplitSeq("\n"+string(text), "\n#") {
		heading, body, _ := strings.Cut(strings.TrimLeft(part, "# "), "\n")
		sections[heading] = body
	}
	return sections
}

var row = regexp.MustCompile("(?m)^\\| `([^`]+)` \\|")

func firstCells(text string) []string {
	var cells []string
	for _, m := range row.FindAllStringSubmatch(text, -1) {
		cells = append(cells, m[1])
	}
	return cells
}

// keysOf returns the JSON keys of a struct, with those of the structs in it.
func keysOf(prefix string, of reflect.Type) []string {
	var keys []string
	for i := range of.NumField() {
		key, _, _ := strings.Cut(of.Field(i).Tag.Get("json"), ",")
		key = prefix + key
		keys = append(keys, key)
		switch inner := of.Field(i).Type; {
		case inner == reflect.TypeFor[[]Field]():
			keys = append(keys, keysOf(key+"[].", inner.Elem())...)
		case inner.Kind() == reflect.Struct && inner != reflect.TypeFor[time.Time]():
			keys = append(keys, keysOf(key+".", inner)...)
		}
	}
	return keys
}

// docs/exporters.md is the promise, so its tables have every key and every limit.
func TestTheSpecificationIsComplete(t *testing.T) {
	sections := specification(t)
	header := keysOf("", reflect.TypeFor[Header]())
	for heading, want := range map[string][]string{
		"`GET /`":        {"exporter", "version", "contracts"},
		"`POST /export`": slices.Concat(keysOf("", reflect.TypeFor[Request]()), keysOf("", reflect.TypeFor[Item]())),
		"The header":     slices.DeleteFunc(header, func(key string) bool { return key == "collection" || key == "tape" }), // only on a tape
		"An entry":       keysOf("", reflect.TypeFor[Entry]()),
		"The answer":     {entriesFile, pictures + "NAME", view + viewIndex},
	} {
		if got := firstCells(sections[heading]); !slices.Equal(got, want) {
			t.Errorf("%q has the rows\n%q\nwant\n%q", heading, got, want)
		}
	}

	thousands := func(n int) string {
		if n < 10_000 && n >= 1000 || n >= 10_000 {
			return fmt.Sprintf("%d,%03d", n/1000, n%1000)
		}
		return fmt.Sprint(n)
	}
	d := DefaultLimits()
	want := []string{
		fmt.Sprintf("Time for the whole answer | %d minutes", DefaultTime/time.Minute),
		fmt.Sprintf("The whole bundle | %d GiB", d.Bytes>>30),
		"Entries | " + thousands(d.Entries),
		fmt.Sprintf("A line of `summary.jsonl` | %d KiB", d.Line>>10),
		fmt.Sprintf("A picture | %d MiB, and %d million pixels", d.Picture>>20, MaxPixels/1_000_000),
		fmt.Sprintf("Files in `view/` | %d", d.ViewFiles),
		fmt.Sprintf("All files in `view/` together | %d MiB", d.ViewBytes>>20),
		fmt.Sprintf("The name of a file in the bundle | %d bytes", maxName),
		fmt.Sprintf("`path` | %s bytes, %d for each part", thousands(maxPath), maxName),
		fmt.Sprintf("`title`, `subtitle`, `group` and `edition` | %d bytes", maxTitle),
		fmt.Sprintf("`description` | %s bytes", thousands(maxDescription)),
		fmt.Sprintf("`tags` | %d, %d bytes for each", maxTags, maxTag),
		fmt.Sprintf("`fields` | %d, %d bytes for a text, %d texts in a list", maxFields, maxValue, maxValues),
		fmt.Sprintf("`links` | %d, %d bytes for a label, %s for an address", maxLinks, maxLabel, thousands(maxURL)),
		fmt.Sprintf("Names and labels in the header | %d bytes", maxLabel),
	}
	var got []string
	for line := range strings.SplitSeq(sections["Limits"], "\n") {
		if cells, ok := strings.CutPrefix(line, "| "); ok && cells != "What | Limit |" && !strings.HasPrefix(cells, "---") {
			got = append(got, strings.TrimSuffix(cells, " |"))
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("the limits are\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if text := fmt.Sprintf("This is contract %d ", Contract); !strings.Contains(sections["Exporters"], text) {
		t.Errorf("there is no %q", text)
	}
	if text := fmt.Sprintf("year` | A whole number from 1 to %d ", maxYear); !strings.Contains(sections["An entry"], text) {
		t.Errorf("there is no %q", text)
	}
}

// The examples of the contract itself. Those that are programs run in cmd/tapeshelf, and
// the view in test/browser.
func TestTheExamplesAreRight(t *testing.T) {
	sections := specification(t)
	example := func(heading string) string {
		t.Helper()
		_, rest, _ := strings.Cut(sections[heading], "\n```json\n")
		text, _, found := strings.Cut(rest, "\n```\n")
		if !found {
			t.Fatalf("%q has no example", heading)
		}
		return text
	}

	g, err := read(t, file(entriesFile, example("An entry")), file("pictures/1234.png", "x"))
	if err != nil || len(g.entries) != 3 || len(g.problems) > 0 || g.entries[0].Group != g.entries[1].Group || g.header.Entry.Many != "games" || len(g.files) != 1 {
		t.Errorf("the example of a summary: %v, %q, %+v", err, g.problems, g)
	}
	var all []string
	for key := range parseObject([]byte(strings.Split(example("An entry"), "\n")[1])).keys {
		all = append(all, key)
	}
	slices.Sort(all)
	if want := slices.Sorted(slices.Values(keysOf("", reflect.TypeFor[Entry]()))); !slices.Equal(all, want) {
		t.Errorf("the example of an entry has the keys %q, want all: %q", all, want)
	}

	if o := parseObject([]byte(example("Errors, and an answer that breaks off"))); o.text("error", maxValue) == "" || o.err != nil {
		t.Errorf("the example of an error: %v", o.err)
	}
	if o := parseObject([]byte(example("`GET /`"))); o.text("exporter", maxLabel) != "romm" || o.err != nil {
		t.Errorf("the example of GET: %v", o.err)
	}

	// The request is what Export would send.
	var sent strings.Builder
	lines := strings.Split(example("`POST /export`"), "\n")
	e := exporterAt(t, recordBody(&sent, archive(t, file(entriesFile, goodHeader))))
	_, err = e.Export(t.Context(), Request{Collection: Collection{"retro-games", "Retro Games", "archive"}, Folders: []string{"games/retro"}, Reason: ForWrite, Job: 57},
		slices.Values([]Item{
			{"games/retro/gba/Golden Sun (Europe).gba", 16777216, time.Date(2019, 3, 2, 10, 11, 12, 0, time.UTC)},
			{"games/retro/psx/Final Fantasy VII", 2100000000, time.Date(2020, 1, 5, 8, 0, 0, 0, time.UTC)},
		}), DefaultLimits(), Handler{})
	if err != nil || sent.String() != strings.Join(lines, "\n")+"\n" {
		t.Errorf("%v; tapeshelf sends\n%s\nand the example is\n%s", err, &sent, strings.Join(lines, "\n"))
	}
}
