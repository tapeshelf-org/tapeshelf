//go:build vtl

package vm

import (
	"fmt"
	"path"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/ontape/ontapetest"
)

// byHand reads files of a tape with the commands that its README has for one that LTFS refuses, and with
// nothing else: no LTFS and no tapeshelf. The virtual drives always mark the end of the data, so this shows that
// the commands find the right blocks, and not what a drive does without the mark. want has the checksums of all files.
func (m machine) byHand(drive, tape, readme string, want map[string]string) {
	m.t.Helper()
	blocks := ontapetest.ByHand(m.t, readme)
	if len(blocks) != 4 || !strings.Contains(blocks[1], "<name>manifest.csv.zst<") || !strings.HasPrefix(blocks[3], "get 1234 56789 > manifest.csv.zst") {
		m.t.Fatalf("the README has other commands than this test knows: %q", blocks)
	}
	m.run(`docker build --quiet --tag tapeshelf/byhand - <<- 'END'
		FROM tapeshelf/tapeshelf
		RUN rm /usr/local/bin/tapeshelf /usr/local/bin/ltfs* /usr/local/bin/mkltfs && apt-get update && apt-get install -y --no-install-recommends mt-st
		ENTRYPOINT []
		END`)
	m.protect(tape)
	m.insert(drive, tape)

	device := m.run("ls /dev/nst?")
	var script strings.Builder
	script.WriteString("set -eu\nmkdir /tmp/hand && cd /tmp/hand\n")
	script.WriteString(strings.Replace(blocks[0], "DRIVE=/dev/nst0", "DRIVE="+device, 1))
	script.WriteString("echo\n" + blocks[2])
	// The second is in two pieces, with an index between them.
	files := []string{"_tapeshelf/manifest.csv.zst", "by hand/split.img", "films/long.mkv", "_tapeshelf/tape.json"}
	for i, name := range files {
		// The reader puts in the name and the two numbers of each piece.
		fmt.Fprintf(&script, "echo 'pieces of %s'\n{ %s; } | tr -dc '0-9\\n' | paste -d ' ' - - > pieces\ncat pieces\nwhile read -r block bytes; do\n%sdone < pieces\n",
			path.Base(name), strings.TrimSpace(strings.Replace(blocks[1], "manifest.csv.zst", path.Base(name), 1)),
			strings.NewReplacer("1234 56789", "$block $bytes", "> manifest.csv.zst", fmt.Sprintf(">> %d", i)).Replace(blocks[3]))
		fmt.Fprintf(&script, "echo \"sum %d $(sha256sum < %d)\"\n", i, i)
	}
	m.give("/srv/bin/byhand", script.String())
	out := m.run("docker run --rm --privileged -v /dev:/dev -v /srv/bin:/srv/bin:ro tapeshelf/byhand sh /srv/bin/byhand 2>&1")
	if !strings.Contains(out, "</ltfsindex>") {
		m.t.Errorf("the end of the list is not there:\n%s", out)
	}
	for i, name := range files {
		if want[name] == "" || !strings.Contains(out, fmt.Sprintf("sum %d %s ", i, want[name])) {
			m.t.Errorf("%s does not come back with the checksum %q", name, want[name])
		}
	}
	m.t.Logf("by hand:\n%s\n%s", &script, out)
	m.eject(drive, tape)
	m.run("docker image rm tapeshelf/byhand")
}
