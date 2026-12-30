package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/schedule"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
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
	t.Parallel()
	root := storageFolder(t)
	c, bus := newStorageClient(t, root)
	changes := bus.Subscribe()
	defer changes.Close()
	c.want(200, `{"state":"idle","result":null,"started_at":null,"finished_at":null,"found":{"files":0,"bytes":0},"expected_files":null,`+
		`"to_read":{"files":0,"bytes":0},"read":{"files":0,"bytes":0},"waits_for_job":null,"folder":null,"quiet_since":null,`+
		`"changes":{"new":0,"changed":0,"returned":0,"moved":0,"deleted":0},"emptied":[],"problems":[],"more_problems":0,"not_read":[],"more_not_read":0,"unread":{"files":0,"bytes":0},"next_at":null}`,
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

// The folder is empty, and no tape has the file that was in it.
func TestConfirmDeleted(t *testing.T) {
	t.Parallel()
	root := storageFolder(t)
	c, bus := newStorageClient(t, root)
	changes := bus.Subscribe()
	defer changes.Close()
	c.call("POST", "/api/v1/collections", fmt.Sprintf(`{"name":"Games","kind":"archive","folders":[{"path":%q}]}`, root+"/games"))
	c.scanStatus(changes, "POST", scanURL, "", 202)
	if err := os.Remove(root + "/games/doom.zip"); err != nil {
		t.Fatal(err)
	}
	s := c.scanStatus(changes, "POST", scanURL, "", 202)
	if len(s.Problems) != 1 || s.Problems[0].Deletion == nil {
		t.Fatalf("the problems are %+v", s.Problems)
	}
	d := *s.Problems[0].Deletion
	if one := (catalog.Amount{Files: 1, Bytes: 4}); d.Amount != one || d.NotOnTape != one || d.Version == "" {
		t.Errorf("the question is about %+v", d)
	}
	const url = scanURL + "/confirm-deleted"
	body := fmt.Sprintf(`{"path":%q,"version":%q}`, root+"/games", d.Version)

	c.wantError(409, "conflict", "POST", url, fmt.Sprintf(`{"path":%q,"version":"9f3a"}`, root+"/games"))
	c.wantError(409, "conflict", "POST", url, fmt.Sprintf(`{"path":%q,"version":%q}`, root+"/home", d.Version))
	if details := c.wantError(400, "bad_request", "POST", url, fmt.Sprintf(`{"path":%q,"version":""}`, root+"/games")); details["field"] != "version" {
		t.Errorf("the details are %v", details)
	}
	c.caller = withScope(access.Queue)
	c.wantError(403, "forbidden_scope", "POST", url, body)
	c.caller = accesstest.Owner

	// A file is there again, and nobody has scanned since.
	if err := os.WriteFile(root+"/games/doom.zip", []byte("doom"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.wantError(409, "conflict", "POST", url, body)
	if err := os.Remove(root + "/games/doom.zip"); err != nil {
		t.Fatal(err)
	}

	c.caller = withScope(access.Manage)
	s = c.scanStatus(changes, "POST", url, body, 202)
	if *s.Result != scan.Complete || len(s.Problems) != 0 || s.Changes != (ScanChanges{Deleted: 1}) || len(s.Emptied) != 1 ||
		s.Emptied[0] != (scan.Emptied{Path: root + "/games", Amount: d.Amount}) {
		t.Errorf("the scan after that is %+v", s)
	}
	rec := c.call("GET", changesURL+"/files", "")
	var page struct {
		Items []ChangedFile `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || len(page.Items) != 1 || page.Items[0].Change != "deleted" || page.Items[0].TapeState != "never" {
		t.Errorf("the changes are %s", rec.Body)
	}
	c.wantError(409, "conflict", "POST", url, body) // once is enough
}

// What an endpoint cannot show in a test with folders of this computer.
func TestScanInJSON(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 18, 3, 0, 0, 0, time.Local)
	got, err := json.Marshal(toScanStatus(scan.Status{
		State: scan.Reading, StartedAt: &at, WaitsForJob: 57, Folder: "/storage/photos", QuietSince: &at, NextAt: &at, Unread: catalog.Amount{Files: 5, Bytes: 6},
		Report: scan.Report{
			Found: catalog.Amount{Files: 10, Bytes: 20}, Expected: 11, ToRead: catalog.Amount{Files: 3, Bytes: 4}, Read: catalog.Amount{Files: 1, Bytes: 2},
			Changes: catalog.Changes{New: 1, Changed: 2, Returned: 3, Moved: 4, Gone: 5, Unchanged: 6},
			Emptied: []scan.Emptied{{Path: "/storage/films", Amount: catalog.Amount{Files: 8, Bytes: 9}}},
			Problems: []scan.Problem{{Path: "/storage/games", Reason: scan.NotMounted, Message: "It is not there."}, {
				Path: "/storage/retro", Reason: scan.Empty, Message: "It is empty.", At: new(at.UTC()),
				Deletion: &scan.Deletion{Amount: catalog.Amount{Files: 5, Bytes: 50}, NotOnTape: catalog.Amount{Files: 1, Bytes: 10}, Version: "9f3a"},
			}}, MoreProblems: 7,
			NotRead: []scan.NotRead{{Path: "/storage/backups", Reason: scan.Forbidden, At: at}, {Path: "/storage/home/.cache", Reason: scan.Unreachable, At: at, Pattern: ".cache/"}}, MoreNotRead: 2,
		},
	}))
	want := fmt.Sprintf(`{"state":"reading","result":null,"started_at":%[1]q,"finished_at":null,"found":{"files":10,"bytes":20},"expected_files":11,`+
		`"to_read":{"files":3,"bytes":4},"read":{"files":1,"bytes":2},"waits_for_job":57,"folder":"/storage/photos","quiet_since":"2026-12-18T02:00:00Z",`+
		`"changes":{"new":1,"changed":2,"returned":3,"moved":4,"deleted":5},"emptied":[{"path":"/storage/films","files":8,"bytes":9}],`+
		`"problems":[{"path":"/storage/games","reason":"not_mounted","message":"It is not there.","at":null,"deletion":null},`+
		`{"path":"/storage/retro","reason":"empty","message":"It is empty.","at":%[1]q,"deletion":{"files":5,"bytes":50,"not_on_tape":{"files":1,"bytes":10},"version":"9f3a"}}],"more_problems":7,`+
		`"not_read":[{"path":"/storage/backups","reason":"forbidden","at":%[1]q,"pattern":null},{"path":"/storage/home/.cache","reason":"unreachable","at":%[1]q,"pattern":".cache/"}],"more_not_read":2,"unread":{"files":5,"bytes":6},"next_at":%[1]q}`,
		at.UTC().Format(time.RFC3339))
	if err != nil || string(got) != want {
		t.Errorf("got  %s, %v\nwant %s", got, err, want)
	}
}

// The patterns of names come with what they left out at the last scan, without one that
// was added since.
func TestLeftOutCount(t *testing.T) {
	t.Parallel()
	root := storageFolder(t)
	for path, text := range map[string]string{"/games/x.tmp": "temp!", "/home/ann/node_modules/a/b.js": "abc", "/home/.zfs/snapshot/daily/ann/x": "x"} {
		if err := os.MkdirAll(root+path[:strings.LastIndexByte(path, '/')], 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(root+path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c, bus := newStorageClient(t, root)
	changes := bus.Subscribe()
	defer changes.Close()
	const url = "/api/v1/storage/exclusions"
	c.call("PUT", url, `{"patterns":["node_modules/",".cache/",".Trash*/","*.tmp","Thumbs.db",".DS_Store"]}`)
	s := c.scanStatus(changes, "POST", scanURL, "", 202)
	at := s.StartedAt.UTC().Format(time.RFC3339Nano)
	counted := `"left_out":{"counted_at":"` + at + `","patterns":[`
	c.want(200, `{"paths":[],"patterns":["node_modules/",".cache/",".Trash*/","*.tmp","Thumbs.db",".DS_Store"],`+counted+
		`{"pattern":"node_modules/","files":1,"bytes":3},{"pattern":".cache/","files":0,"bytes":0},{"pattern":".Trash*/","files":0,"bytes":0},`+
		`{"pattern":"*.tmp","files":1,"bytes":5},{"pattern":"Thumbs.db","files":0,"bytes":0},{"pattern":".DS_Store","files":0,"bytes":0}],"skipped":[],"unread":[]}}`, "GET", url, "")
	c.want(200, `{"paths":[],"patterns":["*.zip","*.tmp"],`+counted+`{"pattern":"*.tmp","files":1,"bytes":5}],"skipped":[],"unread":[]}}`, "PUT", url, `{"patterns":["*.zip","*.tmp"]}`)

	// Nobody knows how much is in the snapshots of a NAS, and the answer does not say 0.
	c.call("PUT", url, `{"patterns":[".zfs/","*.tmp"]}`)
	s = c.scanStatus(changes, "POST", scanURL, "", 202)
	c.want(200, `{"paths":[],"patterns":[".zfs/","*.tmp"],"left_out":{"counted_at":"`+s.StartedAt.UTC().Format(time.RFC3339Nano)+`","patterns":[{"pattern":"*.tmp","files":1,"bytes":5}],"skipped":[".zfs/"],"unread":[]}}`, "GET", url, "")
	c.want(200, `{"paths":[],"patterns":["*.tmp"],"left_out":{"counted_at":"`+s.StartedAt.UTC().Format(time.RFC3339Nano)+`","patterns":[{"pattern":"*.tmp","files":1,"bytes":5}],"skipped":[],"unread":[]}}`, "PUT", url, `{"patterns":["*.tmp"]}`)
}

// Folders in no collection that cannot be read are beside the problems, and the pattern that leaves
// one out says that its amount is too low.
func TestFoldersThatCannotBeReadInNoCollection(t *testing.T) {
	t.Parallel()
	root := storageFolder(t)
	for _, folder := range []string{"/closed", "/home/node_modules"} {
		if err := os.MkdirAll(root+folder, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(root+folder, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(root+folder, 0o755) })
	}
	c, bus := newStorageClient(t, root)
	changes := bus.Subscribe()
	defer changes.Close()
	const url = "/api/v1/storage/exclusions"
	c.call("PUT", url, `{"patterns":["node_modules/","*.tmp"]}`)
	s := c.scanStatus(changes, "POST", scanURL, "", 202)
	if *s.Result != scan.Complete || len(s.Problems) != 0 || len(s.NotRead) != 2 {
		t.Fatalf("the scan says %+v", s)
	}
	if n := s.NotRead[0]; n.Path != root+"/closed" || n.Reason != scan.Forbidden || n.Pattern != nil {
		t.Errorf("the folder about which nobody has decided is %+v", n)
	}
	if n := s.NotRead[1]; n.Path != root+"/home/node_modules" || n.Pattern == nil || *n.Pattern != "node_modules/" {
		t.Errorf("the folder that a pattern leaves out is %+v", n)
	}
	if rec := c.call("GET", url, ""); !strings.Contains(rec.Body.String(), `"unread":["node_modules/"]`) {
		t.Errorf("the patterns are %s", rec.Body)
	}
}
