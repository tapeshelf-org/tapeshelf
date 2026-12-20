package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/summary/summarytest"
)

// rommToken is the one that exporters/romm/madeup.py knows.
const rommToken = "rmm_madeup"

func write(t *testing.T, name, text string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

// wantNoToken fails if a token is in something that people can read, or went to a server that
// is not RomM.
func wantNoToken(t *testing.T, romm *summarytest.Program, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if strings.Contains(text, "rmm_") {
			t.Errorf("a token is in\n%s", text)
		}
	}
	if log := romm.Text(); strings.Contains(log, "the other server got") {
		t.Errorf("another server was asked:\n%s", log)
	}
}

func TestTheExporterForRomM(t *testing.T) {
	t.Parallel()
	romm := summarytest.Python(t, "../../exporters/romm/madeup.py")
	exporter := summarytest.Python(t, "../../exporters/romm/exporter.py", "ROMM_URL="+romm.Address+"/",
		"ROMM_TOKEN_FILE="+write(t, "token", rommToken+"\n"), "ROMM_LIBRARY_PREFIX=/games/retro/", "ROMM_PUBLIC_URL=https://romm.example/")
	out, err := check("--folder", "games/retro", exporter.Address)
	if err != nil {
		t.Fatal(err)
	}
	wantLines(t, out, "exporter   romm 1, contracts [1]\n", "fields     platform (filter), genre (filter), developer, publisher, company, players, regions, languages, rating\n",
		"entries    8, and 0 left out; 0 are not in the folder games/retro\n", "pictures   3 with ", "view       none", "No problems.\n")
	if !strings.Contains(out, "one game, many games") {
		t.Errorf("there are no games in\n%s", out)
	}
	// Only the folders of the collection.
	out, err = check("--folder", "games/retro/roms/psx", exporter.Address)
	if err != nil {
		t.Fatal(err)
	}
	wantLines(t, out, "entries    2, and 0 left out; 0 are not in the folder games/retro/roms/psx\n", "pictures   1 with ")
	if _, err := check("--folder", "films", exporter.Address); err == nil ||
		!strings.Contains(err.Error(), "None of the 10 games in RomM is in films. One of them would be 'games/retro/roms/gba/Lantern Road (Europe).gba'. Check ROMM_LIBRARY_PREFIX") {
		t.Errorf("another folder: %v", err)
	}

	entries, files, err := export(t, exporter.Address, "retro")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]summary.Entry{}
	for _, e := range entries {
		if e.Picture != "" && !strings.HasPrefix(files[e.Picture], "\x89PNG") {
			t.Errorf("%s has the picture %q", e.Path, files[e.Picture])
		}
		got[e.Path] = e
	}
	// The ones on a shelf or without a file are missing, and the one that came twice is there once.
	if want := []string{"psx/Tin Orchestra", "psx/unknown disc.bin", "gba/Cover Gone.gba", "gba/Cover Large.gba", "gba/Cover Text.gba",
		"gba/Lantern Road (Europe).gba", "gba/Second Lantern.gba", "gba/Zażółć (Poland).gba"}; len(entries) != len(want) ||
		slices.ContainsFunc(want, func(path string) bool { return got["games/retro/roms/"+path].Path == "" }) {
		t.Errorf("the paths are %q", slices.Sorted(maps.Keys(got)))
	}
	one := got["games/retro/roms/gba/Lantern Road (Europe).gba"]
	if want := (summary.Entry{
		Path: one.Path, Title: "Lantern Road", Subtitle: "Game Boy Advance", Year: 2002, Description: "A lamplighter walks through a valley.\n\nEvery lamp tells a story.", Picture: one.Picture,
		Fields: map[string]any{"platform": "Game Boy Advance", "genre": []string{"Adventure", "Puzzle"}, "developer": []string{"Small Hours"}, "publisher": []string{"Paper Moon"},
			"players": "1-2", "regions": []string{"Europe"}, "languages": []string{"English", "French"}, "rating": 88.0},
		Links: map[string]string{"RomM": "https://romm.example/rom/1"}, Group: "1 title lantern road", Edition: "Europe, English, French",
	}); one.Picture == "" || !reflect.DeepEqual(one, want) {
		t.Errorf("the first entry is %+v", one)
	}
	if folder := got["games/retro/roms/psx/Tin Orchestra"]; folder.Picture == "" || files[folder.Picture] == files[one.Picture] || folder.Year != 1999 || folder.Subtitle != "PlayStation (Sony)" ||
		!reflect.DeepEqual(folder.Fields, map[string]any{"platform": "PlayStation (Sony)", "genre": []string{"Music"}, "company": []string{"Brass & Sons"}}) {
		t.Errorf("the folder is %+v", folder)
	}
	if unknown := got["games/retro/roms/psx/unknown disc.bin"]; unknown.Title != "unknown disc.bin" || unknown.Description+unknown.Picture != "" || unknown.Year != 0 || len(unknown.Fields) != 1 {
		t.Errorf("a game without metadata is %+v", unknown)
	}
	for _, text := range []string{"left out the cover of game 5: RomM answers with the status 404", "left out the picture '6': it is not a JPEG", "left out the cover of game 7: it is too large", "8 of 10 games, 3 covers, "} {
		exporter.WaitFor(regexp.QuoteMeta(text))
	}
	// Without these, a page would have the ids of all games, or change with the name of a game.
	if pages := regexp.MustCompile(`/api/roms\?offset=(\d+)&limit=500&order_by=id&.*&with_rom_id_index=false&with_provider_metadata=false with a token`).FindAllStringSubmatch(romm.Text(), 3); len(pages) != 3 || pages[2][1] != "8" {
		t.Errorf("the pages are %q", pages)
	}
	wantNoToken(t, romm, out, exporter.Text(), fmt.Sprint(entries), fmt.Sprint(files))
	// Everybody on the computer can read the list of processes. The program has no arguments there.
	processes, err := exec.CommandContext(t.Context(), "ps", "axww", "-o", "command=").Output()
	if err != nil || !regexp.MustCompile(`(?m)/exporters/romm/exporter\.py *$`).Match(processes) {
		t.Errorf("the exporter is not in the list of processes: %v", err)
	}
}

// withSettings runs the exporter with other settings for each request: those in the name of the
// collection. One that begins with a small letter is a variable of the program.
const withSettings = `
import json, os, runpy, sys, tapeshelf_exporter as kit
serve, before = kit.serve, dict(os.environ)

def changed(export, name, version):
    constants = dict(export.__globals__)
    def with_settings(request, items, out):
        os.environ.clear()
        os.environ.update(before)
        export.__globals__.update(constants)
        for key, value in json.loads(request["collection"]["name"]).items():
            if key.startswith("ROMM"): os.environ[key] = value
            else: export.__globals__[key] = json.loads(value)
        export(request, items, out)
    serve(with_settings, name, version)

kit.serve = changed
runpy.run_path(os.environ["EXPORTER"])
`

func TestWhatRomMCanDoWrong(t *testing.T) {
	t.Parallel()
	program, err := filepath.Abs("../../exporters/romm/exporter.py")
	if err != nil {
		t.Fatal(err)
	}
	romm := summarytest.Python(t, "../../exporters/romm/madeup.py")
	token := write(t, "token", rommToken)
	exporter := summarytest.Python(t, write(t, "exporter.py", withSettings), "EXPORTER="+program)
	type settings map[string]string
	ask := func(t *testing.T, way string, with settings) ([]summary.Entry, string) {
		t.Helper()
		all := settings{"ROMM_URL": romm.Address + way, "ROMM_TOKEN_FILE": token, "ROMM_LIBRARY_PREFIX": "retro"}
		maps.Copy(all, with)
		text, err := json.Marshal(all)
		if err != nil {
			t.Fatal(err)
		}
		e, err := summary.At(exporter.Address)
		if err != nil {
			t.Fatal(err)
		}
		var entries []summary.Entry
		_, err = e.Export(t.Context(), summary.Request{Collection: summary.Collection{ID: "retro", Name: string(text)}}, madeUp("retro"), summary.DefaultLimits(), summary.Handler{
			Entry:   func(_ int, e summary.Entry) error { entries = append(entries, e); return nil },
			Problem: func(p summary.Problem) { t.Errorf("%s: a problem: %s", way, p) },
		})
		if err != nil {
			wantNoToken(t, romm, err.Error())
			return nil, strings.TrimPrefix(err.Error(), "the exporter answered 500 Internal Server Error: ")
		}
		return entries, ""
	}
	pictures := func(entries []summary.Entry) (n int) {
		for _, e := range entries {
			if e.Picture != "" {
				n++
			}
		}
		return n
	}

	for _, c := range []struct {
		way  string
		with settings
		want string
	}{
		{"", settings{"ROMM_TOKEN_FILE": write(t, "token", "rmm_wrong")}, "RomM refuses the token in /"},
		{"", settings{"ROMM_TOKEN_FILE": write(t, "token", "rmm_lessrights")}, "may not do enough. In RomM it needs the permissions roms.read and platforms.read"},
		{"", settings{"ROMM_TOKEN_FILE": write(t, "token", "rmm_one\nrmm_two")}, "has to contain one token and nothing else"},
		{"", settings{"ROMM_TOKEN_FILE": write(t, "token", "rmm_\xff")}, "has to contain one token and nothing else"},
		{"", settings{"ROMM_TOKEN_FILE": write(t, "token", "\n")}, "has to contain one token and nothing else"},
		{"", settings{"ROMM_TOKEN_FILE": "/no/such/token"}, "The token cannot be read from /no/such/token: No such file or directory"},
		{"", settings{"ROMM_TOKEN_FILE": ""}, "ROMM_TOKEN_FILE is not set"},
		{"", settings{"ROMM_URL": ""}, "ROMM_URL has to look like http://romm:8080"},
		{"", settings{"ROMM_URL": "http://me:rmm_secret@romm"}, "ROMM_URL has to look like http://romm:8080, without a user"},
		{"", settings{"ROMM_PUBLIC_URL": "romm.example"}, "ROMM_PUBLIC_URL has to look like"},
		{"", settings{"ROMM_LIBRARY_PREFIX": "../games"}, "ROMM_LIBRARY_PREFIX has to be a path below the storage folder"},
		{"", settings{"ROMM_RESOURCES_DIR": "/no/such/folder"}, "ROMM_RESOURCES_DIR is not a folder: /no/such/folder"},
		{"", settings{"ROMM_URL": "http://127.0.0.1:1"}, "RomM does not answer at http://127.0.0.1:1: nothing listens at this port"},
		{"", settings{"ROMM_URL": strings.Replace(romm.Address, "http:", "https:", 1)}, "it does not speak https at this port"},
		{"/html", nil, "but it does not seem to be RomM: /api/platforms is no JSON"},
		{"/deep", nil, "but it does not seem to be RomM: /api/roms is no JSON"},
		{"/other", nil, "RomM answers /api/platforms in a way that this exporter does not know"},
		{"/broken", nil, "RomM answers /api/platforms with the status 502"},
		{"/away", nil, "/away leads to http://127.0.0.1, and this exporter follows no redirect"},
		{"/cut", nil, "/cut: it has closed the connection"},
		{"/endless", nil, "RomM answers /api/roms with more than 64 MiB"},
		{"/drips", settings{"PAGE_SECONDS": "0.2"}, "/drips: nothing complete came in 0.2 seconds"},
		{"/repeats", settings{"MAX_GAMES": "5000"}, "RomM has more than 5000 games, or its list never ends"},
		{"/half", nil, "RomM says that it has 16 games, but sends only 11"},
		{"/empty", nil, "RomM has no games that the user of the token can see"},
	} {
		if entries, got := ask(t, c.way, c.with); !strings.Contains(got, c.want) || c.want == "" {
			t.Errorf("%s with %v: %d entries and the error %q, want %q", c.way, c.with, len(entries), got, c.want)
		}
	}

	// Values that are wrong cost only themselves.
	entries, failure := ask(t, "/bad", nil)
	var titles []string
	for _, e := range entries {
		titles = append(titles, strings.TrimPrefix(e.Path, "retro/roms/gba/")+"|"+e.Title[:min(len(e.Title), 12)])
	}
	if want := []string{"all wrong.gba|all wrong.gb", "wrong numbers.gba|tttttttttttt", "two\nlines\u202e.gba|two lines", "cover elsewhere.gba|elsewhere", "cover without http.gba|elsewhere",
		"cover redirected.gba|redirected", "cover up.gba|up", "cover up too.gba|up", "cover zero.gba|zero", "good.gba|good"}; !slices.Equal(titles, want) {
		t.Fatalf("of the bad games there are %q, %s", titles, failure)
	}
	if e := entries[0]; !reflect.DeepEqual(e.Fields, map[string]any{"languages": []string{"Polish"}}) || e.Subtitle+e.Description != "" {
		t.Errorf("a game with wrong types is %+v", e)
	}
	if e := entries[1]; e.Year != 0 || len(e.Fields) != 2 || len(e.Fields["genre"].([]string)) != 32 {
		t.Errorf("a game with wrong numbers is %+v", e)
	}
	if n := pictures(entries); n != 1 || entries[len(entries)-1].Picture == "" {
		t.Errorf("%d of the bad games have a picture", n)
	}
	exporter.WaitFor("left out the cover of game 112: RomM answers with the status 302")
	exporter.WaitFor("left out 5 in all: its path is none in the library")

	// Versions of one game on one platform. The first id that a game has decides, and never two.
	entries, failure = ask(t, "/versions", nil)
	groups := map[string][]string{}
	for _, e := range entries {
		name := strings.TrimPrefix(e.Path, "retro/roms/")
		groups[e.Group] = append(groups[e.Group], name+"|"+e.Title+"|"+e.Edition)
	}
	if want := map[string][]string{
		"1 igdb_id 7": {"gba/Glass Harbour (Europe) (En,Fr).gba|Glass Harbour|Europe, English, French", "gba/Glass Harbour (USA) (Rev 1) (Beta).gba|Glass Harbour|USA, Rev 1, Beta",
			"gba/Garasu no Minato (Japan) (v1.2).gba|Garasu no Minato|Japan, v1.2"},
		"2 igdb_id 7":          {"psx/Glass Harbour (Europe).bin|Glass Harbour|Europe"},
		"1 ss_id 7":            {"gba/seven.gba|Seven Bells|", "gba/seven (Rev A).gba|Seven  bells|Rev A"},
		"1 flashpoint_id b3c1": {"gba/flash one.gba|Flash|", "gba/flash two.gba|Flash II|"},
		"1 title quiet mill":   {"gba/Quiet Mill.gba|Quiet Mill|", "gba/Quiet Mill (Proto).gba|quiet  Mill|Proto"},
		"":                     {"gba/nameless.gba|nameless.gba|"},
		"1 igdb_id 8":          {"gba/Iron Kite.gba|Iron Kite|"},
		"1 igdb_id 9":          {"gba/Iron Lily.gba|Iron Lily|"},
	}; !reflect.DeepEqual(groups, want) {
		t.Errorf("the versions of games are %q, %s", groups, failure)
	}

	// Deleted games move the others, and none of those is missed. The second page is asked
	// for again, two games earlier.
	entries, failure = ask(t, "/shrinks", nil)
	if len(entries) != 8 {
		t.Errorf("while games are deleted, there are %d entries, %s", len(entries), failure)
	}
	for _, c := range []struct {
		way    string
		with   settings
		covers int
		log    string
	}{
		{"/impatient", nil, 3, ""},
		{"/closes", settings{"MAX_FAILURES": "2"}, 0, "no covers from here on, because 2.* in a row did not come"},
		{"", settings{"MAX_COVERS": "150"}, 2, "left out the cover of game 10: all covers together are too large"},
	} {
		entries, failure := ask(t, c.way, c.with)
		if n := pictures(entries); len(entries) != 8 || n != c.covers {
			t.Errorf("%s with %v: %d entries with %d covers, %s, want 8 with %d", c.way, c.with, len(entries), n, failure, c.covers)
		}
		exporter.WaitFor(c.log)
	}

	// Covers from the folder of RomM. The web server is not asked for any.
	resources, outside := t.TempDir(), write(t, "outside.png", summarytest.PNG)
	cover := func(game string) string {
		folder := filepath.Join(resources, "roms", game, "cover")
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		return folder
	}
	if err := os.WriteFile(filepath.Join(cover("1/1"), "small.png"), []byte(summarytest.PNG), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(cover("2/2"), "small.png")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cover("1/7"), "large.png"), make([]byte, 8<<20+1), 0o600); err != nil {
		t.Fatal(err)
	}
	asked := strings.Count(romm.Text(), "/cover/")
	entries, failure = ask(t, "", settings{"ROMM_RESOURCES_DIR": resources})
	if len(entries) != 8 || pictures(entries) != 1 || entries[0].Picture == "" {
		t.Errorf("with the folder of covers: %+v, %s", entries, failure)
	}
	exporter.WaitFor("left out the cover of game 2: it is outside of ROMM_RESOURCES_DIR")
	exporter.WaitFor("left out the cover of game 5: it is not in ROMM_RESOURCES_DIR")
	if entries, failure = ask(t, "/bad", settings{"ROMM_RESOURCES_DIR": resources}); len(entries) != 10 || pictures(entries) != 1 {
		t.Errorf("bad games with the folder of covers: %d entries, %s", len(entries), failure)
	}
	if now := strings.Count(romm.Text(), "/cover/"); now != asked {
		t.Errorf("RomM was asked for %d covers that are in the folder", now-asked)
	}
	// Not for a path that leads out of the covers, and for no more of them when none comes.
	for _, never := range []string{"..", "/closes/assets/romm/resources/roms/1/5"} {
		if strings.Contains(romm.Text(), never) {
			t.Errorf("RomM was asked for %s", never)
		}
	}
	wantNoToken(t, romm, exporter.Text())
}
