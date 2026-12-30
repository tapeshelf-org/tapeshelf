package e2e

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
)

var tags = regexp.MustCompile(`(?s)<[^>]*>`)

// words is what somebody reads in a piece of HTML.
func words(html string) string {
	return strings.Join(strings.Fields(strings.NewReplacer("&#39;", "'", "&amp;", "&").Replace(tags.ReplaceAllString(html, " "))), " ")
}

// wantPage checks what a page says.
func (s *scenario) wantPage(path string, parts ...string) {
	s.t.Helper()
	main := s.htmlOf(path)
	for _, part := range parts {
		if text := words(main); !strings.Contains(text, part) {
			s.t.Errorf("%s does not say %q:\n%s", path, part, text)
		}
	}
}

// htmlOf returns the HTML of a page without its head and its navigation, or of a fragment.
func (s *scenario) htmlOf(path string) string {
	s.t.Helper()
	page, err := s.process.request(http.MethodGet, path, nil)
	s.must(err)
	if _, main, ok := strings.Cut(string(page), "<main"); ok {
		return main
	}
	return string(page)
}

// press sends what a button on a page sends, and wants an answer with a status that says some words.
func (s *scenario) press(method, path, fragment string, form url.Values, status int, says string) {
	s.t.Helper()
	r, err := http.NewRequestWithContext(s.t.Context(), method, address+path, strings.NewReader(form.Encode()))
	s.must(err)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("HX-Request", "true")
	r.Header.Set("HX-Target", "section#"+fragment)
	defer jobtest.Settle() // as request does
	answer, err := s.process.client.Do(r)
	s.must(err)
	defer answer.Body.Close()
	body, err := io.ReadAll(answer.Body)
	s.must(err)
	if text := words(string(body)); answer.StatusCode != status || !strings.Contains(text, says) {
		s.t.Errorf("%s %s answers %d, want %d with %q:\n%s", method, path, answer.StatusCode, status, says, text)
	}
}

// What somebody does on the pages Tapes, Copy a tape and Places & trips, from an empty shelf to a
// copy in another place.
func TestThePagesAboutTapes(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		const blank = "tapes-blank"
		s.wantPage("/tapes", "Nothing is on tape yet", "Nobody has counted the blank tapes yet.")
		s.wantPage("/trips", "There is only one place", "Nothing is on tape yet")
		s.press("PUT", "/inventory/blank-tapes", blank, url.Values{"count": {"4"}}, 200, "Blank tapes you have")
		s.wantPage("/tapes", "You have 4 blank tapes on the shelf.")
		s.press("POST", "/places", "trips-places", url.Values{"name": {"Family house"}}, 200, "Family house")

		s.nas.games("games", 6)
		games := s.collect("PS5", collection.Archive, "games")
		s.scan()
		originals := s.small(2)
		job := s.archive(games)
		s.waitForBlank(job, 1)
		s.insert(originals[0])
		s.wait(job, "write")
		s.wantPage("/tapes?tape=T001", "In the drive now", fmt.Sprintf("Job #%d uses it", job))
		s.waitForBlank(job, 2)
		s.insert(originals[1])
		s.wait(job, "done")
		known := get[api.Tape](s, "/api/v1/tapes/T001")
		s.wantPage("/tapes?tape=T001", "One copy, as the collection asks", "Keep 2 copies of PS5", "files, with sha256", "Copy just this tape")
		s.wantPage("/tapes/T001/copy", "One more than 1 copy", "Make a copy for Family house", "Insert T001, it's read into", "2 blank tapes on the shelf")
		s.wantPage("/trips", "Every copy at Home", "Keep 2 copies of PS5")

		// Both tabs have the button. Only the first one changes anything.
		two := url.Values{"was.copies": {"1"}, "copies": {"2"}, "was.copy_places": {""}, "copy_places": {"family-house"}}
		s.press("PATCH", "/collections/"+games, "tapes-panel-T001", two, 200, "Copy 2")
		s.press("PATCH", "/collections/"+games, "trips-exposure", two, 200, "Every copy at Home")
		if c := s.collection(games); c.Copies != 2 || len(c.CopyPlaces) != 1 || c.CopyPlaces[0] != "family-house" {
			t.Errorf("the collection is %+v", c)
		}
		three := s.collection(games)
		send[api.Collection](s, http.MethodPatch, "/api/v1/collections/"+games, object{"version": three.Version, "copies": 3})
		s.press("PATCH", "/collections/"+games, "tapes-panel-T001", two, 409, "Somebody else has changed this in the meantime")
		send[api.Collection](s, http.MethodPatch, "/api/v1/collections/"+games, object{"version": s.collection(games).Version, "copies": 2})

		copies := s.unfinished()
		for len(copies) < 2 {
			s.pass(time.Second)
			copies = s.unfinished()
		}
		id := copies[0].ID
		s.waitFor(id, "tape", "T001")
		s.wantPage("/tapes/T002/copy", "Added by itself because PS5 keeps 2 copies and Vol. 2 is full.", "Move to the front", "Remove")
		s.press("POST", jobURL(copies[1].ID)+"/move", "tapes-copy-job-T002", url.Values{"to": {"front"}}, 200, "Queued")
		s.press("DELETE", jobURL(copies[1].ID), "tapes-copy-job-T002", nil, 200, "Copy 2 is missing")
		s.wantPage("/tapes?tape=T002", "1/2 · not queued", fmt.Sprintf("no job makes this one: job #%d was cancelled", copies[1].ID))
		// The job began in the moment before somebody pressed.
		s.press("POST", jobURL(id)+"/move", "tapes-copy-job-T001", url.Values{"to": {"front"}}, 409, "")
		s.press("DELETE", jobURL(id), "tapes-copy-job-T001", nil, 409, "")
		s.wantPage("/tapes/T001/copy", fmt.Sprintf("Job #%d makes this copy.", id), "goes to Family house", "copy 2 at Family house")
		s.wantPage("/tapes?tape=T001", "Copy 2 is in the queue", "1/2 · queued")
		s.insert(originals[0])
		s.waitFor(id, "blank_tape", "T101")
		s.wantPage("/trips", "T101", fmt.Sprintf("Job #%d makes it", id))
		s.insert(s.blank())
		s.wait(id, "done")
		s.wantPage("/tapes?tape=T101", "2 copies, as the collection asks", "copy 2 of T001", "2/2")

		// A tape in the drive cannot leave. Then it does.
		trip := get[api.Trip](s, "/api/v1/trips/next")
		next := fmt.Sprintf("/trips/%d", trip.ID)
		pack := url.Values{"version": {fmt.Sprint(trip.Version)}, "tapes": {"T101"}}
		s.wantPage("/trips", "It is in the drive. Eject it first.", "Nothing on the list can be packed yet.")
		s.press("POST", next+"/pack", "trips-next", pack, 409, "")
		s.drive.eject()
		s.press("POST", next+"/pack", "trips-next", pack, 200, "On the way to Family house")
		s.wantPage("/tapes?tape=T101", "On the way from Home to Family house")
		s.press("DELETE", "/places/family-house", "trips-places", nil, 409, "Family house cannot be deleted")
		s.press("POST", next+"/arrive", "trips-next", url.Values{"tapes": {"T101"}}, 200, "Next trip")
		s.wantPage("/tapes?tape=T101", "T101 at Family house")
		s.press("DELETE", "/places/family-house", "trips-places", nil, 409, "T101")

		// Two windows have the form for the note, as it was before all this.
		note := url.Values{"version": {fmt.Sprint(known.Version)}, "note": {"mine"}}
		s.press("PATCH", "/tapes/T001", "tapes-edit-T001", note, 200, "mine")
		s.press("PATCH", "/tapes/T001", "tapes-edit-T001", note, 409, "changed")
	})
}

func jobURL(id int64) string { return fmt.Sprintf("/jobs/%d", id) }
