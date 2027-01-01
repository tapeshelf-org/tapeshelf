package scan

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
)

// OnlyOn counts the files on a tape that exist nowhere else for certain; see catalog.Tx.OnlyOn. root is the storage
// folder. With 100,000 files on the tape, it took less than half a second on a busy Mac, and about two seconds if all of
// them were in doubt.
func OnlyOn(ctx context.Context, c *catalog.Catalog, root string, tape int64) (catalog.OnlyOn, error) {
	d, err := DoubtsOf(ctx, c, root)
	if err != nil {
		return catalog.OnlyOn{}, err
	}
	return c.OnlyOn(ctx, tape, d)
}

// DoubtsOf returns what nobody knows about the NAS since the last scan. root is the storage folder. It reads what the
// scans have stored, so it needs no Scanner.
//
// A scan that has not ended yet says nothing, so the one before it counts. After a restart, the scan that was
// interrupted is repeated at once, and then the same is true. Only if that has not ended either does nobody know
// when a scan will.
func DoubtsOf(ctx context.Context, c *catalog.Catalog, root string) (catalog.Doubts, error) {
	scans, err := c.LastScans(ctx, 2)
	if err != nil {
		return catalog.Doubts{}, err
	}
	if len(scans) > 0 && scans[0].FinishedAt == nil {
		scans = scans[1:]
	}
	everything := catalog.Doubts{Everything: true}
	if len(scans) == 0 || scans[0].FinishedAt == nil {
		return everything, nil
	}
	if scans[0].Result == "" { // from before scans had a report
		return catalog.Doubts{}, nil
	}
	var last Report
	if err := json.Unmarshal([]byte(scans[0].Result), &last); err != nil {
		return catalog.Doubts{}, fmt.Errorf("scan %d: %w", scans[0].ID, err)
	}
	// Nobody has the paths of the problems that are too many for the list.
	if last.Result != Complete && last.Result != Incomplete || last.MoreProblems > 0 {
		return everything, nil
	}
	var d catalog.Doubts
	for _, p := range last.Problems {
		path, below := strings.CutPrefix(p.Path+"/", strings.TrimSuffix(root, "/")+"/")
		if !below {
			return everything, nil // another folder was the storage folder then
		}
		d.Paths = append(d.Paths, strings.TrimSuffix(path, "/"))
	}
	return d, nil
}
