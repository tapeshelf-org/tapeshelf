// Package screenshots renders screens and puts them next to their mockups, for a
// person to compare. It never judges a picture itself.
package screenshots

import (
	_ "embed"
	"errors"
	"fmt"
	"html/template"
	"image/png"
	"os"
	"path/filepath"
	"strings"

	"github.com/chromedp/chromedp"

	"github.com/tapeshelf-org/tapeshelf/test/browser/chromium"
)

// Screen is a page of tapeshelf and the mockup that it was ported from.
type Screen struct {
	URL    string
	Mockup string // empty if there is none
	// Demo is the same page in demo mode, for a page of another server, or "".
	Demo string
}

const (
	defaultWidth = 1440
	// No mockup is lower than this, so that was the height of their window.
	windowHeight = 800
)

//go:embed index.html.tmpl
var indexSource string

var index = template.Must(template.New("index").Parse(indexSource))

// entry is what the template shows for a screen.
type entry struct {
	Screen
	Width                         int
	Image, MockupImage, DemoImage string // relative to the page
}

// Write renders the screens of the server at base and replaces the directory out
// with the pictures and the page index.html. mockups is the directory with the
// PNG files of the mockups. A screen that reports a problem, such as a console
// error, is in the page as well, and the error says what it was.
func Write(b *chromium.Browser, base string, screens []Screen, mockups, out string) error {
	return WriteBeside(b, base, "", screens, mockups, out)
}

// WriteBeside is Write for the screens of a real server at base, each also next to the page
// of demo mode at demo plus its Demo.
func WriteBeside(b *chromium.Browser, base, demo string, screens []Screen, mockups, out string) error {
	if err := os.RemoveAll(out); err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	var entries []entry
	var problems []error
	shoot := func(url, image string, width int) error {
		picture, err := render(b, url, width)
		if picture == nil {
			return err
		}
		if err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", url, err))
		}
		return os.WriteFile(filepath.Join(out, image), picture, 0o644)
	}
	for i, s := range screens {
		e, err := newEntry(s, mockups, out)
		if err != nil {
			return err
		}
		if demo != "" {
			// Two pages can have the same mockup, and their URLs are long.
			e.Image = fmt.Sprintf("%02d.png", i+1)
		}
		if s.Demo != "" {
			e.DemoImage = fmt.Sprintf("%02d-demo.png", i+1)
			if err := shoot(demo+s.Demo, e.DemoImage, e.Width); err != nil {
				return err
			}
		}
		if err := shoot(base+s.URL, e.Image, e.Width); err != nil {
			return err
		}
		entries = append(entries, e)
	}

	var page strings.Builder
	if err := index.Execute(&page, entries); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, "index.html"), []byte(page.String()), 0o644); err != nil {
		return err
	}
	return errors.Join(problems...)
}

// Image is the name of the picture of the screen that Write makes, such as
// 08-Home.png. The docs for users name pictures by it.
func (s Screen) Image() string {
	if s.Mockup == "" {
		return strings.Trim(strings.ReplaceAll(s.URL, "/", "-"), "-") + ".png"
	}
	return s.Mockup + ".png"
}

func newEntry(s Screen, mockups, out string) (entry, error) {
	e := entry{Screen: s, Width: defaultWidth, Image: s.Image()}
	if s.Mockup == "" {
		return e, nil
	}
	path := filepath.Join(mockups, e.Image)
	file, err := os.Open(path)
	if err != nil {
		return e, fmt.Errorf("the mockup of %s: %w", s.URL, err)
	}
	defer file.Close()
	// The mockup decides about the width: wizards are narrower than other pages.
	config, err := png.DecodeConfig(file)
	if err != nil {
		return e, fmt.Errorf("the mockup %s: %w", path, err)
	}
	e.Width = config.Width
	relative, err := filepath.Rel(out, path)
	e.MockupImage = filepath.ToSlash(relative)
	return e, err
}

// still stops everything that moves.
const still = `{
	const sheet = new CSSStyleSheet();
	sheet.replaceSync("*, ::before, ::after { animation: none !important; transition: none !important; caret-color: transparent !important }");
	document.adoptedStyleSheets.push(sheet);
}`

// render returns a picture of the whole page. With an error and a picture, the
// page was there but reported problems.
func render(b *chromium.Browser, url string, width int) ([]byte, error) {
	tab, err := b.OpenTab(width, windowHeight)
	if err != nil {
		return nil, err
	}
	defer tab.Close()
	if err := tab.Open(url); err != nil {
		return nil, err
	}
	if _, err := chromium.Run(tab, "stop animations", chromedp.Evaluate[chromedp.Void](still)); err != nil {
		return nil, err
	}
	picture, err := chromium.Run(tab, "take a picture of "+url, chromedp.FullScreenshot(100))
	if err != nil {
		return nil, err
	}
	err = tab.Settle()
	for _, problem := range tab.Problems() {
		err = errors.Join(err, errors.New(problem))
	}
	return picture, err
}
