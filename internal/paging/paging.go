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
	entries = entries[:limit]
	content, err := json.Marshal(position(entries[limit-1]))
	if err != nil {
		panic(fmt.Sprintf("paging: the position is not a plain struct: %v", err))
	}
	return Page[T]{Items: entries, Next: base64.RawURLEncoding.EncodeToString(content)}
}
