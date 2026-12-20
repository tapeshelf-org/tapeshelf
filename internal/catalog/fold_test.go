package catalog

import (
	"encoding/json"
	"maps"
	"os"
	"regexp"
	"testing"
)

// The view of a summary folds the texts itself, because it also runs from a tape. A letter
// that is missing there would be found in one place and not in the other.
func TestTheViewOfASummaryFoldsTheSame(t *testing.T) {
	script, err := os.ReadFile("../web/static/summaryview/summaryview.js")
	if err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile(`(?s)const plain = \{\n(.*?)\n\t\};`).FindSubmatch(script)
	if block == nil {
		t.Fatal("summaryview.js has no table plain")
	}
	got := map[rune]string{}
	for _, m := range regexp.MustCompile(`"(.)": ("(?:[^"\\]|\\.)*")`).FindAllSubmatch(block[1], -1) {
		var text string
		if err := json.Unmarshal(m[2], &text); err != nil {
			t.Fatal(err)
		}
		got[[]rune(string(m[1]))[0]] = text
	}
	if !maps.Equal(got, plain) {
		t.Errorf("summaryview.js has the letters\n%q, want those of fold.go\n%q", got, plain)
	}
}
