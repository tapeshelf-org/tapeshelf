package e2e

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/notify/notifytest"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/summary/summarytest"
)

// TestAYear plays a year of a home archive, from the setup to the first check of every tape. Each
// part brings together what has its own tests alone: a tape is lost while its copy is on the way,
// the power fails during a second copy, the catalog dies after all of that. year.compare looks at
// everything after each part.
//
// It is called this so that it begins first: it is the longest scenario, and the others run
// meanwhile.
func TestAYear(t *testing.T) {
	const (
		blank  = "Insert a blank LTO-5 tape"
		noCopy = "The last snapshot of Projects & docs has no copy 2 yet"
	)
	play(t, setup{
		fresh: true, begins: time.Date(2025, 12, 29, 9, 0, 0, 0, time.Local), speed: 1000, maker: camera{}, told: &notifytest.Recorder{},
		env: []string{"TAPESHELF_BASE_URL=" + baseURL, "TAPESHELF_EJECT_AFTER_MINUTES=5"},
	}, func(t *testing.T, s *scenario) {
		y := &year{
			scenario: s, t: t, shelf: map[string]string{}, kept: map[string]map[hash]string{}, lost: map[hash]bool{}, seen: map[string]string{},
			monday: time.Now(),
		}
		var docs, photos, films, games string

		y.phase("December: the setup and the first tapes", func() {
			for n := range 5 {
				y.game(n + 1)
			}
			s.nas.photos("photos", 5)
			s.nas.projects("docs")
			s.nas.write("docs/plan.img", noise("plan", 1_300_000))
			for _, name := range []string{"Alpha", "Beta", "Gamma"} {
				s.nas.write("films/"+name+".mkv", noise(name, 1_200_000))
			}
			s.scan()
			place := send[api.Place](s, http.MethodPost, "/api/v1/places", object{"name": "Family house"}).ID
			s.exporter = summarytest.Start(t, gameEntries(5)...)
			add := func(name string, kind collection.Kind, folder string, settings object) string {
				id := s.collect(name, kind, folder)
				settings["version"] = s.collection(id).Version
				send[api.Collection](s, http.MethodPatch, "/api/v1/collections/"+id, settings)
				return id
			}
			docs = add("Projects & docs", collection.Snapshot, "docs", object{"copies": 2, "copy_places": []string{place}, "snapshot": object{"chain_tapes": 2}})
			photos = add("Photos", collection.Photos, "photos", object{"archive": object{"start_volume_at_bytes": 800_000, "keep_open_above_bytes": 1_000_000}})
			films = add("Films", collection.Archive, "films", object{"archive": object{"start_volume_at_bytes": 2_000_000, "keep_open_above_bytes": 1_000_000}})
			games = add("Games", collection.Archive, "games", object{"copies": 2, "copy_places": []string{place}, "exporter": object{"address": summarytest.Address},
				"archive": object{"start_volume_at_bytes": 2_000_000, "keep_open_above_bytes": 1_500_000}})
			s.scan()
			send[api.Plan](s, http.MethodPut, "/api/v1/plan", object{"version": get[api.Plan](s, "/api/v1/plan").Version, "order": []string{docs, photos, films, games}, "later": []string{}})
			y.buy(12)
			s.insert(s.blank())
			y.blanks--
			y.shelf["T001"] = home
			s.pass(time.Minute)
			send[struct{}](s, http.MethodPost, completeURL, object{"start_first_tape": true, "collection": docs})
			y.serve("T002", "T003", "T004", "T101")
			y.evening()
			y.told(blank, blank, blank, blank, "T101 is out of the drive")
		}, outcome{})

		y.phase("January: too little for a tape, and then a write without the exporter of a game that moves", func() {
			y.game(6)
			y.noon(time.January, 10)
			y.told()
			if waiting := s.waiting(games); len(waiting) != 6 || len(y.unfinished()) != 1 { // without the empty file, and only the next snapshot
				t.Errorf("after the first scan, %v wait, and there are the jobs %+v", waiting, y.unfinished())
			}
			y.game(7)
			s.exporter.Gone()
			y.night(time.January, 17)
			y.told("Insert T004", "The exporter of Games has failed")
			y.move("games/Game 07 (Europe)", "games/Game 07 (World)")
			y.serve("T004")
			y.evening()
			if done := y.told("Finished: Games: 2 new items → Vol. 1", "T004 is out of the drive"); !strings.Contains(done[0].Text, "\nArchived 6 files, 1.3 MB, on T004. 6 files could not be read and go on waiting.\n") {
				t.Errorf("the message about the job is %q", done[0].Text)
			}
			y.wantEntries("T004", 1, 2, 3, 4, 5) // what the exporter has said before
			s.scan()                             // which finds the new name
		}, outcome{waits: map[string]int{games: 6}})

		y.phase("February: a volume is full, and the power fails during its second copy", func() {
			s.exporter.Says(gameEntries(9)...)
			y.game(8)
			y.game(9)
			y.noon(time.February, 14)
			y.told("Insert T004")
			y.next("T004")
			y.next("T005")
			y.next("T004") // to copy it
			s.drive.PowerOffAfter(3_000_000)
			copied := y.next("T104")
			s.awaitPowerCut()
			y.waitUntil(copied.ID, "the question", func(j api.Job) bool { return j.State == job.Stopped })
			s.pass(5 * time.Second)
			s.answer(s.problem(copied.ID, problem.PowerCut), problem.Continue)
			y.serve()
			y.evening()
			y.told(blank, "Insert T004", blank, "Stopped by a power cut", "T104 is out of the drive")
		}, outcome{})

		var march map[string]string
		inMarch := time.Date(2026, time.March, 29, 3, 0, 0, 0, time.Local)
		y.phase("March: the second copies leave the house, and a snapshot comes in the night without an hour from 2 to 3", func() {
			y.goTo(time.March, 21, 10, 0)
			y.pack("T101", "T104")
			y.comparePlaces(get[[]api.Tape](s, "/api/v1/tapes"))
			y.unpack("T101", "T104")
			y.told()
			s.nas.write("docs/plan.txt", noise("spring", 900))
			s.nas.write("docs/budget 2026.ods", noise("budget", 70_000))
			y.remove("docs/app/src/c")
			y.goTo(time.March, 29, 1, 59)
			y.pass(2 * time.Minute)
			if at := time.Now().Format("15:04"); at != "03:01" {
				t.Errorf("it is %s", at)
			}
			y.told()
			y.goTo(time.March, 29, 6, 59)
			y.pass(2 * time.Minute)
			y.told("Insert T001")
			y.serve("T001")
			march = s.nas.content("docs")
			y.told("Finished: Projects & docs: snapshot → Vol. 1", noCopy)
		}, outcome{lack: []string{docs}})

		y.phase("April: the second chain gets the same snapshot, the films are only on tape from now on, and the games fill a volume", func() {
			y.goTo(time.April, 11, 12, 0)
			y.arrive("T101", home)
			y.serve("T101")
			y.evening()
			y.told("Insert T101", "T101 is out of the drive")
			y.remove("films/Alpha.mkv")
			y.remove("films/Beta.mkv")
			y.remove("films/Gamma.mkv")
			for n := range 5 {
				y.game(10 + n)
			}
			s.exporter.Says(gameEntries(14)...)
			s.scan()
			s.pass(time.Minute)
			y.told("Insert T005")
			y.serve("T005", "T105")
			y.evening()
			y.told(blank, "T105 is out of the drive")
		}, outcome{})

		y.phase("April: a tape is lost while its copy is away", func() {
			y.goTo(time.April, 18, 10, 0)
			y.pack("T101", "T105")
			y.remove("games/Game 10 (Europe)") // only the two tapes have it now
			y.remove("games/Game 11 (Europe)")
			s.scan()
			y.lose("T005")
			if plan := get[api.RecoveryPlan](s, "/api/v1/tapes/T005/recovery-plan"); plan.OnNAS.Files != 30 || plan.OnTapes.Files != 12 || plan.Nowhere.Files != 0 || len(plan.Others) != 1 || !plan.Others[0].Away || plan.Refused != "" {
				t.Errorf("without T005, the plan is %+v", plan)
			}
			send[api.Job](s, http.MethodPost, "/api/v1/tapes/T005/rebuild", object{"wait_for_copy": true})
			s.pass(time.Minute)
			if asks := y.told("Insert T105"); !strings.HasPrefix(asks[0].Text, "T105 is on the way to Family house, so bring it to the drive first.") {
				t.Errorf("the message about T105 is %q", asks[0].Text)
			}
		}, outcome{lack: []string{games}, jobs: []string{"rebuild"}, staged: true})

		y.phase("April: the copy comes back, and another job has waited behind the first one", func() {
			y.unpack("T101", "T105")
			y.photos("Easter")
			y.photos("Garden")
			y.noon(time.April, 25)
			y.told()
			y.arrive("T105", home)
			y.serve("T105", "T006", "T002")
			y.evening()
			y.told(blank, "Insert T002", "Finished: Rebuild Games Vol. 2", "T002 is out of the drive")
		}, outcome{})

		y.phase("July: after a snapshot with the right tape in the drive, this tape is lost", func() {
			y.goTo(time.June, 28, 21, 0)
			s.nas.write("docs/plan.txt", noise("summer", 1200))
			s.nas.write("docs/trip to Rome.txt", noise("Rome", 3000))
			y.put(y.cartridge("T001"))
			y.evening() // it stays in the drive, because it is needed tonight
			y.told()
			y.goTo(time.June, 29, 1, 59)
			y.pass(10 * time.Minute)
			y.told()
			y.goTo(time.July, 25, 10, 0)
			y.told(noCopy, "T001 is out of the drive")
			y.lose("T001")
			s.snapshot(docs)
			y.capacity = tapeSize / 2 // so that its chain needs a second tape in January
			y.serve("T007")
			y.evening()
			y.told(blank, "T007 is out of the drive")
		}, outcome{lack: []string{docs}})

		y.phase("September: an old state comes back from the second chain, and a check finds a place that cannot be read", func() {
			y.arrive("T101", home)
			y.serve("T101")
			s.restoreAsOf(docs, "docs", inMarch, march)
			y.evening()
			y.told("T101 has files that exist nowhere else", "Insert T101", "T101 is out of the drive")
			y.pack("T101", "T105")
			s.pass(time.Minute)
			y.unpack("T101", "T105")

			y.goTo(time.September, 12, 10, 0)
			y.told()
			bad := y.cartridge("T004")
			s.must(bad.MakeUnreadable("games/Game 02 (Europe)/disc.iso", 100))
			send[api.Job](s, http.MethodPost, "/api/v1/tapes/T004/check", nil)
			y.serve("T004")
			y.evening()
			y.told("Insert T004", "T004 failed its check", "T004 is out of the drive")
			send[api.Job](s, http.MethodPost, "/api/v1/tapes/T004/rebuild", nil)
			y.serve("T004", "T008")
			y.evening()
			y.told("Insert T004", blank, "T008 is out of the drive")
			s.must(bad.ClearFaults()) // nobody reads it any more, except for checkTapes
		}, outcome{})

		y.phase("October: a snapshot in the night in which the hour from 2 to 3 comes twice", func() {
			s.nas.write("docs/plan.txt", noise("autumn", 1300))
			y.remove("docs/trip to Rome.txt")
			y.goTo(time.October, 25, 1, 59)
			y.told()
			y.put(y.cartridge("T007"))
			y.pass(70 * time.Minute) // it is two o'clock again, and then the tape comes out
			if at := time.Now().Format("15:04"); at != "02:09" {
				t.Errorf("it is %s", at)
			}
			y.goTo(time.October, 25, 6, 59)
			y.pass(2 * time.Minute)
			y.told(noCopy, "T007 is out of the drive")
			if all := get[[]api.Snapshot](s, "/api/v1/collections/"+docs+"/snapshots"); len(all) != 5 {
				t.Errorf("there are %d snapshots, want those of December, March, June, July and October: %+v", len(all), all)
			}
			y.arrive("T101", home)
			y.serve("T101")
			y.evening()
			y.told("Insert T101", "T101 is out of the drive")
		}, outcome{})

		y.phase("November: the disk with the catalog dies, and the tapes bring it back", func() {
			y.goTo(time.November, 14, 10, 0)
			y.told()
			y.put(y.cartridge("T002")) // loseData takes it out
			s.loseData()
			s.readCatalog(y.cartridge("T002"))
			var read, skipped []string
			for {
				missing := s.recovery().Missing
				i := slices.IndexFunc(missing, func(r api.RecoveredTape) bool { return r.State == app.RecoveredWanted })
				if i < 0 {
					break
				}
				next := missing[i].Tape
				if y.shelf[next] == away { // which the catalog of April cannot know
					skipped = append(skipped, next)
					send[api.RecoveryState](s, http.MethodPost, recoveryURL+"/skip-tape", object{"tape": next})
					s.pass(time.Minute)
					continue
				}
				read = append(read, next)
				s.readCatalog(y.cartridge(next))
			}
			if !slices.Equal(read, []string{"T003", "T101", "T007"}) || !slices.Equal(skipped, []string{"T001"}) {
				t.Errorf("the recovery has asked for %v, and it has gone on without %v", read, skipped)
			}
			send[struct{}](s, http.MethodPost, completeURL, object{"start_first_tape": false})
			s.scan()
			s.pass(2 * time.Minute)
			y.told()
		}, outcome{})

		y.phase("December: automatic writes go on with the recovered catalog", func() {
			y.buy(10)
			y.game(15)
			y.game(16)
			s.exporter.Says(gameEntries(16)...)
			y.photos("Advent")
			y.photos("Christmas")
			y.noon(time.December, 23)
			y.serve("T002", "T009")
			y.evening()
			y.told("Insert T002", blank, "T009 is out of the drive")
		}, outcome{})

		y.phase("December: after a year, tapes are due for a check, and one film cannot be read any more", func() {
			y.goTo(time.December, 30, 10, 0)
			y.told("3 tapes are due for a check or a copy")
			bad := y.cartridge("T003")
			s.must(bad.MakeUnreadable("films/Beta.mkv", 5000))
			y.lost[sha256.Sum256(noise("Beta", 1_200_000))] = true
			for _, tape := range []string{"T002", "T003", "T101"} {
				send[api.Job](s, http.MethodPost, "/api/v1/tapes/"+tape+"/check", nil)
			}
			y.serve("T002", "T003", "T101")
			y.evening()
			y.told("Insert T002", "Insert T003", "T003 failed its check", "Insert T101", "T101 is out of the drive")
			send[api.Job](s, http.MethodPost, "/api/v1/tapes/T003/rebuild", nil)
			y.serve("T003", "T010")
			y.evening()
			y.told("Insert T003", blank, "T010 is out of the drive")
			s.must(bad.ClearFaults())
		}, outcome{})

		y.phase("January: the chain from before the recovery goes on on a second tape, and everything comes back from the tapes", func() {
			s.nas.write("docs/plan.txt", noise("winter", 1400))
			s.nas.write("docs/talk.mp4", noise("talk", 3_000_000)) // for which T007 has no room, and T101 has
			y.goTo(time.January, 25, 1, 59)
			y.told()
			y.pass(2 * time.Minute) // the drive is empty, because the page asks for a blank tape
			y.goTo(time.January, 25, 6, 59)
			y.pass(2 * time.Minute)
			y.told(blank)
			s.wait(y.next("T011").ID, "done")
			last := get[[]api.Snapshot](s, "/api/v1/collections/"+docs+"/snapshots")[0]
			if last.Tape != "T011" || !slices.Equal(last.Needs, []string{"T007"}) || last.Kind != "changes" {
				t.Errorf("the last snapshot is %+v, want the changes on T011, which needs T007", last)
			}
			s.restoreAsOf(docs, "docs", last.TakenAt, s.nas.content("docs"), y.cartridge("T007")) // T011 is in the drive
			y.serve("T101")
			s.restoreAsOf(docs, "docs", inMarch, march)
			y.evening()
			y.told("Insert T101", "Finished: Projects & docs: snapshot, changes only → Vol. 3", "Insert T007", "T101 is out of the drive")

			want := map[string]string{}
			for n := range 16 {
				name := fmt.Sprintf("games/Game %02d (Europe)", n+1)
				disc, shot := noise(name, 1_250_000), noise(name+"/media/screenshot-01.png", 100)
				if n+1 == 7 {
					name = "games/Game 07 (World)"
				}
				want[name+"/disc.iso"], want[name+"/media/screenshot-01.png"] = string(disc), string(shot)
			}
			y.bringBack(games, "games", want, "T006", "T008", "T009")
			y.bringBack(films, "films", map[string]string{"films/Alpha.mkv": string(noise("Alpha", 1_200_000)), "films/Gamma.mkv": string(noise("Gamma", 1_200_000))}, "T010")
			y.told("Insert T006", "Insert T008", "Insert T009", "Insert T010")

			// Each tape has the summary of its own games. The exporter knows game 7 only by its old
			// name, under which nothing was written, so no tape has that entry.
			y.wantEntries("T104", 1, 2, 3, 4, 5, 6)
			y.wantEntries("T008", 1, 2, 3, 4, 5, 6)
			y.wantEntries("T105", 8, 9, 10, 11, 12, 13, 14)
			y.wantEntries("T006", 8, 9, 10, 11, 12, 13, 14)
			y.wantEntries("T009", 15, 16)
		}, outcome{})
	})
}
