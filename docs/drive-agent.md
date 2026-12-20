# A tape drive in another computer

tapeshelf runs all day on the NAS, and the tape drive is in another computer, which is on only for backups. That computer runs `tapeshelf drive-agent`, called the agent here. For the main program on the NAS, the agent is a tape drive: one more implementation of `tape.Drive` and `tape.Volume`. The catalog, the plan and the queue stay in the main program. The agent knows drives, tapes and files, and nothing about collections.

This is the design, for whoever builds it. **Nothing of it exists yet.** The epic is `tapeshelf-63w`, and "What is built where" at the end says which issue has which part.

## The decisions

| Question | Answer |
| --- | --- |
| Who connects | The agent, to the address of tapeshelf, also through the reverse proxy. It needs no fixed address and no open port |
| Transport | One connection. It begins as HTTP/1.1 with `Upgrade`, and is HTTP/2 after that, with the roles turned round: the main program sends the requests, the agent answers. Only Go's standard library |
| Trust | A token with the scope `drive`, which can do nothing else |
| Versions | One number for the protocol. If it differs, the agent is refused, with a message on both sides |
| Where files wait | In a folder on the disk of the agent, the spool. `/staging` and the large buffer in the memory of the NAS are not used for such a drive |
| Who starts the tape | The agent alone |
| What says that a file is on the tape | An index that LTFS has written, as today. The agent reports it up to a mark |
| Who keeps the checksums | The main program, in its database, before the agent may keep a file beyond the end of the connection |
| After a broken connection | The main program sees a drive that is gone. The agent finishes what is safe to finish, and offers the drive again when nothing runs in it |
| Erase and Format | Both sides must agree within ten seconds before they begin. Nobody sends them twice |

## The connection

The agent sends this to the address in its configuration, and the main program answers `101`:

```
GET /api/v1/drive-agent HTTP/1.1
Host: tapes.example.org
Authorization: Bearer ts_…
Connection: Upgrade
Upgrade: tapeshelf-drive/1
```

From then on, the agent serves HTTP/2 without TLS of its own on this connection (`http.Server` with `UnencryptedHTTP2` and a listener that returns one connection), and the main program is the client (`http.Transport` with a `DialContext` that returns this connection once, and `Transport.NewClientConn`). That gives everything that the two interfaces need: calls at the same time, such as Status while a file is sent; cancellation of one call; and a receiver that slows down the sender when its disk is full. The client can never dial again, so no request is ever repeated behind our back.

**What else was possible:**

| Transport | For | Against |
| --- | --- | --- |
| `Upgrade`, then HTTP/2 with turned roles | calls, cancellation and flow control are in the standard library; each method is an ordinary handler that `httptest` can test | nginx needs three more lines |
| Ordinary requests of the agent: a long one that brings commands, others that fetch files and report results | works with every proxy as it is | we would have to build the matching of answers to commands, cancellation, and the order of calls ourselves, which is where the errors would be |
| WebSocket | proxies know it | one stream of messages: we would have to share it between calls and slow down the sender ourselves, and it is a new direct dependency |
| gRPC | has all of it | a large dependency and generated code, and the agent would still have to be the one that connects |

The agent does fetch the prepared content, as the owner has put it, in the sense that its free room decides how fast the content comes.

**Settings that matter.** They were tried; see "What the prototype has shown".

- Both sides send a ping when nothing has arrived for 15 seconds, and give up 15 seconds later (`HTTP2Config.SendPingTimeout` and `PingTimeout`). So a peer that is gone or hangs is noticed within 30 seconds, and nginx, which closes a silent connection after 60 seconds, never sees one. No call has a time limit of its own because of the network: a load can take hours, and so can a sync of a full spool.
- The window of one stream must be smaller than that of the connection: 1 MiB, and just below 4 MiB. With equal ones, a file for which the spool has no room blocks every other call that has a body.
- The deadlines of the HTTP server must be taken off the connection after `Hijack`. `Server.Shutdown` does not close it, so the main program does.

**The reverse proxy.** Requests with `Bearer ts_` pass without sign-in already (`docs/install.md`). Traefik and Caddy pass on an upgrade by themselves. nginx needs `proxy_set_header Upgrade $http_upgrade`, `proxy_set_header Connection $connection_upgrade` and a `map` for the second one. Without them the main program gets a request without `Upgrade`. It answers `426`, and both the log of the agent and Settings › Drives say what is missing in the proxy.

**TLS** is that of the proxy. The agent checks the certificate, and there is no option to switch that off; the certificate of a home CA goes into a folder named by `SSL_CERT_DIR`, as for tapeshelf (`docs/install.md`). The address may also be `http://` for a home network without a proxy. Then the agent logs a warning at each start, because everybody in that network can read the token and the files.

**It belongs to the process.** The connection is kept outside of the rounds of `server.Run`, so it survives a recovery, and it is there during the setup, which needs a drive.

**Connecting again.** The agent tries again after 5 seconds, then more and more seldom, up to once a minute. A refusal because of the token, the version or the proxy is logged once and not every minute.

### Versions

`Upgrade: tapeshelf-drive/1` has the number of the protocol. Each program knows exactly one. With another number the main program answers `426` with its own one and the versions of both programs, the agent logs that, and Settings › Drives says which of the two is older.

The versions of the programs may differ as long as this number is the same. It goes up when a change would make an older peer do something wrong. Additions do not need it: a field in JSON that a side does not know is ignored, and an unknown path is a `404`, which the main program treats like a volume without that ability. Supporting two numbers at once is not worth it, because both programs come from the same image and the same owner.

### Trust

- **The scope `drive`** stands beside `read ⊂ queue ⊂ manage ⊂ admin`, not in that row: no other scope includes it, and it includes none. Only the route above asks for it. A token with `drive` has no other scope.
- **One connection for a token.** If another one arrives with the same token, the main program asks the old connection for its drives once more. If that is answered within five seconds, the new one gets `409` and the page names both addresses. If not, the old one is closed and the new one counts, so an agent that has lost its network does not wait for a time limit.
- **One connection for a drive.** A drive is its serial number. If an agent offers one that another connection or the NAS itself has already, that one is left out of its list, and Settings › Drives says so. The other drives of that agent work.
- **Roles** are as for every drive. The first and only one of an instance gets the jobs by itself, because somebody with the scope `admin` has made the token for it. Every other one is `new` and gets nothing until a person adopts it.
- **Revoking the token** closes the connection at the next look, as for the event streams. A job on the drive waits then.

**What somebody with a stolen token can do:** pretend to be a drive while the real agent is off. With the serial number of the real drive, which is no secret, that drive has its role. It then gets the files of every job that runs on it, can say that they were written and read back correctly, and can send wrong content for a restore, which the checksums show. So a token of the agent is worth as much as the files themselves. It is not enough to read the catalog or any page, start or change a job, see the files that no job sends, or erase a real tape. Against it: TLS, the token in a file that only the agent can read, the address and the time of the connection in Settings › Drives, and a check of a tape with the real drive, which finds a tape that was never written. A signature for each connection would protect no better, because its key would be in the same place.

## The drive and its volume over the network

Bodies are JSON, except for the content of files. `{d}` is a serial number and `{v}` the number of a mount, which is never used twice, so a late call cannot reach another mount. In package `internal/tape/remote`, one half turns calls into requests, and the other one requests into calls.

| Method | Request | Remarks |
| --- | --- | --- |
| the drives | `GET /drives` | stays open. Each line has the whole list, with `DriveInfo`, the size of the spool, and what still runs from an earlier connection. Also the name and version of the agent, its LTFS, and the id of the start of its computer |
| `Info` | none | from that list |
| `Status` | `GET /drives/{d}/status` | |
| `Load`, `Eject` | `POST /drives/{d}/load`, `…/eject` | |
| `Format`, `Erase` | `POST /drives/{d}/format`, `…/erase` | with the agreement below |
| `Mount` | `POST /drives/{d}/mount` | answers with `{v}`, `VolumeInfo`, and whether there is a spool |
| what the volume has | `GET /volumes/{v}/changes` | stays open: first every file, then positions, usage and the state of the spool whenever they change. The positions of files come before the mark that makes them safe |
| `Info`, `Usage`, `List`, `Stat`, `Spool` | none | from that stream. They have no context and are called often, so they must not wait for a network |
| `Create`, `Write`, `Close` | `PUT /volumes/{v}/files` | one request for a file. The answer comes after `Close` and has the new usage |
| `Abort` | the same | a last piece that says so. The main program waits for the answer, so that the next `Create` finds the volume free |
| `Open` | `GET /volumes/{v}/files` | with offset and length |
| `Remove`, `Rename`, `SetLabel`, `Sync`, `Unmount` | `POST /volumes/{v}/…` | |
| `Begin`, `Mark`, `Stop`, `Leave` | `POST /volumes/{v}/…` | see "The spool" |
| `Digest` | `POST /volumes/{v}/digest` | see "Reading a tape back" |

- **Content** travels in pieces of up to 1 MiB, each with its length and a CRC-32C. A last piece of length 0 completes the file, so a file that was cut off never looks complete. The agent stores the pieces with their sums and checks them when the tape gets them. So one sum covers the network, the memory and the disk of the agent.
- **One file at a time.** The main program's side answers `ErrBusy` by itself, as any volume does. The agent lets a call wait for the one before it, so that a cancelled file and the next one cannot overtake each other.
- **Cancellation.** The end of a context ends the request (`RST_STREAM`), and the handler of the agent sees the end of its own context. What it does then is what the local drive does. A method without a context ends only with its answer or with the connection.
- **Errors** are `{"code", "message"}`. There is a code for each error of `internal/tape/errors.go`, and for `fs.ErrExist`, `fs.ErrNotExist`, `context.Canceled` and `context.DeadlineExceeded`, so `errors.Is` gives the same answer as beside the drive. A test walks over all of them. Every other error keeps its message, for the log. An error that is final for the volume is remembered by the main program's side.
- **The end of the connection** ends every call with `ErrDriveGone`, and so does every later call to that volume. A new connection brings a new drive value for the registry, and no volume survives it.

### Erase and Format

A request can arrive late: the computer was asleep, and wakes up an hour after the main program has given up and somebody has decided otherwise. So both methods take three steps within one request. The agent answers `ready`. The main program, if it still wants it, sends `go`. The agent begins only if that arrives within ten seconds by its clock, which also counts the time asleep.

- If the context ends, the agent cancels it as the local drive does.
- If the connection ends after `go`, the agent **finishes** the Format or Erase. Somebody wanted it, and a tape in the middle of it is of no use to anybody.
- The main program never repeats it. It treats an interrupted Erase as today: the job looks at the tape, and if that is not blank it asks again. An interrupted Format uses up the number of the tape, as today.

### The drive after a broken connection

The agent offers a drive to a new connection **only when nothing from an earlier one runs in it**. Until then, the drive is in its list as occupied, with the reason, and the source for the registry leaves it out. So the rest of the program knows only a drive that is gone and comes back, which every job can deal with already. Settings › Drives shows the reason, such as "The computer is connected. Its drive still finishes an erase."

## The spool

### What changes for a caller

`Volume.Sync` returns when everything is on the tape. The write job calls it every 10 to 14 GB on LTO-5, so a spool would be emptied each time and never hold 200 GB. The addition is an optional interface in package `tape`, as it would stand in the code:

```go
// Spooled is a Volume with a spool: a folder on a disk, next to the drive, in which files wait
// for the tape. Create, Write and Close fill it, as long as it has room, and the backend decides
// when the tape starts and writes meanwhile. Get it with As, because a Volume can be wrapped.
//
// Everything that Volume says holds for it too, so a caller that knows nothing of the spool gets
// a correct result. Sync waits until the spool is empty and the index is on the tape. So do
// Unmount, and before they begin, Open, Remove, Rename and SetLabel. A closed file is in List and
// Stat at once, but only Sync, or a Mark that is safe, says that it is on the tape.
//
// # Syncs in the background
//
// A caller that has much to write calls Mark where it would call Sync, and goes on. Once the tape
// has everything in front of the mark, with an index, Spool says that the mark is safe. So store
// what the files in front of a mark are before the call of Mark, and record them as written after
// the mark is safe, with the Position that Stat has then.
//
// # Errors that come late
//
// The three final errors can come long after the files were closed. Files in front of the last
// safe mark are on the tape, and no others may be counted.
//
// ErrNoSpace can come late, too, if the tape ends before the size that Usage promised. Then the
// backend drops the first file that did not fit and everything after it, writes the index, and
// every method that changes something returns ErrNoSpace, Sync only once. After that Sync, Stat
// finds the files that are on the tape, and no others. The error names no file, because the caller
// has long been at another one.
//
// # Files that are left
//
// What waits in the spool when the volume is lost, or after Stop and Leave, can stay there, up to
// the last mark. Begin writes it to the tape. That saves the way to the spool and nothing else: a
// backend may throw it away at any time, and nobody may count on it.
type Spooled interface {
	Volume

	// Begin prepares the spool. Call it right after a ReadWrite mount, before List. key stands for
	// one job and one tape, and is random. If the spool has files for this volume with the same
	// key, up to a mark, Begin writes them to the tape, syncs and returns then, which can take an
	// hour; List has them after that. It drops all other files in the spool.
	//
	// When the context ends, Begin returns its error after the file that is being written, and the
	// rest stays in the spool. Without a call of Begin, the first change drops everything that was
	// left, and the spool works without options.
	Begin(ctx context.Context, key string, o SpoolOptions) error

	// Mark asks for a Sync at this place and does not wait for it. The marks of a mount are 1, 2, 3
	// and so on. Without a change since the last one, it returns that again. It fails with ErrBusy
	// while a file is open, and with the error of the volume after a final one.
	Mark() (Mark, error)

	// Spool returns at once and works at any time, also while a file is open, while Sync runs and
	// after the volume is lost or unmounted. Safe never goes back and is never too high.
	Spool() SpoolState

	// Stop ends the writing after the file that the tape gets now, and syncs. It returns after that.
	// What has not reached the tape is no longer in List and stays in the spool, up to the last
	// mark. The volume can only be read and unmounted then. It is for a pause and for a cancelled
	// job, which do not wait for the whole spool.
	Stop() error

	// Leave gives the volume back without waiting. The backend goes on alone up to the last mark,
	// syncs and unmounts. It is for a program that has to end now. Unmount does nothing after it.
	Leave() error
}

// Mark is a place in the order of everything that was written since a mount. 0 is its beginning.
type Mark int64

// SpoolOptions say what is going to come.
type SpoolOptions struct {
	// Total is how many bytes the caller is going to write in this mount, or 0 if it does not
	// know. With it, the tape can start before the spool is full.
	Total int64
	// Everything lets the tape wait until a Sync or Unmount, or until the spool is full.
	Everything bool
}

// SpoolState is how far the tape is.
type SpoolState struct {
	Safe    Mark  // everything in front of it is on the tape
	Waiting int64 // bytes of complete files that the tape has not got yet
	Room    int64 // how large the spool can become
	Writing bool  // the tape runs, or syncs
	Stops   int   // how often the tape has waited for files since the mount
}

// As returns v, or the first volume that v wraps, as a T. A volume that wraps another one has the
// method Unwrap() Volume for it. It is for what only some backends can do: Spooled and Digester.
func As[T Volume](v Volume) (T, bool) {
	for {
		if t, ok := v.(T); ok {
			return t, true
		}
		w, ok := v.(interface{ Unwrap() Volume })
		if !ok {
			var none T
			return none, false
		}
		v = w.Unwrap()
	}
}

// Digester is a Volume that can read a tape without handing over what it reads, because the way
// from the drive to the caller is slow. Get it with As.
type Digester interface {
	Volume

	// Digest reads ranges in the given order, which should be that of the tape, and calls done for
	// each one. The data comes from the tape, as for Open, and the volume is busy until Digest
	// returns. An error of done ends it, and Digest returns it. So does a final error, and the end of
	// the context.
	Digest(ctx context.Context, ranges []Range, done func(Range, Digest) error) error
}

// Range is a part of a file. A Length of ToEnd means up to its end.
type Range struct {
	Path           string
	Offset, Length int64
	// Content asks for the bytes themselves, for up to 1 MiB, such as the headers in a pack.
	Content bool
}

// Digest is what came of one Range.
type Digest struct {
	Size    int64
	SHA256  [32]byte
	Content []byte
	// Err is as from Open and its reader, such as fs.ErrNotExist or ErrMedia. The next ranges may be
	// fine.
	Err error
}
```

It is an interface of its own and not new methods of `Volume`, so LTFS beside the program and the fake drive stay as they are. It was compiled against the code of 2026-12-20: nothing else has to change for it. Who calls `Sync` now:

| Caller | With a spool |
| --- | --- |
| `archiving`: `flush` while it writes | uses `Mark` if there is a spool, otherwise `Sync` as today |
| `archiving`: `flush` at the end, `takeOff` | unchanged: `Sync` waits for the spool |
| `relay`: `sync` (copies and rebuilt tapes) | correct without a change, but the network rests while the tape runs. It gets `Mark` with the write job |
| `relay`: `compare`; `ontape`: the folder `/_tapeshelf/` | unchanged |
| `drives`: `watched` | unchanged. It only notes which drive has written to a volume, which `Unmount` still tells it |

`watched`, `worktape.Mounted` and the `mounted` of `archiving` wrap a volume, and a type assertion does not see through them. Each gets the method `Unwrap`. `fullVolume` in `worktape` does not, because nothing can be written to such a tape, so its `Sync` is enough.

**What else was possible:** a new parameter for `Sync`, which every backend and caller would have to learn; a callback for each file that is safe, which comes on a goroutine that the write job does not have; or a spool that pretends that `Sync` is done, which would break the one promise on which everything rests.

### One buffer, not three

A drive on the NAS has a buffer of 2 GB in memory and, for slow sources, a ring in `/staging` (`internal/pipeline`). With a spool, both would only fill something that fills something. So for a `Spooled` volume the job sets `Options.Buffer` to 64 MB and `StageBelow` to 0. `pipeline.Write` then reads, hashes and sends, and knows nothing of the tape. What it measures about stops says nothing about the tape any more. The agent counts the stops, and `SpoolState.Stops` takes their place.

A copy or a rebuilt tape still collects its files in `/staging` first, because there they come from another tape. For the agent that folder is a source like any other.

The spool takes the rules of the ring, so they move from `pour.go` to where both can use them: collect until the spool is full or the rest comes in time, then write while more arrives; take turns if the disk cannot do both. The storage is another one, because the ring is a file without a name that is gone with the process, and gives room back as soon as it was read. The spool must do neither.

### How it works

- **On the disk:** `/spool/<serial number>/` has a journal, one JSON line for each step, and one file for each file that waits, in the pieces in which it arrived. The journal says for which volume and key the folder is, and has a number of its format. With another number, the folder is emptied.
- **Only complete files go to the tape**, in the order in which they came. So a source that changes while it is read costs no tape. A file larger than half of the spool is the exception: it passes through, its room is free as soon as the tape has it, and nothing of it is left after a broken connection.
- **The tape starts** when the spool is full, when the rest of `Total` will come in time (as in the ring), or when somebody waits: `Sync`, `Unmount`, `Open`, `Remove`, `Rename`, `SetLabel`. With `Everything` the second reason does not count. "Copy everything first, then write" is therefore the same code. If everything does not fit, the tape starts when the spool is full.
- **The index** is written at each mark. If files without an index take more than a third of the spool, the agent also writes one between two files, because only an index gives room back. That matters from LTO-7 on, where the marks of a tape are 60 GB apart or more.
- **Room is free again** when an index has the file. So the spool can always write again what the tape has lost.
- **A full tape** is noticed before it happens: `Usage.Free` leaves out what waits, and `Create` and `Write` return `ErrNoSpace` for a file that does not fit any more. `ErrNoSpace` comes late only if the tape is shorter than it has said.
- **The journal needs no `fsync` for safety.** If a power cut damages a file in the spool, its sums are wrong. Then it and everything after it are dropped, and the main program sends them again.

### The write job

1. After the ReadWrite mount, it calls `Begin` with a random key from its checkpoint, and then compares the tape with the catalog, as today.
2. At each interval, it stores what the files since the last mark are: name, size, time and SHA-256, for packs also every file in them. This is `announce` of today, but in a table with one row for each mark, because there can be 20 marks on the way. Only after that transaction it calls `Mark`.
3. After each file, it looks at `Spool`. For each mark that has become safe it takes the positions from `Stat`, and records the files in the transaction that also deletes the row.
4. At most 500,000 files may be announced and not recorded. Then the job waits for the tape. The checkpoint of today has a limit of 10,000.
5. At the end it calls `Sync` and records the rest. Then it unmounts, mounts again and reads everything back, as today. Only that makes a file count as archived.

The bar of the job shows what the tape has, and next to it how much waits in the spool. So the rule that a job stops after three failures "at the same place" also means what it says.

**After an interruption** there is one way for everything that can happen, and it is that of today: mount, `Begin`, then `adopt`. `Begin` puts what is left in the spool on the tape. `adopt` records the files that are on the tape and in a row, removes those that are in no row and still wait on the NAS, and deletes all rows. Everything else is sent again.

So the checksum of every file in front of a mark is stored before the tape can have the file for good, and once the connection is gone, the agent writes nothing after the last mark. One case is left, as today: a file after the last mark that the tape got before the interruption. Nobody knows its checksum, so `adopt` removes it and it is sent again. That is at most one interval, and only if the spool was almost empty. **What else was possible:** a receipt with the checksum that the agent keeps until the main program has confirmed it. That would put a part of the catalog on a second computer, and would not know what is in a pack.

**`ErrNoSpace`**, when it comes late: the job calls `Sync`, asks `Stat` for each file that waits, and records those that are there. The first one that is missing is the one that did not fit, and its item goes to the next tape as in `full`. **`ErrMedia`:** the job records up to `Safe`; `broken` deals with the rest as today.

**A pause** stores the row, calls `Mark` and `Stop`, records what the tape has, and unmounts. The spool keeps the rest, and the job keeps the rows, for `Begin` and `adopt` when it goes on. **A cancelled job** does the same without `Mark` and deletes its rows. The next job has another key, so its `Begin` drops what is left. **When tapeshelf itself stops,** the job stores the row, calls `Mark` and `Leave`, and the agent goes on alone. **After every other error** the job calls `Stop`, because otherwise the `Unmount` after it would wait for the whole spool.

## When something breaks

"Sent again" always means from the NAS, which still has every file that does not count as archived.

| What happens | The main program | The agent | Sent again |
| --- | --- | --- | --- |
| The connection breaks while a file is sent | sees `ErrDriveGone` at once, or after 30 seconds if nothing answers. The job waits for the drive | drops that file and what came after the last mark. If the tape was running, it writes up to the last mark, syncs and unmounts. If it had not started, the spool waits. When a new connection comes first, it only finishes the file in hand, syncs and unmounts | from the last mark on |
| The main program is killed, or the NAS loses power | at its start: mount, `Begin`, `adopt`. After a power cut of the NAS it asks first, as today | the same | from the last mark on |
| It is killed after it stored a row and before the mark | finds the row. Its files are on the tape or not, and `adopt` looks | has no mark, so it drops what is not on the tape | what is not on the tape |
| It is killed after a mark is safe and before that is recorded | records these files in `adopt`, with the stored checksums | nothing to do | nothing |
| The agent is killed while files arrive | a drive that is gone | at its start: it unmounts what is left of LTFS, and reads the journal. It touches the tape only when the main program mounts it and calls `Begin` | what came after the last mark |
| The agent is killed, or its computer loses power, while the tape is written | the same. Because the list of the drives has another start of the computer, it asks like after a power cut of the NAS, if a tape was mounted for writing | the same. The tape is as at its last index or later. `Begin` skips what it has, and writes the rest | what came after the last mark |
| The network is slow | `Write` takes longer | the tape goes on until the spool is empty, and then waits until it is full again | nothing |
| The network or the peer hangs | both notice within 30 seconds; then as for a broken connection | the same | as there |
| The computer of the agent sleeps | a drive that is gone after 30 seconds | at waking, the connection is dead. Late requests find no one who answers `ready`. Whether the drive and LTFS survive it is not known; if not, the volume is lost as after a power cut | from the last mark on |
| The computer is switched off properly | a drive that is gone | finishes the file in hand, syncs, unmounts, keeps the spool. Docker must give it 10 minutes for that, as for tapeshelf today. A file that needs more than five of them is aborted, and the tape gets it from the spool later | from the last mark on |
| The spool is full | `Write` waits | reads nothing until an index has made room. Other calls work | nothing |
| Another program fills the disk of the spool | `Write` waits | goes on with less room. If nothing waits any more and there is still no room for a file, the volume is lost with `ErrDriveGone` and a message about the disk. The job tries three times, and then stops with that message | the file |
| The disk of the spool loses a file | `ErrDriveGone` with the reason | the sum is wrong: it aborts the file on the tape, drops it and everything after it, and syncs | these files |
| The tape ends early | a late `ErrNoSpace`; see above | drops what did not fit, syncs | these files, to the next tape |
| The tape or the drive fails | a late `ErrMedia`; see above | drops the spool | everything after `Safe`, to the next tape |
| Break before `go` of an Erase or Format | asks again | does nothing | — |
| Break after `go` | a drive that is gone, and then the job looks at the tape. It never repeats it by itself | finishes it, then offers the drive | — |
| Break during a check or a restore | the job goes on after the last stored place | ends the reading, unmounts | — |

## Reading a tape back

After writing, and at each check, the whole tape is read and compared. Over a network of 1 Gbit/s that would slow down every drive from LTO-5 on, and keep the network busy for hours. So the agent reads and hashes, and only the hashes travel. `Digester` above is the interface, and it is optional too.

- `pipeline.Verify`, and `pipeline.Read` without a writer, ask for whole files. They compare the hashes themselves, with those of the catalog.
- `pack.Read` without a writer asks for the content of each file in the pack, and for the bytes of the headers in front of it (`Range.Content`), which it checks as today. If the tape cannot be read at a place, it ends the call and goes on behind it, as today.
- The agent does not get the expected hashes. It cannot say "correct" by mistake because it has them, and it stays without a catalog.
- The proof is the same as today: unmount, mount again, and everything comes from the tape. The spool is empty then, because `Unmount` has emptied it, and `Open` and `Digest` never read from it.
- A volume without `Digester` is read as today. Restores always travel, because the files have to come to the NAS.

**What else was possible:** to send the list of expected hashes and get back what is wrong. It saves nothing worth having: a hash is 32 bytes for a file or a pack of many megabytes.

## Two drives

Nothing here assumes that there is one drive. An agent can offer several, each with its own spool of the configured size and its own mounts, over the one connection. A function in `internal/tape/drives` joins the source for the drives of the NAS with that of the agents; if one of them cannot say anything, it repeats its last answer, so the drives of the other one stay. Which drive gets which job is decided by `internal/job` without asking where the drive is. Two jobs at once share the network.

A copy from one drive to another always goes through the NAS, also if both drives belong to one agent.

## Configuration

The agent has no database and no web page. It needs a few variables. The first four are new, and their names begin with `TAPESHELF_` like all others; the table leaves that out, because a test refuses names in the documents that the program does not know yet.

| Variable | Default | Meaning |
| --- | --- | --- |
| `AGENT_SERVER` | none | the address of tapeshelf, such as `https://tapes.example.org` |
| `AGENT_TOKEN_FILE` | none | a file with the token |
| `AGENT_SPOOL_DIR` | `/spool` | the folder for the spool |
| `AGENT_SPOOL_GB` | `200` | how large it can become, for each drive. 1 GB of the disk always stays free |
| `TAPESHELF_DRIVE_DEVICE` | `auto` | as for tapeshelf |

The size belongs to the computer with the disk, so only the agent has it. Whether the tape waits for everything is a setting of the main program, because it belongs to the jobs: "as soon as it can run without stopping", which is the default, or "when everything is there". A folder for the spool that is missing or too small does not switch off the drive: the volumes are then without a spool, and the job uses the buffers of the NAS.

## What the prototype has shown

A throwaway program, on 2026-12-20, with Go 1.26.8 on an ARM Mac and nginx 1.29 in a container:

| Tried | Seen |
| --- | --- |
| HTTP/2 with turned roles after an upgrade, only with the standard library | works, directly and through nginx |
| nginx with the configuration of `docs/install.md` | the request arrives without `Upgrade`, and is refused with `426` |
| A file of 4 GB in one request | 830 MB/s through nginx and 1,600 MB/s without it, both ends in one container of a busy computer. With `proxy_buffer_size 64k` nginx was as fast as without it |
| Status calls while the file was sent | at most 3 ms in the container, and 74 ms through the virtual network of Docker on the Mac |
| An answer before the end of the body, as for `ErrNoSpace` | arrives after 37 ms, and the rest of the file is not sent |
| A file that nobody reads, next to another call with 100 kB | with a window for one stream as large as that of the connection, the call hung. With 1 MiB of 4 MiB it took 3 ms |
| Cancelling a call | the handler saw it at once, and the connection went on |
| A call that is silent for 80 seconds, through nginx with its limit of 60 seconds | the pings kept the connection open |
| The agent stopped with `SIGSTOP` | noticed after the two time limits, 10 seconds in this test. Every later call failed at once |
| The main program killed during an Erase | the handler could tell the end of the connection from a cancellation |
| An Erase that arrived while the agent was stopped, and was given up meanwhile | `go` came 12 seconds after `ready`, or never, and nothing was erased |

Not tried: two computers, a real network, the processor of a NAS, and sleep. Nothing of the spool was built.

## Assumptions

Only a real drive or the real computers can confirm these. Each is in the notes of the issue that measures it.

| Assumption | If it is wrong | Issue |
| --- | --- | --- |
| A sync takes about a minute or less | marks must be further apart, and the spool holds more without an index. The rule "a third of the spool" changes, the interface does not | `tapeshelf-ebk.7` |
| Mount and unmount take a few minutes together, also on a tape that is nearly full | a short break of the network is expensive. Then the agent should keep the tape mounted for a new connection | `tapeshelf-ebk.5` |
| The tape runs without stopping as long as the next file is in the spool | between small files the tape stops, and the agent needs more than one file in memory ahead | `tapeshelf-ebk.6` |
| LTO-5 takes 47 to 140 MB/s, and the disk of the spool can write 110 and read 140 MB/s at once | otherwise the spool takes turns, and a tape takes about twice as long | `tapeshelf-ebk.6` |
| 1 Gbit/s brings about 110 MB/s, also with the processor of the NAS | the tape stops more often. With 200 GB and 110 against 140 MB/s it runs for about 870 GB | `tapeshelf-cqg.7` |
| `Usage.Free` is right to about 0.5 % | `ErrNoSpace` comes late more often, which costs the way over the network and nothing else | `tapeshelf-ebk.8` |
| After a power cut of only the drive's computer, the tape is as after one of everything | the question after a power cut and the repair need another text | `tapeshelf-ebk.7` |
| The drive or LTFS does not survive sleep | if it does, nothing changes. If LTFS hangs instead of failing, the agent must notice sleep and unmount by force | `tapeshelf-ebk.5` |
| LTFS through its mount stays the way to write | nothing: the design is above `tape.Volume` | `tapeshelf-ebk.9` |

## What is built where

| Issue | What |
| --- | --- |
| `tapeshelf-63w.2` | `Spooled` and `As` in package `tape`, and `internal/tape/spool`: a drive around any other drive that gives its volumes a spool |
| `tapeshelf-63w.5` | the write job, copies and rebuilt tapes use `Mark`, `Begin`, `Stop` and `Leave` |
| `tapeshelf-63w.3` | `internal/tape/remote`: both halves of the protocol over a connection, with `tapetest` |
| `tapeshelf-63w.6` | the command `drive-agent`, the route, the scope, the source for the registry, configuration, and the tests with two processes |
| `tapeshelf-63w.7` | `Digester`: comparing a tape on the side of the agent |
| `tapeshelf-63w.4` | Settings › Drives, the messages about waiting jobs, and `docs/install.md` |

Not planned: Windows on the computer with the drive, switching it on over the network, and a transport for more than one main program. Several computers with drives are not forbidden by anything here, but nobody tests that.
