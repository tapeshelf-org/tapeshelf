//go:build vtl

package vm

import (
	"fmt"
	"path"
	"strconv"
	"strings"
)

// split writes on a tape as another program may do, with the LTFS of the image: a file that is open while
// LTFS writes an index, so that its blocks are in two places, and one that gets new bytes in its middle and
// at its end. LTFS leaves a copy of its last index in /out/index.
const split = `#!/bin/sh
set -eu
mkdir /tmp/tape
ltfs -o devname=$1 -o sync_type=close -o work_directory=/out/index -o capture_index /tmp/tape
cd /tmp/tape
mkdir 'by hand'
exec 3> 'by hand/split.img'
head -c 3000001 /dev/urandom >&3
echo 'its end makes LTFS write an index' > 'by hand/small.txt'
head -c 2000003 /dev/urandom >&3
exec 3>&-
head -c 5000000 /dev/urandom > 'by hand/changed.img'
head -c 700001 /dev/urandom | dd of='by hand/changed.img' bs=1M seek=1234567 oflag=seek_bytes conv=notrunc iflag=fullblock status=none
head -c 1000 /dev/urandom >> 'by hand/changed.img'
: > 'by hand/empty'
cd / && umount /tmp/tape
while grep -qx ltfs /proc/[0-9]*/comm 2> /dev/null; do sleep 0.1; done
`

// sums writes the checksum of every file that LTFS shows, and copies the README of the tape.
const sums = `#!/bin/sh
set -eu
mkdir /tmp/tape
ltfs -o devname=$1 -o ro /tmp/tape
cd /tmp/tape
find . -type f -exec sha256sum --zero {} + > /out/sums
cp _tapeshelf/README.txt /out
cd / && umount /tmp/tape
while grep -qx ltfs /proc/[0-9]*/comm 2> /dev/null; do sleep 0.1; done
`

// cutOff kills LTFS in the middle of a write, after an index that the file before it has brought.
const cutOff = `#!/bin/sh
set -eu
mkdir /tmp/tape
ltfs -o devname=$1 -o sync_type=close /tmp/tape
head -c 20000000 /dev/urandom > /tmp/tape/synced.img
echo synced > /tmp/tape/synced.txt
head -c 200000000 /dev/urandom > /tmp/tape/interrupted.img 2> /dev/null &
sleep 1
for p in /proc/[0-9]*; do
	if grep -qx ltfs $p/comm 2> /dev/null; then kill -9 ${p#/proc/}; fi
done
wait || true
umount -l /tmp/tape
`

// direct reads a tape that the real LTFS has written in several sessions without LTFS, as tapeshelf
// reads a tape without an end of data, and compares every file with what LTFS reads. These drives always say that
// the end is there, so the application itself would use LTFS, and "lab direct" takes its place here.
func (m machine) direct(drive string) {
	m = m.films()
	const names, shorts = 11, 300
	m.more("names", 0, names)
	m.more("shorts", 0, shorts)
	m.run("head -c 40000001 /dev/urandom > /mnt/nas/films/long.mkv")
	m.beginWith(drive)
	tape := "D00001" + media[drive]
	m.blank(tape)
	m.insert(drive, tape)
	m.collect("films")
	// What is on a virtual tape never reaches the usual limits.
	m.change(map[string]any{"archive": map[string]any{"keep_open_above_bytes": 0}, "exporter": map[string]any{"address": "http://films:8080"}})
	m.updated(6+names+shorts, 3+names+shorts)
	m.finished(m.write("films"))
	m.more("shorts", shorts, shorts+100) // and the files in _tapeshelf are replaced
	m.add(6+names+shorts+100, 3+names+shorts+100)
	m.end()

	device := m.run("ls /dev/sg?")
	for name, script := range map[string]string{"split": split, "sums": sums, "cutoff": cutOff} {
		m.give("/srv/bin/"+name, script)
	}
	m.run("chmod +x /srv/bin/*; rm -rf /srv/out/index; mkdir -p /srv/out/index")
	in := func(command string) string {
		m.t.Helper()
		out, err := m.contain("-v /srv/bin:/srv/bin:ro -v /srv/out:/out -e TAPESHELF_HW_DEVICE="+device, command)
		if err != nil {
			m.t.Fatalf("%s: %v\n%s", command, err, out)
		}
		return out
	}
	// direct returns the checksum of every file, as the drive gives it without LTFS.
	direct := func(options string) map[string]string {
		m.t.Helper()
		found := map[string]string{}
		for line := range strings.Lines(in("tapeshelf lab direct --files 0 " + options)) {
			sum, name, _ := strings.Cut(strings.TrimPrefix(line, "sha256 "), "  ")
			if name, err := strconv.Unquote(strings.TrimSpace(name)); err == nil && len(sum) == 64 {
				found[name] = sum
			}
		}
		return found
	}
	marked := func(when string) {
		m.t.Helper()
		if out := in("tapeshelf lab end --blocks 0"); !strings.Contains(out, "The drive lists log page 17h.") || !strings.Contains(out, "end of the data, by partition: [marked marked]") {
			m.t.Errorf("%s, the drive says something else about the end of the data than AGENTS.md:\n%s", when, out)
		}
	}

	in("/srv/bin/split " + device)
	marked("after an unmount")
	in("/srv/bin/sums " + device)
	readme := m.run("cat /srv/out/README.txt")
	want := map[string]string{}
	for line := range strings.SplitSeq(m.run("cat /srv/out/sums"), "\x00") {
		if sum, name, ok := strings.Cut(line, "  "); ok {
			want[path.Clean(name)] = sum
		}
	}
	index := m.run("cat /srv/out/index/*.schema")
	for name, least := range map[string]int{"split.img": 2, "changed.img": 4} {
		_, file, _ := strings.Cut(index, "<name>"+name+"</name>")
		file, _, _ = strings.Cut(file, "</file>")
		if n := strings.Count(file, "<extent>"); n < least {
			m.t.Errorf("%s is in %d pieces on the tape, want at least %d, so this test shows less than it should", name, n, least)
		}
	}
	packs := 0
	for name := range want {
		if strings.HasSuffix(name, ".tar") {
			packs++
		}
	}
	if packs == 0 || want["_tapeshelf/tape.json"] == "" || want["by hand/split.img"] == "" || want["films/long.mkv"] == "" {
		m.t.Errorf("the tape does not have what this test needs, but %q", fmt.Sprint(want))
	}
	m.same("what is read without LTFS", direct(""), want)
	m.same("what is read without LTFS from the end to the beginning", direct("--backwards"), want)
	// It compares the sizes, the times and the places too.
	if out := in("/srv/bin/ltfs.test -test.v -test.run '^TestDirectVolume$'"); !strings.Contains(out, "--- PASS: TestDirectVolume ") || strings.Contains(out, "nothing to compare with") {
		m.t.Errorf("the lists were not compared:\n%s", out)
	}
	m.t.Logf("compared %d files, %d of them packs", len(want), packs)

	// A session that was cut off changes nothing about the files that were there before.
	in("/srv/bin/cutoff " + device)
	marked("after LTFS was killed")
	m.same("what is read without LTFS after LTFS was killed", direct(""), want)

	// The repair of LTFS without options brings back what it had synced.
	if out, err := m.contain("", "ltfsck "+device); err == nil || !strings.Contains(out, "Volume is consistent") {
		m.t.Errorf("ltfsck = %v:\n%s", err, out)
	}
	repaired := direct("")
	for _, name := range []string{"synced.txt", "synced.img"} {
		if repaired[name] == "" {
			m.t.Errorf("the repair has not brought back %s, which was synced", name)
		}
		delete(repaired, name)
	}
	m.same("what is read without LTFS after the repair", repaired, want)
	m.eject(drive, tape)
	m.byHand(drive, tape, readme, want)
}
