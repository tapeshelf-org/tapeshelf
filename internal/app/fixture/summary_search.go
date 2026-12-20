package fixture

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
)

// SummaryThings looks for the words in everything that the two exporters say. It is a simple form
// of what the catalog does.
func (a *App) SummaryThings(ctx context.Context, search collection.Search, open string, most int) (result collection.SummaryThings, err error) {
	words := strings.Fields(plain(search.Text))
	if len(words) == 0 {
		return result, nil
	}
	has := func(text string) bool {
		text = plain(text)
		return !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(text, w) })
	}
	inTitle := func(t collection.SummaryThing) int {
		if slices.ContainsFunc(t.Versions, func(e collection.SummaryEntry) bool { return has(e.Title) }) {
			return 0
		}
		return 1
	}
	var all []collection.SummaryThing
	for _, c := range a.home.collections {
		if a.home.summaries[c.ID] == nil || search.Collection != "" && c.ID != search.Collection {
			continue
		}
		of := collection.ThingsOfCollection{Collection: c.ID, Name: c.Name}
		var groups []string
		entries := map[string][]collection.SummaryEntry{}
		hits := map[string]int{}
		for _, e := range a.home.entriesOf(c.ID) {
			key := cmp.Or(e.Group, e.Path)
			entry := a.summaryEntry(c.ID, e)
			if entries[key] == nil {
				groups = append(groups, key)
			}
			entries[key] = append(entries[key], entry)
			if (e.OnNAS || search.Gone) && within(entry.Path, search.Folder) && has(textOf(e)) &&
				(search.Tape == "" || slices.ContainsFunc(entry.Tapes, func(t library.Tape) bool { return t.ID == search.Tape })) {
				hits[key]++
			}
		}
		for _, key := range groups {
			if hits[key] > 0 {
				of.Count++
				all = append(all, collection.SummaryThing{Versions: entries[key], Found: hits[key]})
			}
		}
		if of.Count > catalog.CountedThings {
			of.Count, of.More = catalog.CountedThings, true
		}
		if of.Count > 0 {
			result.Collections = append(result.Collections, of)
		}
	}
	slices.SortStableFunc(all, func(a, b collection.SummaryThing) int {
		return cmp.Or(cmp.Compare(inTitle(a), inTitle(b)), strings.Compare(plain(a.Versions[0].Title), plain(b.Versions[0].Title)))
	})
	slices.SortStableFunc(result.Collections, func(a, b collection.ThingsOfCollection) int { return cmp.Compare(b.Count, a.Count) })
	result.Things = all[:min(len(all), most)]
	for _, t := range result.Things {
		if len(t.Versions) > 1 && t.Key() != open {
			continue
		}
		for i := range t.Versions {
			v := &t.Versions[i]
			if folder, err := a.Folder(ctx, v.Collection, v.Path); err == nil {
				v.Of.Folder = &folder
				if len(folder.Tapes) == 0 {
					v.Tapes = nil // the made-up games and folders do not agree about a few
				}
			} else if at, err := a.AtPath(ctx, v.Path); err == nil {
				v.Of.File = at.File
			}
		}
	}
	return result, nil
}

var polish = strings.NewReplacer("ą", "a", "ć", "c", "ę", "e", "ł", "l", "ń", "n", "ó", "o", "ś", "s", "ź", "z", "ż", "z")

// plain returns a text in small letters and without the accents that the samples have.
func plain(text string) string { return polish.Replace(strings.ToLower(text)) }

// textOf has all that somebody can look for.
func textOf(e summary.ViewEntry) string {
	text := []string{e.Title, e.Subtitle, e.Description, e.Edition}
	if e.Year != 0 {
		text = append(text, fmt.Sprint(e.Year))
	}
	text = append(text, e.Tags...)
	for _, value := range e.Fields {
		text = append(text, fmt.Sprint(value))
	}
	return strings.Join(text, "\n")
}

func (a *App) summaryEntry(id string, e summary.ViewEntry) collection.SummaryEntry {
	entry := collection.SummaryEntry{
		SummaryEntry: catalog.SummaryEntry{Entry: e.Entry, Kept: e.Kept, PictureHash: pictureHash(e.Picture)}, Collection: id, Path: storageDir + "/" + e.Path, OnNAS: e.OnNAS,
	}
	if entry.PictureHash != nil {
		entry.PictureTag = "demo"
	}
	for _, t := range e.Tapes {
		entry.Tapes = append(entry.Tapes, a.home.copiesOf(t.ID)...)
	}
	return entry
}
