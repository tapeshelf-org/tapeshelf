package catalog

// version is a version of a file in the terms of the tables.
type version struct {
	n       int64
	size    int64
	mtime   int64 // Unix nanoseconds
	content int64 // 0 while nobody has read the file
}

// history is what next needs to know besides the current version.
type history struct {
	// onTape is true if a tape has the content of the current version, also one
	// that is lost or was not read back yet.
	onTape bool
	// before is the version before the current one. Its n is 0 if there is none.
	before version
}

type change int

const (
	unchanged change = iota
	changed
)

// needsHistory says whether next depends on its argument h.
func (v version) needsHistory(seen version) bool {
	return !(v.sameStamp(seen) && (seen.content == 0 || seen.content == v.content))
}

func (v version) sameStamp(o version) bool { return v.size == o.size && v.mtime == o.mtime }

// next returns the version of a file after seen was found at its path. Size and
// time decide first, then the hash.
//
// The number rises only when a tape has the current version, because otherwise
// that version is forgotten. It falls when the file has got back the content of
// the version before and no tape has anything in between.
func (v version) next(seen version, h history) (version, change) {
	var next version
	kind := unchanged
	switch {
	case v.sameStamp(seen) && (seen.content == 0 || seen.content == v.content):
		return v, unchanged
	case seen.content != 0 && seen.content == v.content:
		// Only the time differs.
		next = version{n: v.n, size: seen.size, mtime: seen.mtime, content: v.content}
		return next, unchanged
	case v.sameStamp(seen) && v.content == 0:
		// The file was read for the first time.
		next = version{n: v.n, size: v.size, mtime: v.mtime, content: seen.content}
	default:
		next = version{n: v.n, size: seen.size, mtime: seen.mtime, content: seen.content}
		kind = changed
		if h.onTape {
			next.n++
			return next, kind
		}
	}
	if h.before.n != 0 && next.content == h.before.content {
		next.n = h.before.n
	}
	return next, kind
}
