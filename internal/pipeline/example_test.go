package pipeline_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// Writing files, and reading them back after a new mount.
func Example() {
	ctx := context.Background()
	dir, err := os.MkdirTemp("", "")
	check(err)
	defer os.RemoveAll(dir)
	drive := driveWithVolume(ctx, dir)
	check(os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o600))

	p := pipeline.New() // one for each drive, for as long as the process runs
	files := []pipeline.File{
		{Name: "Docs/a.txt", Source: pipeline.Disk{Path: filepath.Join(dir, "a.txt")}},
		{Name: "Docs/b.txt", Source: pipeline.Disk{Path: filepath.Join(dir, "b.txt")}},
	}

	volume, err := drive.Mount(ctx, tape.ReadWrite)
	check(err)
	var expected []pipeline.Expected
	_, err = p.Write(ctx, volume, slices.Values(files), pipeline.Options{}, func(r pipeline.Result) error {
		switch {
		case errors.Is(r.Err, pipeline.ErrUnreachable):
			return r.Err // the share is gone, so the others would fail too
		case r.Err != nil:
			fmt.Println(r.File.Name, "is missing:", errors.Is(r.Err, os.ErrNotExist))
		default:
			fmt.Printf("%s: %d bytes, %x…\n", r.File.Name, r.Size, r.SHA256[:4])
			expected = append(expected, r.Expected())
		}
		return nil
	})
	check(err)
	check(volume.Sync())    // only now the files count as written
	check(volume.Unmount()) // so that the next bytes come from the tape

	volume, err = drive.Mount(ctx, tape.ReadOnly)
	check(err)
	_, err = p.Verify(ctx, volume, slices.Values(expected), pipeline.Options{}, func(v pipeline.Verified) error {
		fmt.Println(v.Name, "is the same:", v.Err == nil)
		return nil
	})
	check(err)
	check(volume.Unmount())

	// Output:
	// Docs/a.txt: 5 bytes, 2cf24dba…
	// Docs/b.txt is missing: true
	// Docs/a.txt is the same: true
}

func driveWithVolume(ctx context.Context, dir string) tape.Drive {
	shelf, err := fake.Open(filepath.Join(dir, "shelf"))
	check(err)
	drive, err := shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: fake.Instant})
	check(err)
	blank, err := shelf.AddTape(fake.TapeOptions{Generation: 5})
	check(err)
	check(drive.Insert(blank))
	check(drive.Load(ctx))
	check(drive.Format(ctx, tape.FormatOptions{Name: "Docs Vol. 1", Barcode: "T00001L5"}))
	return drive
}

func check(err error) {
	if err != nil {
		log.Panic(err)
	}
}
