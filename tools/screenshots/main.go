// Command screenshots renders the screens listed in test/browser/screenshots next
// to their mockups, with the sample data of demo mode. `make screenshots` runs it in the root of the repository.
//
// With -year and the directory that TestAYear has kept (test/e2e, TAPESHELF_E2E_KEEP), it starts
// the program on that data instead, and renders the pages of screenshots.Year next to their
// mockups and to demo mode. `make screenshots-year` does both steps.
package main

import (
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/demo"
	"github.com/mikolajmikolajczyk/tapeshelf/test/browser/chromium"
	"github.com/mikolajmikolajczyk/tapeshelf/test/browser/screenshots"
)

func main() {
	year := flag.String("year", "", "the directory that TestAYear has kept; the pages of a real server on it are rendered")
	flag.Parse()
	if err := run(*year); err != nil {
		fmt.Fprintln(os.Stderr, "screenshots:", err)
		os.Exit(1)
	}
}

func run(year string) (err error) {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	server := httptest.NewServer(accesstest.As(accesstest.Owner, demo.New(log, true)))
	defer server.Close()

	out := filepath.Join("test", "screenshots")
	write := func(b *chromium.Browser) error {
		return screenshots.Write(b, server.URL, screenshots.Screens, filepath.Join("design", "screenshots"), out)
	}
	if year != "" {
		out = filepath.Join("test", "screenshots-year")
		real, err := start(year)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, real.stop()) }()
		write = func(b *chromium.Browser) error {
			return screenshots.WriteBeside(b, real.base, server.URL, screenshots.Year(real.storage), filepath.Join("design", "screenshots"), out)
		}
	}

	browser, err := chromium.Start()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, browser.Close()) }()
	err = write(browser)
	// The page is there as well when a screen only reported a problem.
	if page, statErr := filepath.Abs(filepath.Join(out, "index.html")); statErr == nil {
		if _, statErr := os.Stat(page); statErr == nil {
			fmt.Println("Open", page)
		}
	}
	return err
}
