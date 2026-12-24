package web

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/sse"
)

// The fields that only the dialog for a new collection or only the page with its settings has,
// and why.
var (
	onlyWhenMade = map[string]string{
		"include_subfolders": "each folder says it for itself later",
		"to":                 "who gets the folders is no setting",
	}
	onlyLater = map[string]string{
		"label_name":                  "it is the name of the collection until somebody wants another one",
		"exporter.address":            "an exporter is set up for a collection that is there",
		"exporter.time_limit_minutes": "the same",
	}
)

// A collection is asked about its settings in three places: in the dialog that makes it, on its
// own page, and on its card in the setup. Whoever has chosen something in one of them finds it in
// the others by its name.
func TestSettingsOfACollectionHaveTheSameWords(t *testing.T) {
	t.Parallel()
	a := changedApp{App: fixture.Open(fixture.FreshInstall), collections: func(all []collection.Collection) {
		for i := range all {
			all[i].Volumes = []library.Volume(nil) // so that the page has the settings of every kind
		}
	}}
	pages := pagesOf(a)
	made := wordsOf(pageAt(t, pages, routes.CollectionNew()).first("#collections-chooser-form"))
	all, err := a.Collections(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	setup := pageAt(t, pages, routes.SetupData())
	cards := 0
	for _, c := range all {
		later := wordsOf(pageAt(t, pages, routes.CollectionSettings(c.ID)).first("#" + sse.ID("collections-settings", c.ID)))
		same := func(name string, form map[string]string, only map[string]string) {
			for _, field := range slices.Sorted(maps.Keys(form)) {
				if words, ok := later[field]; !ok && only[field] == "" {
					t.Errorf("%s has %s, which the settings of %s lack", name, field, c.Name)
				} else if ok && words != form[field] {
					t.Errorf("%s says %q for %s, and the settings of %s %q", name, form[field], field, c.Name, words)
				}
			}
		}
		skip := onlyWhenMade
		if c.Kind == collection.Snapshot {
			skip = maps.Clone(onlyWhenMade)
			skip["archive.new_items"] = "a collection of snapshots has no items to choose, until it is saved with another kind"
		}
		same("a new collection", made, skip)
		if c.Kind != collection.Snapshot {
			for _, field := range slices.Sorted(maps.Keys(later)) {
				if _, ok := made[field]; !ok && onlyLater[field] == "" {
					t.Errorf("the settings of %s have %s, which a new collection lacks", c.Name, field)
				}
			}
			for field := range onlyLater {
				if _, ok := later[field]; !ok {
					t.Errorf("the settings of %s have no %s", c.Name, field)
				}
			}
		}
		for _, form := range setup.all("form") {
			if form.attr("hx-action") != routes.Collection(c.ID) {
				continue
			}
			card := wordsOf(form)
			cards++
			delete(card, "name") // it says which collection it is
			same("the card of "+c.Name, card, nil)
			if len(card) < 4 {
				t.Errorf("the card of %s has only %v", c.Name, card)
			}
		}
	}
	if cards == 0 || cards != len(all) {
		t.Errorf("the setup has %d cards for %d collections", cards, len(all))
	}
}

var waitsNow = regexp.MustCompile(` · \S+ \S+ is waiting now`) // which is no name

// wordsOf returns what a form says around each of its fields, without the options. Fields that
// nobody sees are left out.
func wordsOf(form element) map[string]string {
	words := map[string]string{}
	if form.Node == nil {
		return words
	}
	for n := range form.Descendants() {
		e := element{n}
		name := e.attr("name")
		if name == "" || e.attr("type") == "hidden" || words[name] != "" {
			continue
		}
		words[name] = e.attr("aria-label")
		for up := range n.Ancestors() {
			if around := (element{up}); up.Data == "fieldset" && e.attr("type") == "radio" {
				words[name] = around.first("legend").text()
				break
			} else if up.Data == "label" && e.attr("type") != "radio" {
				words[name] = waitsNow.ReplaceAllString(withoutOptions(up), "")
				break
			}
		}
	}
	return words
}

func withoutOptions(n *html.Node) string {
	var says []string
	for child := range n.ChildNodes() {
		if child.Data != "select" {
			says = append(says, element{child}.text())
		}
	}
	return strings.Join(strings.Fields(strings.Join(says, " ")), " ")
}
