package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/setup/setuptest"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// newStorageClient returns a client for an instance whose storage folder is root.
func newStorageClient(t *testing.T, root string) (*client, *events.Bus) {
	t.Helper()
	c := newClient(t, app.Versions{})
	log, st, bus := slog.New(slog.DiscardHandler), storetest.New(t), events.New()
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir(), "TAPESHELF_STORAGE_DIR=" + root})
	if err != nil {
		t.Fatal(err)
	}
	current, err := settings.Open(t.Context(), cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := drives.Open(t.Context(), log, st, bus, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := app.New(log, st, registry, job.New(job.Config{Log: log, Store: st, Bus: bus}), app.Versions{})
	a.UseSetup(setuptest.Done(t, st, bus))
	folders := storage.New(storage.Config{Root: root, Data: cfg.DataDir.Value, Staging: cfg.StagingDir.Value, Log: log, Bus: bus})
	a.UseStorage(folders, current.Get)
	collections := collection.New(st, bus, folders)
	a.UseCollections(collections)
	scanner := newScanner(log, st, bus, collections, folders, root)
	a.UseScanner(scanner)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		var both sync.WaitGroup
		both.Go(func() { folders.Run(ctx) })
		both.Go(func() { scanner.Run(ctx) })
		both.Wait()
	}()
	t.Cleanup(func() { cancel(); <-done })
	c.api = New(log, a, bus)
	return c, bus
}

// storageFolder has two folders, one with a file that is too small for a test of
// the speed, and a link to the outside.
func storageFolder(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, folder := range []string{"storage/home/ann", "storage/games", "secret"} {
		if err := os.MkdirAll(filepath.Join(root, folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(root+"/storage/games/doom.zip", []byte("doom"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root+"/secret", root+"/storage/link"); err != nil {
		t.Fatal(err)
	}
	return root + "/storage"
}

func TestStorageTree(t *testing.T) {
	t.Parallel()
	root := storageFolder(t)
	c, _ := newStorageClient(t, root)
	c.want(200, strings.ReplaceAll(`[{"name":"games","path":"$/games","size_bytes":null,"files":null,"collection":"","collections_inside":[]},`+
		`{"name":"home","path":"$/home","size_bytes":null,"files":null,"collection":"","collections_inside":[]}]`, "$", root),
		"GET", "/api/v1/storage/tree", "")
	c.want(200, strings.ReplaceAll(`[{"name":"ann","path":"$/home/ann","size_bytes":null,"files":null,"collection":"","collections_inside":[]}]`, "$", root),
		"GET", "/api/v1/storage/tree?path="+root+"/home", "")
	c.want(200, `[]`, "GET", "/api/v1/storage/tree?path="+root+"/games", "")

	for _, path := range []string{"/", "/etc", root + "/..", root + "/../secret", "%2e%2e", root + "/%2e%2e/secret", "games", root + "x"} {
		if details := c.wantError(400, "bad_request", "GET", "/api/v1/storage/tree?path="+path, ""); details["field"] != "path" {
			t.Errorf("%s: the details are %v", path, details)
		}
	}
	for _, path := range []string{"/link", "/none", "/games/doom.zip", "/link/x"} {
		c.wantError(404, "not_found", "GET", "/api/v1/storage/tree?path="+root+path, "")
	}
}

func TestStorageMounts(t *testing.T) {
	t.Parallel()
	root := storageFolder(t)
	c, bus := newStorageClient(t, root)
	changes := bus.Subscribe()
	defer changes.Close()
	mounts := func(method, url string, status int) Mount {
		t.Helper()
		rec := c.call(method, url, "")
		var list []Mount
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != status || len(list) != 1 {
			t.Fatalf("%s %s = %d %s", method, url, rec.Code, rec.Body)
		}
		return list[0]
	}

	// Nothing is mounted at the folder, so it is listed as a part of the disk.
	m := mounts("GET", "/api/v1/storage/mounts", 200)
	if m.Path != root || m.Kind != storage.Local || m.State != storage.Available || m.ReadOnly || m.Speed != (MountSpeed{State: storage.NotMeasured}) {
		t.Errorf("the mount is %+v", m)
	}
	if runtime.GOOS == "linux" && (m.Filesystem == "" || m.SourcePath == "") {
		t.Errorf("the mount has no file system or source: %+v", m)
	}

	if m = mounts("POST", "/api/v1/storage/mounts/check", 202); m.Speed.State != storage.Waiting {
		t.Errorf("after the check has begun, the speed is %+v", m.Speed)
	}
	for m.Speed.State != storage.TooLittleData {
		select {
		case <-changes.C:
		case <-time.After(10 * time.Second):
			t.Fatalf("the check does not end: %+v", m.Speed)
		}
		m = mounts("GET", "/api/v1/storage/mounts", 200)
	}
	if m.Speed.MeasuredAt == nil || m.Speed.BytesPerSecond != nil {
		t.Errorf("the result is %+v", m.Speed)
	}

	c.wantError(400, "bad_request", "POST", "/api/v1/storage/mounts/check", `{"path":"/"}`)
	c.caller = access.Caller{Via: access.ViaToken, Token: "tok", Scope: access.Manage}
	c.wantError(403, "forbidden_scope", "POST", "/api/v1/storage/mounts/check", "")
	c.caller = accesstest.Owner
}

// Every value that the application can return is in the contract.
func TestAdviceAndStatesAreInTheContract(t *testing.T) {
	t.Parallel()
	spec, err := published()
	if err != nil {
		t.Fatal(err)
	}
	enum := func(keys ...string) []any {
		list, _ := spec.at(node{spec.doc, "#"}, append([]string{"components", "schemas"}, keys...)...).value.([]any)
		return list
	}
	wantAll := func(what string, documented []any, values ...string) {
		t.Helper()
		if len(documented) != len(values) {
			t.Errorf("%s: the contract has %v, want %q", what, documented, values)
		}
		for _, v := range values {
			found := false
			for _, d := range documented {
				found = found || d == v
			}
			if !found {
				t.Errorf("%s: %s is not in the contract", what, v)
			}
		}
	}
	var advice []string
	for _, a := range storage.AllAdvice {
		if a != storage.TooSmallForTape { // only for tapeshelf's own folders
			advice = append(advice, string(a))
		}
	}
	wantAll("advice", enum("Mount", "properties", "advice", "items", "enum"), advice...)
	wantAll("kind", enum("Mount", "properties", "kind", "enum"), string(storage.Network), string(storage.Local), string(storage.Cloud))
	wantAll("state", enum("Mount", "properties", "state", "enum"), string(storage.Available), string(storage.Unreachable))
	wantAll("speed", enum("MountSpeed", "properties", "state", "enum"), string(storage.NotMeasured), string(storage.Waiting),
		string(storage.Measuring), string(storage.Measured), string(storage.TooLittleData), string(storage.Failed))
}

// What an endpoint cannot show in a test with folders of this computer.
func TestMountInJSON(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 18, 21, 5, 0, 0, time.Local)
	got, err := json.Marshal(toMount(storage.Mount{
		Path: "/storage/games", Kind: storage.Network, Filesystem: "nfs4", Source: "192.168.1.20:/Games", SourcePath: "/", ReadOnly: true,
		State: storage.Available, Speed: storage.Speed{State: storage.Measured, BytesPerSecond: 108e6, MeasuredAt: at},
		BackupsAt: "/storage/games/tapeshelf",
		Advice:    []storage.Advice{storage.SlowerThanDrive, storage.CannotFreeze, storage.HasBackups},
	}))
	want := `{"path":"/storage/games","kind":"network","filesystem":"nfs4","source":"192.168.1.20:/Games","source_path":"/","subvolume":"",` +
		`"read_only":true,"freeze":"","state":"available","speed":{"state":"measured","bytes_per_second":108000000,"measured_at":"2026-12-18T20:05:00Z"},` +
		`"backups_at":"/storage/games/tapeshelf","advice":["slower_than_drive","cannot_freeze","has_backups"]}`
	if err != nil || string(got) != want {
		t.Errorf("got  %s, %v\nwant %s", got, err, want)
	}
	got, err = json.Marshal(toTreeNode(storage.Node{Name: "home", Path: "/storage/home", Facts: storage.Facts{
		Totals: &storage.Totals{Bytes: 1.4e12, Files: 0}, Collection: "a", CollectionsInside: []string{"b"}}}))
	want = `{"name":"home","path":"/storage/home","size_bytes":1400000000000,"files":0,"collection":"a","collections_inside":["b"]}`
	if err != nil || string(got) != want {
		t.Errorf("got  %s, %v\nwant %s", got, err, want)
	}
}
