package archiving

import (
	"sync"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pack"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
)

// details are what the user wants to keep about a file besides its content. Only what is
// switched on is here.
type details struct {
	owner      *filemeta.Owner
	attributes filemeta.Attributes
	// kind finds out the type while the file is read, or is nil if that is not needed. Most
	// files of a new collection are read for the first time here, and not by a scan.
	kind *kind
	// modTime is what the last scan has found.
	modTime time.Time
}

func detailsOf(f catalog.File, keep filemeta.Keep) details {
	d := details{modTime: f.ModTime}
	if keep.Owner {
		d.owner = f.Owner
	}
	if keep.Attributes {
		d.attributes = f.Attributes
	}
	if keep.Type && f.Type == "" {
		d.kind = &kind{}
	}
	return d
}

// extra is what a pack needs besides for the file.
func (d details) extra(path string) int64 { return pack.ExtraSize(path, d.attributes) }

// source returns the content of a file, and watches it for its type.
func (d details) source(s pipeline.Source) pipeline.Source {
	if d.kind == nil {
		return s
	}
	return watched{s, d.kind}
}

// kind is the type of a file, once it is known.
type kind struct {
	mu   sync.Mutex // a read that hangs can end after everything else
	name string
}

func (k *kind) get() string {
	if k == nil {
		return ""
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.name
}

type watched struct {
	pipeline.Source
	kind *kind
}

func (w watched) Open() (pipeline.Content, error) {
	c, err := w.Source.Open()
	if err != nil {
		return nil, err
	}
	return &watching{Content: c, kind: w.kind}, nil
}

type watching struct {
	pipeline.Content
	kind *kind
	head []byte
}

func (w *watching) Read(p []byte) (int, error) {
	n, err := w.Content.Read(p)
	if missing := filemeta.HeadSize - len(w.head); missing > 0 {
		w.head = append(w.head, p[:min(n, missing)]...)
	}
	return n, err
}

// Check comes after the last byte. Only then it is certain that all of them belong to the
// content whose hash is stored.
func (w *watching) Check() error {
	err := w.Content.Check()
	if err == nil {
		w.kind.mu.Lock()
		defer w.kind.mu.Unlock()
		w.kind.name = filemeta.TypeOf(w.head)
	}
	return err
}
