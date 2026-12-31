package catalog_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
)

// lacks describes what a tape lacks for good, such as "a/x:nas a/y:T3", in pages of one.
func (l *library) lacks(tape int64) string {
	l.t.Helper()
	var all []string
	for _, u := range catalogtest.All(l.t, 1, func(p paging.Request) (paging.Page[catalog.Unreadable], error) {
		return l.MissingFiles(l.t.Context(), tape, p)
	}) {
		where := []string{}
		if u.OnNAS {
			where = append(where, "nas")
		}
		for _, o := range u.Others {
			where = append(where, fmt.Sprintf("T%d", o.Tape))
		}
		all = append(all, u.Path+":"+strings.Join(where, ","))
	}
	return strings.Join(all, " ")
}

// wanted describes what a job has to look for, with where it can be.
func (l *library) wanted(tape int64, state catalog.MissingState) string {
	l.t.Helper()
	var all []string
	for after := (catalog.MissingAt{}); ; {
		page, err := l.ListMissing(l.t.Context(), tape, state, after, 2)
		l.must(err)
		if len(page) == 0 {
			return strings.Join(all, " ")
		}
		for _, m := range page {
			one := fmt.Sprintf("%s@%d", m.Path, m.Offset)
			for _, p := range m.Places {
				one += fmt.Sprintf(",T%d", p.Tape)
			}
			for _, p := range m.NAS {
				one += ",nas:" + p
			}
			all, after = append(all, one), m.MissingAt
		}
	}
}

// Thousands of files can be the same. Each content has only the first paths, and none takes those of another.
func TestMissingNamesAFewPaths(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	for i := range 9 {
		l.record(found(fmt.Sprint("a/", i), "same", 0))
	}
	l.record(found("b/other", "other", 0))
	one, two := l.write(1, "a/7", "same"), l.write(1, "b/other", "other")
	l.verified(one, two)
	l.gone(l.at("a/1").ID)
	l.change(func(tx catalog.Tx) error { return errors.Join(tx.Miss(one), tx.Miss(two)) })
	const want = "a/7@0,T1,nas:a/0,nas:a/2,nas:a/3,nas:a/4,nas:a/5 b/other@0,T1,nas:b/other"
	if got := l.wanted(1, catalog.MissingWanted); got != want {
		t.Errorf("wanted are %q, want %q", got, want)
	}
}

// What an old tape cannot give is looked for, some of it is found, and the new tape lacks the rest.
func TestMissing(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	for path, text := range map[string]string{"a/x": "xx", "a/y": "yyy", "a/z": "zzzz", "b/one": "one", "b/two": "two"} {
		f := found(path, text, 0)
		f.Item = path[:1]
		l.record(f)
	}
	one := l.write(1, "b/one", "one")
	pack := l.put(1, catalog.Written{Size: 4096, Pack: &catalog.WrittenPack{Item: l.at("a/x").Item, Members: []catalog.PackMember{
		{WrittenContent: content(l.at("a/x"), "xx"), Offset: 512}, {WrittenContent: content(l.at("a/y"), "yyy"), Offset: 1536}, {WrittenContent: content(l.at("a/z"), "zzzz"), Offset: 2560},
	}}})
	two := l.write(1, "b/two", "two")
	l.verified(one, pack, two)
	l.archive(3, "a/y", "yyy")
	l.gone(l.at("a/y").ID, l.at("a/z").ID, l.at("b/two").ID)

	l.change(func(tx catalog.Tx) error {
		if err := tx.Miss(pack); err != nil {
			return err
		}
		return tx.Miss(two)
	})
	if got, want := l.wanted(1, catalog.MissingWanted), "a/x@512,T1,nas:a/x a/y@1536,T1,T3 a/z@2560,T1 b/two@0,T1"; got != want {
		t.Errorf("wanted are %q, want %q", got, want)
	}
	if got := l.lacks(1); got != "" {
		t.Errorf("while a job rebuilds tape 1, it lacks %q for good", got)
	}
	sum, err := l.SumMissing(t.Context(), 1, catalog.MissingWanted)
	if err != nil || sum != (catalog.Amount{Files: 4, Bytes: 12}) {
		t.Errorf("wanted are %+v, %v", sum, err)
	}
	l.change(func(tx catalog.Tx) error {
		on, err := tx.MissingOnTapes(1)
		if err != nil || len(on) != 2 || on[1] != 4 || on[3] != 1 {
			t.Errorf("on tapes are %v, %v", on, err)
		}
		return err
	})

	// Two files of the pack are found, and the third nowhere. The new pack has the two.
	l.change(func(tx catalog.Tx) error {
		for _, offset := range []int64{512, 1536} {
			if err := tx.HasMissing(1, catalog.MissingAt{Entry: pack, Offset: offset}, catalog.MissingLoose); err != nil {
				return err
			}
		}
		if files, wanted, err := tx.OfPack(1, pack); err != nil || files != 3 || wanted != 1 {
			t.Errorf("of the pack are %d files missing and %d not found, %v", files, wanted, err)
		}
		return nil
	})
	if got := l.wanted(1, catalog.MissingLoose); got != "a/x@512,T1,nas:a/x a/y@1536,T1,T3" {
		t.Errorf("in the folder are %q", got)
	}
	l.change(func(tx catalog.Tx) error { return tx.HasMissingPack(1, pack, catalog.MissingLoose) })
	if got := l.wanted(1, catalog.MissingWanted); got != "a/z@2560,T1 b/two@0,T1" {
		t.Errorf("still wanted are %q", got)
	}

	l.change(func(tx catalog.Tx) error {
		if err := tx.MoveMissing(1, 2); err != nil {
			return err
		}
		return tx.CopyMissing(2, 4)
	})
	// Tape 1 is replaced by now, so it is no other place.
	for tape, want := range map[int64]string{1: "", 2: "a/z: b/two:", 4: "a/z: b/two:"} {
		if got := l.lacks(tape); got != want {
			t.Errorf("tape %d lacks %q, want %q", tape, got, want)
		}
	}
	// Later, one of them turns up, and the job is cancelled after it was read back.
	l.change(func(tx catalog.Tx) error {
		return tx.HasMissing(2, catalog.MissingAt{Entry: two}, catalog.MissingFound)
	})
	l.archive(2, "b/two", "two")
	l.change(func(tx catalog.Tx) error {
		if err := tx.MissingIsThere(2); err != nil {
			return err
		}
		return tx.ResetMissing(2, false)
	})
	l.change(func(tx catalog.Tx) error {
		counts, err := tx.CountMissing()
		if err != nil || len(counts) != 2 || counts[2] != 1 || counts[4] != 2 {
			t.Errorf("the tapes lack %v, %v", counts, err)
		}
		return err
	})
}

// A job that ends without a new tape leaves nothing behind.
func TestResetMissing(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	l.record(found("b/one", "one", 0))
	one := l.write(1, "b/one", "one")
	l.verified(one)
	l.change(func(tx catalog.Tx) error { return tx.Miss(one) })
	l.change(func(tx catalog.Tx) error {
		return tx.HasMissing(1, catalog.MissingAt{Entry: one}, catalog.MissingFound)
	})
	l.change(func(tx catalog.Tx) error { return tx.ResetMissing(1, false) })
	if got := l.wanted(1, catalog.MissingWanted); got != "b/one@0,T1,nas:b/one" {
		t.Errorf("wanted are %q", got)
	}
	l.change(func(tx catalog.Tx) error { return tx.ResetMissing(1, true) })
	if got := l.wanted(1, catalog.MissingWanted); got != "" {
		t.Errorf("left are %q", got)
	}
}
