// Package paging cuts long lists into pages. A cursor holds the position of the
// last entry of a page, so a list that changes in the meantime neither repeats
// nor skips the others.
package paging

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
)

const (
	DefaultLimit = 100
	MaxLimit     = 1000
)

// Request asks for one page. Its Limit is positive.
type Request struct {
	Limit  int
	Cursor string // Page.Next of the page before, or "" for the first page
}

// Page is one page of a list.
type Page[T any] struct {
	Items []T
	Next  string // the cursor for the next page, or "" when this is the last one
}

// After decodes the cursor into position, a pointer to the struct that the list
// gives to Cut. It leaves position alone when the request is for the first page,
// so set it to a value before the first entry.
func (r Request) After(position any) error {
	if r.Cursor == "" {
		return nil
	}
	content, err := base64.RawURLEncoding.DecodeString(r.Cursor)
	if err == nil {
		// A cursor of another list has other fields.
		decoder := json.NewDecoder(bytes.NewReader(content))
		decoder.DisallowUnknownFields()
		err = decoder.Decode(position)
		if _, end := decoder.Token(); err == nil && end != io.EOF {
			err = errors.New("there is something after the position")
		}
	}
	if err != nil {
		return fault.Invalid("cursor", "must be the next_cursor of the same list.")
	}
	return nil
}

// Cut makes a page of at most limit entries. Query one entry more than the limit:
// that one tells Cut whether there is another page. position returns what
// identifies the place of an entry in the order of the list, as a small struct
// with exported fields. End the order with a unique column, such as the id.
func Cut[T any](entries []T, limit int, position func(T) any) Page[T] {
	if len(entries) <= limit {
		return Page[T]{Items: entries}
	}
	return Page[T]{Items: entries[:limit], Next: Cursor(position(entries[limit-1]))}
}

// Filler makes a page from a list of which only some entries belong on it, so that
// nobody knows how many have to be read. The reader passes on what belongs there and
// ends with End, or with Stop before the end of the list.
type Filler[T any] struct {
	limit int
	items []T
	last  any
}

// Fill begins a page.
func Fill[T any](r Request) *Filler[T] { return &Filler[T]{limit: r.Limit} }

// Add puts an entry on the page. position is as for Cut. It returns false when the page
// is full already; then the entry is the first of the next page, so call Stop.
func (f *Filler[T]) Add(entry T, position any) bool {
	if len(f.items) == f.limit {
		return false
	}
	f.items, f.last = append(f.items, entry), position
	return true
}

// End returns the last page.
func (f *Filler[T]) End() Page[T] { return Page[T]{Items: f.items} }

// Stop returns a page with another one behind it. position is how far the list was read.
// So a reader can stop after it has done enough for one request, even if it has found
// nothing: a page may have fewer entries than the limit.
func (f *Filler[T]) Stop(position any) Page[T] {
	if len(f.items) == f.limit {
		position = f.last
	}
	return Page[T]{Items: f.items, Next: Cursor(position)}
}

// Cursor returns the cursor for a position in a list. Cut and Filler do it for most lists.
func Cursor(position any) string {
	content, err := json.Marshal(position)
	if err != nil {
		panic(fmt.Sprintf("paging: the position is not a plain struct: %v", err))
	}
	return base64.RawURLEncoding.EncodeToString(content)
}
