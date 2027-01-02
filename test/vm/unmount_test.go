//go:build vtl

package vm

import "strings"

// synced writes a file, which brings an index to the data partition and a note to the chip, and kills LTFS. That
// is the state of a tape before an unmount overwrites the index of the index partition.
const synced = `#!/bin/sh
set -eu
mkdir /tmp/tape
ltfs -o devname=$1 -o sync_type=close /tmp/tape
echo synced > /tmp/tape/synced.txt
sleep 2
for p in /proc/[0-9]*; do
	if grep -qx ltfs $p/comm 2> /dev/null; then kill -9 ${p#/proc/}; fi
done
umount -l /tmp/tape
`

// overwrite writes the file mark with which an unmount begins to overwrite the index of the index partition, at
// block 4. Behind it, the partition ends. It reads block 5 before and after that.
const overwrite = `
import ctypes, fcntl, os, sys

class Header(ctypes.Structure):
    _fields_ = [("interface", ctypes.c_int), ("direction", ctypes.c_int), ("cdb_length", ctypes.c_ubyte), ("sense_length", ctypes.c_ubyte),
                ("iovec", ctypes.c_ushort), ("length", ctypes.c_uint), ("data", ctypes.c_void_p), ("cdb", ctypes.c_void_p),
                ("sense", ctypes.c_void_p), ("timeout", ctypes.c_uint), ("flags", ctypes.c_uint), ("id", ctypes.c_int),
                ("user", ctypes.c_void_p), ("status", ctypes.c_ubyte), ("masked", ctypes.c_ubyte), ("message", ctypes.c_ubyte),
                ("sense_written", ctypes.c_ubyte), ("host", ctypes.c_ushort), ("driver", ctypes.c_ushort), ("rest", ctypes.c_int),
                ("duration", ctypes.c_uint), ("info", ctypes.c_uint)]

drive = os.open(sys.argv[1], os.O_RDWR | os.O_EXCL)

def send(cdb, length=0):
    """Returns the data, the sense key and the code."""
    cdb, data, sense = bytes(cdb), ctypes.create_string_buffer(max(length, 1)), ctypes.create_string_buffer(64)
    h = Header(interface=ord("S"), direction=-3 if length else -1, cdb_length=len(cdb), sense_length=64, length=length,
               data=ctypes.addressof(data), cdb=ctypes.cast(ctypes.c_char_p(cdb), ctypes.c_void_p), sense=ctypes.addressof(sense), timeout=60000)
    fcntl.ioctl(drive, 0x2285, h)
    if h.host:
        sys.exit("the host says %d" % h.host)
    return data.raw, sense.raw[2] & 15 if h.status else 0, sense.raw[12] << 8 | sense.raw[13] if h.status else 0

def locate(block):
    said = send([0x92, 2, 0, 0] + list(block.to_bytes(8, "big")) + [0] * 4)[1:]
    if said != (0, 0):
        sys.exit("LOCATE to block %d: %s" % (block, said))

size = 1 << 18
read = [0x08, 2] + list(size.to_bytes(3, "big")) + [0]
for _ in range(5): # what the drive has to say after LTFS was killed
    send([0] * 6)
locate(5)
if b"<ltfsindex" not in send(read, size)[0]:
    sys.exit("there is no index at block 5")
locate(4)
said = send([0x10, 0, 0, 0, 1, 0])[1:]
if said != (0, 0):
    sys.exit("WRITE FILEMARKS: %s" % (said,))
locate(5)
if send(read, size)[1:] != (8, 5):
    sys.exit("the index partition does not end behind the file mark")
`

// cutUnmount makes by hand what is left when LTFS is killed just as an unmount overwrites the index of the index
// partition: no index there, and a newer one in the data partition that the chip names. The time for a real kill
// is too short here. tapeshelf has to take the tape for its own, and the next job repairs it and adds to it.
func (m machine) cutUnmount() {
	const tape = "U00001L5"
	defer m.run("rm -f /mnt/nas/projects/letter*") // the test of a full tape uses this folder too
	m.run(`cd /mnt/nas/projects
		for i in $(seq 40); do head -c $((1000000 + i * 777)) /dev/urandom > "letter $i.img"; done`)
	m.begin()
	m.blank(tape)
	m.insert(hp, tape)
	m.await("the blank tape", func() bool { return m.loaded().Blank })
	m.collect("projects")
	var c struct {
		Version int64 `json:"version"`
	}
	m.must(m.ask("GET", "/collections/projects", nil, &c))
	// What is on a virtual tape never reaches the usual limit.
	m.must(m.ask("PATCH", "/collections/projects", map[string]any{"version": c.Version, "archive": map[string]any{"keep_open_above_bytes": 0}}, nil))
	m.finished(m.write("projects"))
	if got := m.loaded(); got.Tape != "T001" || got.Foreign {
		m.t.Fatalf("after the first job the drive has %+v", got)
	}

	m.run(m.compose + "stop tapeshelf 2>&1")
	m.give("/srv/bin/synced", synced)
	m.give("/srv/bin/overwrite.py", overwrite)
	m.run("chmod +x /srv/bin/synced")
	if out, err := m.contain("-v /srv/bin:/srv/bin:ro", "/srv/bin/synced "+devices[hp]); err != nil {
		m.t.Fatalf("the session that is killed: %v\n%s", err, out)
	}
	m.run("python3 /srv/bin/overwrite.py " + devices[hp])
	// The drive lets go of a tape after LTFS was killed only if it begins anew.
	m.run("systemctl restart vtltape@" + hp)
	m.insert(hp, tape)

	// For LTFS, this is a tape like after any kill.
	out, err := m.contain("", "ltfs -f -o devname="+devices[hp]+" /tmp")
	if err == nil || !strings.Contains(out, "No index found in the index partition") || !strings.Contains(out, "Run ltfsck") {
		m.t.Errorf("LTFS = %v, want that it asks for ltfsck:\n%s", err, out)
	}

	m.run(m.compose + "up --detach --wait --wait-timeout 60 2>&1")
	m.await("the tape", func() bool { return m.loaded() != loaded{} })
	if got := m.loaded(); got.Tape != "T001" || got.Foreign || got.Blank {
		m.t.Errorf("without an index in the index partition, the drive has %+v, want T001", got)
	}
	m.run(`cd /mnt/nas/projects; for i in $(seq 41 45); do head -c $((1000000 + i * 777)) /dev/urandom > "letter $i.img"; done`)
	m.must(m.ask("POST", "/scan", struct{}{}, nil))
	m.await("the new letters", func() bool { return m.waiting("projects") > 0 })
	m.finished(m.write("projects"))
	log := m.run(m.compose + "logs --no-color 2>&1")
	for _, want := range []string{"the index partition has lost its index", "the volume was not unmounted properly; going back to its last index"} {
		if !strings.Contains(log, want) {
			m.t.Errorf("the log does not say %q:\n%s", want, tail(log))
		}
	}
	m.allOn("projects", tape)
}
