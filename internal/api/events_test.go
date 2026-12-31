package api

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/access/accesstest"
	"github.com/tapeshelf-org/tapeshelf/internal/app/simulator"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
)

func TestProgressEvents(t *testing.T) {
	t.Parallel()
	withWorkshop(t, testKinds(), func(t *testing.T, w *workshop) {
		stream := w.listen(fmt.Sprint(w.bus.LastID()))
		defer stream.close()
		if e := stream.next(); e.name != "heartbeat" || e.id != fmt.Sprint(w.bus.LastID()) || e.data != "{}" {
			t.Errorf("the stream begins with %+v", e)
		}
		id := w.job("POST", jobsURL, writeJob).ID

		// The job reports its progress ten times a second.
		start := time.Now()
		var last event
		for n := 0; n < 60; {
			e := stream.next()
			if e.name != "job.progress" {
				continue
			}
			n++
			// The stream reads the job for each event, and SQLite may sleep for some milliseconds
			// when many read at once, so one event can be late and the next is not. One report too
			// early would be 100 ms. internal/events tests the second itself.
			if gap := e.at.Sub(last.at); n > 1 && gap < time.Second-50*time.Millisecond {
				t.Errorf("two progress events came within %v", gap)
			}
			j := e.job(t)
			if j.ID != id || j.State != "running" || j.Progress.DoneBytes < int64(10*(n-1)) {
				t.Errorf("event %d after %v has the job %+v with %+v", n, time.Since(start), j, j.Progress)
			}
			last = e
		}
		if took := time.Since(start); took > 65*time.Second {
			t.Errorf("60 progress events took %v", took)
		}

		// Somebody who was away for ten seconds gets only what is later, and the job
		// once.
		stream.close()
		time.Sleep(10 * time.Second)
		w.job("POST", jobURL(id, "/pause"), "")
		time.Sleep(time.Second)
		jobtest.Settle()
		again := w.listen(last.id)
		defer again.close()
		if e := again.next(); e.name != "heartbeat" || e.id != last.id {
			t.Errorf("the stream continues with %+v, want a heartbeat with the id %s", e, last.id)
		}
		var names []string
		for e := again.next(); e.name != "heartbeat"; e = again.next() {
			names = append(names, e.name)
			if e.id <= last.id { // all have the same length
				t.Errorf("after %s, the stream has %+v", last.id, e)
			}
			if e.name == "job.updated" && e.job(t).State != "paused" {
				t.Errorf("the job is %s, want it as it is now", e.job(t).State)
			}
		}
		slices.Sort(names)
		if want := []string{"drive.updated", "job.updated"}; !slices.Equal(names, want) {
			t.Errorf("the stream has caught up with %q, want %q", names, want)
		}
	})
}

func TestQueueAndDriveEvents(t *testing.T) {
	t.Parallel()
	withWorkshop(t, testKinds(), func(t *testing.T, w *workshop) {
		w.job("POST", jobsURL, copyJob)
		w.job("POST", jobsURL, writeJob)
		w.job("POST", jobsURL, writeJob)
		time.Sleep(time.Second)
		jobtest.Settle()
		stream := w.listen(fmt.Sprint(w.bus.LastID()))
		defer stream.close()

		w.job("POST", jobURL(3, "/move"), `{"to":"up"}`)
		if e := stream.until("queue.changed"); e.data != "[1,3,2]" {
			t.Errorf("after a move, the queue is %s", e.data)
		}
		w.call("DELETE", jobURL(3, ""), "")
		if e := stream.until("queue.changed"); e.data != "[1,2]" {
			t.Errorf("without job 3, the queue is %s", e.data)
		}
		w.job("POST", jobURL(1, "/cancel"), "")
		w.job("POST", jobURL(2, "/cancel"), "")
		for stream.until("queue.changed").data != "[]" {
		}

		w.insertBlank()
		for !strings.Contains(stream.until("drive.updated").data, `"blank":true`) {
		}
		w.must(w.sim.FailDrive(simulator.FaultPowerOff, 0))
		for !strings.Contains(stream.until("drive.updated").data, `"state":"gone"`) {
		}
	})
}

func TestCollectionEvents(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		stream := w.listen(fmt.Sprint(w.bus.LastID()))
		defer stream.close()
		const one = "/api/v1/collections/games"
		created := w.call("POST", "/api/v1/collections", `{"name":"Games","kind":"archive"}`).Body.String()
		if e := stream.until("collection.updated"); e.data != created {
			t.Errorf("the event of a new collection is %s, want %s", e.data, created)
		}
		w.call("POST", one+"/folders", fmt.Sprintf(`{"path":%q}`, w.storage+"/games"))
		if e := stream.until("collection.updated"); `[`+e.data+`]` != w.call("GET", "/api/v1/collections", "").Body.String() || !strings.Contains(e.data, "/games") {
			t.Errorf("the event of a new folder is %s", e.data)
		}
		w.call("DELETE", one, "")
		jobtest.Settle()
		w.bus.Publish(events.QueueChanged{})
		if e := stream.next(); e.name != "queue.changed" {
			t.Errorf("a deleted collection sends %+v", e)
		}
	})
}

// TestSettingsEvents has no event for a request that changes nothing, and tells only an
// administrator of the tokens, with their scopes and without a secret.
func TestSettingsEvents(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		const tokens = "/api/v1/tokens"
		for _, scope := range []access.Scope{access.Admin, access.Manage} {
			w.caller = withScope(scope)
			stream := w.listen(fmt.Sprint(w.bus.LastID()))
			defer stream.close()
			stream.until("heartbeat")
			w.caller = withScope(access.Admin)

			version, _ := w.client.settings("GET", "")
			w.client.settings("PATCH", fmt.Sprintf(`{"version":%d}`, version))
			version, _ = w.client.settings("PATCH", fmt.Sprintf(`{"version":%d,"writing":{"staging_gb":%d},"notify":{"ntfy_url":"https://ntfy.example.org/ts-7f3a"}}`, version, 200+version))
			// The stream shows the settings as GET does to the same caller: the topic of
			// ntfy only to whoever may change them.
			w.caller = withScope(scope)
			shown := w.call("GET", settingsURL, "").Body.String()
			w.caller = withScope(access.Admin)
			if e := stream.next(); e.name != "settings.updated" || !strings.Contains(e.data, fmt.Sprintf(`"version":%d`, version)) || e.data != shown ||
				strings.Contains(e.data, "ts-7f3a") != (scope == access.Admin) {
				t.Errorf("%s: after a change, the event is %+v", scope, e)
			}

			rec := w.call("POST", tokens, `{"name":"dashboard","scopes":["read"]}`)
			var made NewToken
			w.must(json.Unmarshal(rec.Body.Bytes(), &made))
			jobtest.Settle()
			w.bus.Publish(events.QueueChanged{})
			e := stream.next()
			if scope == access.Admin {
				if e.name != "tokens.changed" || e.data != w.call("GET", tokens, "").Body.String() || strings.Contains(e.data, made.Secret) {
					t.Errorf("after a new token, the event is %+v", e)
				}
				e = stream.next()
			}
			if e.name != "queue.changed" {
				t.Errorf("%s: after a new token, the stream has %+v", scope, e)
			}

			w.call("DELETE", tokens+"/"+made.ID, "")
			jobtest.Settle()
			w.call("DELETE", tokens+"/"+made.ID, "") // it is gone already
			w.bus.Publish(events.QueueChanged{})
			if e = stream.next(); scope == access.Admin {
				if e.name != "tokens.changed" || e.data != "[]" {
					t.Errorf("after a token was revoked, the event is %+v", e)
				}
				e = stream.next()
			}
			if e.name != "queue.changed" {
				t.Errorf("%s: after that, the stream has %+v", scope, e)
			}
			stream.close()
		}
	})
}

// TestEventsWithoutAResource has events about something that was removed before
// they were sent, and about something that the API does not have yet.
func TestEventsWithoutAResource(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		stream := w.listen(fmt.Sprint(w.bus.LastID()))
		defer stream.close()
		stream.next()
		for _, e := range []events.Event{events.JobUpdated{Job: 99}, events.JobProgress{Job: 98}, events.DriveUpdated{Drive: "HU9"}, events.CollectionUpdated{Collection: "x"}, events.TapeUpdated{Tape: "T099"}} {
			w.bus.Publish(e)
		}
		jobtest.Settle()
		w.bus.Publish(events.QueueChanged{})
		if e := stream.next(); e.name != "queue.changed" || e.id != fmt.Sprint(w.bus.LastID()) {
			t.Errorf("the next event is %+v, want queue.changed", e)
		}
		if w.log.Len() > 0 {
			t.Errorf("the log has %s", w.log)
		}
	})
}

// A client must not believe that it is up to date when tapeshelf could not load
// what has changed.
func TestEventsWhenTheCatalogFails(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.stop() // nothing else shall use the catalog
		time.Sleep(time.Minute)
		stream := w.listen(fmt.Sprint(w.bus.LastID()))
		defer stream.close()
		w.must(w.store.Close())
		w.bus.Publish(events.QueueChanged{})
		if e := stream.until("stale"); e.id != "" {
			t.Errorf("%+v has an id, so a client that connects again would not get it", e)
		}
		if !strings.Contains(w.log.String(), "event=queue.changed") {
			t.Errorf("the log has no reason: %s", w.log)
		}
	})
}

func TestEventsNeedAValidToken(t *testing.T) {
	t.Parallel()
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		token, _, err := w.app.CreateToken(t.Context(), "nas-cron", []string{"read"})
		w.must(err)
		w.caller = access.Caller{Name: token.Name, Via: access.ViaToken, Scope: access.Read, Token: token.ID}
		stream := w.listen("1")
		defer stream.close()
		if e := stream.next(); e.name != "stale" {
			t.Errorf("after an unknown id, the stream begins with %+v", e)
		}
		stream.until("heartbeat")
		w.must(w.app.RevokeToken(t.Context(), token.ID))
		for e := stream.next(); e.name != "end"; e = stream.next() {
			if e.name == "heartbeat" {
				t.Error("the stream goes on after the token was revoked")
			}
		}
	})
}

func TestCombine(t *testing.T) {
	t.Parallel()
	var waiting []events.Message
	for i, e := range []events.Event{
		events.JobProgress{Job: 1}, events.JobProgress{Job: 2}, events.QueueChanged{}, events.JobUpdated{Job: 1}, events.DriveUpdated{Drive: "HU1"},
		events.QueueChanged{}, events.JobProgress{Job: 1}, events.JobProgress{Job: 2}, events.JobUpdated{Job: 3}, events.JobUpdated{Job: 3}, events.DriveUpdated{Drive: "HU2"},
	} {
		waiting = append(waiting, events.Message{ID: uint64(i + 1), Event: e})
	}
	got := fmt.Sprintf("%#v", combine(waiting))
	want := fmt.Sprintf("%#v", []events.Message{
		{ID: 5, Event: events.DriveUpdated{Drive: "HU1"}}, {ID: 6, Event: events.QueueChanged{}}, {ID: 7, Event: events.JobUpdated{Job: 1}},
		{ID: 8, Event: events.JobProgress{Job: 2}}, {ID: 10, Event: events.JobUpdated{Job: 3}}, {ID: 11, Event: events.DriveUpdated{Drive: "HU2"}},
	})
	if got != want {
		t.Errorf("combine returns\n%s, want\n%s", got, want)
	}
}

// TestEveryEventHasAResource compares the table in docs/api.md with resource. When a
// resource gets into the API, remove its events from later and add them to resource.
// All resources in the table need the scope read, like the stream, except the tokens.
func TestEveryEventHasAResource(t *testing.T) {
	t.Parallel()
	later := map[events.Event]bool{}
	now := []events.Event{events.SetupUpdated{}, events.BufferUpdated{}, events.JobUpdated{}, events.JobProgress{}, events.QueueChanged{}, events.DriveUpdated{}, events.CollectionUpdated{}, events.SnapshotTaken{}, events.SummaryUpdated{}, events.ScanProgress{}, events.ScanDone{}, events.PreviewsProgress{}, events.CatalogBackedUp{}, events.TapeUpdated{}, events.TripUpdated{}, events.PlacesChanged{}, events.BlankTapesChanged{}, events.LabelLayoutUpdated{Kind: "case"}, events.ProblemOpened{}, events.ProblemResolved{}, events.SettingsUpdated{}, events.TokensChanged{}}

	documented := documentedEvents(t)
	if len(documented) != len(later)+len(now) {
		t.Errorf("docs/api.md has the events %q, but this test knows %d", documented, len(later)+len(now))
	}
	withWorkshop(t, nil, func(t *testing.T, w *workshop) {
		w.useCatalog(w.store, w.bus, t.TempDir())
		owner := access.With(t.Context(), accesstest.Owner)
		for e := range later {
			if r, err := w.api.resource(owner, e); r != nil || err != nil || !slices.Contains(documented, e.Name()) {
				t.Errorf("%s has the resource %v, %v", e.Name(), r, err)
			}
		}
		for _, e := range now {
			if r, err := w.api.resource(owner, e); r == nil && err == nil || !slices.Contains(documented, e.Name()) {
				t.Errorf("%s has no resource", e.Name())
			}
		}
	})
}

func documentedEvents(t *testing.T) []string {
	document, err := os.ReadFile("../../docs/api.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, _ := strings.Cut(string(document), "\n### Event stream\n")
	section, _, _ = strings.Cut(section, "\n## ")
	var names []string
	for line := range strings.Lines(section) {
		if strings.HasPrefix(line, "| `") {
			for _, name := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(strings.Split(line, "|")[1], -1) {
				names = append(names, name[1])
			}
		}
	}
	return names
}
