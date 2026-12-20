package events

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestEventsOfTheAPI(t *testing.T) {
	doc, err := os.ReadFile("../../docs/api.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, _ := strings.Cut(string(doc), "\n### Event stream\n")
	section, _, _ = strings.Cut(section, "\n## ")
	var want []string
	for line := range strings.Lines(section) {
		if strings.HasPrefix(line, "| `") {
			column := strings.Split(line, "|")[1]
			for _, name := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(column, -1) {
				want = append(want, name[1])
			}
		}
	}

	var got []string
	for _, e := range []Event{
		JobUpdated{}, JobProgress{}, QueueChanged{}, DriveUpdated{}, TapeUpdated{},
		LabelLayoutUpdated{}, PlacesChanged{}, BlankTapesChanged{}, CollectionUpdated{}, SnapshotTaken{}, SummaryUpdated{}, ScanProgress{}, ScanDone{}, PreviewsProgress{}, ProblemOpened{},
		ProblemResolved{}, TripUpdated{}, CatalogBackedUp{}, SetupUpdated{}, BufferUpdated{}, SettingsUpdated{}, TokensChanged{},
	} {
		got = append(got, e.Name())
	}
	if !slices.Equal(got, want) {
		t.Errorf("events are\n%q\nbut docs/api.md has\n%q", got, want)
	}
}
