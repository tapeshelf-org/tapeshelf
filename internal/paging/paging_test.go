package paging

import (
	"encoding/base64"
	"errors"
	"slices"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
)

type position struct{ ID int }

// list returns a page of the numbers 1 to size, as a query with
// "WHERE id > ? ORDER BY id LIMIT ?" would.
func list(size int, r Request) (Page[int], error) {
	var after position
	if err := r.After(&after); err != nil {
		return Page[int]{}, err
	}
	var rows []int
	for id := after.ID + 1; id <= size && len(rows) < r.Limit+1; id++ {
		rows = append(rows, id)
	}
	return Cut(rows, r.Limit, func(id int) any { return position{id} }), nil
}

func TestPages(t *testing.T) {
	tests := []struct {
		size, limit int
		want        [][]int
	}{
		{0, 3, [][]int{nil}},
		{2, 3, [][]int{{1, 2}}},
		{3, 3, [][]int{{1, 2, 3}}}, // no empty page at the end
		{4, 3, [][]int{{1, 2, 3}, {4}}},
		{3, 1, [][]int{{1}, {2}, {3}}},
	}
	for _, tt := range tests {
		var got [][]int
		for r := (Request{Limit: tt.limit}); len(got) <= tt.size; {
			page, err := list(tt.size, r)
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, page.Items)
			if r.Cursor = page.Next; r.Cursor == "" {
				break
			}
		}
		if !slices.EqualFunc(got, tt.want, slices.Equal) {
			t.Errorf("%d entries with limit %d: pages %v, want %v", tt.size, tt.limit, got, tt.want)
		}
	}
}

func TestInvalidCursors(t *testing.T) {
	encode := base64.RawURLEncoding.EncodeToString
	for name, cursor := range map[string]string{
		"not base64":        "%%%",
		"not JSON":          encode([]byte("hello")),
		"of another list":   encode([]byte(`{"Path":"/a"}`)),
		"wrong type":        encode([]byte(`{"ID":"a"}`)),
		"something after":   encode([]byte(`{"ID":1}{"ID":2}`)),
		"cut short":         encode([]byte(`{"ID":1`)),
		"nothing in base64": "=",
	} {
		_, err := list(3, Request{Limit: 1, Cursor: cursor})
		var f *fault.Error
		if !errors.As(err, &f) || f.Code != fault.BadRequest || f.Details["field"] != "cursor" {
			t.Errorf("%s: %v, want bad_request for the field cursor", name, err)
		}
	}
}
