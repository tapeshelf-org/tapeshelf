package files

import (
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
)

// The details of a file show the owner as numbers with the mode, and the whole sha256 (the
// decision of the owner of 2026-12-21): the container does not know the names of the users of
// the NAS, and the whole hash can be compared with what sha256sum says.
func TestTheDetailsOfAFile(t *testing.T) {
	t.Parallel()
	var sum catalog.SHA256
	for i := range sum {
		sum[i] = byte(i * 7)
	}
	now := time.Date(2026, 12, 18, 21, 0, 0, 0, time.UTC)
	f := collection.File{Path: "/storage/games/one.iso"}
	f.Size, f.ModTime, f.SHA256 = 1000, now.Add(-time.Hour), &sum
	f.Owner = &filemeta.Owner{UID: 1000, GID: 100, Mode: 0o644}
	vm := newOne(oneData{file: f, collection: collection.Collection{Kind: collection.Archive}}, now)

	facts := map[string]FactVM{}
	for _, fact := range vm.Facts {
		facts[fact.Label] = fact
	}
	if owner := facts[copy.FilesOwner]; owner.Text != "1000:100 0644" || !owner.Code {
		t.Errorf("the owner is %+v, want the numbers and the mode", owner)
	}
	if hash := facts[copy.FilesHash]; hash.Text != sum.String() || len(hash.Text) != 64 || strings.Contains(hash.Text, "…") || !hash.Code {
		t.Errorf("the sha256 is %+v, want all of %s", hash, sum)
	}
}
