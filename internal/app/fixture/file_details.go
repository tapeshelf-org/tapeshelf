package fixture

import (
	"path"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta"
)

// typeOf returns the type that the contents of a file would show.
func typeOf(file string) string {
	switch strings.ToLower(path.Ext(file)) {
	case ".txt", ".cue", ".m3u", ".md", ".log":
		return "text/plain"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".nef":
		return "image/tiff"
	case ".mkv":
		return "video/x-matroska"
	case ".tar":
		return "application/x-tar"
	case ".pdf":
		return "application/pdf"
	case ".zip", ".odt":
		return "application/zip"
	}
	return "application/octet-stream"
}

// owner returns the owner of every file of the household.
func owner() *filemeta.Owner { return &filemeta.Owner{UID: 1000, GID: 100, Mode: 0o644} }
