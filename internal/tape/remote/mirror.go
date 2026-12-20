package remote

import (
	"cmp"
	"fmt"
	"sync"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// mirror is what the main program knows of a mounted volume. The Agent sends every change.
type mirror struct {
	mu      sync.Mutex
	changed *sync.Cond

	files listing
	next  *listing // a new list that is not complete yet
	seen  int64    // the number of the last change
	ready bool     // the first list is complete
	ended error    // no more changes come

	usage   tape.Usage
	unknown error // why there is no usage
	lost    error // why nothing can be read any more
	spool   tape.SpoolState
}

// listing has the files in the order in which the Agent has listed them, or in which they came.
type listing struct {
	files []tape.File // without a path where one was removed
	at    map[string]int
}

func newListing() listing { return listing{at: map[string]int{}} }

// put adds a file, or changes it where it is.
func (l *listing) put(f tape.File) {
	if i, ok := l.at[f.Path]; ok {
		l.files[i] = f
		return
	}
	l.at[f.Path] = len(l.files)
	l.files = append(l.files, f)
}

func (l *listing) remove(path string) {
	if i, ok := l.at[path]; ok {
		l.files[i] = tape.File{}
		delete(l.at, path)
	}
	if len(l.files) > 1000 && len(l.files) > 2*len(l.at) {
		again := newListing()
		for _, f := range l.all() {
			again.put(f)
		}
		*l = again
	}
}

func (l *listing) rename(from, to string) {
	if _, ok := l.at[from]; !ok || from == to {
		return
	}
	l.remove(to)
	i := l.at[from] // remove can have moved it
	delete(l.at, from)
	l.files[i].Path = to
	l.at[to] = i
}

func (l *listing) all() []tape.File {
	files := make([]tape.File, 0, len(l.at))
	for _, f := range l.files {
		if f.Path != "" {
			files = append(files, f)
		}
	}
	return files
}

func newMirror() *mirror {
	m := &mirror{files: newListing()}
	m.changed = sync.NewCond(&m.mu)
	return m
}

func (m *mirror) apply(c volumeChange) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c.Number != m.seen+1 {
		return fmt.Errorf("%w: change %d of a volume after %d", errDamaged, c.Number, m.seen)
	}
	m.seen = c.Number
	if c.Begins {
		next := newListing()
		m.next = &next
	}
	files := &m.files
	if m.next != nil {
		files = m.next
	}
	for _, f := range c.Files {
		if f.Path == "" || f.Size < 0 {
			return fmt.Errorf("%w: a file %q of %d bytes", errDamaged, f.Path, f.Size)
		}
		files.put(f.file())
	}
	if len(files.at) > mostFiles {
		return fmt.Errorf("%w: more than %d files", errDamaged, mostFiles)
	}
	if c.Removed != "" {
		files.remove(c.Removed)
	}
	if c.Renamed != nil {
		files.rename(c.Renamed.From, c.Renamed.To)
	}
	if c.Complete && m.next != nil {
		m.files, m.next, m.ready = *m.next, nil, true
	}
	if c.Usage != nil {
		m.usage, m.unknown = *c.Usage, nil
	}
	if c.Unknown != nil {
		m.unknown = c.Unknown.decode()
	}
	if c.Lost != nil {
		m.lost = c.Lost.decode()
	}
	if c.Spool != nil {
		safe := max(m.spool.Safe, c.Spool.Safe)
		m.spool = *c.Spool
		m.spool.Safe = safe
	}
	m.changed.Broadcast()
	return nil
}

// end says that no more changes come, and why.
func (m *mirror) end(why error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ended = cmp.Or(m.ended, why)
	m.changed.Broadcast()
}

// wait returns when a change is here.
func (m *mirror) wait(there func() bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for !there() {
		if m.ended != nil {
			return m.ended
		}
		m.changed.Wait()
	}
	return nil
}
