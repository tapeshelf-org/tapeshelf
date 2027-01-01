//go:build vtl

package vm

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/ontape/ontapetest"
)

const papersCompose = `
services:
  tapeshelf:
    volumes:
      - /mnt/nas/papers:/storage/papers:ro
`

// papers makes the folder of a snapshot collection as it is before each of the six snapshots, with
// a file of so many bytes that fills the tape. "list" prints the checksum of each file below a folder.
// Files of more than 1 MB are on the tape under their own names, and the others are in packs.
const papers = `
import hashlib, json, os, sys
what, size = sys.argv[1], int(sys.argv[3]) if len(sys.argv) > 3 else 0
os.chdir(sys.argv[2])

if what == "list":
    found = {}
    for folder, _, names in os.walk("."):
        for name in names:
            path = os.path.join(folder, name)
            with open(path, "rb") as file:
                found[path[2:]] = hashlib.file_digest(file, "sha256").hexdigest()
    print(json.dumps(found))
    sys.exit()

def put(path, content):
    os.makedirs(os.path.dirname(path) or ".", exist_ok=True)
    with open(path, "wb") as file:
        file.write(content)

def random(path, size):
    put(path, os.urandom(size))

def image(i):
    return "disks/disk %02d.img" % i

# Names that are difficult for LTFS, for a list or for a shell.
odd = ["ż" * 127 + "/" + "ó" * 125 + "%s", "Ame\u0301lie%s", "Amélie%s", "ALIEN%s", "Alien%s",
       "What? “50%%” <of> it: all | * 🎬%s", "%%41 %%%s", "two\nlines%s", "trailing. /a %s", "-rf%s",
       "a \"quoted\" \\0101 $(touch no) 'x'%s"]

if what == "1":
    for i in range(10):
        random(image(i), 28_000_000 + i * 777)
    for i in range(300):
        random("notes/%d/note %d.txt" % (i // 50, i), 1 + i * 91)
    for i, name in enumerate(odd):
        random("odd/" + name % ".img", 1_300_000 + i)
        random("odd/" + name % ".txt", 700 + i)
    put("notes/empty", b"")
    put("plain.img", b"first" * 300_000)
elif what == "2": # changes, and nearly as much as fits on the tape
    random("large.img", size)
    random(image(0), 1_500_000)
    random("notes/0/note 1.txt", 5000)
    os.rename(image(1), "disks/moved.img")
    os.remove("notes/0/note 2.txt")
elif what == "3": # has no room there
    for i in range(7): # the job syncs the tape between files of this size
        random("more/%d.img" % i, 21_000_000 + i)
    for gone in "large.img", image(4), image(5):
        os.remove(gone)
    for i, name in enumerate(odd[::2]):
        random("odd/" + name % ".img", 1_400_000 + i)
        random("odd/" + name % ".txt", 1400 + i)
    random("notes/1/note 60.txt", 6000)
    put("plain.img", b"second" * 300_000)
elif what == "4": # nearly as much as fits on the second tape
    for i in range(6, 10):
        random(image(i), 30_000_000 + i)
    random("large.img", size - 4 * 30_000_100)
    for i in range(5):
        os.remove("more/%d.img" % i)
    random("notes/1/note 60.txt", 6001)
    random("notes/2/note 100.txt", 6002)
elif what == "5": # has no room there either
    random("large.img", 50_000_000)
    random(image(3), 2_000_000)
    put("plain.img", b"first" * 300_000) # the first tape has it
    put("odd/again%s.img" % odd[7][:3], b"second" * 300_000) # and this the second one
    random("odd/" + odd[7] % " more.txt", 900)
elif what == "6":
    random(image(3), 2_000_001) # another version on the same tape
    random("notes/1/note 60.txt", 6003)
    put("notes/also empty", b"")
    os.remove("notes/3/note 150.txt")
`

// chain takes six snapshots on a chain of three tapes, and kills the program between the first two and
// on the second one. Then it brings snapshots back with nothing but LTFS and the README of
// a tape, also after the first tape is gone. Two of the snapshots fill their tape to about 7 MB
// before its end, because only a real LTFS says whether that much fits.
func (m machine) chain() {
	m.run("rm -rf /mnt/nas/papers /srv/back && mkdir -p /mnt/nas/papers /srv/back")
	m.give("/srv/repo/compose.papers.yml", papersCompose)
	m.give("/srv/papers.py", papers)
	m.compose += "-f compose.papers.yml "
	names := map[string]string{"T001": "Q00001L5", "T002": "Q00002L5", "T003": "Q00003L5"}
	var want []map[string]string // each snapshot
	change := func(size int64) {
		m.t.Helper()
		m.run(fmt.Sprintf("python3 /srv/papers.py %d /mnt/nas/papers %d", len(want)+1, size))
		want = append(want, m.list("/mnt/nas/papers"))
	}
	snapshot := func() int64 {
		m.t.Helper()
		var j job
		m.must(m.ask("POST", "/jobs", map[string]any{"kind": "snapshot", "collection": "papers"}, &j))
		return j.ID
	}
	// What has changed since the last snapshot is as it was then only on the tape. So the first job that adds to a
	// tape asks whether it may, and no later one.
	adds := func(id int64, tape string) {
		m.t.Helper()
		var j struct {
			State   string `json:"state"`
			Problem *int64 `json:"problem"`
		}
		m.await("the question whether the job may add to "+tape, func() bool {
			m.must(m.ask("GET", fmt.Sprintf("/jobs/%d", id), nil, &j))
			return j.State == "stopped" && j.Problem != nil
		})
		var p struct {
			Kind string `json:"kind"`
			Tape string `json:"tape"`
		}
		m.must(m.ask("GET", fmt.Sprintf("/problems/%d", *j.Problem), nil, &p))
		if p.Kind != "only_copy" || p.Tape != tape {
			m.t.Fatalf("the problem is %+v", p)
		}
		m.must(m.ask("POST", fmt.Sprintf("/problems/%d/resolve", *j.Problem), map[string]any{"action": "continue"}, nil))
		m.finished(id)
	}
	// The plan keeps 2 MB at the end of such a tape, and some 100 KB for what the tape says about itself.
	rest := func(tape string) int64 {
		m.t.Helper()
		var on struct {
			Used     int64 `json:"used_bytes"`
			Capacity int64 `json:"capacity_bytes"`
		}
		m.must(m.ask("GET", "/tapes/"+tape, nil, &on))
		m.t.Logf("%s has %d of %d bytes", tape, on.Used, on.Capacity)
		return on.Capacity - on.Used - 8_000_000
	}

	m.begin()
	m.blank(names["T001"])
	m.insert(hp, names["T001"])
	m.await("the blank tape", func() bool { return m.loaded().Blank })
	change(0)
	m.must(m.ask("POST", "/collections", map[string]any{
		"name": "papers", "kind": "snapshot", "folders": []any{map[string]any{"path": "/storage/papers"}},
		"snapshot": map[string]any{"chain_tapes": 3},
	}, nil))
	m.must(m.ask("POST", "/scan", struct{}{}, nil))
	m.await("the files of papers", func() bool { return m.waiting("papers") > 280e6 })
	m.must(m.ask("POST", "/setup/complete", map[string]any{"start_first_tape": false}, nil))
	m.finished(snapshot())
	change(rest("T001"))
	adds(snapshot(), "T001")
	rest("T001")

	change(0)
	id := snapshot()
	asks := func() bool {
		var j job
		return m.ask("GET", fmt.Sprintf("/jobs/%d", id), nil, &j) == nil && j.State == "waiting" && j.Wait != nil && j.Wait.Reason == "blank_tape"
	}
	m.await("the job to wait for the second tape", asks)
	first := m.run("docker inspect --format '{{.State.StartedAt}}' $(" + m.compose + "ps --quiet tapeshelf)")
	m.run("kill -9 $(docker inspect --format '{{.State.Pid}}' $(" + m.compose + "ps --quiet tapeshelf))")
	m.await("the program to start again and the job to wait as before", func() bool {
		again, err := m.try("docker inspect --format '{{.State.StartedAt}}' $("+m.compose+"ps --quiet tapeshelf)", "")
		return err == nil && again != first && asks()
	})
	m.eject(hp, names["T001"])
	repairs := m.repairs()
	m.blank(names["T002"])
	m.when(names["T002"], 60_000_000, "kill -9 $pid")
	m.insert(hp, names["T002"])
	m.finished(id)
	if m.repairs() == repairs {
		m.t.Errorf("the second tape was not left open, so the kill did not hit the write:\n%s", tail(m.run(m.compose+"logs --no-color 2>&1")))
	}
	log := m.log(id)
	for _, part := range []string{"so the chain goes on on a new tape with the changes (2 of 3).", "tapeshelf was stopped while this job ran."} {
		if !strings.Contains(log, part) {
			m.t.Errorf("the log of the job that was killed twice does not say %q:\n%s", part, log)
		}
	}

	change(rest("T002"))
	adds(snapshot(), "T002")
	rest("T002")
	change(0)
	id = snapshot()
	m.await("the job to wait for the third tape", asks)
	m.eject(hp, names["T002"])
	m.blank(names["T003"])
	m.insert(hp, names["T003"])
	m.finished(id)
	change(0)
	adds(snapshot(), "T003")

	taken := m.snapshots("papers")
	on := []string{"T001 full []", "T001 changes []", "T002 changes [T001]", "T002 changes [T001]", "T003 changes [T001 T002]", "T003 changes [T001 T002]"}
	for i, s := range taken {
		if got := fmt.Sprintf("%s %s %v", s.Tape, s.Kind, s.Needs); i >= len(on) || got != on[i] || s.LeftOut != 0 || s.Files != len(want[i]) {
			m.t.Errorf("snapshot %d is %+v, want %q with %d files", i+1, s, on[min(i, len(on)-1)], len(want[i]))
		}
	}
	if len(taken) != len(on) {
		m.t.Fatalf("there are %d snapshots, want %d", len(taken), len(on))
	}

	// tapeshelf itself can read all of it, too.
	in := "T003"
	m.check(in)
	m.run("rm -rf /mnt/nas/restore/back")
	var j job
	m.must(m.ask("POST", "/jobs", map[string]any{
		"kind": "restore", "folders": []any{map[string]any{"collection": "papers", "path": "/storage/papers"}},
		"as_of": taken[5].TakenAt, "to": "/storage/restore/back",
	}, &j))
	for range 2 {
		m.await("the restore to wait for another tape", func() bool {
			j = m.job(j.ID)
			return j.State == "waiting" && j.Wait != nil && j.Wait.Reason == "tape" && j.Wait.Tape != in
		})
		m.eject(hp, names[in])
		in = j.Wait.Tape
		m.insert(hp, names[in])
	}
	m.finished(j.ID)
	m.same("what tapeshelf has restored", m.list("/mnt/nas/restore/back/papers"), want[5])
	for _, tape := range []string{"T001", "T002"} {
		if in != tape {
			m.eject(hp, names[in])
			m.insert(hp, names[tape])
			in = tape
		}
		m.check(tape)
	}
	m.end()
	m.eject(hp, names[in])

	// From here on there is no tapeshelf.
	m.run(`docker build --quiet --tag tapeshelf/reader - <<- 'END'
		FROM tapeshelf/tapeshelf
		RUN rm /usr/local/bin/tapeshelf && apt-get update && apt-get install -y --no-install-recommends sqlite3 zstd
		ENTRYPOINT []
		END`)
	for _, name := range names {
		m.protect(name)
	}
	for _, get := range []struct {
		tape   string
		number int // on this tape, or 0 for the one that the README has in its first line
		want   map[string]string
		asks   []string
	}{{"T003", 0, want[5], []string{"T001", "T002"}}, {"T003", 1, want[4], []string{"T001", "T002"}}, {"T002", 2, want[3], []string{"T001"}}} {
		_, back, asks, said := m.follow(names, get.tape, get.number, "")
		what := fmt.Sprintf("snapshot %d from the README of %s", get.number, get.tape)
		m.same(what, back, get.want)
		if said != "" || !slices.Equal(asks, get.asks) {
			m.t.Errorf("%s asks for %q and says\n%s", what, asks, said)
		}
	}

	// The first tape is gone for good. Whatever was in one of its two snapshots is on it alone, because no
	// later tape gets that again.
	m.run("rm -r /var/lib/mhvtl/" + names["T001"])
	text, back, _, said := m.follow(names, "T003", 0, "T001")
	lost, onlyThere := maps.Clone(want[5]), map[string]bool{}
	for _, before := range want[:2] {
		for _, sum := range before {
			onlyThere[sum] = true
		}
	}
	maps.DeleteFunc(lost, func(_, sum string) bool { return !onlyThere[sum] })
	rescued := maps.Clone(want[5])
	maps.DeleteFunc(rescued, func(path, _ string) bool { return lost[path] != "" })
	m.t.Logf("without T001, %d of %d files come back", len(rescued), len(want[5]))
	if len(lost) < 100 || len(rescued) < 10 {
		m.t.Errorf("%d files are only on the lost tape, and %d on the others, which shows little", len(lost), len(rescued))
	}
	m.same("the snapshot without T001", back, rescued)
	for _, part := range []string{"T001, barcode ", "needs T001 and T002 too", "If one of these tapes is lost, the snapshots that need it lack the files that are only there."} {
		if !strings.Contains(strings.Join(strings.Fields(text), " "), part) {
			m.t.Errorf("the README of T003 does not say %q:\n%s", part, text)
		}
	}
	if !strings.HasPrefix(said, "There is no tape in /mnt/tape.\n") {
		m.t.Errorf("without a tape, the commands say\n%.500s", said)
	}
	// The check names just these. It leaves out the names that the list has in another way, as the README says.
	named := map[string]string{}
	for _, line := range regexp.MustCompile(`(?m)^papers/(.+): FAILED open or read$`).FindAllStringSubmatch(said, -1) {
		named[line[1]] = lost[line[1]]
	}
	maps.DeleteFunc(lost, func(path, _ string) bool { return strings.ContainsAny(path, "\\\"\n") })
	m.same("what the check of the README names as missing", named, lost)
	m.run("rm -rf /srv/back /srv/hand /mnt/nas/papers; docker image rm tapeshelf/reader")
}

// follow brings a snapshot back with the README of a tape and nothing else: LTFS and the commands are
// used as they are printed there. For a tape that is lost, the drive stays empty. It returns the README, the files that came
// back, the other tapes for which it asks, and what the check of the snapshot and the commands have said.
func (m machine) follow(names map[string]string, tape string, number int, lost string) (text string, back map[string]string, asks []string, said string) {
	m.t.Helper()
	began := time.Now()
	m.insert(hp, names[tape])
	run := func(script string) string {
		m.t.Helper()
		m.give("/srv/hand/script", script)
		// The hand changes the tapes when the script asks for it.
		return m.run(`
			(while read -r from to < /srv/hand/ask; do vtlcmd 11 unload "$from"; if [ "$to" != none ]; then vtlcmd 11 load "$to"; fi; echo done > /srv/hand/done; done) > /srv/hand/log 2>&1 < /dev/null &
			hand=$!
			docker run --rm --privileged -v /dev:/dev -v /srv/hand:/hand -v /srv/back:/back tapeshelf/reader sh -c '
				sh /hand/script > /hand/said 2> /hand/complaints
				umount /mnt/tape
				while grep -qx ltfs /proc/[0-9]*/comm 2> /dev/null; do sleep 0.1; done'
			kill $hand
			cat /srv/hand/said`)
	}
	m.run("rm -rf /srv/hand /srv/back/* && mkdir -p /srv/hand && mkfifo /srv/hand/ask /srv/hand/done")
	const quietly = " > /hand/ltfs.log 2>&1\n"
	text = run("mkdir -p /mnt/tape\nltfs -o devname=/dev/sg0 -o ro /mnt/tape" + quietly + "cat /mnt/tape/_tapeshelf/README.txt\n")
	mount := regexp.MustCompile(`(?m)^    (ltfs .* /mnt/tape)$`).FindStringSubmatch(text)
	if mount == nil {
		m.t.Fatalf("the README does not say how to mount the tape:\n%s\n%s", text, m.run("cat /srv/hand/ltfs.log"))
	}
	in := names[tape]
	insert := func(next string) string {
		swap := ""
		if in != "none" {
			swap = "umount /mnt/tape\nwhile grep -qx ltfs /proc/[0-9]*/comm 2> /dev/null; do sleep 0.1; done\n"
		}
		to, then := names[next], mount[1]+quietly
		if next == lost {
			to, then = "none", ""
		}
		swap += fmt.Sprintf("echo %s %s > /hand/ask\nread -r _ < /hand/done\n", in, to)
		in = to
		return swap + then
	}
	script, asks := ontapetest.SnapshotCommands(m.t, text, tape, "/mnt/tape", "/back", number, insert)
	steps := ontapetest.Steps(run("mkdir -p /mnt/tape\n" + mount[1] + quietly + script))
	m.eject(hp, in)
	complaints := m.run("cat /srv/hand/complaints")
	folder := m.run("cd /srv/back && echo snapshot*/")
	m.t.Logf("the README of %s gave %s after %s", tape, folder, time.Since(began).Round(time.Second))
	return text, m.list("/srv/back/" + folder + "papers"), asks, strings.TrimSpace(steps["4"] + complaints)
}

// list returns the checksums of all files below a folder of the VM by their paths.
func (m machine) list(folder string) map[string]string {
	m.t.Helper()
	files := map[string]string{}
	m.must(json.Unmarshal([]byte(m.run("python3 /srv/papers.py list '"+folder+"'")), &files))
	return files
}

// same compares two lists of files.
func (m machine) same(what string, got, want map[string]string) {
	m.t.Helper()
	wrong := 0
	for _, path := range slices.Sorted(maps.Keys(want)) {
		if got[path] != want[path] {
			if wrong++; wrong <= 20 {
				m.t.Errorf("%s: %q has the checksum %q, want %q", what, path, got[path], want[path])
			}
		}
	}
	for _, path := range slices.Sorted(maps.Keys(got)) {
		if want[path] == "" {
			if wrong++; wrong <= 20 {
				m.t.Errorf("%s: %q should not be there", what, path)
			}
		}
	}
	m.t.Logf("%s: compared %d files, %d are wrong", what, len(want), wrong)
}

type snapshot struct {
	Tape    string    `json:"tape"`
	TakenAt time.Time `json:"taken_at"`
	Kind    string    `json:"kind"`
	Needs   []string  `json:"needs"`
	Files   int       `json:"files"`
	LeftOut int       `json:"left_out"`
}

// snapshots returns those of a collection, the oldest first.
func (m machine) snapshots(collection string) (all []snapshot) {
	m.t.Helper()
	m.must(m.ask("GET", "/collections/"+collection+"/snapshots", nil, &all))
	slices.Reverse(all)
	return all
}
