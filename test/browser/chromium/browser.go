// Package chromium starts a headless Chrome or Chromium and opens pages in it,
// for the browser tests in test/browser and for tools/screenshots. The server
// must never import it.
package chromium

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/chromedp"
)

// PathVariable names the environment variable with the browser to use. Without
// it, the first known program that is installed is used.
const PathVariable = "CHROME_PATH"

// oldestVersion is the first one in which --headless means the same browser
// that people use. Before that, it was a separate program that behaved
// differently.
const oldestVersion = 132

// Browser is a running browser with a profile of its own. It shares nothing with
// a browser that is already open on this machine.
type Browser struct {
	ctx     context.Context
	stop    func()
	cleaner *cleaner
}

// Start starts a browser. Close stops it. If this process ends without a call of
// Close, also by a signal, the browser and its profile disappear as well.
func Start() (*Browser, error) {
	path, err := find(os.Getenv(PathVariable), knownPrograms())
	if err != nil {
		return nil, err
	}
	profile, err := os.MkdirTemp("", "tapeshelf-browser-")
	if err != nil {
		return nil, err
	}
	cleaner, err := startCleaner(profile)
	if err != nil {
		return nil, errors.Join(err, os.RemoveAll(profile))
	}

	options := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(path),
		chromedp.UserDataDir(profile),
		// Linux keeps the sockets of the browser there. macOS ignores it.
		chromedp.Env("TMPDIR="+profile),
		// A page that needs something from the internet must fail here, as it
		// would on a NAS without a connection.
		chromedp.Flag("host-resolver-rules", "MAP * ~NOTFOUND , EXCLUDE 127.0.0.1"),
		chromedp.Flag("no-proxy-server", true),
		// As for a person: a window opens only after a click. chromedp allows every one.
		chromedp.Flag("disable-popup-blocking", false),
		// Two screenshots must not differ because of the screen or the font
		// settings of the machine.
		chromedp.Flag("force-device-scale-factor", "1"),
		chromedp.Flag("font-render-hinting", "none"),
		chromedp.Flag("disable-lcd-text", true),
		// A graphics processor does not paint the edge of a round corner the same each time.
		chromedp.Flag("disable-gpu-rasterization", true),
		// Without SpareRenderer…, the browser starts a process in advance for every page that
		// somebody may open next, which is a fifth of its work in the tests. Without
		// IsolateSandboxedIframes, a frame with a sandbox has a process of its own, and a tab
		// hears nothing of its requests and problems. What it may do is the same. The others
		// are those of chromedp.DefaultExecAllocatorOptions, which this replaces.
		chromedp.Flag("disable-features", "Translate,BlinkGenPropertyTrees,SpareRendererForSitePerProcess,IsolateSandboxedIframes"),
	)
	if runtime.GOOS == "linux" {
		// The sandbox needs privileges that containers and some distributions do
		// not give. The browser opens only our own pages, so it protects nothing.
		options = append(options, chromedp.NoSandbox)
	}
	allocator, stopAllocator := chromedp.NewExecAllocator(context.Background(), options...)
	ctx, cancel := chromedp.NewContext(allocator)
	b := &Browser{ctx: ctx, cleaner: cleaner, stop: func() {
		cancel()
		stopAllocator()
	}}

	// The first call starts the process. chromedp gives up after 30 seconds and
	// adds what the browser printed to the error.
	err = chromedp.Do(ctx)
	if err == nil {
		err = b.checkVersion()
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("start the browser %s: %w", path, err), b.Close())
	}
	return b, nil
}

// Close stops the browser and deletes its profile.
func (b *Browser) Close() error {
	b.stop()
	return b.cleaner.finish()
}

func (b *Browser) checkVersion() error {
	ctx, cancel := context.WithTimeout(b.ctx, limit)
	defer cancel()
	v, err := cdp.Call(ctx, chromedp.FromContext(ctx).Browser, browser.GetVersion, cdp.Empty{})
	if err != nil {
		return fmt.Errorf("ask for its version: %w", err)
	}
	return checkProduct(v.Product)
}

// checkProduct takes a name and a version such as "Chrome/159.0.8154.112".
func checkProduct(product string) error {
	_, version, _ := strings.Cut(product, "/")
	major, _, _ := strings.Cut(version, ".")
	n, err := strconv.Atoi(major)
	if err != nil {
		return fmt.Errorf("it says that it is %q, which is not a version of Chrome or Chromium", product)
	}
	if n < oldestVersion {
		return fmt.Errorf("it is %s, but version %d or newer is needed", product, oldestVersion)
	}
	return nil
}

// find returns the program to start: the chosen one, or else the first of the
// known ones that exists. A program is a path, or a name that is looked up in
// PATH.
func find(chosen string, known []string) (string, error) {
	if chosen != "" {
		path, err := exec.LookPath(chosen)
		if err != nil {
			return "", fmt.Errorf("%s must name a Chrome or Chromium that can be started: %w", PathVariable, err)
		}
		return path, nil
	}
	for _, program := range known {
		if path, err := exec.LookPath(program); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("no Chrome or Chromium was found, and the browser tests need one, version %d or newer. "+
		"Install Google Chrome or Chromium (on Debian: apt-get install chromium), or set %s to the program. Looked for: %s",
		oldestVersion, PathVariable, strings.Join(known, ", "))
}

func knownPrograms() []string {
	programs := []string{"chromium", "chromium-browser", "google-chrome", "google-chrome-stable"}
	if runtime.GOOS != "darwin" {
		return programs
	}
	folders := []string{"/Applications"}
	if home, err := os.UserHomeDir(); err == nil {
		folders = append(folders, filepath.Join(home, "Applications"))
	}
	for _, folder := range folders {
		for _, app := range []string{"Chromium", "Google Chrome"} {
			programs = append(programs, filepath.Join(folder, app+".app", "Contents", "MacOS", app))
		}
	}
	return programs
}
