package fixture

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/summary"
)

// This file has the entries of the two summaries. Those that a mockup shows are written down,
// and the rest is made up, with names that belong to no real game.

const t007 = "T007"

// entriesOf returns the entries of a collection, as many as its summary has.
func (h *household) entriesOf(id string) []summary.ViewEntry {
	s := h.summaries[id]
	if id == retro {
		return games(int(s.Entries), int(s.Pictures), h.tape(t007).Name)
	}
	return documents(int(s.Entries))
}

// entriesOnTape returns those of which a tape has content. A copy has what its original has.
func (h *household) entriesOnTape(t library.Tape) []summary.ViewEntry {
	if h.summaries[t.Collection] == nil {
		return nil
	}
	first := h.original(t)
	var some []summary.ViewEntry
	for _, e := range h.entriesOf(t.Collection) {
		if slices.ContainsFunc(e.Tapes, func(n summary.Named) bool { return n.ID == first }) {
			some = append(some, e)
		}
	}
	return some
}

// platforms are the folders with games, and what the exporter calls them.
var platforms = []struct {
	folder, name string
	from         int // the year of the first games
}{
	{"nes", "NES", 1985}, {"snes", "Super Nintendo", 1991}, {"gba", "Game Boy Advance", 2001}, {"psx", "PlayStation", 1995}, {"n64", "Nintendo 64", 1996},
}

var genres = []string{"Action", "Adventure", "Fighting", "Platform", "Puzzle", "Racing", "Role-playing", "Shooter", "Sports", "Strategy"}

// shownGames are those of the mockups: the title, the folder, the year and the genre.
var shownGames = []struct {
	title, folder string
	year          int
	genre         string
}{
	{"Advance Wars", "gba", 2001, "Strategy"}, {"Ape Escape", "psx", 1999, "Platform"}, {"Banjo-Kazooie", "n64", 1998, "Platform"},
	{"Castlevania: Symphony of the Night", "psx", 1997, "Action"}, {"Chrono Trigger", "snes", 1995, "Role-playing"}, {"Einhänder", "psx", 1998, "Shooter"},
	{"F-Zero", "snes", 1991, "Racing"}, {"Final Fantasy VII", "psx", 1997, "Role-playing"}, {"Golden Sun", "gba", 2001, "Role-playing"},
	{"Kirby's Adventure", "nes", 1993, "Platform"}, {"The Legend of Zelda: A Link to the Past", "snes", 1992, "Adventure"}, {"Mega Man 2", "nes", 1989, "Platform"},
	{"Metal Gear Solid", "psx", 1998, "Action"}, {"Metroid Fusion", "gba", 2002, "Action"}, {"Super Mario 64", "n64", 1996, "Platform"},
	{"Super Metroid", "snes", 1994, "Action"}, {"Tomba!", "psx", 1998, "Platform"}, {"Vagrant Story", "psx", 2000, "Role-playing"},
	{"Wario Land 4", "gba", 2001, "Platform"}, {"Wave Race 64", "n64", 1996, "Racing"},
	{"Bugs Bunny: Lost in Time", "psx", 1999, "Platform"}, {"Crash Bandicoot", "psx", 1996, "Platform"}, {"Crash Bandicoot 2: Cortex Strikes Back", "psx", 1997, "Platform"},
	{"Crash Bandicoot: Warped", "psx", 1998, "Platform"}, {"Croc: Legend of the Gobbos", "psx", 1997, "Platform"}, {"Gex: Enter the Gecko", "psx", 1998, "Platform"},
	{"Heart of Darkness", "psx", 1998, "Platform"}, {"Jumping Flash!", "psx", 1995, "Platform"}, {"Klonoa: Door to Phantomile", "psx", 1998, "Platform"},
	{"Mega Man 8", "psx", 1997, "Platform"}, {"Oddworld: Abe's Oddysee", "psx", 1997, "Platform"}, {"Pac-Man World", "psx", 1999, "Platform"},
	{"Pandemonium!", "psx", 1996, "Platform"}, {"Rayman", "psx", 1995, "Platform"}, {"Rayman 2: The Great Escape", "psx", 2000, "Platform"},
	{"Spyro the Dragon", "psx", 1998, "Platform"}, {"Spyro 2: Ripto's Rage!", "psx", 1999, "Platform"}, {"Spyro: Year of the Dragon", "psx", 2000, "Platform"},
	{"Tomb Raider", "psx", 1996, "Action"}, {"Tomb Raider II", "psx", 1997, "Action"}, {"Tomb Raider III", "psx", 1998, "Action"},
	{"Tomb Raider Chronicles", "psx", 2000, "Action"}, {"Tomb Raider: The Last Revelation", "psx", 1999, "Action"},
	{"Tomba! 2: The Evil Swine Return", "psx", 2000, "Platform"},
}

var languages = map[string]string{"USA": "English", "Europe": "English", "Germany": "German", "Japan": "Japanese"}

// otherVersions are the files of the games above for other regions. Only the last ones of Final
// Fantasy VII and Tomb Raider II are not on tape yet.
var otherVersions = map[string][]string{
	"Chrono Trigger": {"Japan"}, "Final Fantasy VII": {"Europe", "Japan, International"},
	"The Legend of Zelda: A Link to the Past": {"Europe, Rev 1", "Germany"}, "Super Mario 64": {"Europe"},
	"Tomb Raider": {"Europe"}, "Tomb Raider II": {"Europe", "Japan"},
}

// noPicture are those of the games above without one.
var noPicture = []string{"Einhänder", "Tomb Raider Chronicles"}

// The parts of the names that are made up.
var (
	firstWords = strings.Fields("Amber Brass Cinder Copper Crooked Distant Dusty Emerald Faded Gentle Hollow Iron Ivory Jade Lantern Little Marble Midnight Misty Northern " +
		"Opal Paper Quiet Restless Rusty Silver Sleeping Tidal Velvet Wandering Winter Wooden Yonder Zephyr")
	secondWords = strings.Fields("Acorn Alley Anvil Atlas Beacon Bramble Cabinet Canyon Carousel Clockwork Comet Courier Ferry Garden Harbour Hedgerow Island Junction Kettle " +
		"Lagoon Lighthouse Meadow Orchard Parade Pendulum Quarry Railway Signal Station Tinker Umbrella Viaduct Voyage Windmill")
)

func platformOf(folder string) (name string, from int) {
	for _, p := range platforms {
		if p.folder == folder {
			return p.name, p.from
		}
	}
	panic("fixture: there is no folder " + folder)
}

// games returns n entries, some of them versions of one game. All but the last ones have a
// picture, and two of those that a mockup shows have none.
func games(n, pictures int, volume string) []summary.ViewEntry {
	tape := []summary.Named{{ID: t007, Name: volume}}
	all := make([]summary.ViewEntry, 0, n)
	add := func(title, folder, name, edition string, year int, genre ...string) *summary.ViewEntry {
		platform, _ := platformOf(folder)
		region, _, _ := strings.Cut(edition, ",")
		all = append(all, summary.ViewEntry{
			Entry: summary.Entry{
				Path: "games/retro/" + folder + "/" + name + " (" + strings.ReplaceAll(edition, ", ", ") (") + ")", Title: title, Subtitle: platform, Year: year,
				Group: folder + " " + title, Edition: edition,
				Fields: map[string]any{"platform": platform, "genre": genre, "region": region, "language": languages[region], "players": float64(1 + len(all)%4)},
			},
			Tapes: tape, OnNAS: true,
		})
		e := &all[len(all)-1]
		if i := len(all); i <= pictures+len(noPicture) && !slices.Contains(noPicture, title) {
			e.Picture = &summary.ViewPicture{File: summary.PicturesFile(1 + i/summary.PicturesInFile), ID: fmt.Sprint(i)}
		}
		return e
	}
	for _, g := range shownGames {
		for i, edition := range append([]string{"USA"}, otherVersions[g.title]...) {
			e := add(g.title, g.folder, strings.ReplaceAll(g.title, ":", " -"), edition, g.year, g.genre)
			switch g.title {
			case "Ape Escape", "Wave Race 64", "Tomb Raider: The Last Revelation":
				e.Tapes = nil
			case "Tomb Raider II":
				if edition == "Japan" {
					e.Tapes = nil
				}
			case "Final Fantasy VII":
				if region := e.Fields["region"]; region == "Japan" {
					e.Tapes, e.Year = nil, 1998
				}
				e.Description = "Cloud Strife, once a soldier, joins a small group of rebels against Shinra, a company that burns the life of the planet to make electricity. " +
					"Then Sephiroth, the hero he looked up to, comes back, and the fight for one city becomes a chase across the world."
				e.Tags = []string{"favourite", "finished"}
				e.Fields["developer"], e.Fields["publisher"], e.Fields["players"] = "Square", "Sony Computer Entertainment", 1.0
				e.Links = map[string]string{"RomM": fmt.Sprintf("https://romm.example/rom/%d", 1187+i)}
			case "Tomba!":
				e.OnNAS, e.Kept = false, true
				e.Description = "Tomba, a wild boy with pink hair, goes after the pigs that stole his grandfather’s golden bracelet. He jumps on their backs, bites and throws them. " +
					"On the way people ask him for favours, about 130 in all, and each one is a small adventure."
				e.Fields["genre"] = []string{"Platform", "Adventure"}
				e.Fields["developer"], e.Fields["publisher"], e.Fields["players"] = "Whoopee Camp", "Sony Computer Entertainment", 1.0
			}
		}
	}
	shown := len(all)
	for i := 0; len(all) < n; i++ {
		p := platforms[i%len(platforms)]
		title := firstWords[i%len(firstWords)] + " " + secondWords[(i/len(firstWords)+i)%len(secondWords)]
		if round := i / (len(firstWords) * len(secondWords)); round > 0 {
			title += fmt.Sprintf(" %d", round+1)
		}
		editions := []string{"USA", "Europe", "Japan"}
		// The answer of Dec 12 has the first 1,722 entries. It ends with both versions of
		// Sleeping Alley 2 and without Tidal Anvil 2, so it has the 1,533 games of mockup 38.
		two := i%11 == 4
		if title == "Sleeping Alley 2" || title == "Tidal Anvil 2" {
			two = !two
		}
		switch { // how many versions
		case i%61 == 4 && i > 100:
		case two:
			editions = editions[:2]
		default:
			editions = editions[:1]
		}
		for _, edition := range editions[:min(len(editions), n-len(all))] {
			add(title, p.folder, fmt.Sprintf("Working title %03d", 1+i/len(platforms)), edition, p.from+i%6, genres[i/7%len(genres)])
		}
	}
	// What is not on tape yet is spread evenly, besides those above. After Dec 12 more of it came.
	// The shift moves the first 18 marks one entry earlier. Two of them then take a game with one
	// version instead of one of two versions, so T007 has the 1,501 games of mockup 42.
	waits, shift := 119-5, 18
	if n < 1790 {
		waits = 118 - 5
	}
	for i := range n - shown {
		if (i*waits+shift)/(n-shown) != ((i+1)*waits+shift)/(n-shown) {
			all[shown+i].Tapes = nil
		}
	}
	return all
}

// covers returns the pictures of a file. Each is a few rectangles in one of some colours.
func covers(entries []summary.ViewEntry, file string) []summary.SmallPicture {
	var all []summary.SmallPicture
	for _, e := range entries {
		if e.Picture != nil && e.Picture.File == file {
			n, _ := strconv.Atoi(e.Picture.ID)
			all = append(all, summary.SmallPicture{ID: e.Picture.ID, JPEG: coverNumber(n - 1)})
		}
	}
	return all
}

// drawnCovers is how many covers there are to draw. The entries take them in turn. The frame of a
// page gets 500 pictures in one file, and asks for up to four files, so drawing each picture for
// each request kept a slow computer busy for many seconds, also after the page was gone. With
// this number, hardly any two alike are close to each other in the frame.
const drawnCovers = 139

func coverNumber(n int) []byte { return allCovers()[n%drawnCovers] }

var allCovers = sync.OnceValue(func() [][]byte {
	all := make([][]byte, drawnCovers)
	for n := range all {
		all[n] = drawCover(n)
	}
	return all
})

func drawCover(n int) []byte {
	tint := func(i int) color.Color {
		level := func(shift int) uint8 { return uint8(40 + (i*(37+shift*22)+shift*61)%170) }
		return color.RGBA{level(0), level(1), level(2), 255}
	}
	const width, height = 150, 200
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	fill := func(r image.Rectangle, c color.Color) {
		draw.Draw(picture, r, image.NewUniform(c), image.Point{}, draw.Src)
	}
	fill(picture.Bounds(), tint(n))
	for i := range 3 + n%3 {
		x, y := (n*23+i*47)%110, 60+(n*31+i*29)%100
		fill(image.Rect(x, y, x+20+(n+i*13)%50, y+16+(n*7+i*17)%60), tint(n*5+i*11+1))
	}
	fill(image.Rect(0, 180, width, height), tint(n+3))
	var out bytes.Buffer
	if err := jpeg.Encode(&out, picture, &jpeg.Options{Quality: 60}); err != nil {
		panic(err) // the picture is our own
	}
	return out.Bytes()
}

// shownDocuments are those of the mockup.
var shownDocuments = []struct {
	title, subtitle, kind, person, place string
	year, pages                          int
}{
	{"Allotment garden lease", "Plot 47, with a plan of the garden", "Agreement", "Stanisław", "Poznań", 1978, 3},
	{"Birth certificate of Helena Zawadzka", "Certified copy from 1952", "Certificate", "Helena", "Łódź", 1931, 1},
	{"Building permit for the house", "With the drawings of the architect", "Permit", "Stanisław", "Luboń", 1974, 12},
	{"Grandma Helena’s recipes", "Notebook, handwritten", "Notebook", "Helena", "Poznań", 1962, 84},
	{"Health record book of Anna", "Vaccinations and school check-ups", "Medical", "Anna", "Poznań", 1958, 22},
	{"Land register extract", "The plot in Luboń", "Deed", "Stanisław", "Luboń", 1973, 4},
	{"Letters from Vilnius", "From aunt Maria, 1946 to 1948", "Letter", "Helena", "Vilnius", 1946, 31},
	{"Marriage certificate of Helena and Stanisław", "Civil registry office", "Certificate", "Helena,Stanisław", "Łódź", 1955, 2},
	{"Primary school reports of Anna", "Eight school years", "School", "Anna", "Poznań", 1965, 16},
	{"Purchase agreement for the Fiat 126p", "Yellow, the first car of the family", "Agreement", "Stanisław", "Poznań", 1979, 2},
	{"Ration cards", "Sugar, butter and meat, not used", "Keepsake", "Helena", "Poznań", 1981, 5},
	{"University diploma of Anna", "Chemistry, with the supplement", "Certificate", "Anna", "Poznań", 1982, 4},
}

// madeDocuments are the kinds of the others, with what stands in front of their number.
var madeDocuments = []struct{ title, kind, person string }{
	{"Postcard", "Letter", "Maria"}, {"Letter", "Letter", "Józef"}, {"Receipt", "Keepsake", "Stanisław"}, {"School notebook", "School", "Anna"},
	{"Prescription", "Medical", "Helena"}, {"Invitation", "Keepsake", "Maria"}, {"Travel permit", "Permit", "Józef"},
}

// documents returns n entries without a picture. Nothing of them is on tape yet.
func documents(n int) []summary.ViewEntry {
	places := []string{"Poznań", "Łódź", "Luboń", "Vilnius"}
	all := make([]summary.ViewEntry, n)
	for i := range all {
		e := summary.Entry{Path: fmt.Sprintf("home/scans/scan-%04d.tif", 2201+i)}
		if i < len(shownDocuments) {
			d := shownDocuments[i]
			e.Title, e.Subtitle = d.title, d.subtitle
			e.Fields = map[string]any{"kind": d.kind, "person": strings.Split(d.person, ","), "place": d.place, "year": float64(d.year), "pages": float64(d.pages)}
		} else {
			d := madeDocuments[i%len(madeDocuments)]
			year := 1925 + i%60
			e.Title, e.Subtitle = fmt.Sprintf("%s no. %d", d.title, 1+i/len(madeDocuments)), fmt.Sprintf("From the box with the years after %d", year/10*10)
			e.Fields = map[string]any{"kind": d.kind, "person": d.person, "place": places[i/3%len(places)], "year": float64(year), "pages": float64(1 + i%9)}
		}
		if e.Title == "Letters from Vilnius" {
			e.Description = "Maria stayed in Vilnius when the rest of the family moved west in 1945. She writes about the winter, the neighbours who left, and the piano she could not sell. " +
				"The last letter says that she has a train ticket to Łódź. The pages are in the order of the postmarks; one page from June 1947 is missing."
			e.Tags = []string{"grandparents", "typed out"}
			e.Fields["original"] = "blue folder, top shelf"
		}
		all[i] = summary.ViewEntry{Entry: e, OnNAS: true}
	}
	return all
}
