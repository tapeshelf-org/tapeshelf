package api

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
)

const suggestionsURL = "/api/v1/setup/suggestions"

func (c *client) suggestions() (all []Suggestion) {
	c.t.Helper()
	rec := c.call("GET", suggestionsURL, "")
	if err := json.Unmarshal(rec.Body.Bytes(), &all); err != nil || rec.Code != 200 {
		c.t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	return all
}

func TestSuggestions(t *testing.T) {
	t.Parallel()
	root := storageFolder(t)
	long := time.Now().AddDate(-2, 0, 0)
	for i := range 12 {
		name := fmt.Sprintf("%s/films/%02d.avi", root, i)
		if err := os.MkdirAll(root+"/films", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte("film"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(name, long, long); err != nil {
			t.Fatal(err)
		}
	}
	c, bus := newStorageClient(t, root)
	changes := bus.Subscribe()
	defer changes.Close()
	c.want(200, "[]", "GET", suggestionsURL, "")

	if s := c.scanStatus(changes, "POST", scanURL, "", 202); *s.Result != scan.Complete {
		t.Fatalf("%+v", s)
	}
	all := c.suggestions()
	if len(all) != 2 {
		t.Fatalf("%+v", all)
	}
	one, guess := all[0], all[1]
	if one.ID == nil || one.Action != collection.GuessNew || one.Reason != collection.Quiet || *one.Name != "Films" || *one.Kind != collection.Archive || one.Archive.ItemDepth != 1 ||
		one.Photos != nil || one.Snapshot != nil || one.Accepted != nil || one.CanUndo || one.Folders[0] != root+"/films" ||
		one.Facts.Files != 12 || one.Facts.Bytes != 48 || one.Facts.SmallFiles != 12 || one.Facts.NewestAt.Unix() != long.Unix() {
		t.Errorf("the suggestion is %+v", one)
	}
	if guess.ID != nil || guess.Action != collection.GuessNothing || guess.Reason != collection.FewFiles || guess.Folders[0] != root+"/games" || guess.Kind != nil || guess.Name != nil {
		t.Errorf("the guess is %+v", guess)
	}

	// Both need manage, as a new collection does.
	accept := suggestionsURL + "/" + *one.ID + "/accept"
	c.caller = withScope(access.Queue)
	c.wantError(403, "forbidden_scope", "POST", accept, "")
	c.wantError(403, "forbidden_scope", "DELETE", accept, "")
	c.caller = withScope(access.Manage)

	first := c.call("POST", accept, "")
	var made Collection
	if err := json.Unmarshal(first.Body.Bytes(), &made); err != nil || first.Code != 201 || made.Name != "Films" || *made.Archive != *one.Archive || len(made.Folders) != 1 {
		t.Errorf("accept = %d %s", first.Code, first.Body)
	}
	if again := c.call("POST", accept, ""); again.Code != 200 || again.Body.String() != first.Body.String() {
		t.Errorf("accept again = %d %s, want %s", again.Code, again.Body, first.Body)
	}
	if all := c.suggestions(); len(all) != 2 || *all[0].ID != *one.ID || all[0].Accepted == nil || *all[0].Accepted != "films" || !all[0].CanUndo {
		t.Errorf("then there are %+v", all)
	}

	c.want(204, "", "DELETE", accept, "")
	c.wantError(404, "not_found", "DELETE", accept, "")
	c.want(200, "[]", "GET", "/api/v1/collections", "")

	// A changed collection is not removed, and a suggestion of another day is not made.
	c.call("POST", accept, "")
	c.call("PATCH", "/api/v1/collections/films", `{"version":1,"copies":2}`)
	c.wantError(409, "conflict", "DELETE", accept, "")
	c.wantError(409, "conflict", "POST", suggestionsURL+"/0011223344556677/accept", "")
	c.wantError(404, "not_found", "POST", suggestionsURL+"/films/accept", "")

	// A folder can go to a collection that exists.
	for i := range 12 {
		name := fmt.Sprintf("%s/games/%02d.iso", root, i)
		if err := os.WriteFile(name, []byte("game"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(name, long, long); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(root+"/games/doom.zip", long, long); err != nil {
		t.Fatal(err)
	}
	c.scanStatus(changes, "POST", scanURL, "", 202)
	all = c.suggestions()
	if last := all[len(all)-1]; last.Action != collection.GuessAdd || last.AddTo == nil || *last.AddTo != "films" || !strings.HasSuffix(last.Folders[0], "/games") {
		t.Errorf("the guess for games is %+v", last)
	}
}
