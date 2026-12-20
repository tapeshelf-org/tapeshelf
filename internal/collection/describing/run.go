package describing

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash/maphash"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
)

const (
	// spare is how much stays free on the disk with the catalog, besides room for a copy of
	// the catalog, which a backup needs. docs/install.md has the number.
	spare = 2_000_000_000
	// checkEvery is how much is written before somebody looks again.
	checkEvery = 16 << 20
	// growth is how much larger the catalog becomes for each byte of the entries: the rows
	// are there once more until the old ones are gone, and its log has them as well.
	growth = 3
	// atOnce is how many entries are in memory.
	atOnce = 500
	// maxProblems is how many of them are stored with their text.
	maxProblems = 100
)

// ownError is an error that is not the fault of the exporter. Its text is for the log.
type ownError struct{ cause error }

func (e *ownError) Error() string { return e.cause.Error() }
func (e *ownError) Unwrap() error { return e.cause }

func own(err error) error {
	if err == nil {
		return nil
	}
	return &ownError{err}
}

// noRoom is for the user.
type noRoom struct{ free, floor int64 }

func (e *noRoom) Error() string {
	return fmt.Sprintf("the disk with the catalog has only %s free, and %s have to stay free for the catalog itself", gigabytes(e.free), gigabytes(e.floor))
}

func gigabytes(n int64) string { return fmt.Sprintf("%.1f GB", float64(max(n, 0))/1e9) }

var errSlowToStore = fmt.Errorf("storing the answer took more than %s", minutes(storeTime))

// ask does a run from the beginning to the end. The caller has registered it.
func (s *Service) ask(ctx context.Context, r *run) Result {
	before, err := s.Catalog.Summary(ctx, r.c.Row)
	b := &bundle{}
	if err == nil {
		// From the beginning of the run on, whatever else it has to wait for.
		reading, cancel := context.WithDeadlineCause(ctx, r.since.Add(r.settings.Time()), tooLong{r.settings.Time()})
		err = s.read(ctx, reading, r, b)
		cancel()
	} else {
		err = own(err)
	}
	if err == nil {
		var now *catalog.Summary
		if now, err = s.Catalog.Summary(ctx, r.c.Row); err == nil {
			return Result{true, whoIs(r.c, now), "", good(now)}
		}
		err = own(err)
	}
	who := whoIs(r.c, before)
	if b.header != nil {
		who = "the exporter " + b.header.Exporter.Name
	}
	if b.header != nil && errors.As(err, new(tooLong)) {
		err = fmt.Errorf("it was %w", err)
	}
	result := Result{true, who, s.explain(r.c, who, err), good(before)}
	if ctx.Err() != nil || errors.Is(err, errChanged) {
		return result // nobody needs to know
	}
	s.Log.Info("the exporter of a collection has given no summary", "collection", r.c.ID, "why", result.Failure)
	failure := catalog.SummaryFailure{At: time.Now(), Reason: r.reason, Took: time.Since(r.since), Message: result.Failure}
	if err := s.Catalog.SummaryFailed(ctx, r.c.Row, failure, r.unchanged); err != nil && !errors.Is(err, errChanged) && ctx.Err() == nil {
		s.Log.Error("store that an exporter has failed", "collection", r.c.ID, "error", err)
	}
	return result
}

// unchanged refuses to store something after somebody has changed the exporter, or deleted
// the collection.
func (r *run) unchanged(tx catalog.Tx) error {
	now, err := collection.ExporterIn(tx, r.c.Row)
	if err != nil {
		return err
	}
	if now == nil || *now != r.settings {
		return errChanged
	}
	return nil
}

// good returns the last good summary, or nil if there was none.
func good(s *catalog.Summary) *catalog.Summary {
	if s == nil || s.Run == 0 {
		return nil
	}
	return s
}

// whoIs names the exporter: as it has called itself, if that was the one at this address.
func whoIs(c collection.Described, last *catalog.Summary) string {
	if last != nil && last.Exporter.Name != "" && last.Address == c.Exporter.Address {
		return "the exporter " + last.Exporter.Name
	}
	return "the exporter at " + c.Exporter.Address
}

// explain makes a sentence for the user from the error of a run, and writes into the log
// what the sentence does not say.
func (s *Service) explain(c collection.Described, who string, err error) string {
	var (
		late   tooLong
		ours   *ownError
		little *noRoom
	)
	why := err.Error()
	switch {
	case errors.As(err, &late) && err == error(late):
		return fmt.Sprintf("No answer from %s after %s.", who, minutes(late.limit))
	case errors.As(err, &little):
		why = little.Error()
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		why = "the disk with the catalog is full"
	case errors.Is(err, errSlowToStore), errors.Is(err, errChanged):
	case errors.Is(err, context.Canceled):
		why = errStopping.Error()
	case errors.As(err, &ours):
		s.Log.Error("store the answer of an exporter", "collection", c.ID, "error", err)
		why = "tapeshelf could not store its answer, and its log says why"
	}
	return sentence(fmt.Sprintf("no summary from %s: %s", who, why))
}

// sentence makes one from the text of an error.
func sentence(text string) string {
	_, n := utf8.DecodeRuneInString(text)
	text = strings.ToUpper(text[:n]) + text[n:]
	if strings.HasSuffix(text, ".") || strings.HasSuffix(text, "…") {
		return text
	}
	return text + "."
}

// read asks the exporter until the end of reading, and stores the answer until that of ctx.
func (s *Service) read(ctx, reading context.Context, r *run, b *bundle) (err error) {
	unlock, err := s.lock(reading, r.c.ID)
	if err != nil {
		return err
	}
	defer unlock()
	last, err := s.tidy(ctx, r.c)
	if err != nil {
		return own(err)
	}
	stored, err := s.Catalog.NewSummaryRun(ctx, r.c.Row)
	if err != nil {
		return own(err)
	}
	size, err := s.Size(ctx)
	if err != nil {
		return own(err)
	}
	folder := s.folder(r.c.ID)
	b.folder = folder.run(strconv.FormatInt(stored.Run, 10))
	b.disk = disk{free: s.Free, path: s.Folder, floor: spare + size}
	if err := os.MkdirAll(filepath.Join(b.folder, picturesFolder), 0o700); err != nil {
		return own(err)
	}
	defer func() {
		if err == nil {
			return
		}
		// If this does not work, the next run or the next start does it.
		tidying, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if _, err := s.tidy(tidying, r.c); err != nil {
			s.Log.Error("delete what is left of a failed summary", "collection", r.c.ID, "error", err)
		}
	}()
	if err := b.disk.check(0); err != nil {
		return err
	}
	items, err := s.items(reading, r.c)
	if err != nil {
		return cmp.Or(context.Cause(reading), own(err))
	}
	exporter, err := s.at(r.settings.Address)
	if err != nil {
		return err
	}
	if err := b.ask(reading, exporter, r, items); err != nil {
		return err
	}

	storing, cancel := context.WithTimeoutCause(ctx, storeTime, errSlowToStore)
	defer cancel()
	if err := s.store(storing, r, b, stored, last, items); err != nil {
		if errors.Is(err, errChanged) {
			return err
		}
		return cmp.Or(context.Cause(storing), own(err))
	}
	if _, err := s.tidy(ctx, r.c); err != nil {
		// The new one counts already.
		s.Log.Error("delete the summary before the last one", "collection", r.c.ID, "error", err)
	}
	return nil
}

// items returns the items of a collection that are on the NAS.
func (s *Service) items(ctx context.Context, c collection.Described) (items []summary.Item, err error) {
	err = s.Catalog.PresentItems(ctx, c.Row, func(i catalog.PresentItem) error {
		items = append(items, summary.Item{Path: i.Path, Size: i.Bytes, Modified: i.Changed.UTC().Truncate(time.Second)})
		return nil
	})
	return items, err
}

// disk keeps room for the catalog, however much an exporter sends.
type disk struct {
	free    func(path string) (int64, error)
	path    string
	floor   int64
	written int64 // since the last look
}

// check refuses to write more bytes if too little stays free.
func (d *disk) check(more int64) error {
	d.written = 0
	free, err := d.free(d.path)
	if err != nil {
		return own(err)
	}
	if free-more < d.floor {
		return &noRoom{free, d.floor}
	}
	return nil
}

func (d *disk) Write(p []byte) (int, error) {
	if d.written += int64(len(p)); d.written >= checkEvery {
		return len(p), d.check(0)
	}
	return len(p), nil
}

// bundle is what is on the disk of an answer.
type bundle struct {
	folder string
	disk   disk

	header     *summary.Header
	counts     summary.Counts
	entryBytes int64
	pictures   map[string]catalog.SHA256 // by the name in the bundle
	problems   []summary.Problem
	found      int64 // how many problems
	noPicture  int64 // how many pictures are of a type that cannot be used
}

func (b *bundle) problem(p summary.Problem) {
	if b.found++; len(b.problems) < maxProblems {
		b.problems = append(b.problems, p)
	}
}

// stagedEntry is a line of the file with the entries.
type stagedEntry summary.Entry

// ask reads the answer into the folder. Nothing is in the catalog yet.
func (b *bundle) ask(ctx context.Context, exporter *summary.Exporter, r *run, items []summary.Item) error {
	file, err := os.Create(filepath.Join(b.folder, entriesFile))
	if err != nil {
		return own(err)
	}
	defer file.Close()
	entries := bufio.NewWriterSize(io.MultiWriter(&b.disk, file), 64<<10)
	lines := json.NewEncoder(entries)
	b.pictures = map[string]catalog.SHA256{}
	sent := func(yield func(summary.Item) bool) {
		for _, i := range items {
			if utf8.ValidString(i.Path) && !yield(i) {
				return
			}
		}
	}
	request := summary.Request{
		Collection: summary.Collection{ID: r.c.ID, Name: r.c.Name, Kind: string(r.c.Kind)},
		Folders:    r.c.Folders, Reason: r.reason, Job: r.job,
	}
	b.counts, err = exporter.Export(ctx, request, sent, r.settings.Limits(), summary.Handler{
		Header:  func(h summary.Header) error { b.header = &h; return nil },
		Entry:   func(_ int, e summary.Entry) error { return disked(lines.Encode(stagedEntry(e))) },
		File:    b.file,
		Problem: b.problem,
	})
	if err != nil {
		return err
	}
	if err := entries.Flush(); err != nil {
		return disked(err)
	}
	info, err := file.Stat()
	if err != nil {
		return own(err)
	}
	b.entryBytes = info.Size()
	return b.disk.check(growth * b.entryBytes)
}

// disked marks an error of the disk as ours, if it is not the one for the user.
func disked(err error) error {
	if errors.As(err, new(*noRoom)) {
		return err
	}
	return own(err)
}

// file stores a picture or a file of the view.
func (b *bundle) file(name string, _ int64, content io.Reader) error {
	if rest, ok := strings.CutPrefix(name, viewFolder+"/"); ok {
		// The package summary lets only harmless names through.
		to := filepath.Join(b.folder, viewFolder, filepath.FromSlash(rest))
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return own(err)
		}
		return b.copy(to, content)
	}
	first := make([]byte, 12)
	n, err := io.ReadFull(content, first)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return err
	}
	if summary.PictureType(first[:n]) == "" {
		b.noPicture++
		b.problem(summary.Problem{File: name, Reason: "it is not a JPEG, PNG or WebP"})
		return nil
	}
	hash := sha256.New()
	to := filepath.Join(b.folder, picturesFolder, "new")
	if err := b.copy(to, io.TeeReader(io.MultiReader(strings.NewReader(string(first[:n])), content), hash)); err != nil {
		return err
	}
	sum := catalog.SHA256(hash.Sum(nil))
	b.pictures[name] = sum
	return own(os.Rename(to, pictureFile(b.folder, sum)))
}

// copy returns an error of the stream as it is.
func (b *bundle) copy(path string, content io.Reader) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return own(err)
	}
	to := &writer{to: io.MultiWriter(&b.disk, file)}
	// A small file takes a block too.
	_, err = b.disk.Write(make([]byte, 4096))
	if err == nil {
		_, err = io.Copy(to, content)
	}
	if to.failed {
		err = disked(err)
	}
	return cmp.Or(err, own(file.Close()))
}

// writer knows whether an error of io.Copy was its own.
type writer struct {
	to     io.Writer
	failed bool
}

func (w *writer) Write(p []byte) (int, error) {
	n, err := w.to.Write(p)
	w.failed = err != nil
	return n, err
}

// store puts the bundle into the catalog, beside the last one, and makes it count.
func (s *Service) store(ctx context.Context, r *run, b *bundle, stored *catalog.SummaryRun, last *catalog.Summary, items []summary.Item) error {
	staged := filepath.Join(b.folder, entriesFile)
	file, err := os.Open(staged)
	if err != nil {
		return err
	}
	defer file.Close()
	without := 0
	lines := json.NewDecoder(bufio.NewReaderSize(file, 64<<10))
	for more := true; more; {
		entries := make([]catalog.SummaryEntry, 0, atOnce)
		for len(entries) < atOnce {
			var e stagedEntry
			if err := lines.Decode(&e); err == io.EOF {
				more = false
				break
			} else if err != nil {
				return err
			}
			entry := catalog.SummaryEntry{Entry: summary.Entry(e)}
			if hash, ok := b.pictures[e.Picture]; ok {
				entry.PictureHash = &hash
			}
			entries = append(entries, entry)
		}
		n, err := stored.Add(ctx, entries)
		if err != nil {
			return s.orChanged(ctx, r, err)
		}
		without += n
	}
	if last != nil {
		before := s.folder(r.c.ID).run(strconv.FormatInt(last.Run, 10))
		if err := stored.Keep(ctx, func(hash catalog.SHA256) error { return b.takeOver(before, hash) }); err != nil {
			return err
		}
	}
	itemsWithout, err := withoutEntry(ctx, stored, items)
	if err != nil {
		return err
	}
	if err := os.Remove(staged); err != nil {
		return err
	}
	// Not every picture: that takes minutes on a slow disk, and the next run heals one that a
	// power cut has damaged.
	if err := errors.Join(syncAll(filepath.Join(b.folder, viewFolder)), syncFile(b.folder)); err != nil {
		return err
	}
	now := time.Now()
	generated := b.header.GeneratedAt
	if generated.IsZero() {
		generated = now
	}
	return stored.Finish(ctx, catalog.Summary{
		At: now, Reason: r.reason, Took: now.Sub(r.since), Address: r.settings.Address, Exporter: b.header.Exporter, GeneratedAt: generated,
		Entry: b.header.Entry, Fields: b.header.Fields, WithoutPath: int64(without), LeftOut: int64(b.counts.LeftOut),
		ItemsWithout: itemsWithout, Problems: b.problems, ProblemCount: b.found, PicturesLeftOut: b.noPicture + int64(b.counts.NoPicture),
	}, r.unchanged)
}

// orChanged explains an error that comes because the collection was deleted meanwhile.
func (s *Service) orChanged(ctx context.Context, r *run, err error) error {
	now, failed := s.Collections.Described(ctx, r.c.ID)
	if ctx.Err() == nil && (failed != nil || now.Row != r.c.Row) {
		return errChanged
	}
	return err
}

// withoutEntry counts the items about which nothing is known: no entry is for the item, for
// a folder above it, or for something in it.
func withoutEntry(ctx context.Context, stored *catalog.SummaryRun, items []summary.Item) (int64, error) {
	// Hashes, because there can be 200,000 long paths.
	seed := maphash.MakeSeed()
	described, above := map[uint64]struct{}{}, map[uint64]struct{}{}
	err := stored.Paths(ctx, func(path string) {
		described[maphash.String(seed, path)] = struct{}{}
		for i := len(path) - 1; i > 0; i-- {
			if path[i] == '/' {
				above[maphash.String(seed, path[:i])] = struct{}{}
			}
		}
	})
	has := func(in map[uint64]struct{}, path string) bool { _, ok := in[maphash.String(seed, path)]; return ok }
	n := int64(0)
	for _, i := range items {
		known := has(above, i.Path) || has(described, i.Path)
		for at := 0; at < len(i.Path) && !known; at++ {
			known = i.Path[at] == '/' && has(described, i.Path[:at])
		}
		if !known {
			n++
		}
	}
	return n, err
}
