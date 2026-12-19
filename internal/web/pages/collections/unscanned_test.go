package collections

import (
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
)

// A folder that was added after the last scan is missing in all numbers, which must not look
// as if it were empty.
func TestUnscanned(t *testing.T) {
	size := int64(0)
	one := func(name string, folders ...collection.Folder) collection.Collection {
		return collection.Collection{Name: name, State: collection.Active, Folders: folders}
	}
	scanned, missing := collection.Folder{Size: &size}, collection.Folder{}
	stopped := one("Old", missing)
	stopped.State = collection.Stopped
	for _, tt := range []struct {
		name   string
		all    []collection.Collection
		state  scan.State
		want   string
		button bool
	}{
		{"nothing", nil, scan.Idle, "", false},
		{"all scanned", []collection.Collection{one("A", scanned), one("B")}, scan.Idle, "", false},
		{"a stopped one and the cloud", []collection.Collection{stopped, one("C", collection.Folder{MountKind: storage.Cloud})}, scan.Idle, "", false},
		{"one of two folders", []collection.Collection{one("A", scanned, missing), one("B", scanned)}, scan.Idle, "No scan has gone through all folders of A yet", true},
		{"a scan runs", []collection.Collection{one("A", missing)}, scan.Walking, "A scan goes through the folders of A now", false},
		{"many", []collection.Collection{one("A", missing), one("B", missing), one("C", missing), one("D", missing), one("E", missing)}, scan.Idle, "of A, B, C, D and 1 other yet", true},
	} {
		got := NewUnscanned(tt.all, scan.Status{State: tt.state}, "x")
		if !strings.HasPrefix(got.Text, tt.want) && !strings.Contains(got.Text, tt.want) || (got.Text == "") != (tt.want == "") || (got.Scan != nil) != tt.button {
			t.Errorf("%s: %+v, want %q", tt.name, got, tt.want)
		}
	}
}
