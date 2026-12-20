// Package static holds the style sheets, the scripts, the fonts and the icon, which
// are part of the binary. Nothing that a page needs comes from the internet.
//
// htmax.min.js and sortable.min.js come from npm packages and are not edited.
// docs/dependencies.md says how to upgrade them.
package static

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
	"slices"
)

//go:embed *.css *.js *.svg *-LICENSE.txt fonts
var files embed.FS

// summaryView has the files of SummaryView. They are not in files, because a browser gets
// them only for the frame, with the policy of that.
//
//go:embed summaryview
var summaryView embed.FS

// Version identifies the content of all files together. It is part of their
// URLs, so a browser can keep a file for ever and still gets a changed one.
var Version = version(files)

func version(files fs.FS) string {
	h := sha256.New()
	err := fs.WalkDir(files, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		content, err := fs.ReadFile(files, path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(content)
		h.Write([]byte(path))
		h.Write(sum[:])
		return nil
	})
	if err != nil {
		panic(err) // an embedded file can always be read
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// PhotoTape returns the script and the style sheet for the page on a tape with photos. Their
// names change with their content. The fonts stay here: they are larger than everything else,
// and every computer has some.
func PhotoTape() map[string][]byte {
	read := func(name string) []byte {
		content, err := files.ReadFile(name)
		if err != nil {
			panic(err) // an embedded file can always be read
		}
		return content
	}
	_, app, _ := bytes.Cut(read("app.css"), []byte("/* Elements."))
	assets := map[string][]byte{}
	for ending, content := range map[string][]byte{
		".css": slices.Concat(read("tokens.css"), []byte("\n/* Elements."), app),
		".js":  slices.Concat(read("photogrid.js"), []byte("\n"), read("phototape.js")),
	} {
		sum := sha256.Sum256(content)
		assets["page-"+hex.EncodeToString(sum[:6])+ending] = content
	}
	return assets
}

// SummaryView returns the page that shows the summary of a collection, with its script and its
// style sheet. It is the view for the contract in docs/exporters.md that tapeshelf itself has:
// the page Summary shows it in a frame, and a tape has the same files beside its data.js.
func SummaryView() map[string][]byte {
	view := map[string][]byte{}
	for _, name := range []string{"index.html", "summaryview.js", "summaryview.css"} {
		content, err := summaryView.ReadFile("summaryview/" + name)
		if err != nil {
			panic(err) // an embedded file can always be read
		}
		if name == "summaryview.css" {
			tokens, err := files.ReadFile("tokens.css")
			if err != nil {
				panic(err)
			}
			content = slices.Concat(tokens, []byte("\n"), content)
		}
		view[name] = content
	}
	return view
}

// Serve answers with the file named by the path values "version" and "path".
func Serve(w http.ResponseWriter, r *http.Request) {
	path := r.PathValue("path")
	if info, err := fs.Stat(files, path); err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	// A page that was open during an upgrade still asks for the old version. It
	// gets the current file, which must not be stored under the old name.
	if r.PathValue("version") == Version {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-store")
	}
	http.ServeFileFS(w, r, files, path)
}
