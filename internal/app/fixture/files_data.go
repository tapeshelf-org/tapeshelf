package fixture

import (
	"fmt"
	"strconv"
	"time"
)

// This file has the folders and files that the mockups show. files.go makes up the rest.

const (
	mb = int64(1e6)
	kb = int64(1e3)
)

// sampleFolders returns the folders of each collection by their path. In everyday, what is
// new waits and the rest is on tape. Otherwise it is the day of the setup, when nothing was
// on tape and nothing that is new or gone in everyday had happened.
func sampleFolders(everyday bool) map[string]map[string]node {
	all := map[string]map[string]node{
		ps5:    {"/storage/games/ps5": ps5Folder()},
		ps4:    {"/storage/games/ps4": ps4Folder()},
		retro:  {"/storage/games/retro": retroFolder()},
		photos: {"/storage/photos": photosFolder(everyday)},
		family: familyFolders(),
		docs:   docsFolders(),
	}
	if !everyday {
		for id, folders := range all {
			for path, folder := range folders {
				// Most of Retro Games and Family archive waited already.
				folders[path] = onFirstDay(folder, id == retro || id == family || id == docs)
			}
		}
	}
	return all
}

// onFirstDay returns a folder as it was before the first tape. With all, it had already
// what is new in everyday.
func onFirstDay(n node, all bool) node {
	n.facts = factsOnFirstDay(n.facts, all)
	inside, files := n.inside, n.files
	n.inside, n.files = nil, nil
	for _, one := range inside {
		if one = onFirstDay(one, all); one.waiting.files > 0 {
			n.inside = append(n.inside, one)
		}
	}
	for _, one := range files {
		if one.facts = factsOnFirstDay(one.facts, all); one.waiting.files > 0 {
			one.versions, one.current, one.movedTo = nil, 0, ""
			n.files = append(n.files, one)
		}
	}
	return n
}

func factsOnFirstDay(f facts, all bool) facts {
	day := contents{}
	for _, s := range f.on {
		day = day.plus(s.contents)
	}
	if all {
		day = day.plus(f.waiting)
	}
	return facts{waiting: day}
}

// gone marks files on the tapes that the NAS does not have any more.
func (f facts) without(gone int64) facts {
	f.gone = gone
	return f
}

func ps5Folder() node {
	return contains(node{
		inside: []node{
			{name: "T001", facts: onto("T001", 1460*gb, 96, 12_903)}, {name: "T006", facts: onto("T006", 1490*gb, 82, 4_310)},
			{name: "T008", facts: onto("T008", 1150*gb, 34, 2_218)},
		},
		files: []leaf{{name: "Astro Bot.pkg", facts: waits(61*gb, 1, 1)}, {name: "Title 001.pkg", facts: waits(35*gb, 1, 1)}},
	}).madeUp("PPSA%05d", 9)
}

func ps4Folder() node {
	return contains(node{
		inside: []node{{facts: onto("T002", 1450*gb, 172, 178)}, {facts: onto("T004", 1450*gb, 168, 173)}, {facts: facts{later: contents{38 * gb, 1, 1}}}},
	}).madeUp("CUSA%05d.pkg", 0)
}

// madeUp forgets the folders that only had the numbers, so that files.go makes up items in
// their place.
func (n node) madeUp(rest string, gone int64) node {
	n.inside, n.rest, n.gone = nil, rest, gone
	return n
}

func retroFolder() node {
	const name = "Working title %03d (USA)"
	game := func(name string, files ...leaf) node { return contains(node{name: name, item: true, files: files}) }
	disc := func(name string, size int64) leaf { return leaf{name: name, facts: onto("T007", size, 0, 1)} }
	small := func(name string, size, offset int64) leaf {
		return leaf{name: name, facts: onto("T007", size, 0, 1), offset: offset, modified: at(2018, time.August, 14, 21, 40)}
	}
	fresh := func(name string, size int64) leaf { return leaf{name: name, facts: waits(size, 0, 1)} }
	lost := func(l leaf) leaf {
		l.gone = 1
		return l
	}
	item := func(n node) node {
		// The item is counted where its files are.
		if len(n.on) > 0 {
			n.on[0].items = 1
		} else {
			n.waiting.items = 1
		}
		return n
	}
	// A disc with music has a file for each piece, and a small one that names them.
	tracks := func(name string) (files []leaf) {
		for i := range 57 {
			size := int64(412)
			if i > 0 {
				size = 3 + int64(i*7%12)/10
			}
			files = append(files, disc(fmt.Sprintf("%s (Track %02d).bin", name, i+1), size*mb+int64(i)*25*kb))
		}
		return append(files, small(name+".cue", 6*kb, 8192))
	}
	ff7 := "Final Fantasy VII (USA)"
	psx := node{name: "psx", rest: name, facts: facts{on: []share{{"T007", contents{880 * gb, 484, 96_000}}}, waiting: contents{100 * gb, 120, 24_000}, gone: 4}, inside: []node{
		item(game("Ape Escape (USA)", fresh("Ape Escape (USA).bin", 640*mb), fresh("Ape Escape (USA).cue", 83))),
		item(game("Castlevania - Symphony of the Night (USA)",
			disc("Castlevania - Symphony of the Night (USA).bin", 690*mb), small("Castlevania - Symphony of the Night (USA).cue", 108, 2048))),
		item(game(ff7, disc(ff7+" (Disc 1).bin", 747*mb), small(ff7+" (Disc 1).cue", 1200, 18_432), disc(ff7+" (Disc 2).bin", 739*mb), small(ff7+" (Disc 2).cue", 1200, 20_480),
			disc(ff7+" (Disc 3).bin", 701*mb), small(ff7+" (Disc 3).cue", 1200, 22_528), small(ff7+".m3u", 102, 24_576))),
		item(game("Metal Gear Solid (USA)", disc("Metal Gear Solid (USA) (Disc 1).bin", 721*mb), disc("Metal Gear Solid (USA) (Disc 2).bin", 679*mb))),
		item(game("Tomb Raider (USA)", tracks("Tomb Raider (USA)")...)),
		item(game("Tomba! (USA)", lost(disc("Tomba! (USA) (Track 1).bin", 310*mb)), lost(disc("Tomba! (USA) (Track 2).bin", 205*mb)),
			lost(disc("Tomba! (USA) (Track 3).bin", 5*mb)), lost(small("Tomba! (USA).cue", 240, 4096)))),
		item(game("Vagrant Story (USA)", disc("Vagrant Story (USA).bin", 690*mb))),
		{name: "homebrew", item: true, facts: waits(12*gb, 1, 4_000)},
		{name: "translations", item: true, facts: waits(8*gb, 1, 3_000)},
	}}
	return contains(node{inside: []node{
		{name: "nes", rest: name, facts: onto("T007", 90*gb, 312, 41_206)},
		{name: "snes", rest: name, facts: onto("T007", 210*gb, 488, 96_880)},
		{name: "gba", rest: name, facts: onto("T007", 120*gb, 428, 88_312)},
		psx,
		{name: "n64", rest: name, facts: facts{on: []share{{"T007", contents{170 * gb, 120, 49_142}}}, waiting: contents{530 * gb, 94, 17_589}}, inside: []node{
			{name: "homebrew", item: true, facts: waits(9*gb, 1, 2_500)}, {name: "romhacks", item: true, facts: waits(21*gb, 1, 1_800)},
		}},
	}})
}

func familyFolders() map[string]node {
	films := node{}
	for i, size := range []int64{6, 7, 7, 7, 7, 8, 8, 8, 8, 8, 9, 10, 11, 12, 12, 13, 13, 14, 12} {
		films.inside = append(films.inside, node{name: strconv.Itoa(2008 + i), item: true, rest: "film-%02d.mkv", facts: waits(size*gb, 1, 1)})
	}
	return map[string]node{
		"/storage/movies/family":     contains(films),
		"/storage/home/scans":        {facts: waits(210*gb, 6460, 6460), rest: "scan-%04d.tif"},
		"/storage/projects/old-2015": {facts: waits(84*gb, 40, 40), rest: "project-%02d.tar"},
	}
}

func docsFolders() map[string]node {
	const draft, note = "draft-%04d.odt", "note-%04d.md"
	with := func(f facts, waiting contents) facts {
		f.waiting = waiting
		return f
	}
	old := func(f facts, bytes, files int64) facts {
		f.old = []share{{"T009", contents{bytes: bytes, files: files}}}
		return f
	}
	return map[string]node{
		"/storage/docs": contains(node{inside: []node{
			{name: "2025", rest: note, facts: onto("T009", 12*gb/10, 0, 1_213)},
			{name: "2026", rest: draft, facts: with(onto("T009", 86*gb/100, 0, 800), contents{bytes: 994*gb/100 + 21*mb/10, files: 282}), files: []leaf{
				{name: "umowa-najmu.pdf", facts: waits(21*mb/10, 0, 1), modified: at(2026, time.December, 11, 10, 30)},
			}},
		}}),
		"/storage/projects": contains(node{inside: []node{
			{name: "homelab", rest: note, facts: old(onto("T009", 2427*gb/10, 0, 13_881), 813*gb/10, 2_900)},
			{name: "mesa-ps4", rest: draft, facts: old(with(onto("T009", 40*gb, 0, 3_100), contents{bytes: 1112 * gb / 100, files: 282}), 63*gb/10, 137), inside: []node{
				contains(node{name: "build", files: []leaf{
					{name: "config.log", facts: onto("T009", 310*kb, 0, 1)},
					{name: "radv.tar", facts: old(waits(1200*mb, 0, 1), 2400*mb, 2), versions: []int64{1, 2}, current: 3, modified: at(2026, time.December, 9, 23, 15)},
				}}),
			}},
			oldProject(),
			{name: "tapeshelf", rest: draft, facts: old(with(onto("T009", 5*gb, 0, 2_400), contents{bytes: 994 * gb / 100, files: 282}), 2*gb, 100)},
		}}),
	}
}

// oldProject was deleted from the NAS since its files went on tape.
func oldProject() node {
	return node{name: "old", facts: onto("T009", 13*gb/10, 0, 19).without(19), inside: []node{
		{name: "drafts", rest: "draft-%02d.odt", facts: onto("T009", 600*mb, 0, 18).without(18)},
	}, files: []leaf{{name: "demo-2019.iso", facts: onto("T009", 700*mb, 0, 1).without(1), modified: at(2019, time.May, 3, 12, 0)}}}
}
