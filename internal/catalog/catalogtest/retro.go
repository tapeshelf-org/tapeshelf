package catalogtest

import (
	"fmt"
	"iter"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
)

// What RetroGames has, with items of depth 1 and the default packs: the numbers of the
// mockup CollectionEdit.
const (
	RetroItems      = 2046
	RetroMarked     = 3 // of the items
	RetroLargest    = 4_200_000_000
	RetroSmallFiles = 412_906
	RetroPacks      = 1961
)

// RetroGames returns the files of the folder games/retro, folder by folder. Three of the
// items are folders with a marker further down.
func RetroGames() iter.Seq[catalog.Found] {
	return func(yield func(catalog.Found) bool) {
		const (
			bundle    = 3000 // small files of the first item, which need three packs
			bundled   = 900_000
			withSmall = RetroPacks - 3 // the other items with small files have one pack each
		)
		rest := RetroSmallFiles - bundle
		for i := range RetroItems {
			item, small, large := fmt.Sprintf("games/retro/Game %04d (USA)", i), 0, int64(700_000_000+i*1_000_000)
			switch {
			case i == 0:
				small, large = bundle, RetroLargest-bundle*bundled
			case i <= withSmall:
				small = rest / withSmall
				if i <= rest%withSmall {
					small++
				}
			}
			var names []string
			if i > 0 && i <= RetroMarked {
				item = fmt.Sprintf("games/retro/Game 0000 (USA)/extras %d", i) // in the first item
				names = append(names, catalog.Marker)
			}
			for n := range small - len(names) {
				names = append(names, fmt.Sprintf("media/%03d/shot-%05d.png", n/100, n))
			}
			if !yield(catalog.Found{Path: item + "/disc.bin", Item: item, Size: large, ModTime: Now}) {
				return
			}
			for n, name := range names {
				size := int64(2000 + n*40)
				if i == 0 {
					size = bundled
				} else if name == catalog.Marker {
					size = 0
				}
				if !yield(catalog.Found{Path: item + "/" + name, Item: item, Size: size, ModTime: Now}) {
					return
				}
			}
		}
	}
}
