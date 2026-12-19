package scsi

import (
	"bytes"
	"path/filepath"
	"reflect"
	"testing"
)

func fixture(t testing.TB, name string) Exchange {
	t.Helper()
	x, err := ReadExchange(filepath.Join("testdata", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func (x Exchange) response() Response {
	return Response{Data: x.Data, Status: x.Status, Host: x.Host, Driver: x.Driver, Sense: x.Sense}
}

// replay answers with fixtures in their order and requires the commands that
// the fixtures were recorded with.
type replay struct {
	t     testing.TB
	queue []Exchange
}

func replayed(t testing.TB, names ...string) *Device {
	r := &replay{t: t}
	for _, n := range names {
		r.queue = append(r.queue, fixture(t, n))
	}
	t.Cleanup(func() {
		if len(r.queue) > 0 && !t.Failed() {
			t.Errorf("%d expected commands were not sent, next: %s", len(r.queue), r.queue[0].Command)
		}
	})
	return New(r)
}

func (r *replay) Do(req Request) (Response, error) {
	r.t.Helper()
	if len(r.queue) == 0 {
		r.t.Fatalf("unexpected command % X", req.CDB)
	}
	x := r.queue[0]
	r.queue = r.queue[1:]
	if !bytes.Equal(req.CDB, x.CDB) || req.In != x.In || !bytes.Equal(req.Out, x.Out) {
		r.t.Errorf("sent % X (%d in, %d out), want % X (%d in, %d out)",
			req.CDB, req.In, len(req.Out), []byte(x.CDB), x.In, len(x.Out))
	}
	return x.response(), nil
}

func (r *replay) Close() error { return nil }

// answer is a transport that gives the same answer to every command and keeps
// the commands.
type answer struct {
	Response
	err  error
	sent []Request
}

func (a *answer) Do(r Request) (Response, error) {
	a.sent = append(a.sent, r)
	return a.Response, a.err
}

func (a *answer) Close() error { return nil }

// Recorded data comes from real drives and tapes, some of them the owner's.
func TestFixturesAreRedacted(t *testing.T) {
	files, err := filepath.Glob("testdata/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no fixtures: %v", err)
	}
	for _, f := range files {
		x, err := ReadExchange(f)
		if err != nil {
			t.Error(err)
			continue
		}
		if x.Source == "" {
			t.Errorf("%s: source is empty; say where the data comes from", f)
		}
		if !x.Synthetic && !reflect.DeepEqual(Redact(x), x) {
			t.Errorf("%s contains data that identifies a drive or a tape; run go run ./tools/scsiredact", f)
		}
	}
}
