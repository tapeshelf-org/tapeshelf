package lab

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/preview"
)

const previewsHelp = `Makes previews of photos and videos with the programs that tapeshelf uses, and
measures how many it makes in a second. It throws the previews away.

Insert:     nothing. This command needs no drive.
The tape:   is not touched. The photos are only read.
Time:       about 10 minutes for the defaults on a small NAS.
Send back:  the whole report directory. It has no names of files.

It answers:
  - How long does a library take? Numbers: "files_per_second" of each type, size
    and number of workers, and how many files of each type there are in "found".
  - How many previews should be made at the same time? Compare the cases with
    another "workers". TAPESHELF_PREVIEW_WORKERS takes the number.
  - What does it cost? Numbers: "cpu_cores" and "largest_program_bytes".
  - How large are the previews? Number: "preview_bytes", an average.

Each case gets other files, so that they come from the disk. If there are not
enough, "files_used_before" counts those that can come from the memory. Stop
everything else that uses the disk, and do not run it while a tape is written.

Files: report.json, summary.txt, previews.csv with every file.

Examples:
  tapeshelf lab previews --source /storage/photos
  tapeshelf lab previews --source /storage/photos --sizes 96,256,400 --workers 2
`

// previewResults answers risk 6 of docs/implementation-plan.md.
type previewResults struct {
	// Found counts the files of each type. It is a part if there are very many.
	Found map[string]int `json:"found"`
	Cases []previewCase  `json:"cases"`
}

type previewCase struct {
	Type       string  `json:"type"`
	Px         int     `json:"px"`
	Workers    int     `json:"workers"`
	Files      int     `json:"files"`
	UsedBefore int     `json:"files_used_before"`
	Bytes      int64   `json:"source_bytes"`
	Seconds    float64 `json:"seconds"`
	PerSecond  float64 `json:"files_per_second"`
	Cores      float64 `json:"cpu_cores"`
	// LargestProgram is the most memory that one program has used so far, also in the
	// cases before.
	LargestProgram int64 `json:"largest_program_bytes"`
	PreviewBytes   int64 `json:"preview_bytes"`
	// Failed counts the files without a preview by the reason.
	Failed map[string]int `json:"failed,omitempty"`
}

// mostPhotos is how many files it looks for. A sample does not need more.
const mostPhotos = 200_000

func (l *lab) previews(ctx context.Context, args []string) (err error) {
	flags := l.flags("previews", previewsHelp)
	source := flags.String("source", "", "the `directory` with the photos and videos")
	sizesText := flags.String("sizes", "256", "the longest sides of the previews in pixels: 96, 160, 256 or 400")
	workersText := flags.String("workers", "1,2,4", "how many previews to make at the same time")
	each := flags.Int("files", 100, "how many files of each type to use in each case")
	reportDir := flags.String("report", "", "a new `directory` for the report")
	if err := parse(flags, args); err != nil {
		return err
	}
	sizes, err1 := list(*sizesText, strconv.Atoi)
	workers, err2 := list(*workersText, strconv.Atoi)
	outside := func(values []int, ok func(int) bool) bool {
		return slices.ContainsFunc(values, func(n int) bool { return !ok(n) })
	}
	info, err3 := os.Stat(*source)
	switch {
	case *source == "":
		return errors.New("--source must name the directory with the photos")
	case err3 != nil:
		return err3
	case !info.IsDir():
		return fmt.Errorf("%s is no directory", *source)
	case err1 != nil || outside(sizes, func(n int) bool { return slices.Contains([]int{96, 160, 256, 400}, n) }):
		return errors.New("--sizes must have numbers of 96, 160, 256 and 400")
	case err2 != nil || outside(workers, func(n int) bool { return n >= 1 && n <= 16 }):
		return errors.New("--workers must have numbers from 1 to 16")
	case *each < 1:
		return errors.New("--files must be at least 1")
	}
	root, err := filepath.Abs(*source)
	if err != nil {
		return err
	}
	if err := (preview.Tools{}).Check(ctx); err != nil {
		return err
	}

	results := previewResults{Found: map[string]int{}}
	ctx, r, err := l.newReport(ctx, "previews", *reportDir, &results, func() string { return previewSummary(results) })
	if err != nil {
		return err
	}
	defer func() { err = r.finish(ctx, err) }()
	// The arguments are in the report, and the name of a folder can be private.
	r.change(func() {
		r.content.Arguments = slices.Clone(r.content.Arguments)
		for i, a := range r.content.Arguments {
			r.content.Arguments[i] = strings.ReplaceAll(a, *source, "SOURCE")
		}
	})
	rows, err := r.table("previews.csv", "case", "type", "px", "workers", "source_bytes", "seconds", "preview_bytes", "error")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, rows.close()) }()

	r.say("Looking for photos and videos ...")
	found, err := findPhotos(ctx, root)
	if err != nil {
		return err
	}
	if len(found) == 0 {
		return errors.New("there are no photos or videos in the directory")
	}
	types := slices.SortedFunc(maps.Keys(found), func(a, b string) int { return cmp.Or(len(found[b])-len(found[a]), strings.Compare(a, b)) })
	r.change(func() {
		for _, t := range types {
			results.Found[t] = len(found[t])
		}
	})
	for _, t := range types {
		all := found[t]
		next := 0
		for _, px := range sizes {
			for _, n := range workers {
				c := previewCase{Type: t, Px: px, Workers: n, Failed: map[string]int{}}
				// Neighbours were often taken with the same camera, so this takes some from
				// everywhere.
				count := min(*each, len(all))
				step := max(len(all)/(count*len(sizes)*len(workers)), 1)
				sample := make([]string, count)
				for i := range sample {
					if next*step >= len(all) {
						c.UsedBefore++
					}
					sample[i] = all[next*step%len(all)]
					next++
				}
				r.say("%d %s files, %d px, %d at the same time ...", count, t, px, n)
				number := len(results.Cases) + 1
				err := c.measure(ctx, sample, func(f previewFile) error {
					return rows.add(number, t, px, n, f.bytes, f.seconds, f.preview, f.failure)
				})
				if c.Files > 0 {
					r.change(func() { results.Cases = append(results.Cases, c) })
				}
				if err := errors.Join(err, r.save()); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// findPhotos returns the files in a directory by their type, in the order of the names.
func findPhotos(ctx context.Context, root string) (map[string][]string, error) {
	found, count := map[string][]string{}, 0
	err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if path == root {
				return err
			}
			return nil // some folders can be private
		}
		if t := preview.TypeOf(path); t != "" && e.Type().IsRegular() {
			found[t] = append(found[t], path)
			if count++; count == mostPhotos {
				return fs.SkipAll
			}
		}
		return nil
	})
	return found, err
}

type previewFile struct {
	bytes, preview int64
	seconds        float64
	failure        string
}

// measure makes the previews of some files. done is called for each, one after another.
func (c *previewCase) measure(ctx context.Context, files []string, done func(previewFile) error) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	next := make(chan string)
	var mu sync.Mutex
	var previews int64
	began, before := time.Now(), usage()
	var working sync.WaitGroup
	for range c.Workers {
		working.Go(func() {
			maker := preview.Tools{}.New()
			defer maker.Close()
			for path := range next {
				f, err := c.make(ctx, maker, path)
				if err != nil {
					stop(err)
					continue
				}
				mu.Lock()
				c.Files++
				c.Bytes += f.bytes
				previews += f.preview
				if f.failure != "" {
					c.Failed[f.failure]++
				}
				if err := done(f); err != nil {
					stop(err)
				}
				mu.Unlock()
			}
		})
	}
	for _, f := range files {
		select {
		case next <- f:
		case <-ctx.Done():
		}
	}
	close(next)
	working.Wait()
	took, after := time.Since(began).Seconds(), usage()
	c.Seconds, c.PerSecond = round(took, 3), round(float64(c.Files)/took, 2)
	c.Cores = round((after.cpu-before.cpu).Seconds()/took, 2)
	c.LargestProgram = after.memory
	failed := 0
	for _, n := range c.Failed {
		failed += n
	}
	if made := c.Files - failed; made > 0 {
		c.PreviewBytes = previews / int64(made)
	}
	return context.Cause(ctx)
}

func (c *previewCase) make(ctx context.Context, maker preview.Maker, path string) (f previewFile, err error) {
	if err := ctx.Err(); err != nil {
		return f, err
	}
	began := time.Now()
	file, err := os.Open(path)
	if err != nil {
		f.failure = "it cannot be opened"
		return f, nil
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		f.failure = "it cannot be opened"
		return f, nil
	}
	f.bytes = info.Size()
	result, err := maker.Make(ctx, preview.File{Path: path, Open: file, ModTime: info.ModTime()}, preview.Want{Px: c.Px, Details: true, GPS: true})
	f.seconds, f.preview = round(time.Since(began).Seconds(), 3), int64(len(result.JPEG))
	f.failure = strings.ReplaceAll(result.Failure, path, "FILE")
	return f, err
}

type programUsage struct {
	cpu    time.Duration
	memory int64
}

// usage returns what all programs that have ended have used.
func usage() programUsage {
	var u syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_CHILDREN, &u); err != nil {
		return programUsage{}
	}
	memory := int64(u.Maxrss)
	if runtime.GOOS == "linux" {
		memory <<= 10 // elsewhere it is in bytes
	}
	return programUsage{time.Duration(u.Utime.Nano() + u.Stime.Nano()), memory}
}

func previewSummary(results previewResults) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%-6s %8s %5s %8s %6s %11s %6s %13s %8s\n", "type", "found", "px", "workers", "files", "per second", "cores", "preview size", "failed")
	for _, c := range results.Cases {
		failed := 0
		for _, n := range c.Failed {
			failed += n
		}
		fmt.Fprintf(&b, "%-6s %8d %5d %8d %6d %11.2f %6.2f %13s %8d\n", c.Type, results.Found[c.Type], c.Px, c.Workers, c.Files, c.PerSecond, c.Cores, formatSize(c.PreviewBytes), failed)
	}
	return b.String()
}
