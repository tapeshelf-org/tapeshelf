package scan

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
)

// The patterns of names that are always left out; docs/product.md, "Names that are always
// left out", has the rules. The Layout knows them: a folder that a pattern matches belongs
// to no collection, so the walk lists it like any other such folder and records nothing. A
// file that one matches is taken out of the entries of its folder before anything else
// looks at them. What the catalog has of either, from before the pattern, goes to
// Config.LeaveOut after the walk.

// LeftOut is what one pattern has left out in a scan.
type LeftOut struct {
	Pattern string `json:"pattern"`
	catalog.Amount
}

// Counted is what the patterns left out at the last scan that ended complete or
// incomplete, which is the last one that saw everything that it could.
type Counted struct {
	At       time.Time // when that scan began
	Patterns []LeftOut // in the order that the list had then, also with nothing
}

// counts says whether a scan that ended so has counted for Counted.
func counts(report Report) bool {
	return (report.Result == Complete || report.Result == Incomplete) && report.LeftOut != nil
}

// leaving is what the catalog of a collection has, and the patterns leave out now.
type leaving struct {
	folders []string // as the catalog has them
	files   []int64
}

// withoutLeftOut counts what the patterns leave out in a folder that was listed, and
// returns its entries without the files that they leave out. found is what the folder has.
// In a folder that a pattern leaves out, everything counts for that pattern, and in one
// that is left out on purpose, nothing does.
func (w *walker) withoutLeftOut(path string, entries []storage.Entry, found catalog.Amount) []storage.Entry {
	if w.layout.LeftOut(path) {
		if pattern := w.layout.LeftOutBy(path); pattern != "" && !w.layout.Excluded(path) {
			w.countLeftOut(pattern, found)
		}
		return entries
	}
	excluded := w.layout.Excluded(path)
	return slices.DeleteFunc(entries, func(e storage.Entry) bool {
		if e.Type != storage.File {
			return false
		}
		pattern := w.layout.FileLeftOut(e.Name)
		if pattern != "" && !excluded {
			w.countLeftOut(pattern, catalog.Amount{Files: 1, Bytes: e.Size})
		}
		return pattern != ""
	})
}

func (r *run) countLeftOut(pattern string, a catalog.Amount) {
	if a.Files == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	sum := r.leftOut[pattern]
	if sum == nil {
		sum = &catalog.Amount{}
		r.leftOut[pattern] = sum
	}
	sum.Add(a)
}

// leaveFolder and leaveFile note what the catalog has of a collection, and a pattern leaves
// out now.
func (r *run) leaveFolder(collection int64, path string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.leavingOf(collection).folders = append(r.leavingOf(collection).folders, path)
}

func (r *run) leaveFile(collection, id int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.leavingOf(collection).files = append(r.leavingOf(collection).files, id)
}

// leavingOf needs r.mu.
func (r *run) leavingOf(collection int64) *leaving {
	l := r.leaving[collection]
	if l == nil {
		l = &leaving{}
		r.leaving[collection] = l
	}
	return l
}

// leaveOut takes out of the collections what the walk has noted, in transactions of a
// batch each. Where a job writes, it stays as it is until the next scan.
func (r *run) leaveOut(ctx context.Context) error {
	if r.LeaveOut == nil {
		return nil
	}
	for _, collection := range slices.Sorted(maps.Keys(r.leaving)) {
		l := r.leaving[collection]
		folders := l.folders
		for files := range chunks(l.files, batchSize) {
			done, err := r.LeaveOut(ctx, collection, folders, files)
			if err != nil {
				return err
			}
			if !done {
				r.Log.InfoContext(ctx, "a job writes the collection, so what the patterns of names leave out stays in it until the next scan", "collection", collection)
				break
			}
			folders = nil
		}
	}
	return nil
}

// chunks is slices.Chunk that also has one empty chunk for no values.
func chunks(values []int64, n int) func(yield func([]int64) bool) {
	return func(yield func([]int64) bool) {
		if len(values) == 0 {
			yield(nil)
			return
		}
		for part := range slices.Chunk(values, n) {
			if !yield(part) {
				return
			}
		}
	}
}

// leftOutReport has every pattern of the scan, in its order.
func (r *run) leftOutReport() []LeftOut {
	r.mu.Lock()
	defer r.mu.Unlock()
	report := []LeftOut{}
	for _, pattern := range r.layout.Patterns() {
		one := LeftOut{Pattern: pattern}
		if a := r.leftOut[pattern]; a != nil {
			one.Amount = *a
		}
		report = append(report, one)
	}
	return report
}

func countFiles(entries []storage.Entry) (n int64) {
	for _, e := range entries {
		if e.Type == storage.File {
			n++
		}
	}
	return n
}
