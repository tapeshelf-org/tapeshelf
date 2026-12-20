package describing_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/describing"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/preview"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen/previews"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary/summarytest"
)

// pictured is a rig that makes pictures without a program. The small picture of a picture is
// "small " and what its content says after the beginning.
type pictured struct {
	*rig
	entries *preview.Entries
	data    string // the directory with previews.db

	mu     sync.Mutex
	made   []string
	broken error                                                  // what Check says
	onMake func(ctx context.Context, text string) (string, error) // returns a failure
}

func picturing(t *testing.T, f func(t *testing.T, r *pictured)) {
	t.Helper()
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		p := &pictured{rig: start(t), data: t.TempDir()}
		p.stop()
		p.open()
		p.run()
		f(t, p)
	})
}

// open opens previews.db. The service must not run.
func (p *pictured) open() {
	p.t.Helper()
	s, replaced, err := store.OpenPreviews(p.t.Context(), p.data)
	p.must(errors.Join(err, replaced))
	p.t.Cleanup(func() { p.stop(); s.Close() })
	p.entries = &preview.Entries{Store: s}
	p.pictures = &describing.Pictures{Store: p.entries, Make: p.make, Check: func(context.Context) error {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.broken
	}}
}

func (p *pictured) set(f func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f()
}

func (p *pictured) make(ctx context.Context, file *os.File) ([]byte, string, error) {
	content, err := io.ReadAll(file)
	text := strings.TrimPrefix(string(content), summarytest.PNG)
	p.mu.Lock()
	p.made = append(p.made, text)
	hook := p.onMake
	p.mu.Unlock()
	if hook != nil && err == nil {
		var failure string
		if failure, err = hook(ctx, text); failure != "" {
			return nil, failure, err
		}
	}
	return []byte("small " + text), "", err
}

// sends makes the exporter send entries with these pictures, such as "films/a=1". Only one
// with the sign has a picture.
func (p *pictured) sends(entries ...string) {
	var lines []string
	var files []summarytest.File
	for _, e := range entries {
		path, text, with := strings.Cut(e, "=")
		if !with {
			lines = append(lines, entry(path, path))
			continue
		}
		name := "pictures/" + text
		lines = append(lines, fmt.Sprintf(`{"title":%q,"path":%q,"picture":%q}`, path, path, name))
		if !slices.ContainsFunc(files, func(f summarytest.File) bool { return f.Name == name }) {
			files = append(files, summarytest.File{Name: name, Content: summarytest.PNG + text})
		}
	}
	p.exporter.Sends(summarytest.Bundle(p.t, lines, files...))
}

// asks does a run, and waits until nothing is left to do.
func (p *pictured) asks() {
	p.t.Helper()
	if result := p.write(); result.Failure != "" {
		p.t.Fatal(result.Failure)
	}
	synctest.Wait()
}

func (p *pictured) wantMade(when string, want ...string) {
	p.t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	slices.Sort(p.made)
	if !slices.Equal(p.made, want) {
		p.t.Errorf("%s: these were made: %q, want %q", when, p.made, want)
	}
	p.made = nil
}

// wantStored compares the pictures that are stored, such as "1".
func (p *pictured) wantStored(when string, want ...string) {
	p.t.Helper()
	list, err := p.entries.List(p.t.Context(), p.row, catalog.SHA256{}, 1000)
	p.must(err)
	var got []string
	for _, e := range list {
		content, err := p.entries.JPEG(p.t.Context(), p.row, e.Hash)
		p.must(err)
		got = append(got, strings.TrimPrefix(string(content), "small "))
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		p.t.Errorf("%s: there are pictures of %q, want %q", when, got, want)
	}
}

func (p *pictured) state() describing.PictureState {
	p.t.Helper()
	s, err := p.Summary(p.t.Context(), "films")
	p.must(err)
	if s.Pictures == nil {
		p.t.Fatal("nobody has counted the pictures")
	}
	s.Pictures.Reasons, s.Pictures.Bytes = nil, 0
	return *s.Pictures
}

func (p *pictured) wantState(when, want string) {
	p.t.Helper()
	s := p.state()
	if got := fmt.Sprintf("%d ready, %d waiting, %d left out, %d missing", s.Ready, s.Waiting, s.LeftOut, s.Missing); got != want {
		p.t.Errorf("%s: %s, want %s", when, got, want)
	}
}

func (p *pictured) wantDisk(when string, want int) {
	p.t.Helper()
	if got := p.disk(); len(got) != want {
		p.t.Errorf("%s: on the disk are %q, want %d", when, got, want)
	}
}

func hashOf(text string) catalog.SHA256 { return *catalogtest.Hash(summarytest.PNG + text) }

// Each picture is made once, whoever names it and however often it comes, and goes when
// nobody names it any more.
func TestPicturesAreMade(t *testing.T) {
	picturing(t, func(t *testing.T, p *pictured) {
		p.files("films/a", "films/b", "films/c", "films/d")
		p.sends("films/a=1", "films/b=1", "films/c=2", "films/d")
		p.asks()
		p.wantMade("the first run", "1", "2")
		p.wantStored("the first run", "1", "2")
		p.wantState("the first run", "2 ready, 0 waiting, 0 left out, 0 missing")
		p.wantDisk("the first run", 0)

		p.asks()
		p.wantMade("the same again")
		p.wantStored("the same again", "1", "2")
		p.wantDisk("the same again", 0)

		p.sends("films/a=1", "films/b=3", "films/c", "films/d")
		p.asks()
		p.wantMade("other pictures", "3")
		p.wantStored("other pictures", "1", "3")
		p.wantState("other pictures", "2 ready, 0 waiting, 0 left out, 0 missing")

		p.sends("films/a")
		p.asks()
		p.wantMade("no pictures")
		p.wantStored("no pictures")
	})
}

// The picture of a kept entry stays, although what it was made from is gone.
func TestThePictureOfAKeptEntry(t *testing.T) {
	picturing(t, func(t *testing.T, p *pictured) {
		p.files("films/a", "films/b")
		p.archive("films/a")
		p.sends("films/a=1", "films/b=2")
		p.asks()
		p.files("-films/a", "-films/b", "films/c")
		p.sends("films/c=3")
		for range 2 {
			p.asks()
			p.want("the next runs", "films/a* films/c")
			p.wantStored("the next runs", "1", "3")
			p.wantState("the next runs", "2 ready, 0 waiting, 0 left out, 0 missing")
		}
		// Not even without the exporter.
		p.rig.set(collection.ExporterChanges{Remove: true})
		synctest.Wait()
		p.want("without the exporter", "films/a*")
		p.wantStored("without the exporter", "1")
		p.stop()
		p.run()
		p.wantStored("after a start", "1")
		p.wantMade("all in all", "1", "2", "3")
	})
}

// A kept entry whose picture was not made yet takes the file with it to the next run.
func TestAKeptEntryWaitsForItsPicture(t *testing.T) {
	picturing(t, func(t *testing.T, p *pictured) {
		p.files("films/a")
		p.archive("films/a")
		p.sends("films/a=1")
		p.set(func() { p.broken = errors.New("not there") })
		p.asks()
		p.files("-films/a", "films/c")
		p.sends("films/c")
		p.asks()
		p.wantState("without programs", "0 ready, 1 waiting, 0 left out, 0 missing")
		p.set(func() { p.broken = nil })
		time.Sleep(time.Hour)
		synctest.Wait()
		p.wantStored("with them", "1")
	})
}

// A start finds out what is left, whenever the process has ended.
func TestPicturesAfterAStop(t *testing.T) {
	picturing(t, func(t *testing.T, p *pictured) {
		p.files("films/a", "films/b", "films/c")
		p.sends("films/a=1", "films/b=2", "films/c=3")
		p.set(func() {
			n := 0
			p.onMake = func(ctx context.Context, text string) (string, error) {
				if n++; n == 2 {
					<-ctx.Done() // a program is killed
					return "", ctx.Err()
				}
				return "", nil
			}
		})
		p.asks()
		p.wantState("in the middle", "0 ready, 3 waiting, 0 left out, 0 missing")
		p.stop()
		n, _, err := p.entries.Usage(t.Context(), p.row)
		p.must(err)
		if n != 1 || len(p.disk()) != 3 {
			t.Errorf("after the stop, %d are stored, and on the disk are %q", n, p.disk())
		}
		p.set(func() { p.onMake = nil })
		p.wantMadeCount("before the stop", 2)
		p.run()
		p.wantMadeCount("after the start", 2) // and not the one that was stored
		p.wantStored("after the start", "1", "2", "3")
		p.wantState("after the start", "3 ready, 0 waiting, 0 left out, 0 missing")
		p.wantDisk("after the start", 0)
	})
}

func (p *pictured) wantMadeCount(when string, want int) {
	p.t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.made) != want {
		p.t.Errorf("%s: %q were made, want %d", when, p.made, want)
	}
	p.made = nil
}

// After a power cut, a file of the last answer can be a part of itself, and previews.db can be
// gone. The first must not become a picture, and both come with the next answer.
func TestPicturesAfterAPowerCut(t *testing.T) {
	picturing(t, func(t *testing.T, p *pictured) {
		p.files("films/a", "films/b")
		p.sends("films/a=1", "films/b=2")
		p.set(func() { p.broken = errors.New("not there") })
		p.asks()
		p.stop()
		hash := hashOf("1")
		p.must(os.WriteFile(filepath.Join(p.folder, "films/1/pictures", hash.String()), []byte(summarytest.PNG), 0o600))
		p.set(func() { p.broken = nil })
		p.run()
		p.wantMade("after the start", "2")
		p.wantStored("after the start", "2")
		p.wantState("after the start", "1 ready, 0 waiting, 0 left out, 1 missing")
		p.wantDisk("after the start", 0)
		if !strings.Contains(p.log.String(), "damaged") {
			t.Errorf("the log is\n%s", &p.log)
		}

		p.stop()
		p.data = t.TempDir()
		p.open()
		p.run()
		p.wantState("without previews.db", "0 ready, 0 waiting, 0 left out, 2 missing")
		p.asks()
		p.wantStored("after the next answer", "1", "2")
	})
}

// A picture that fails costs only itself. It has a new chance with each answer of the
// exporter, and three in all.
func TestPicturesThatFail(t *testing.T) {
	picturing(t, func(t *testing.T, p *pictured) {
		p.files("films/a", "films/b")
		p.sends("films/a=bad", "films/b=good")
		p.set(func() {
			p.onMake = func(_ context.Context, text string) (string, error) {
				if text == "bad" {
					return "the program crashed", nil
				}
				return "", nil
			}
		})
		p.asks()
		p.wantMade("the first run", "bad", "good")
		p.wantStored("the first run", "good")
		p.wantState("the first run", "1 ready, 0 waiting, 1 left out, 0 missing")
		p.wantDisk("the first run", 0)
		s, err := p.Summary(t.Context(), "films")
		p.must(err)
		if problems, more := s.Problems(); len(problems) != 1 || more != 0 || problems[0].String() != "pictures/bad: the program crashed" || s.PicturesLeftOut() != 1 {
			t.Errorf("the problems are %v and %d more", problems, more)
		}
		p.stop()
		p.run()
		p.wantMade("after a start")
		p.asks()
		p.wantMade("the second run", "bad")
		p.asks()
		p.wantMade("the third run", "bad")
		p.asks()
		p.wantMade("the fourth run")
		p.wantState("the fourth run", "1 ready, 0 waiting, 1 left out, 0 missing")
		p.wantDisk("the fourth run", 0)
	})
}

func TestPicturesWithoutTheProgram(t *testing.T) {
	picturing(t, func(t *testing.T, p *pictured) {
		p.files("films/a")
		p.sends("films/a=1")
		p.set(func() { p.broken = errors.New("exec: not found") })
		sub := p.bus.Subscribe()
		defer sub.Close()
		p.asks()
		p.wantMade("without it")
		p.want("without it", "films/a")
		if s := p.state(); s.Waiting != 1 || s.Trouble != "The program that makes them, vipsthumbnail, is missing or does not work. The log of tapeshelf says more." {
			t.Errorf("the state is %+v", s)
		}
		if n := len(sub.C); n != 4 { // the beginning, the end, the number and the trouble
			t.Errorf("there were %d events", n)
		}
		if !strings.Contains(p.log.String(), "exec: not found") {
			t.Errorf("the log is\n%s", &p.log)
		}
		p.wantDisk("without it", 1)
		p.set(func() { p.broken = nil })
		time.Sleep(time.Hour)
		synctest.Wait()
		p.wantStored("an hour later", "1")
		if s := p.state(); s.Trouble != "" {
			t.Errorf("the trouble is still %q", s.Trouble)
		}
	})
}

func TestPicturesOnAFullDisk(t *testing.T) {
	picturing(t, func(t *testing.T, p *pictured) {
		p.files("films/a")
		p.sends("films/a=1")
		p.set(func() {
			p.broken = errors.New("later")
		})
		p.asks()
		p.set(func() { p.broken = nil })
		p.free.Store(1_000_000_000)
		time.Sleep(time.Hour)
		synctest.Wait()
		if s := p.state(); s.Waiting != 1 || !strings.HasPrefix(s.Trouble, "The disk with the catalog has only 1.0 GB free") {
			t.Errorf("the state is %+v", s)
		}
		p.free.Store(1 << 40)
		time.Sleep(time.Hour)
		synctest.Wait()
		p.wantStored("with room again", "1")
	})
}

// Nobody waits for the pictures: neither a job nor the next question.
func TestNobodyWaitsForPictures(t *testing.T) {
	picturing(t, func(t *testing.T, p *pictured) {
		p.files("films/a", "films/b")
		p.sends("films/a=1", "films/b=2")
		release := make(chan struct{})
		p.set(func() {
			p.onMake = func(context.Context, string) (string, error) { <-release; return "", nil }
		})
		began := time.Now()
		p.asks()
		p.wantState("meanwhile", "0 ready, 2 waiting, 0 left out, 0 missing")
		p.sends("films/a=1", "films/b=3")
		p.asks() // while a picture is being made
		if time.Since(began) != 0 || p.last().Run != 2 {
			t.Errorf("after %s, the last run is %d", time.Since(began), p.last().Run)
		}
		close(release)
		synctest.Wait()
		p.wantStored("in the end", "1", "3")
		p.wantState("in the end", "2 ready, 0 waiting, 0 left out, 0 missing")
		p.wantDisk("in the end", 0)
	})
}

// They appear by and by, and what is made is deleted on the way.
func TestPicturesOfManyEntries(t *testing.T) {
	picturing(t, func(t *testing.T, p *pictured) {
		var files, entries []string
		for n := range 250 {
			path := fmt.Sprintf("films/%03d", n)
			files, entries = append(files, path), append(entries, fmt.Sprintf("%s=%d", path, n))
		}
		p.files(files...)
		p.sends(entries...)
		gate := make(chan struct{})
		p.set(func() {
			n := 0
			p.onMake = func(ctx context.Context, _ string) (string, error) {
				if n++; n == 101 || n == 201 {
					select {
					case <-gate:
					case <-ctx.Done():
						return "", ctx.Err()
					}
				}
				return "", nil
			}
		})
		p.asks()
		p.wantState("after a hundred", "100 ready, 150 waiting, 0 left out, 0 missing")
		p.wantDisk("after a hundred", 150)
		gate <- struct{}{}
		synctest.Wait()
		p.wantState("after two hundred", "200 ready, 50 waiting, 0 left out, 0 missing")
		gate <- struct{}{}
		synctest.Wait()
		p.wantState("at the end", "250 ready, 0 waiting, 0 left out, 0 missing")
		p.wantDisk("at the end", 0)
	})
}

// A new version makes them again when the exporter sends them, and until then the old ones stay.
func TestPicturesOfAnOlderVersion(t *testing.T) {
	picturing(t, func(t *testing.T, p *pictured) {
		p.files("films/a", "films/b")
		p.archive("films/b")
		p.sends("films/a=1", "films/b=2")
		p.asks()
		p.wantMade("the first run", "1", "2")
		p.stop()
		for _, text := range []string{"1", "2"} {
			p.older(text)
		}
		p.run()
		p.wantMade("after the update")
		p.wantStored("after the update", "old", "old")
		p.wantState("after the update", "2 ready, 0 waiting, 0 left out, 0 missing")
		p.files("-films/b")
		p.sends("films/a=1")
		p.asks()
		p.wantMade("the next run", "1")
		p.wantStored("the next run", "1", "old") // nobody has sent the one of the kept entry
	})
}

// older makes a picture one of an older version.
func (p *pictured) older(text string) {
	p.t.Helper()
	ctx, hash := p.t.Context(), hashOf(text)
	p.must(p.entries.Store.WriteTx(ctx, func(q *previews.Queries) error {
		id, err := q.AddEntryImage(ctx, []byte("old"))
		if err != nil {
			return err
		}
		return q.SetEntryPicture(ctx, previews.SetEntryPictureParams{CollectionID: p.row, Sha256: hash[:], Version: preview.Version - 1, Run: 1, ImageID: &id, Bytes: 3})
	}))
}

func TestPicturesOfADeletedCollection(t *testing.T) {
	picturing(t, func(t *testing.T, p *pictured) {
		p.files("films/a")
		p.sends("films/a=1")
		p.asks()
		p.must(p.collections.Delete(t.Context(), "films"))
		p.Settle(t.Context(), "films")
		synctest.Wait()
		if rows, err := p.entries.Collections(t.Context()); err != nil || len(rows) != 0 {
			t.Errorf("there are pictures of %v, %v", rows, err)
		}
	})
}
