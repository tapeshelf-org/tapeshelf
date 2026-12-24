package archiving

import (
	"slices"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file is about files with the same content. The job reads only the first one that it gets to and passes
// over the others, because the tape needs the content once. If that one does not give the content, the
// next one stands in for it, after all other files and one at a time, until one has given it or
// all have failed. Only then the log says of each of them why it is not on the tape.
//
// Only this call of the step knows which files it has passed over. So the checkpoint stays in front of the
// first file that did not give its content, and after an interruption the next call finds all of them again.

// lost is a file that did not give the content that the last scan has found there.
type lost struct {
	failed
	reason string // why it is not on the tape, or "" if it is there with another content
	// counted means that the room for another file with the first content was taken off.
	counted bool
}

// passOver says whether another file gives the content of this one, or is going to.
func (l *walk) passOver(f failed) bool {
	if f.sha256 == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	given, seen := l.seen[*f.sha256]
	if !seen {
		l.seen[*f.sha256] = false
		return false
	}
	if !given {
		l.others[*f.sha256] = append(l.others[*f.sha256], f)
	}
	return true
}

// give notes that the tape gets a content, so nobody has to stand in for it.
func (l *walk) give(content catalog.SHA256) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seen[content] = true
	delete(l.others, content)
}

func (l *walk) given(content catalog.SHA256) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.seen[content]
}

func (l *walk) hasOther(content catalog.SHA256) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.others[content]) > 0
}

// other takes the next file with a content that was passed over.
func (l *walk) other(content catalog.SHA256) (f failed, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if all := l.others[content]; len(all) > 0 {
		f, l.others[content] = all[0], all[1:]
		return f, true
	}
	return f, false
}

// gave looks at what a file has given that is on the tape now.
func (t *writing) gave(u *unit, i int, content catalog.SHA256) error {
	f := u.files[i]
	if f.sha256 == nil {
		return nil
	}
	if *f.sha256 == content {
		t.list.give(content)
		return nil
	}
	_, err := t.lose(failed{f, u.item, u.before}, "")
	return err
}

// lose notes that a file did not give its content, if there is another one with the same. The walk may not have
// got there yet, so the catalog has to know it too.
func (t *writing) lose(f failed, reason string) (noted bool, err error) {
	if f.sha256 == nil {
		return false, nil
	}
	if !t.list.hasOther(*f.sha256) {
		if other, err := t.Catalog.HasOther(t.ctx, f.ID, *f.sha256); !other || err != nil {
			if err != nil {
				err = storeError{err}
			}
			return false, err
		}
	}
	t.hold(f)
	t.lost = append(t.lost, lost{failed: f, reason: reason})
	return true, nil
}

// hold keeps the checkpoint in front of a file with which the job is not done. The results come in the order of
// the list, so the first one is enough.
func (t *writing) hold(f failed) {
	if t.held == nil {
		t.held = &f
	}
}

// standIn adds to the files of the next try one for each content that no file has given yet.
func (t *writing) standIn() error {
	tried := map[catalog.SHA256]bool{}
	for _, f := range t.coming {
		if f.sha256 != nil {
			tried[*f.sha256] = true
		}
	}
	for i := range t.lost {
		f := &t.lost[i]
		content := *f.sha256
		if tried[content] || t.list.given(content) || !t.list.hasOther(content) {
			continue
		}
		tried[content] = true
		if f.reason == "" && !f.counted {
			// The other content has taken the room of this one.
			f.counted = true
			t.list.room -= pack.EntrySize(f.Path, f.Size) + f.Extra + pack.EndSize
		}
		if t.list.room < 0 {
			return &pipeline.TapeError{Err: tape.ErrNoSpace} // the next tape gets it
		}
		other, _ := t.list.other(content)
		t.coming = append(t.coming, other)
	}
	return nil
}

// missed returns the files of which the tape does not have the content, because no other one has given it either.
func (t *writing) missed() []lost {
	return slices.DeleteFunc(slices.Clone(t.lost), func(f lost) bool { return f.reason == "" || t.list.given(*f.sha256) })
}
