package catalog_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// itemsOn describes the items on a tape, such as "Zelda [USA] 12, big 3".
func (l *library) itemsOn(tape int64) string {
	l.t.Helper()
	var all []string
	l.must(l.store.ReadTx(l.t.Context(), func(q *gen.Queries) error {
		items, err := catalog.In(l.t.Context(), q).ItemsOnTape(tape)
		for _, i := range items {
			all = append(all, strings.Replace(fmt.Sprintf("%s [%s] %d", i.Name, i.Edition, i.Bytes), " []", "", 1))
		}
		return err
	}))
	slices.Sort(all)
	return strings.Join(all, ", ")
}

func TestItemsOnATape(t *testing.T) {
	t.Parallel()
	l := newLibrary(t)
	for path, item := range map[string]string{"snes/game/a.txt": "snes/game", "snes/game/big": "snes/game", "gba/Zelda.gba": "gba/Zelda.gba", "gba/Metroid.gba": "gba/Metroid.gba"} {
		f := found(path, path, 0)
		f.Item = item
		l.record(f)
	}
	want := func(when string, tape int64, want string) {
		t.Helper()
		if got := l.itemsOn(tape); got != want {
			t.Errorf("%s, the tape has %s\nwant %s", when, got, want)
		}
	}
	want("before anything is written", 1, "")
	pack := catalog.WrittenPack{Item: l.at("snes/game/a.txt").Item, Members: []catalog.PackMember{{WrittenContent: content(l.at("snes/game/a.txt"), "snes/game/a.txt"), Offset: 512}}}
	packed := l.put(1, catalog.Written{Size: 10240, Pack: &pack})
	big := l.write(1, "snes/game/big", "snes/game/big")
	want("before anything is read back", 1, "")
	l.verified(packed, big)
	l.archive(1, "gba/Zelda.gba", "gba/Zelda.gba")
	l.archive(2, "gba/Metroid.gba", "gba/Metroid.gba")
	l.verified(l.put(4, catalog.Written{CopyOf: packed}))
	want("without a summary", 1, "Zelda.gba 13, game 10253")
	want("the second one", 2, "Metroid.gba 15")
	want("the copy", 4, "game 10240")

	// The titles of the last finished run. An entry that only names a file inside of an
	// item says nothing about the item.
	entries := described("gba/Zelda.gba=The Legend of Zelda", "snes/game=A Game", "snes/game/big=Something inside")
	entries[0].Edition = "USA"
	l.summarize(entries...)
	want("with a summary", 1, "A Game 10253, The Legend of Zelda [USA] 13")
	l.summarize(described("gba/Zelda.gba=Zelda")...)
	want("with another one", 1, "Zelda 13, game 10253")
}

func TestMonthsOnATape(t *testing.T) {
	t.Parallel()
	l := newPhotoLibrary(t)
	at := func(year int, month time.Month) time.Time { return time.Date(year, month, 5, 12, 0, 0, 0, time.UTC) }
	for text, taken := range map[string]time.Time{"1": at(2010, 6), "22": at(2010, 6), "333": at(2009, 12), "4444": at(2012, 1)} {
		l.record(found(text+".jpg", text, 0))
		l.taken(text, taken)
	}
	l.archive(1, "1.jpg", "1")
	l.archive(1, "22.jpg", "22")
	l.archive(1, "333.jpg", "333")
	l.archive(2, "4444.jpg", "4444")
	for tape, want := range map[int64]string{1: "2009-12 1 3, 2010-06 2 3", 2: "2012-01 1 4", 3: ""} {
		var got []string
		l.must(l.store.ReadTx(t.Context(), func(q *gen.Queries) error {
			months, err := catalog.In(t.Context(), q).MonthsOnTape(tape)
			for _, m := range months {
				got = append(got, fmt.Sprintf("%s %d %d", m.Month.Format("2006-01"), m.Files, m.Bytes))
			}
			return err
		}))
		if text := strings.Join(got, ", "); text != want {
			t.Errorf("tape %d has %s, want %s", tape, text, want)
		}
	}
}
