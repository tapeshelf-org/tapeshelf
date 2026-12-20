package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"iter"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
)

const exporterUsage = `usage: tapeshelf exporter check [flags] <address>

It asks the exporter at an address such as http://localhost:8080 for a bundle, as
tapeshelf does, and says what is in it and what is wrong with it. It fails if tapeshelf
would refuse the bundle. Nothing is stored.

flags:
`

// maxProblems is how many are printed. There can be one for each of 200,000 entries.
const maxProblems = 100

// exporterCommand is for people who write an exporter. It needs neither a catalog nor a
// server, and no settings.
func exporterCommand(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("exporter check", flag.ContinueOnError)
	flags.SetOutput(out)
	flags.Usage = func() {
		fmt.Fprint(out, exporterUsage)
		flags.PrintDefaults()
	}
	folder := flags.String("folder", "example", "the `path` of the folder of the collection, below the storage folder")
	limit := flags.Duration("timeout", summary.DefaultTime, "how long the exporter may take")
	if len(args) == 0 || args[0] != "check" {
		flags.Usage()
		return errors.New("the only command for exporters is check")
	}
	switch err := flags.Parse(args[1:]); {
	case errors.Is(err, flag.ErrHelp):
		return nil
	case err != nil:
		return err
	case flags.NArg() != 1:
		flags.Usage()
		return errors.New("one address is needed, after the flags")
	}
	exporter, err := summary.At(flags.Arg(0))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeoutCause(context.Background(), *limit, fmt.Errorf("the exporter was not done after %s", *limit))
	defer cancel()
	return checkExporter(ctx, exporter, strings.Trim(*folder, "/"), out)
}

func checkExporter(ctx context.Context, exporter *summary.Exporter, folder string, out io.Writer) error {
	say := func(what, text string, args ...any) { fmt.Fprintf(out, "%-10s %s\n", what, fmt.Sprintf(text, args...)) }
	about, err := exporter.About(ctx)
	if err != nil {
		return err
	}
	say("exporter", "%s %s, contracts %v", about.Exporter, cmp.Or(about.Version, "without a version"), about.Contracts)

	var problems []summary.Problem
	found := 0
	report := func(p summary.Problem) {
		if found++; len(problems) < maxProblems {
			problems = append(problems, p)
		}
	}
	var header *summary.Header
	outside := 0
	groups := map[string]int{}
	started := time.Now()
	counts, err := exporter.Export(ctx, summary.Request{
		Collection: summary.Collection{ID: "example", Name: "Example", Kind: "archive"},
		Folders:    []string{folder}, Reason: summary.ForCheck,
	}, madeUp(folder), summary.DefaultLimits(), summary.Handler{
		Header: func(h summary.Header) error {
			header = &h
			return nil
		},
		Entry: func(_ int, e summary.Entry) error {
			if e.Path != folder && !strings.HasPrefix(e.Path, folder+"/") {
				outside++
			}
			if e.Group != "" {
				groups[e.Group]++
			}
			return nil
		},
		File: func(name string, _ int64, content io.Reader) error {
			if !strings.HasPrefix(name, "pictures/") {
				return nil
			}
			first := make([]byte, 12)
			n, err := io.ReadFull(content, first)
			if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
				return err
			}
			if summary.PictureType(first[:n]) == "" {
				report(summary.Problem{File: name, Reason: "it is not a JPEG, PNG or WebP"})
			}
			return nil
		},
		Problem: report,
	})
	if header != nil {
		made := "without a time"
		if !header.GeneratedAt.IsZero() {
			made = "made at " + header.GeneratedAt.Format(time.RFC3339)
		}
		say("header", "%s, %s; one %s, many %s", strings.TrimSpace(header.Exporter.Name+" "+header.Exporter.Version), made, header.Entry.One, header.Entry.Many)
		var fields []string
		for _, f := range header.Fields {
			text := f.Name
			if f.Filter {
				text += " (filter)"
			}
			fields = append(fields, text)
		}
		say("fields", "%s", cmp.Or(strings.Join(fields, ", "), "none"))
	}
	if err == nil {
		say("entries", "%d, and %d left out; %d are not in the folder %s", counts.Entries, counts.LeftOut, outside, folder)
		sayStacks(groups, say)
		say("pictures", "%d with %d bytes, and %d that no entry names", counts.Pictures, counts.PictureBytes, counts.Unused)
		if counts.ViewFiles > 0 {
			say("view", "%d files with %d bytes", counts.ViewFiles, counts.ViewBytes)
		} else {
			say("view", "none, so that of tapeshelf is shown")
		}
		say("bundle", "%d bytes in %s", counts.Bytes, time.Since(started).Round(time.Millisecond))
	}
	for _, p := range problems {
		say("problem", "%s", p)
	}
	if found > len(problems) {
		say("problem", "%d more", found-len(problems))
	}
	if err != nil {
		return err
	}
	if found == 0 {
		fmt.Fprintln(out, "No problems.")
	} else {
		fmt.Fprintf(out, "tapeshelf can use the bundle. Problems: %d.\n", found)
	}
	return nil
}

// manyVersions is how many entries of one group are probably a mistake.
const manyVersions = 200

// sayStacks says how many things have several versions. A group of only one entry is none of them.
func sayStacks(groups map[string]int, say func(what, text string, args ...any)) {
	stacks, versions, largest := 0, 0, ""
	for _, group := range slices.Sorted(maps.Keys(groups)) {
		n := groups[group]
		if n < 2 {
			continue
		}
		stacks, versions = stacks+1, versions+n
		if n > groups[largest] {
			largest = group
		}
	}
	if stacks == 0 {
		say("stacks", "none")
		return
	}
	say("stacks", "%d with %d entries; the largest has %d, with the group %q", stacks, versions, groups[largest], largest)
	if groups[largest] >= manyVersions {
		say("hint", "a group is for the versions of one thing, such as one game, and not for a genre or a folder")
	}
}

// madeUp returns items that no collection has. An exporter that describes only what it is
// asked about still has something to do.
func madeUp(folder string) iter.Seq[summary.Item] {
	at := time.Date(2026, 12, 18, 19, 0, 0, 0, time.UTC)
	return slices.Values([]summary.Item{
		{Path: path.Join(folder, "A file (2001).bin"), Size: 1 << 30, Modified: at},
		{Path: path.Join(folder, "A folder"), Size: 2 << 30, Modified: at},
		{Path: path.Join(folder, "Zażółć gęślą jaźń.bin"), Size: 1, Modified: at},
	})
}
