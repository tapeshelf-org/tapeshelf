package web

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/copying"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// element is a part of a page. The methods accept nil, which has no text.
type element struct{ *html.Node }

func pageAt(t *testing.T, pages http.Handler, url string) element {
	t.Helper()
	rec := httptest.NewRecorder()
	pages.ServeHTTP(rec, httptest.NewRequest("GET", url, nil))
	root, err := html.Parse(rec.Body)
	if err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%s: status %d, %v", url, rec.Code, err)
	}
	return element{root}
}

func (e element) attr(key string) string {
	for _, a := range e.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

// all returns the elements in e that are what a selector says: "#id", ".class" or "tag".
func (e element) all(selector string) (found []element) {
	if e.Node == nil {
		return nil
	}
	for n := range e.Descendants() {
		one := element{n}
		if n.Type == html.ElementNode && (n.Data == selector || "#"+one.attr("id") == selector ||
			selector[0] == '.' && slices.Contains(strings.Fields(one.attr("class")), selector[1:])) {
			found = append(found, one)
		}
	}
	return found
}

func (e element) first(selector string) element {
	if all := e.all(selector); len(all) > 0 {
		return all[0]
	}
	return element{}
}

// text is what a screen reader says.
func (e element) text() string {
	if e.Node == nil {
		return ""
	}
	var b strings.Builder
	var add func(n *html.Node)
	add = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data + " ")
		}
		if (element{n}).attr("aria-hidden") != "true" {
			for child := range n.ChildNodes() {
				add(child)
			}
		}
	}
	add(e.Node)
	return strings.Join(strings.Fields(b.String()), " ")
}

func texts(all []element) (found []string) {
	for _, e := range all {
		found = append(found, e.text())
	}
	return found
}

var (
	missingCopy       = regexp.MustCompile(`copy \d.*`)
	numberOfSnapshots = regexp.MustCompile(` · \d+ snapshots?$`)
)

// copiesOn returns what the chips of the volumes say about missing copies, by the volume. On
// Overview this follows the number of copies, and on Collections the number of snapshots can follow.
func copiesOn(e element) map[string]string {
	lacks := map[string]string{}
	for _, chip := range e.all(".volume") {
		if says := missingCopy.FindString(chip.first(".pill").text()); says != "" {
			lacks[chip.first("b").text()] = numberOfSnapshots.ReplaceAllString(says, "")
		}
	}
	return lacks
}

type sampleApp interface {
	App
	Collections(ctx context.Context) ([]collection.Collection, error)
}

// Overview and Collections say the same about each collection: how much waits, why, its place in the
// queue, what becomes of each copy, and what somebody can do. What changed has less room, and says a
// part of it.
func TestEveryPageSaysTheSameAboutACollection(t *testing.T) {
	t.Parallel()
	first := library.Copy{Number: 1, Tape: "T004", State: library.CopyWritten}
	// ps4 has Vol. 2 with these copies, and nobody makes one of them for a reason.
	ps4 := func(keeps, number int, reason collection.WhyNot, others ...library.Copy) sampleApp {
		return changedApp{App: fixture.Open(fixture.Everyday), collections: func(all []collection.Collection) {
			for i := range all {
				if all[i].ID == "ps4" {
					all[i].Copies, all[i].Volumes = keeps, slices.Clone(all[i].Volumes[1:])
					all[i].Volumes[0].Copies = append([]library.Copy{first}, others...)
				}
			}
		}, due: []app.CopyDue{{NotQueued: copying.NotQueued{Collection: "ps4", From: library.Tape{ID: "T004"}, Copy: number, Reason: reason, Job: 7, Plan: &copying.Plan{}}}}}
	}
	in := func(state collection.State) sampleApp {
		return changedApp{App: fixture.Open(fixture.Everyday), collections: func(all []collection.Collection) {
			for i := range all {
				all[i].State = state
			}
		}}
	}
	second := library.Copy{Number: 2, Tape: "T104", State: library.CopyWritten}
	begun := second
	begun.Incomplete = true
	third := library.Copy{Number: 3, State: library.CopyPlanned}
	cases := map[string]sampleApp{
		"copy 3 is missing": ps4(3, 3, collection.NotBlank, second, third),
		"cancelled halfway": ps4(2, 2, collection.NotCancelled, begun),
		"later":             in(collection.Later),
		"photos on the way": changedApp{App: fixture.Open(fixture.Everyday), job: func(j *job.Job) { j.Collection = "photos" }},
		"stopped":           in(collection.Stopped),
	}
	for _, s := range fixture.Scenarios {
		cases[string(s)] = fixture.Open(s)
	}
	says := map[string]string{ // on every page
		"copy 3 is missing": "copy 3 needs a blank tape",
		"cancelled halfway": "copy 2 not finished (job cancelled)",
		"everyday":          "copy 2 needs a blank tape",
	}
	for name, a := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pages := pagesOf(a)
			overview, collections, changes := pageAt(t, pages, routes.Overview()), pageAt(t, pages, routes.Collections()), pageAt(t, pages, routes.Changes())
			all, err := a.Collections(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range all {
				row, card := overview.first("#overview-collections-"+c.ID), collections.first("#collections-list-"+c.ID)
				if row.Node == nil || card.Node == nil {
					t.Errorf("%s has a row on Overview: %t, and a card on Collections: %t", c.Name, row.Node != nil, card.Node != nil)
					continue
				}
				left, right := row.first(".overview-state"), card.first(".collection-state")
				state := left.first("b").text()
				planned := strings.HasSuffix(state, " to write") // the plan of the first day, which only Overview has
				if planned {
					state = strings.TrimSuffix(state, " to write") + " waiting"
				}
				if !strings.HasPrefix(right.text(), state) {
					t.Errorf("%s: Overview says %q, and Collections %q", c.Name, state, right.text())
				}
				// Overview adds the copies and the previews to the reason.
				note, reason := left.first(".hint").text(), ""
				if caption := right.first(".caption"); len(caption.all("a")) == 0 { // the link is that to the items for later
					reason = caption.text()
				}
				if !planned && !strings.HasPrefix(note, reason) {
					t.Errorf("%s: the reason on Overview is %q, and on Collections %q", c.Name, note, reason)
				}
				place := texts(left.all(".pill"))
				if got := texts(right.all(".pill")); !planned && !slices.Equal(got, place) {
					t.Errorf("%s: the place in the queue on Overview is %q, and on Collections %q", c.Name, place, got)
				}
				buttons := func(e element) []string {
					found := append(texts(e.all(".btn")), texts(e.all("button"))...)
					found = slices.DeleteFunc(found, func(s string) bool { return s == "Browse" || s == "Open" }) // links of the kind
					slices.Sort(found)
					return slices.Compact(found)
				}
				if a, b := buttons(left), buttons(right); !slices.Equal(a, b) {
					t.Errorf("%s: Overview has the buttons %q, and Collections %q", c.Name, a, b)
				}
				lacks, others := copiesOn(row), copiesOn(card)
				if !maps.Equal(lacks, others) {
					t.Errorf("%s: Overview says about its copies %q, and Collections %q", c.Name, lacks, others)
				}

				var line element
				for _, one := range changes.all("tr") {
					if one.first("a").text() == c.Name {
						line = one
						break
					}
				}
				cells := texts(line.all("td"))
				if len(cells) != 5 {
					t.Fatalf("%s: the row of What changed has the cells %q", c.Name, cells)
				}
				for volume, what := range others {
					what, _, _ = strings.Cut(what, " · ") // the tape is only on the chip
					if !strings.Contains(cells[4], what) || !strings.Contains(cells[4], volume) && !strings.Contains(cells[4], " volumes: ") {
						t.Errorf("%s: What changed says about the copies %q, and Collections %s %q", c.Name, cells[4], volume, what)
					}
				}
				if len(others) == 0 && strings.Contains(cells[4], ": ") {
					t.Errorf("%s: only What changed says %q", c.Name, cells[4])
				}
				if want := says[name]; c.ID == "ps4" && !strings.Contains(cells[4]+note, want) {
					t.Errorf("PS4: no page says %q", want)
				}
				why := ""
				for _, link := range line.all("a") {
					if link.attr("href") == routes.Collections()+"#"+card.attr("id") {
						why = link.text()
					}
				}
				if c.Kind == collection.Photos && why != "" { // the grid writes it next to a month that is on no tape
					var grid struct{ Texts struct{ Waits string } }
					page := pageAt(t, pages, routes.Photos(c.ID)).first("#photos-data")
					if err := json.Unmarshal([]byte(page.FirstChild.Data), &grid); err != nil || grid.Texts.Waits != why {
						t.Errorf("%s: What changed says %q, and the page with the photos %q, %v", c.Name, why, grid.Texts.Waits, err)
					}
				}
				short, _, _ := strings.Cut(why, ", T") // the number of the tape
				if everything := strings.ToLower(right.text()); !strings.Contains(everything, strings.ToLower(short)) {
					t.Errorf("%s: What changed says %q, and Collections %q", c.Name, why, right.text())
				}
				if size, _, waits := strings.Cut(state, " waiting"); waits && size != "Nothing" && !strings.HasPrefix(cells[3], size) {
					t.Errorf("%s: %s wait, and What changed says %q", c.Name, size, cells[3])
				}
			}
		})
	}
}
