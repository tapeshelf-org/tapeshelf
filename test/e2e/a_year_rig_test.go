package e2e

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"iter"
	"maps"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/notify/notifytest"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
)

// This file has the owner of TestAYear and what is checked after each phase of the year. The
// owner knows only what a person can know: what is written on the labels, where he has put each
// tape, and what he has told tapeshelf.

type hash [sha256.Size]byte

// year is a scenario with such an owner.
type year struct {
	*scenario
	t *testing.T
	// shelf are the places of the tapes as they really are, by their numbers.
	shelf map[string]string
	// blanks are the tapes that the owner has bought and not used.
	blanks int
	// capacity is that of the next blank tape, or 0 for the usual one.
	capacity int64
	// kept is everything that a collection had on a tape after a phase, with a path for messages.
	// It has to stay on one for good.
	kept map[string]map[hash]string
	// lost is what no tape has any more, and nobody can do anything about it.
	lost map[hash]bool
	// agreed are the tapes for which the owner was asked whether a job may add to the only copy of files.
	agreed []string
	// seen is what tapes and collections were when somebody has opened their pages.
	seen   map[string]string
	phases int
	trip   api.Trip // the last one that was packed
	// monday is the last one whose summary was sent.
	monday time.Time
}

const (
	home   = "home"
	family = "family-house"
	onTrip = "on the way"
	away   = "nobody knows where"
)

// phase plays a part of the year, and then compares everything. When something is wrong, it says
// in which phase, and the year ends there, because what follows would only repeat it.
func (y *year) phase(name string, play func(), want outcome) {
	y.t.Helper()
	began := time.Now()
	over := false
	defer func() {
		if y.t.Failed() || !over {
			y.t.Errorf("^ This was in the phase %q, which began on %s. Now it is %s.", name, began.Format("Mon, Jan 2, 2006, 15:04"), time.Now().Format("Mon, Jan 2, 2006, 15:04:05"))
		}
	}()
	play()
	y.compare(want)
	over = true
	if y.t.Failed() {
		y.t.FailNow()
	}
}

// goTo lets time pass until a moment in the zone of the owner. tapeshelf is switched off
// meanwhile, because a day with it costs ten seconds.
func (y *year) goTo(month time.Month, day, hour, minute int) {
	y.t.Helper()
	at := y.date(month, day, hour, minute)
	y.must(y.process.stop())
	time.Sleep(time.Until(at))
	y.process = newProcess(y.scenario, y.process.dir)
	y.process.start()
	y.pass(10 * time.Second)
}

// night plays the night before a day: the scan, and the messages that wait for the morning. Between
// them nothing happens, and tapeshelf is off.
func (y *year) night(month time.Month, day int) {
	y.t.Helper()
	y.goTo(month, day, 2, 59)
	y.pass(2 * time.Minute)
	y.goTo(month, day, 6, 59)
	y.pass(2 * time.Minute)
}

// noon is a day on which somebody presses "Scan now". It has the same effect as the night, but the
// jobs wait only minutes for their tapes, so nobody is told that they have finished.
func (y *year) noon(month time.Month, day int) {
	y.t.Helper()
	y.goTo(month, day, 12, 0)
	y.scan()
	y.pass(time.Minute)
}

// evening is long enough for a tape that no job needs to come out of the drive.
func (y *year) evening() {
	y.t.Helper()
	y.pass(6 * time.Minute)
}

// date is the next day with this name.
func (y *year) date(month time.Month, day, hour, minute int) time.Time {
	at := time.Date(time.Now().Year(), month, day, hour, minute, 0, 0, time.Local)
	if at.Before(time.Now()) {
		at = at.AddDate(1, 0, 0)
	}
	return at
}

// label is what the owner reads on a cartridge.
func label(t *fake.Tape) string {
	code := t.State().Volume.Barcode // T00007L5
	n, err := strconv.Atoi(strings.TrimLeft(code[:max(0, len(code)-2)], "T"))
	if err != nil {
		return ""
	}
	return fmt.Sprintf("T%03d", n)
}

func (y *year) cartridge(number string) *fake.Tape {
	y.t.Helper()
	for _, t := range y.scenario.shelf.Tapes() {
		if label(t) == number {
			return t
		}
	}
	y.t.Fatalf("there is no cartridge with the label %s", number)
	return nil
}

// put takes a tape out of the drive, if there is one, and inserts another.
func (y *year) put(t *fake.Tape) {
	y.t.Helper()
	if y.inside() != nil {
		y.drive.eject()
	}
	y.insert(t)
}

func (y *year) inside() *api.LoadedTape {
	y.t.Helper()
	return get[api.Drive](y.scenario, "/api/v1/drives/"+y.drive.id).Loaded
}

// serve stands at the drive and does what the jobs ask for, until none of them needs anything any
// more. It fails if they ask for other tapes than these.
func (y *year) serve(want ...string) {
	y.t.Helper()
	var inserted []string
	for {
		j, asks := y.asks()
		if !asks {
			y.pass(time.Minute) // for what follows from the last one
			break
		}
		inserted = append(inserted, wanted(j))
		if len(inserted) > len(want)+3 {
			break
		}
		y.give(j)
	}
	if !slices.Equal(inserted, want) {
		y.t.Errorf("the jobs have asked for %v, want %v", inserted, want)
	}
}

// wanted is the tape that a job asks for. A blank one gets this number.
func wanted(j api.Job) string {
	switch {
	case j.Wait.Reason != job.ReasonBlankTape:
		return j.Wait.Tape
	case j.TapeIndex == 0: // a copy, whose tapes are the original and the new one
		return j.Tapes[len(j.Tapes)-1]
	}
	return j.Tapes[j.TapeIndex-1]
}

// next gives the first job that asks for a tape what it needs, which has to be this tape.
func (y *year) next(want string) api.Job {
	y.t.Helper()
	j, asks := y.asks()
	if !asks || wanted(j) != want {
		y.t.Fatalf("no job asks for %s\n%s", want, describeJob(j))
	}
	y.give(j)
	return j
}

// give inserts the tape that a job asks for.
func (y *year) give(j api.Job) {
	y.t.Helper()
	y.pass(5 * time.Second) // so that the message about it is sent
	// This owner makes no mistakes. What is in the drive is the tape of the job before.
	y.blamesNobodyIn(describeJob(j) + j.Wait.WrongTape)
	number := wanted(j)
	var t *fake.Tape
	if j.Wait.Reason == job.ReasonBlankTape {
		t = y.tape(fake.TapeOptions{Capacity: y.capacity})
		y.capacity = 0
		y.blanks--
		y.shelf[number] = home
	} else {
		t = y.cartridge(number)
	}
	if y.shelf[number] != home {
		y.t.Fatalf("job %d asks for %s, which is %s\n%s", j.ID, number, y.shelf[number], describeJob(j))
	}
	y.put(t)
	y.waitUntil(j.ID, "the next step", func(now api.Job) bool { return now.State != job.Waiting })
}

// asks waits until a job asks for a tape, or until there is none that has anything to do. This owner agrees that a job
// adds to a tape with files that exist nowhere else, once for each tape; told has the message about that.
func (y *year) asks() (waits api.Job, ok bool) {
	y.t.Helper()
	for {
		agrees := int64(0)
		if waits, ok = y.looks(&agrees); agrees == 0 {
			return waits, ok
		}
		p := y.problem(agrees, problem.OnlyCopy)
		if slices.Contains(y.agreed, p.Tape) {
			y.t.Errorf("the question about %s comes again", p.Tape)
		}
		y.agreed = append(y.agreed, p.Tape)
		y.pass(5 * time.Second) // so that the message about it is sent
		y.answer(p, problem.Continue)
	}
}

// looks is asks, or says which job has the question about the only copy.
func (y *year) looks(agrees *int64) (waits api.Job, ok bool) {
	y.t.Helper()
	const all = "/api/v1/jobs?state=queued,running,pausing,waiting,paused,stopped"
	y.must(y.watch(all, []string{"job.updated", "queue.changed"}, func([]byte) (bool, error) {
		jobs := get[struct{ Items []api.Job }](y.scenario, all).Items
		ok = false
		for _, j := range jobs {
			if j.State == job.Stopped && j.Problem != nil && get[api.Problem](y.scenario, fmt.Sprint("/api/v1/problems/", *j.Problem)).Kind == app.ProblemOnlyCopy {
				*agrees = j.ID
				return true, nil
			}
			tape := j.State == job.Waiting && (j.Wait.Reason == job.ReasonTape || j.Wait.Reason == job.ReasonBlankTape)
			switch {
			case j.State == job.Running, j.State == job.Pausing:
				return false, nil
			case tape && !ok:
				waits, ok = j, true
			case !tape && j.State != job.Queued:
				return false, fmt.Errorf("nobody can go on with this:\n%s", describeJob(j))
			}
		}
		return ok || len(jobs) == 0, nil
	}))
	return waits, ok
}

// told compares the messages since the last time. The summary of the week has its own rule: there
// is one if a Monday morning has passed, and never more. During the quiet hours there is none.
func (y *year) told(titles ...string) []notifytest.Message {
	y.t.Helper()
	all := y.scenario.told.Take()
	weekly := 0
	all = slices.DeleteFunc(all, func(m notifytest.Message) bool {
		if m.Title == copy.NoticeWeekly {
			weekly++
		}
		return m.Title == copy.NoticeWeekly
	})
	monday := time.Now()
	monday = time.Date(monday.Year(), monday.Month(), monday.Day(), 7, 0, 0, 0, time.Local)
	for monday.Weekday() != time.Monday || monday.After(time.Now()) {
		monday = monday.AddDate(0, 0, -1)
	}
	want := 0
	if hour := time.Now().Hour(); hour >= 23 || hour < 7 {
		monday = y.monday
	}
	if monday.After(y.monday) {
		want = 1
	}
	if weekly != want {
		y.t.Errorf("there are %d summaries of the week, want %d", weekly, want)
	}
	y.monday = monday
	var got []string
	for _, m := range all {
		if strings.HasPrefix(m.Title, "Insert ") {
			y.blamesNobodyIn(m.Text)
		}
		got = append(got, m.Title)
		path, ok := strings.CutPrefix(m.Link, baseURL)
		if !ok {
			y.t.Errorf("the link of %q is %q", m.Title, m.Link)
		} else if _, err := y.process.request(http.MethodGet, path, nil); err != nil {
			y.t.Errorf("the link of %q: %v", m.Title, err)
		}
	}
	if !slices.Equal(got, titles) {
		var texts strings.Builder
		for _, m := range all {
			fmt.Fprintf(&texts, "\n- %s: %s", m.Title, strings.ReplaceAll(m.Text, "\n", " / "))
		}
		y.t.Fatalf("the messages are\n%q, want\n%q%s", got, titles, &texts)
	}
	return all
}

// outcome is what differs after a phase from a library in which everything is in order.
type outcome struct {
	// waits are the files of each collection that no tape has, by its id.
	waits map[string]int
	// lack are the collections of which something has fewer copies than the settings say.
	lack []string
	// jobs are the kinds of those that have not ended, without the next snapshots.
	jobs []string
	// staged says that a job keeps something in the staging folder.
	staged bool
}

// copied is a content on a tape.
type copied struct {
	tape, chain  string // chain is the first tape of its chain
	name, path   string
	copy         int
	offset, size int64
	closed       bool // nothing more gets on this tape
}

// compare looks at everything after a phase. Whatever the catalog says is compared with the files
// on the NAS, the tapes, and what the owner knows.
func (y *year) compare(want outcome) {
	y.t.Helper()
	y.checkTapes()
	y.checkDescribed()
	if errors := y.log.takeErrors(); len(errors) > 0 {
		y.t.Errorf("the log has errors:\n%s", strings.Join(errors, "\n"))
	}
	if !want.staged {
		y.wantEmptyStaging()
	}
	for _, p := range y.problems() {
		y.t.Errorf("there is an open problem of the kind %s: %s", p.Kind, p.Message)
	}
	var jobs []string
	for _, j := range y.unfinished() {
		if j.State != job.Scheduled {
			jobs = append(jobs, j.Kind)
		}
	}
	if !slices.Equal(jobs, want.jobs) {
		y.t.Errorf("the jobs that have not ended are %v, want %v", jobs, want.jobs)
	}
	if got := get[api.BlankTapes](y.scenario, "/api/v1/inventory/blank-tapes").Count; got != y.blanks {
		y.t.Errorf("tapeshelf counts %d blank tapes, and there are %d", got, y.blanks)
	}
	on := y.onTapes()
	tapes := get[[]api.Tape](y.scenario, "/api/v1/tapes")
	y.comparePlaces(tapes)
	for _, c := range get[[]api.Collection](y.scenario, "/api/v1/collections") {
		y.compareCollection(c, on[c.ID], want)
	}
	y.look(tapes)
}

// onTapes returns every content on the tapes that count, by the id of the collection and by its
// SHA-256. It reads only the tapes: the files on them and what each says about itself.
func (y *year) onTapes() map[string]map[hash][]copied {
	y.t.Helper()
	all := map[string]map[hash][]copied{}
	known, err := y.library().Tapes(y.t.Context())
	y.must(err)
	for _, k := range known {
		if k.Condition != library.OK || y.shelf[k.ID] == away {
			continue
		}
		t := y.cartridge(k.ID)
		folder, err := ontape.Open(y.t.Context(), onTape{t})
		y.must(err)
		if folder.Collection.ID != k.Collection || folder.Volume != k.Volume || folder.Copy != k.Copy {
			y.t.Errorf("%s says that it is %+v, and the catalog %+v", k.ID, folder.Info, k)
		}
		on := all[k.Collection]
		if on == nil {
			on = map[hash][]copied{}
			all[k.Collection] = on
		}
		contents := map[string][]byte{}
		y.must(folder.Manifest(y.t.Context(), func(l ontape.Line) error {
			content, read := contents[l.Name]
			if !read {
				if content, err = t.ReadFile(l.Name); err != nil {
					return err
				}
				contents[l.Name] = content
			}
			content = content[l.Offset:][:l.Length]
			if l.Kind == ontape.Part {
				return fmt.Errorf("%s has a part of %s, and no file is so large", k.ID, l.Path)
			}
			one := copied{tape: k.ID, chain: k.Chain, copy: k.Copy, name: l.Name, path: l.Path, offset: l.Offset, size: l.Size, closed: folder.Full}
			if sum := hash(sha256.Sum256(content)); !slices.ContainsFunc(on[sum], func(c copied) bool { return c.tape == one.tape && c.name == one.name && c.offset == one.offset }) {
				on[sum] = append(on[sum], one)
			}
			return nil
		}))
	}
	return all
}

// compareCollection checks that everything is on tape that should be, on as many as the settings
// say, and nothing twice.
func (y *year) compareCollection(c api.Collection, on map[hash][]copied, want outcome) {
	y.t.Helper()
	var waiting []string
	there := map[hash]string{}
	files := 0
	for _, f := range c.Folders {
		for name, content := range y.nas.content(strings.TrimPrefix(f.Path, y.nas.root+"/")) {
			files++
			sum := hash(sha256.Sum256([]byte(content)))
			there[sum] = name
			if len(on[sum]) == 0 {
				waiting = append(waiting, name)
			}
		}
	}
	slices.Sort(waiting)
	if len(waiting) != want.waits[c.ID] {
		y.t.Errorf("%d files of %s are on the NAS and on no tape, want %d: %q", len(waiting), c.Name, want.waits[c.ID], waiting)
	}
	if got := y.waiting(c.ID); !slices.Equal(slices.Sorted(slices.Values(got)), waiting) {
		y.t.Errorf("according to the catalog, %q of %s wait, and the tapes lack %q", got, c.Name, waiting)
	}
	if c.Stats.Files != int64(files) {
		y.t.Errorf("according to the catalog, %s has %d files on the NAS, and there are %d", c.Name, c.Stats.Files, files)
	}

	if y.kept[c.ID] == nil {
		y.kept[c.ID] = map[hash]string{}
	}
	for sum, name := range y.kept[c.ID] {
		if _, again := there[sum]; len(on[sum]) == 0 && !again && !y.lost[sum] {
			y.t.Errorf("%s was on a tape of %s, and is nowhere any more", name, c.Name)
		}
	}
	var lacks []string
	for sum, all := range on {
		y.kept[c.ID][sum] = all[0].path
		copies := map[int]bool{}
		for _, one := range all {
			copies[one.copy] = true
		}
		// An open volume is copied when it is full. The last snapshot is on every chain at once, and
		// what was deleted before it can be on one of them.
		_, now := there[sum]
		must := slices.ContainsFunc(all, func(one copied) bool { return one.closed })
		if c.Snapshot != nil {
			must = now
		}
		if must && len(copies) < c.Copies {
			lacks = append(lacks, all[0].path)
		}
		if all[0].size == 0 {
			continue
		}
		// A chain of snapshots begins with a full copy, so only one chain has something once, on
		// however many tapes it is.
		type where struct {
			copy  int
			chain string
		}
		times := map[where]int{}
		for _, one := range all {
			w := where{copy: one.copy}
			if c.Snapshot != nil {
				w.chain = one.chain
			}
			times[w]++
		}
		for w, n := range times {
			if n > 1 {
				y.t.Errorf("%s of %s was written %d times as copy %d: %+v", all[0].path, c.Name, n, w.copy, all)
			}
		}
	}

	if slices.Sort(lacks); len(lacks) > 0 != slices.Contains(want.lack, c.ID) {
		y.t.Errorf("of %s, %d files have fewer than %d copies, and these collections may have such files: %q. They are %q", c.Name, len(lacks), c.Copies, want.lack, lacks)
	}

	// Everything comes back, and the plan knows from where. An old version of a snapshot has its
	// own way, which the phases try.
	if len(on) == 0 || c.Snapshot != nil {
		return
	}
	for _, f := range c.Folders {
		plan := send[api.RestorePlan](y.scenario, http.MethodPost, "/api/v1/jobs?dry_run=true", object{"kind": "restore", "folders": []object{{"collection": c.ID, "path": f.Path}}})
		if plan.OnNoTape != 0 || plan.Files < int64(files-len(waiting)) || len(plan.Tapes) == 0 {
			y.t.Errorf("the plan to restore %s has %d files, and %d on the NAS are on a tape: %+v", c.Name, plan.Files, files-len(waiting), plan)
		}
		for _, t := range plan.Tapes {
			if y.shelf[t.ID] == away {
				y.t.Errorf("the plan to restore %s asks for %s, which is lost", c.Name, t.ID)
			}
		}
	}
}

// comparePlaces checks that tapeshelf knows where each tape is.
func (y *year) comparePlaces(tapes []api.Tape) {
	y.t.Helper()
	for _, t := range tapes {
		where := y.shelf[t.ID]
		switch {
		case where == away && t.State != library.State(library.Lost) && t.State != library.State(library.Destroyed) && t.State != library.State(library.Replaced):
			y.t.Errorf("%s is %s", t.ID, t.State)
		case where == onTrip && t.Trip == nil, where == home && (t.Place != home || t.Trip != nil), where == family && (t.Place != family || t.Trip != nil):
			y.t.Errorf("according to tapeshelf, %s is at %s on the trip %v, and it is %s", t.ID, t.Place, t.Trip, where)
		}
	}
	if len(tapes) != len(y.shelf) {
		y.t.Errorf("tapeshelf knows %d tapes, and the owner has %v", len(tapes), slices.Sorted(maps.Keys(y.shelf)))
	}
}

// nonsense is what no page should say.
var nonsense = []string{"%!", "NaN", "&lt;nil&gt;", "Jan 1, 0001", "Jan 1, 1970", ">-1 ", ">1 files", " 1 files", ">1 tapes", " 1 tapes", ">1 items", " 1 items", ">1 days", " 1 days"}

// randomKey is the part of an address that can have any letters, also "NaN".
var randomKey = regexp.MustCompile(`/summary/view/[^/"]+`)

// look opens the pages that somebody opens on a normal evening. A tape and a collection have pages of
// their own, which are only opened again when something has changed there.
func (y *year) look(tapes []api.Tape) {
	y.t.Helper()
	pages := []string{"/"}
	const turns = 4 // because the pages are many
	for i, page := range []string{"/jobs", "/jobs/history", "/problems", "/tapes", "/files", "/restore", "/trips", "/labels", "/changes", "/collections", "/drives", "/settings/catalog", "/settings/notifications"} {
		if i%turns == y.phases%turns {
			pages = append(pages, page)
		}
	}
	y.phases++
	changed := func(id string, now any) bool {
		text, err := json.Marshal(now)
		y.must(err)
		before := y.seen[id]
		y.seen[id] = string(text)
		return before != string(text)
	}
	for i, t := range tapes {
		if !changed(t.ID, t) {
			continue
		}
		pages = append(pages, "/tapes?tape="+t.ID)
		if i%turns == y.phases%turns {
			pages = append(pages, "/tapes/"+t.ID+"/files")
		}
	}
	for _, c := range get[[]api.Collection](y.scenario, "/api/v1/collections") {
		if !changed(c.ID, c) {
			continue
		}
		pages = append(pages, "/collections/"+c.ID+"/settings", "/collections/"+c.ID+"/files?path="+url.QueryEscape(c.Folders[0].Path))
		switch {
		case c.Snapshot != nil:
			pages = append(pages, "/collections/"+c.ID+"/snapshots")
		case c.Photos != nil:
			pages = append(pages, "/collections/"+c.ID+"/photos")
		case c.Exporter != nil:
			pages = append(pages, "/collections/"+c.ID+"/items", "/collections/"+c.ID+"/summary")
		}
	}
	for _, page := range pages {
		answer, err := y.process.request(http.MethodGet, page, nil)
		if err != nil {
			y.t.Error(err)
			continue
		}
		_, main, _ := bytes.Cut(randomKey.ReplaceAll(answer, nil), []byte("<main"))
		for _, text := range nonsense {
			if at := bytes.Index(main, []byte(text)); at >= 0 {
				y.t.Errorf("%s says %q", page, main[max(0, at-80):min(len(main), at+80)])
			}
		}
	}
}

// game writes one game with the date of today.
func (y *year) game(n int) {
	y.t.Helper()
	game := fmt.Sprintf("games/Game %02d (Europe)", n)
	y.nas.write(game+"/disc.iso", noise(game, 1_250_000))
	for i := range 5 {
		name := fmt.Sprintf("%s/media/screenshot-%02d.png", game, i+1)
		y.nas.write(name, noise(name, 100+i*811))
	}
	y.nas.write(game+"/.nomedia", nil)
}

// photos writes those of one event, with what a program has noted about each.
func (y *year) photos(event string) {
	y.t.Helper()
	for i := range 8 {
		name := fmt.Sprintf("photos/%d/%s/DSC_%04d", time.Now().Year(), event, i+1)
		y.nas.write(name+".NEF", noise(name, 60_000))
		y.nas.write(name+".xmp", noise(name+".xmp", 900))
	}
}

func (y *year) remove(name string) {
	y.t.Helper()
	y.must(os.RemoveAll(y.nas.path(name)))
}

func (y *year) move(from, to string) {
	y.t.Helper()
	y.must(os.Rename(y.nas.path(from), y.nas.path(to)))
}

// arrive carries a tape to a place and scans the code on its case there.
func (y *year) arrive(tape, place string) {
	y.t.Helper()
	y.shelf[tape] = place
	send[api.Tape](y.scenario, http.MethodPost, "/api/v1/tapes/"+tape+"/arrive", object{"place": place})
	y.pass(time.Minute) // for what this changes
}

// pack puts these tapes into the bag for the family. tapeshelf has to propose exactly them.
func (y *year) pack(tapes ...string) {
	y.t.Helper()
	trip := get[api.Trip](y.scenario, "/api/v1/trips/next")
	var ready []string
	for _, t := range trip.Tapes {
		if t.Ready {
			ready = append(ready, t.Tape)
		}
	}
	if trip.To != family || !slices.Equal(ready, tapes) || len(trip.Tapes) != len(tapes) {
		y.t.Errorf("the next trip is %+v, want one to %s with %v", trip, family, tapes)
	}
	y.trip = send[api.Trip](y.scenario, http.MethodPost, fmt.Sprintf("/api/v1/trips/%d/pack", trip.ID), object{"version": trip.Version})
	for _, t := range tapes {
		y.shelf[t] = onTrip
	}
}

// unpack confirms that they have arrived.
func (y *year) unpack(tapes ...string) {
	y.t.Helper()
	send[api.Trip](y.scenario, http.MethodPost, fmt.Sprintf("/api/v1/trips/%d/arrive", y.trip.ID), object{})
	for _, t := range tapes {
		y.shelf[t] = family
	}
}

// bringBack restores a folder of a collection to another place, and compares some files. They are
// also those that were deleted on the NAS long ago. The items have to be those of these files, so
// that none comes twice.
func (y *year) bringBack(slug, folder string, want map[string]string, tapes ...string) {
	y.t.Helper()
	y.queue("restore", object{"folders": []object{{"collection": slug, "path": y.nas.path(folder)}}, "to": y.nas.path("restore/back")})
	y.serve(tapes...)
	got := y.nas.content("restore/back")
	for name, content := range want {
		if got["restore/back/"+name] != content {
			y.t.Errorf("%s has not come back as it was", name)
		}
	}
	items := func(files iter.Seq[string]) []string {
		var all []string
		for name := range files {
			all = append(all, strings.Split(strings.TrimPrefix(name, "restore/back/"), "/")[1])
		}
		slices.Sort(all)
		return slices.Compact(all)
	}
	if back, wanted := items(maps.Keys(got)), items(maps.Keys(want)); !slices.Equal(back, wanted) {
		y.t.Errorf("these have come back: %q, want %q", back, wanted)
	}
	y.remove("restore/back")
}

// wantEntries checks which games have an entry in the summary on a tape.
func (y *year) wantEntries(tape string, games ...int) {
	y.t.Helper()
	var titles []string
	for _, n := range games {
		titles = append(titles, fmt.Sprintf("The game %d", n))
	}
	y.wantSummary(y.cartridge(tape), titles...)
}

// buy puts new tapes on the shelf, and counts them.
func (y *year) buy(n int) {
	y.t.Helper()
	y.blanks += n
	send[struct{}](y.scenario, http.MethodPut, "/api/v1/inventory/blank-tapes", object{"count": y.blanks})
}

// lose marks a tape that nobody can find.
func (y *year) lose(tape string) {
	y.t.Helper()
	y.shelf[tape] = away
	send[api.Tape](y.scenario, http.MethodPost, "/api/v1/tapes/"+tape+"/lost", object{"reason": library.Lost})
}
