package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// github plays the API of GitHub and the registry.
type github struct {
	visibility string // empty: the API refuses
	anonymous  int    // what the registry answers without a login
	versions   []version
	deleted    []int64
}

func (g *github) start(t *testing.T, out io.Writer) *pack {
	const path = "/orgs/some-org/packages/container/some-image"
	mux := http.NewServeMux()
	api := func(pattern string, answer func(w http.ResponseWriter, r *http.Request)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer secret" || g.visibility == "" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			answer(w, r)
		})
	}
	api("GET "+path, func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"visibility":%q}`, g.visibility)
	})
	api("GET "+path+"/versions", func(w http.ResponseWriter, r *http.Request) {
		size, _ := strconv.Atoi(r.FormValue("per_page"))
		page, _ := strconv.Atoi(r.FormValue("page"))
		from := min((page-1)*size, len(g.versions))
		_ = json.NewEncoder(w).Encode(g.versions[from:min(from+size, len(g.versions))])
	})
	api("DELETE "+path+"/versions/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		g.deleted = append(g.deleted, id)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /token", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.FormValue("scope") != "repository:some-org/some-image:pull" {
			t.Errorf("the request without a login has the scope %q and a login %q", r.FormValue("scope"), r.Header.Get("Authorization"))
		}
		w.WriteHeader(g.anonymous)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return &pack{org: "some-org", name: "some-image", token: "secret", api: server.URL, registry: server.URL, out: out}
}

func tagged(id int64, age time.Duration, tags ...string) version {
	v := version{ID: id, CreatedAt: now.Add(-age)}
	v.Metadata.Container.Tags = tags
	return v
}

var now = time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)

// Not parallel: it changes retryAfter.
func TestPrivate(t *testing.T) {
	defer func(d time.Duration) { retryAfter = d }(retryAfter)
	retryAfter = 0
	for _, tt := range []struct {
		name       string
		visibility string
		anonymous  int
		want       string // in the error; empty: the package is private
		deleted    []int64
	}{
		{"private", "private", 403, "", nil},
		{"private, with the other answer", "private", 401, "", nil},
		{"public", "public", 200, "ANYBODY", []int64{2, 3}},
		{"public, only GitHub says so", "public", 403, "ANYBODY", []int64{2, 3}},
		{"public, only the registry says so", "private", 200, "ANYBODY", []int64{2, 3}},
		{"for the whole enterprise", "internal", 403, "ANYBODY", []int64{2, 3}},
		{"no package, or no right to see it", "", 403, "not certain", nil},
		{"the registry is broken", "private", 500, "not certain", nil},
		{"the registry has no such page", "private", 404, "not certain", nil},
	} {
		g := &github{visibility: tt.visibility, anonymous: tt.anonymous,
			versions: []version{tagged(1, 0, "older"), tagged(2, 0, "ltfs-cache"), tagged(3, 0, "new", "main"), tagged(4, 0)}}
		p := g.start(t, t.Output())
		err := p.private(t.Context(), []string{"new", "ltfs-cache"})
		if (err == nil) != (tt.want == "") || err != nil && !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want %q", tt.name, err, tt.want)
		}
		if !slices.Equal(g.deleted, tt.deleted) {
			t.Errorf("%s: deleted %v, want %v", tt.name, g.deleted, tt.deleted)
		}
		// Before the push, there is nothing to delete.
		g.deleted = nil
		if again := p.private(t.Context(), nil); (again == nil) != (err == nil) || g.deleted != nil {
			t.Errorf("%s: before a push: %v, deleted %v", tt.name, again, g.deleted)
		}
	}
}

func TestPrune(t *testing.T) {
	t.Parallel()
	const day = 24 * time.Hour
	g := &github{visibility: "private", versions: []version{
		tagged(1, 300*day, "v1.0.0", "aaa"),
		tagged(2, 300*day, "main"),
		tagged(3, 300*day, "ltfs-cache"),
		tagged(4, 300*day, "vaguely"),
		tagged(5, 61*day, "bbb"),
		tagged(6, 61*day),
		tagged(7, 59*day, "ccc"),
	}}
	// These are new and come first, so the others are on the second page of the answer.
	var recent []version
	for i := range int64(120) {
		recent = append(recent, tagged(100+i, day, fmt.Sprint("new", i)))
	}
	g.versions = append(recent, g.versions...)
	p := g.start(t, t.Output())
	if err := p.prune(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	slices.Sort(g.deleted)
	if want := []int64{4, 5, 6}; !slices.Equal(g.deleted, want) {
		t.Errorf("deleted %v, want %v", g.deleted, want)
	}

	// Nothing was pushed for a long time: the newest stay.
	var quiet []version
	for i := range int64(keepNewest + 1) {
		quiet = append(quiet, tagged(i, time.Duration(100+i)*day, fmt.Sprint("t", i)))
	}
	if got := old(quiet, now); len(got) != 1 || got[0].ID != keepNewest {
		t.Errorf("of %d old versions, %v would go", len(quiet), got)
	}

	g.visibility = ""
	if err := p.prune(t.Context(), now); err == nil {
		t.Error("prune without the right to do it passes")
	}
}

func TestArguments(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{nil, {"private"}, {"prune", "ghcr.io/a/b", "tag"}, {"private", "docker.io/a/b"}, {"private", "ghcr.io/a"}} {
		if err := run(t.Context(), args, "secret", io.Discard); err == nil {
			t.Errorf("%q is accepted", args)
		}
	}
	if err := run(t.Context(), []string{"prune", "ghcr.io/a/b"}, "", io.Discard); err == nil || !strings.Contains(err.Error(), "GITHUB_TOKEN") {
		t.Errorf("without a token: %v", err)
	}
}
