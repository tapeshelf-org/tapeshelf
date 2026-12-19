// Package attachment answers with a large file that the browser saves, such as a backup of
// the catalog. The file is never in memory as a whole.
package attachment

import (
	"context"
	"io"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/eventstream"
)

// File is what Serve sends. Its content never changes as long as it has this name.
type File struct {
	Name    string
	Type    string // such as application/zstd
	ModTime time.Time
	Content io.ReadSeeker
}

// Serve sends a file, or the part of it that a client asks for to go on after an
// interruption.
//
// It can take hours over a slow connection, and a client may pause it. So there is no time
// limit, only the end of the server: without that, the server would wait for the client.
// If Content fails in the middle, the connection is closed, so a client notices that the
// file is not complete.
func Serve(w http.ResponseWriter, r *http.Request, f File) {
	header := w.Header()
	header.Set("Content-Type", f.Type)
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.Name}))
	header.Set("Cache-Control", "no-store")
	header.Set("ETag", strconv.Quote(f.Name))

	conn := http.NewResponseController(w)
	defer context.AfterFunc(eventstream.Stopping(r.Context()), func() { conn.SetWriteDeadline(time.Now()) })()
	http.ServeContent(w, r, "", f.ModTime, f.Content)
}
