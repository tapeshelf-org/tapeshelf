package phototape

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

// sample is the tape T003 of the mockups.
func sample() ontape.Page {
	return ontape.Page{
		Info: ontape.Info{
			Tape: "T003", VolumeName: "Photos Vol. 1", WrittenAt: golden.Now,
			Photos: &ontape.PhotoCount{Files: 9214, Previews: 9214 - 1207},
		},
		Months:  []ontape.PhotoMonth{{Month: "2021-12", Files: 5100, Missing: 1207}, {Month: "2010-03", Files: 4114}},
		Lists:   []ontape.PhotoList{{Number: 3, First: 0}, {Number: 4, First: 5000}},
		Missing: map[ontape.Missing]int64{ontape.NotMade: 1200, ontape.Unreadable: 4, ontape.Elsewhere: 1, ontape.NoRoom: 2},
		Style:   "photos/page-0a.css", Script: "photos/page-0b.js", Folder: "photos/",
	}
}

func TestPage(t *testing.T) {
	golden.Check(t, "page", Page(newPage(sample())))
	one := sample()
	one.Months = one.Months[:1]
	one.Photos = &ontape.PhotoCount{Files: 1, Previews: 1}
	one.Summary = &ontape.SummaryInfo{Exporter: "albums"} // which gives a link
	golden.Check(t, "page-one", Page(newPage(one)))
}

// Not even the name of a collection can end a tag or the script with the data.
func TestNamesAreText(t *testing.T) {
	p := sample()
	p.VolumeName = `"><script>alert(1)</script>`
	p.Months[0].Month = `2021-12</script><script>alert(2)</script>`
	var out bytes.Buffer
	if err := Write(&out, p); err != nil {
		t.Fatal(err)
	}
	if html := out.String(); strings.Contains(html, "alert(1)</script>") || strings.Contains(html, "alert(2)</script>") || strings.Count(html, "<script") != 2 {
		t.Errorf("a name is part of the page:\n%s", html)
	}
	if err := Write(full{}, p); err == nil {
		t.Error("an error of the tape is lost")
	}
}

type full struct{}

func (full) Write([]byte) (int, error) { return 0, errors.New("no space") }

// The page can ask nobody for anything, and has everything that it needs next to it.
func TestThePageNeedsNothingElse(t *testing.T) {
	var out bytes.Buffer
	if err := Write(&out, sample()); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"index.html": out.String()}
	for name, content := range Assets() {
		files[name] = string(content)
	}
	if len(files) != 3 {
		t.Errorf("%d files, want 3", len(files))
	}
	for name, content := range files {
		for _, bad := range []string{"https://", "http://", "url(", "@import", "@font-face", "XMLHttpRequest", "hx-get"} {
			if i := strings.Index(content, bad); i >= 0 {
				t.Errorf("%s has %q in %q", name, bad, content[max(0, i-60):min(len(content), i+60)])
			}
		}
	}
	if !strings.Contains(files["index.html"], "default-src &#39;none&#39;") {
		t.Error("the page has no policy")
	}
}
