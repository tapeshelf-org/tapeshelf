// Command screenshots renders the screens listed in test/browser/screenshots next
// to their mockups. `make screenshots` runs it in the root of the repository.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access/accesstest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/simulator"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web"
	"github.com/mikolajmikolajczyk/tapeshelf/test/browser/chromium"
	"github.com/mikolajmikolajczyk/tapeshelf/test/browser/screenshots"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "screenshots:", err)
		os.Exit(1)
	}
}

func run() (err error) {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	dir, err := os.MkdirTemp("", "tapeshelf-screenshots-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	st, err := store.Open(context.Background(), dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, st.Close()) }()
	// An empty catalog. The screens do not need the simulated drive yet.
	bus := events.New()
	a := app.New(log, st, nil, job.New(job.Config{Log: log, Store: st, Bus: bus}), app.Versions{})
	server := httptest.NewServer(accesstest.As(accesstest.Owner, web.Routes(log, a, bus, &simulator.Simulator{})))
	defer server.Close()
	browser, err := chromium.Start()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, browser.Close()) }()

	out := filepath.Join("test", "screenshots")
	err = screenshots.Write(browser, server.URL, screenshots.Screens, filepath.Join("design", "screenshots"), out)
	// The page is there as well when a screen only reported a problem.
	if page, statErr := filepath.Abs(filepath.Join(out, "index.html")); statErr == nil {
		if _, statErr := os.Stat(page); statErr == nil {
			fmt.Println("Open", page)
		}
	}
	return err
}
