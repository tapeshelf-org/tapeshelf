package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/schedule"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
)

const scanURL = "/api/v1/scan"

// newScanner returns a scanner that never scans by itself.
func newScanner(log *slog.Logger, st *store.Store, bus *events.Bus, collections *collection.Collections, folders *storage.Folders, root string) *scan.Scanner {
	return scan.New(scan.Config{
		Log: log, Bus: bus, Catalog: catalog.New(st), Layout: collections.Layout, Arrange: collections.Arrange, Files: folders, Root: root,
		Nightly: func(context.Context) (*schedule.Daily, error) { return nil, nil },
		Busy:    func(context.Context) (int64, error) { return 0, nil },
	})
}

// scanStatus sends a request and waits for its answer, or with done for the end of
// the scan.
func (c *client) scanStatus(changes *events.Subscription, method, url, body string, status int) (s ScanStatus) {
	c.t.Helper()
	rec := c.call(method, url, body)
	if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil || rec.Code != status {
		c.t.Fatalf("%s %s = %d %s", method, url, rec.Code, rec.Body)
	}
	for changes != nil && s.State != scan.Idle {
		select {
		case <-changes.C:
		case <-time.After(10 * time.Second):
			c.t.Fatalf("the scan does not end: %+v", s)
		}
		s = c.scanStatus(nil, "GET", scanURL, "", 200)
	}
	return s
}

func TestScan(t *testing.T) {
	root := storageFolder(t)
	c, bus := newStorageClient(t, root)
	changes := bus.Subscribe()
	defer changes.Close()
	c.want(200, `{"state":"idle","result":null,"started_at":null,"finished_at":null,"found":{"files":0,"bytes":0},"expected_files":null,`+
		`"to_read":{"files":0,"bytes":0},"read":{"files":0,"bytes":0},"waits_for_job":null,`+
		`"changes":{"new":0,"changed":0,"returned":0,"moved":0,"deleted":0},"problems":[],"more_problems":0,"unread":{"files":0,"bytes":0},"next_at":null}`,
		"GET", scanURL, "")

	c.call("POST", "/api/v1/collections", `{"name":"Games","kind":"archive"}`)
	c.call("POST", "/api/v1/collections/games/folders", fmt.Sprintf(`{"path":%q}`, root+"/games"))
	s := c.scanStatus(changes, "POST", scanURL, "", 202)
	if *s.Result != scan.Complete || s.Changes != (ScanChanges{New: 1}) || s.Found != (catalog.Amount{Files: 1, Bytes: 4}) || s.ExpectedFiles != nil || s.FinishedAt == nil {
		t.Errorf("the scan is %+v", s)
	}
	// Now the sizes are known.
	rec := c.call("GET", "/api/v1/storage/tree", "")
	var nodes []TreeNode
	if err := json.Unmarshal(rec.Body.Bytes(), &nodes); err != nil || len(nodes) != 2 || nodes[0].Files == nil || *nodes[0].Files != 1 || *nodes[0].SizeBytes != 4 ||
		nodes[0].Collection != "games" || *nodes[1].Files != 0 {
		t.Errorf("the tree is %s", rec.Body)
	}

	if err := os.Remove(root + "/games/doom.zip"); err != nil {
		t.Fatal(err)
	}
	s = c.scanStatus(changes, "POST", scanURL, `{"include_cloud":true}`, 202)
	if *s.Result != scan.Incomplete || len(s.Problems) != 1 || s.Problems[0].Path != root+"/games" || s.Problems[0].Reason != scan.Empty || *s.ExpectedFiles != 1 {
		t.Errorf("the scan of an empty folder is %+v", s)
	}
	if s = c.scanStatus(nil, "POST", scanURL+"/cancel", "", 202); *s.Result != scan.Incomplete {
		t.Errorf("a cancel without a scan returns %+v", s)
	}

	c.wantError(400, "bad_request", "POST", scanURL, `{"cloud":true}`)
	c.wantError(400, "bad_request", "POST", scanURL+"/cancel", `{"id":1}`)
	c.caller = withScope(access.Read)
	c.wantError(403, "forbidden_scope", "POST", scanURL, "")
	c.wantError(403, "forbidden_scope", "POST", scanURL+"/cancel", "")
	c.caller = accesstest.Owner
}

// What an endpoint cannot show in a test with folders of this computer.
func TestScanInJSON(t *testing.T) {
	at := time.Date(2026, 12, 18, 3, 0, 0, 0, time.Local)
	got, err := json.Marshal(toScanStatus(scan.Status{
		State: scan.Reading, StartedAt: &at, WaitsForJob: 57, NextAt: &at, Unread: catalog.Amount{Files: 5, Bytes: 6},
		Report: scan.Report{
			Found: catalog.Amount{Files: 10, Bytes: 20}, Expected: 11, ToRead: catalog.Amount{Files: 3, Bytes: 4}, Read: catalog.Amount{Files: 1, Bytes: 2},
			Changes:  catalog.Changes{New: 1, Changed: 2, Returned: 3, Moved: 4, Gone: 5, Unchanged: 6},
			Problems: []scan.Problem{{Path: "/storage/games", Reason: scan.NotMounted, Message: "It is not there."}}, MoreProblems: 7,
		},
	}))
	want := fmt.Sprintf(`{"state":"reading","result":null,"started_at":%[1]q,"finished_at":null,"found":{"files":10,"bytes":20},"expected_files":11,`+
		`"to_read":{"files":3,"bytes":4},"read":{"files":1,"bytes":2},"waits_for_job":57,`+
		`"changes":{"new":1,"changed":2,"returned":3,"moved":4,"deleted":5},`+
		`"problems":[{"path":"/storage/games","reason":"not_mounted","message":"It is not there."}],"more_problems":7,"unread":{"files":5,"bytes":6},"next_at":%[1]q}`,
		at.UTC().Format(time.RFC3339))
	if err != nil || string(got) != want {
		t.Errorf("got  %s, %v\nwant %s", got, err, want)
	}
}
