# A tape drive in another computer

tapeshelf runs all day on the NAS, and the tape drive is in another computer, which is on only for backups. That computer runs `tapeshelf drive-agent`, called the agent here. For the main program on the NAS, the agent is a tape drive: one more implementation of `tape.Drive` and `tape.Volume`. The catalog, the plan and the queue stay in the main program. The agent knows drives, tapes and files, and nothing about collections.

This is the design, for whoever works on it. **All of it is built**: the command `drive-agent`, the spool in `internal/tape/spool`, the protocol in `internal/tape/remote` with the check of a tape, the jobs that use a spool, and the pages. "Assumptions" says what only a real drive can confirm. The epic is `tapeshelf-63w`, and "What is built where" at the end says which issue has which part. To connect a computer, follow [Install](install.md#a-drive-in-another-computer).

## The decisions

| Question | Answer |
| --- | --- |
| Who connects | The agent, to the address of tapeshelf, also through the reverse proxy. It needs no fixed address and no open port |
| Transport | One connection. It begins as HTTP/1.1 with `Upgrade`, and is HTTP/2 after that, with the roles turned round: the main program sends the requests, the agent answers. Only Go's standard library |
| Trust | A token with the scope `drive`, which can do nothing else |
| Versions | One number for the protocol. If it differs, the agent is refused, with a message on both sides |
| Where files wait | In a folder on the disk of the agent, the spool. `/staging` and the large buffer in the memory of the NAS are not used for such a drive |
| Who starts the tape | The agent alone. By default as soon as it can run without stopping; the other choice is "when everything is there" |
| How fast the disk, the network and the drive are | Nobody knows in advance. Every home has others, so the spool measures them, decides with the numbers, and reports them |
| What says that a file is on the tape | An index that LTFS has written, as today. The agent reports it up to a mark |
| Who keeps the checksums | The main program, in its database, before the agent may keep a file beyond the end of the connection |
| After a broken connection | The main program sees a drive that is gone. The agent finishes what is safe to finish, and offers the drive again when nothing runs in it |
| Erase and Format | Both sides must agree within ten seconds before they begin. Nobody sends them twice |
| Switching the computer off | Only if a variable of the agent allows it, and only if the agent itself finds that it is safe. The agent leaves a request in a folder, and systemd on the computer does it |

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
- On the side of the agent, the window of one stream must be smaller than that of the connection: 1 MiB, and just below 4 MiB. With equal ones, a file for which the spool has no room blocks every other call that has a body. The main program leaves the window of the connection as Go has it, because it reads every stream to its end.
- So at most 1 MiB is on the way for one file. That is 1 MiB for each round trip: 1,000 MB/s at 1 ms, and 50 MB/s at 20 ms, as between two homes.
- A ping waits behind what was sent before it. A connection that cannot bring 1 MiB in 15 seconds, so less than about 70 kB/s, therefore counts as one that hangs.
- The deadlines of the HTTP server must be taken off the connection after `Hijack`. `Server.Shutdown` does not close it, so the main program does.

**The reverse proxy.** Requests with `Bearer ts_` pass without sign-in already (`docs/install.md`). Traefik and Caddy pass on an upgrade by themselves. nginx needs `proxy_set_header Upgrade $http_upgrade`, `proxy_set_header Connection $connection_upgrade` and a `map` for the second one. Without them the main program gets a request without `Upgrade`. It answers `426`, and both the log of the agent and the page Drives say what is missing in the proxy.

**TLS** is that of the proxy. The agent checks the certificate, and there is no option to switch that off; the certificate of a home CA goes into a folder named by `SSL_CERT_DIR`, as for tapeshelf (`docs/install.md`). The address may also be `http://` for a home network without a proxy. Then the agent logs a warning at each start, because everybody in that network can read the token and the files. It also says so in its list of drives, and the page Drives shows the same warning on its card. Only the agent can know: TLS can end at a proxy in front of tapeshelf, so the main program cannot tell from the request.

**It belongs to the process.** The connection is kept outside of the rounds of `server.Run`, so it survives a recovery, and it is there during the setup, which needs a drive.

**Connecting again.** The agent tries again after 5 seconds, then more and more seldom, up to once a minute. A refusal because of the token, the version or the proxy is logged once and not every minute. After somebody has accepted the computer (see "A computer that knocks"), it can take a minute until it is there. The page says so; a shorter time would make every computer that is refused knock more often.

### Versions

`Upgrade: tapeshelf-drive/1` has the number of the protocol. Each program knows exactly one. With another number the main program answers `426` with its own one and the versions of both programs, the agent logs that, and the page Drives says which of the two is older.

The versions of the programs may differ as long as this number is the same. It goes up when a change would make an older peer do something wrong. Additions do not need it: a field in JSON that a side does not know is ignored, and an unknown path is a `404`, which the main program treats like a volume without that ability. Supporting two numbers at once is not worth it, because both programs come from the same image and the same owner.

### Trust

- **The scope `drive`** stands beside `read ⊂ queue ⊂ manage ⊂ admin`, not in that row: no other scope includes it, and it includes none. Only the route above asks for it. A token with `drive` has no other scope.
- **One connection for a token.** If another one arrives with the same token, the main program asks the old connection for its drives once more. If that is answered within five seconds, the new one gets `409` and the page names both addresses. If not, the old one is closed and the new one counts, so an agent that has lost its network does not wait for a time limit.
- **One connection for a drive.** A drive is its serial number. If an agent offers one that another connection or the NAS itself has already, that one is left out of its list, and the page Drives says so. The other drives of that agent work.
- **Roles** are as for every drive. The first and only one of an instance gets the jobs by itself, because somebody with the scope `admin` has made the token for it. Every other one is `new` and gets nothing until a person adopts it.
- **Revoking the token** closes the connection at the next look, as for the event streams. A job on the drive waits then.

**What somebody with a stolen token can do:** pretend to be a drive while the real agent is off. With the serial number of the real drive, which is no secret, that drive has its role. It then gets the files of every job that runs on it, can say that they were written and read back correctly, and can send wrong content for a restore, which the checksums show. So a token of the agent is worth as much as the files themselves. It is not enough to read the catalog or any page, start or change a job, see the files that no job sends, or erase a real tape. Against it: TLS, the token in a file that only the agent can read, the address and the time of the connection on the page Drives, and a check of a tape with the real drive, which finds a tape that was never written. A signature for each connection would protect no better, because its key would be in the same place.

### A computer that knocks

Tokens are on no tape and in no backup, on purpose. So after the catalog was lost, the computer with the drive goes on to ask for a connection with a token that nobody knows any more, and the tape that would bring the catalog back is in its drive. A person who recognises the computer accepts it with one click, on the first page of the setup, on the page Drives or on the page Recovery. The token that it has then counts here, only for the scope `drive`. The way with a new token stays.

- **Only the hash is kept**, the same SHA-256 that the table `tokens` has. The secret is gone when the check of the token ends. `access.TokenHash` does not print itself, and neither does the error of an unknown token, so neither of them gets into a log or an answer.
- **How a person recognises the computer.** The page shows a code such as `K7QF-3MXA-P2TD`, the address, and the time of the first and the last try. The code is the only thing that nobody else can have: it is 60 bits of a hash of the hash, so it says nothing about the token, and nobody can look for another token with the same code in a useful time. The agent writes it into its log when it starts, and the refusal, which the agent logs too, has it as well. So the log of an agent from before the code has it in the text of the refusal. In case it has no code all the same, the page says what to compare then: the address, and the time of the first try.
- **The address** is that of the connection. If that is the trusted proxy, the page has the last entry of `X-Forwarded-For`, and says that the proxy says so. This header still counts for nothing in the question who may do what. nginx passes on what the other side has sent unless it is told to write the header; `docs/install.md`, "3. Let the upgrade through the proxy", has the line.
- **What the computer says about itself is a claim**, and the page says so: its name in the header `Tapeshelf-Computer`, and its program in `User-Agent`. Both are cut to 64 printable characters. An older agent sends no name. tapeshelf does not ask for the drives before the computer is accepted: that would need the connection which the refusal keeps from being made.
- **Nothing is accepted by itself.** The button needs what making a token needs: the sign-in, or a token with the scope `admin` for `POST /drive-agents/knocking/{id}/accept`. Requests from other websites are refused as for every other button.
- **What was shown is what is accepted.** The button has the id of this knock. If the same token comes from another address, with another name or with another program, the id is a new one, and the old one is refused with a sentence, together with what is there now. If the address has changed, the page also says that somebody may have a copy of the token.
- **A flood** finds little. Only a text of the exact form of a token counts, `ts_` and 26 characters. The list is in memory: at most 8 computers, and 3 from one address, where a `/64` of IPv6 is one address. A computer that goes on to knock has one line, which goes five minutes after its last try. When the list is full, a new one is left out, and an old one never goes for it, so the line that somebody is looking at stays. What is left out is logged at most once a minute, and so is each computer that has a line, however often it knocks, and a request with no token or a wrong one. Somebody can fill the list from many addresses and keep a computer out of it; then a new token still helps, and the refusal says so.
- **A token that was revoked here** is no unknown one. The table `revoked_tokens` keeps its hash, its name and when it was revoked. The page says that and offers to make a new token; it cannot be accepted, and the code that accepts looks into this table once more, in the same transaction.
- **A token that is here with another scope** is refused with `403` as before, and is not offered. It would connect a drive with a token that somebody has made for scripts.
- **A recovery** puts another catalog in the place of this one. The tokens are carried over, and with them the accepted ones and the list of the revoked ones. The connection stays.

**What this does not see:** `revoked_tokens` is not in the copies of the catalog, because the names of tokens are nobody's business. So after the catalog was lost, a token that was revoked before looks like an unknown one. The same goes for one that was revoked by a version before this table. The person who accepts has to know that the computer is one of theirs, and the page says what is at stake: the files that jobs write.

## The drive and its volume over the network

In package `internal/tape/remote`, `Connection` turns calls into requests for the main program, and `Agent` turns requests into calls. Both get a `net.Conn`. Every request is a `POST`, because none may be repeated or kept by anybody. `{d}` is the number of a drive, `{v}` that of a mount and `{c}` that of a call. None is ever used twice while the agent runs, so a late call cannot reach another mount, or a drive that was attached since.

| Method | Request | Remarks |
| --- | --- | --- |
| the drives | `/drives` | stays open. Each change sends the whole list, with `DriveInfo`, the size of the spool or why there is none, and what still runs from an earlier connection. Also the name and version of the agent, its LTFS, the id of the start of its computer, and whether its address of tapeshelf is `http` or `https`. An older main program ignores that field, and an older agent leaves it empty, so the protocol keeps its number |
| `Info` | none | from that list |
| `Status`, `Load`, `Eject` | `/drives/{d}/status`, `…/load`, `…/eject` | `Status` also while a volume is mounted: once a minute, for the temperature and the TapeAlert flags. An older agent answers with those of the time before the mount and without a temperature, and an older main program ignores it, so the protocol keeps its number |
| `Format`, `Erase` | `/drives/{d}/format`, `…/erase` | with the agreement below |
| `Mount` | `/drives/{d}/mount` | stays open as long as the volume is mounted, so neither side can have a volume that the other one has given up. First `{v}`, `VolumeInfo` and whether there is a spool; then every file; then positions, usage and the state of the spool whenever they change |
| `Info`, `Usage`, `List`, `Stat`, `Spool` | none | from the answer to `Mount`. They have no context and are called often, so they must not wait for a network |
| `Create`, `Write`, `Close` | `/volumes/{v}/create` | one request for a file. The answer comes after `Close` |
| `Open` | `/volumes/{v}/open` | with offset and length |
| `Remove`, `Rename`, `SetLabel`, `Sync`, `Unmount` | `/volumes/{v}/…` | |
| `Begin`, `Mark`, `Drain`, `Stop`, `Leave` | `/volumes/{v}/…` | see "The spool" |
| `Done` | none | the end of the answer to `Mount` |
| the end of a context, `Abort` | `/calls/{c}/cancel` | see "Cancellation" |
| | `/calls/{c}/go` | see "Erase and Format" |
| | `/ping` | asks whether the other side answers |
| | `/poweroff` | with the agreement below; see "Switching the computer off" |
| `Digest` | `/volumes/{v}/digest` | all ranges first, then one answer for each. See "Reading a tape back" |

- **Frames.** Requests and answers consist of frames: a letter for the kind, the length, a CRC-32C, and then JSON or up to 1 MiB of a file. A frame of its own completes a file, so one that was cut off never looks complete. The last frame of an answer says that it is the last one; without it, the call has failed. The agent checks the sum when a piece arrives. The spool stores its own pieces with a sum of its own, and checks that when the tape gets them, so that it needs nothing but `Write`. What happens in between, in the memory of the agent, only reading the tape back shows.
- **What the main program knows of the volume** comes in numbered changes. The answer to every call has the number of the last change that the call has made, and the main program returns from the call when that change is here. So a file that was closed is in `List`, and `Stat` has the positions of all files in front of a mark that is safe. LTFS cannot say how much room there is while it writes an index, so between two answers the agent subtracts the bytes that came.
- **One file at a time.** The main program's side answers `ErrBusy` by itself, as any volume does.
- **Cancellation.** When a context ends, the main program sends `cancel` and waits for the answer to the call. The agent ends the context of the local call, and what that does is what the local drive does. Only a question that changes nothing, such as `Status`, ends without waiting. **What else was possible:** to reset the stream. Then nobody knows when the call has ended, and the next one finds the drive busy. And a word at the end of the content, for `Abort`, does not arrive while the spool has no room for what is in front of it. A method without a context ends only with its answer or with the connection.
- **Errors** are a list of codes and a message. There is a code for each error of package `tape`, and for `fs.ErrExist`, `fs.ErrNotExist`, `context.Canceled`, `context.DeadlineExceeded` and `io.ErrUnexpectedEOF`, so `errors.Is` gives the same answer as beside the drive, also for an error that is two of them. A test reads the source of package `tape` and finds each one without a code. Every other error keeps its message, for the log.
- **Limits.** Each side trusts the other one to want nothing bad, and not to be without mistakes. A frame has at most 1 MiB, the arguments of a call 64 KiB, an error 4,000 bytes; there are at most 100 calls at once, 64 drives, and 10 million files on a volume, because the main program has them in memory. A `Digest` has at most 100,000 ranges and 8 MiB for them; the main program makes several calls if there are more. What breaks a limit or has a wrong sum ends the connection, because then nobody knows what the other side believes.
- **The end of the connection** ends every call with `ErrDriveGone`, and so does every later call to that volume. A new connection brings a new drive value for the registry, and no volume survives it. The agent cancels what runs. A `Sync` or `Unmount` cannot be cancelled, so it ends first, also if the whole spool has to go to the tape. Only when the agent itself stops does it have no more than five minutes; see "When something breaks".

### Erase and Format

A request can arrive late: the computer was asleep, and wakes up an hour after the main program has given up and somebody has decided otherwise. So both methods take three steps. The agent answers `ready`. The main program, if it still wants it, sends `go`. The agent begins only if that arrives within ten seconds by both of its clocks: the steady one, which nobody can set, and the one on the wall, which also counts the time asleep. Otherwise the call fails with `ErrDriveGone`, and nothing has changed on the tape.

- If the context ends, the agent cancels it as the local drive does.
- If the connection ends after `go`, the agent **finishes** the Format or Erase. Somebody wanted it, and a tape in the middle of it is of no use to anybody.
- The main program never repeats it. It treats an interrupted Erase as today: the job looks at the tape, and if that is not blank it asks again. An interrupted Format uses up the number of the tape, as today.

### Switching the computer off

`internal/tape/remote/poweroff.go` has the side of the agent. The computer is on only for backups, so somebody has to switch it off after them, and that can be tapeshelf. Switching it on over the network is another thing, and not planned.

**Who allows it.** Only `TAPESHELF_AGENT_POWEROFF_DIR`, a variable of the agent. The main program learns in the list of the drives whether it is set (`Computer.Power`), and has no way to set it. An agent without the variable, or from before it, sends no such field, and the main program then never asks. An older main program ignores the field. So the protocol keeps its number.

**The container has no power over its computer**, and gets none: no capability, no D-Bus, no socket of Docker. The agent writes the file `request` into the folder, in one step with a rename. On the computer, `systemd/tapeshelf-poweroff.path` watches for it and starts `tapeshelf-poweroff.service`, which runs `systemctl poweroff`. Four things keep an old request from switching the computer off at its next start:

- the path unit uses `PathChanged`, which does not look at what is there already when it starts;
- the service deletes the request before it does anything, and stops if it cannot;
- it leaves a request alone that is older than five minutes;
- the agent takes back a request that nobody has taken: after five minutes, at its end, and at its next start.

Nothing reads the request, so its text can do nothing. A folder that is missing or cannot be written is an error in the log of the agent, and `Computer.Power.Broken` for the main program. The agent never makes the folder, because nobody would look into one that is only in the container.

**The agent decides whether it is safe**, whatever the main program says. It refuses, with the reason as a sentence, while

- any call uses a drive, also one of an earlier connection: a tape is loaded, ejected, mounted, formatted or erased, or something is written into its chip. A mounted tape is one for a job, a check, a restore and a test alike;
- a drive says that a tape moves in it, that it cleans itself or that it measures a new tape, or does not say what it does;
- the journal of a spool has files that no index on a tape has, whichever job they are from. They would survive, but only the next job writes them or drops them.

A tape that is in the drive and not mounted is no reason. Because a call takes time to find all of that out, what wants to use a drive meanwhile waits for the decision. After a yes, nothing begins any more: every drive is in the list with the work `poweroff`, so the main program sees drives that are gone, and jobs wait for them.

**When it is asked** is up to the main program: a person presses the button, or `internal/tape/switchoff` finds that nothing has needed the computer for the time of the setting; its package comment has the rules. `remote.Hub` remembers in `HubState.Off` that a computer went because it was asked to, so the pages and the messages do not call it lost. That is not stored: after a restart of tapeshelf, such a computer is only not connected.

**Late requests.** `/poweroff` takes the three steps of an Erase. So a request that was on the way while the computer slept does not switch it off when somebody has just woken it.

**If the computer is still on after five minutes**, the agent takes the request back, offers its drives again, and says why in `Computer.Power.Failed`: nobody has taken the request, so the path unit is missing or watches another folder; or the computer has taken it and did not go off, and then its journal has the reason.

**What else was possible:** the socket of D-Bus or of Docker in the container, which is power over the whole computer; a fixed command over `ssh`, which needs a key in the container and a server on the computer; `--pid=host` with a signal to systemd, which needs more rights than the drive does.

### The drive after a broken connection

The agent offers a drive to a new connection **only when nothing from an earlier one runs in it**. Until then, the drive is in its list as occupied, with the reason, and the source for the registry leaves it out. So the rest of the program knows only a drive that is gone and comes back, which every job can deal with already. The page Drives shows the reason, such as "The computer is connected. Its drive still finishes an erase.", and changes with each list that the agent sends, so at once when the drive is done.

## The spool

### What changes for a caller

`Volume.Sync` returns when everything is on the tape. The write job calls it every 10 to 14 GB on LTO-5, so a spool would be emptied each time and never hold 200 GB. The addition is an optional interface, `Spooled` in `internal/tape/spooled.go`. Its comments are the contract, and this is the short form:

| Method | What it is for |
| --- | --- |
| `Begin` | after the mount: writes what an earlier mount has left for the same job and the same tape, and says how much is going to come |
| `Mark` | asks for a `Sync` at this place, and does not wait for it |
| `Spool` | how far the tape is (`Safe` is the last mark that is on the tape with an index), how much waits, and what was measured |
| `Drain` | is `Sync` for a caller that has to look at something else meanwhile: when its context ends, the call ends at once, and the tape goes on |
| `Stop` | ends after the file that the tape gets now, or after a part of it when its context ends. The rest stays in the spool. After `Leave`, it does the same with what the backend does alone, and waits for the unmount |
| `Leave` | does not wait at all. A tape that runs goes on up to the last mark; one that has not started does not start. Then the backend unmounts |
| `Done` | is closed when the tape is unmounted, also some time after `Leave` |

`tape.As` finds it behind the types that wrap a volume. `Digester` in `internal/tape/digester.go` is a second interface of that kind, for "Reading a tape back":

| Method | What it is for |
| --- | --- |
| `Digest` | reads ranges of files in the given order, and says the size and the SHA-256 of each, or its bytes if it is short and somebody wants them. The data comes from the tape, as with `Open`, and the volume is busy meanwhile |

They are interfaces of their own and not new methods of `Volume`, so LTFS beside the program and the fake drive stay as they are. Who calls `Sync` without a spool:

| Caller | With a spool |
| --- | --- |
| `archiving` and `relay`, while they write | call `Mark`, and go on |
| `archiving` and `relay`, at the end | call `Drain` each second, and record what has become safe. So a pause or the end of the program never waits for the whole spool |
| `archiving`: `takeOff` | unchanged. `Drain` has emptied the spool before it |
| `relay`: `compare`; `ontape`: the folder `/_tapeshelf/` | unchanged |
| `drives`: `watched` | unchanged. It only notes which drive has written to a volume, which `Unmount` still tells it |

`watched`, `worktape.Mounted` and the `mounted` of `archiving` wrap a volume, and a type assertion does not see through them. Each has the method `Unwrap` for `tape.As`. `fullVolume` in `worktape` does not, because nothing can be written to such a tape, so its `Sync` is enough.

**What else was possible:** a new parameter for `Sync`, which every backend and caller would have to learn; a callback for each file that is safe, which comes on a goroutine that the write job does not have; or a spool that pretends that `Sync` is done, which would break the one promise on which everything rests.

### One buffer, not three

A drive on the NAS has a buffer of 2 GB in memory and, for slow sources, a ring in `/staging` (`internal/pipeline`). With a spool, both would only fill something that fills something. So for a `Spooled` volume the job sets `Options.Buffer` to 64 MB and `StageBelow` to 0. `pipeline.Write` then reads, hashes and sends, and knows nothing of the tape. What it measures about stops says nothing about the tape any more. The agent counts the stops, and `SpoolState.Stops` takes their place.

A copy or a rebuilt tape still collects its files in `/staging` first, because there they come from another tape. For the agent that folder is a source like any other.

The spool takes the rules of the ring, in `internal/pipeline/rules.go`: collect until the spool is full or the rest comes in time, then write while more arrives; take turns if the disk cannot do both; and what counts as a stop of the tape. The storage is another one, because the ring is a file without a name that is gone with the process, and gives room back as soon as it was read. The spool must do neither.

### How it works

- **On the disk:** `/spool/drive-<serial number>/` has a journal, one JSON line for each step, and the files that wait, in parts of about a thirtieth of the spool. A part has the pieces in which the file arrived, each with a sum. The names of the parts are numbers, so it does not matter what the disk thinks of a name on the tape. The journal says for which volume and key the folder is, and has the number of its format. If one of them differs, the folder is emptied.
- **Only complete files go to the tape**, in the order in which they came. So a source that changes while it is read costs no tape. A file for which the spool has no room is the exception, if nothing else waits that could make some: it passes through, its room is free as soon as the tape has it, and nothing of it is left after a broken connection. **What else was possible:** to let every file through that is larger than half of the spool. That is one more rule, and it gives up the safety of a file that fits.
- **The tape starts** when the spool is full, when the rest of `Total` will come in time (as in the ring), or when somebody waits: `Sync`, `Unmount`, `Open`, `Remove`, `Rename`, `SetLabel`. With `Everything` the second reason does not count. "Copy everything first, then write" is therefore the same code. If everything does not fit, the tape starts when the spool is full. The guess "in time" needs a minute of files. It is careful by a quarter, and by the largest file so far, because the tape can start with a file only when all of it has come.
- **The tape runs** until the spool is empty. Then it waits until one of these reasons comes again, except for the guess, which is used once for a mount.
- **The index** is written at each mark, and when the spool is empty, because the tape stops then anyway. If files without an index take more than a third of the spool, the spool also writes one between two files, because only an index gives room back. That matters from LTO-7 on, where the marks of a tape are 60 GB apart or more. At most 100,000 files wait, as in the ring, and a third of that asks for an index too.
- **Room is free again** when an index has the file. So the spool can always write again what the tape has lost.
- **Removing and renaming** wait for the spool and note it in the journal first. From then on, a name does not say any more whether the tape has a file already. So if the next index does not come, `Begin` has nothing to write, and the files come from the NAS again. What the tape has after `Begin` is always what was asked for up to some moment, and never a mixture.
- **A full tape** is noticed before it happens: `Usage.Free` leaves out what waits, and `Create` and `Write` return `ErrNoSpace` for a file that does not fit any more. `ErrNoSpace` comes late only if the tape is shorter than it has said.
- **The journal needs no `fsync` for safety.** If a power cut damages a file in the spool, its sums are wrong. Then it and everything after it are dropped, and the main program sends them again.
- **A drive that goes** while the tape rests is noticed at the next call that changes something, because each asks the volume behind. Nothing asks it while nobody calls.
- **A name that only the backend refuses,** which no check in front of it knows, ends the mount with `ErrDriveGone` and the name, because the caller has long been at another file.

### What is measured

`Spool` reports it, for Settings and the page of the job, which can then advise:

| Number | Meaning | What to say |
| --- | --- | --- |
| `Stops`, `Idle` | how often and how long the tape has waited for files since the mount | nothing, if there are few |
| `Starts` | how much waits when the tape starts, by the reasons above. It moves with the speed of the files. It is 0 while the tape runs, and while nobody can say: when nobody has said how much comes, and in the first minute if the guess is allowed | the mark on the bar of the job, and about when the tape starts. An older agent does not send it; then the page shows what waits, and says that the start is not known. The spool does not know how large the file is that arrives, so the main program moves the mark to its end |
| `Speed.Source` | how fast files came while the tape rested | if it is below `Fastest`, the tape has to stop now and then. A larger spool means fewer stops |
| `Speed.Both`, `Turns` | how fast the disk was read while files arrived, and whether that was less than `Slowest` | the spool works in turns then, and a tape takes longer. A faster disk, or one that nothing else uses, would help |
| `Speed.Alone` | how fast the disk was read with nothing else to do | if it is below `Slowest`, the tape stops all the time, and this disk is not good for a spool |
| `Speed.Slowest`, `Fastest` | between what speeds the drive writes this tape, from the data sheets | |

Each is 0 until it is known. `Both` needs ten seconds of reading, and `Alone` three minutes. They stay for an hour, also from one mount to the next. Nothing is measured before the first files come.

### The write job

This is `syncing.go` in `internal/collection/archiving`, and `spool.go` in `internal/library/worktape` for what it shares with copies and rebuilt tapes.

1. After the ReadWrite mount, it calls `Begin` with a random key from its checkpoint, and then compares the tape with the catalog.
2. At each interval, it stores what the files since the last mark are: name, size, time and SHA-256, for packs also every file in them. They go into the table `announced_files`, which jobs for a drive without a spool use too. There can be 20 marks on the way. Only after that transaction it calls `Mark`.
3. After each file, it looks at `Spool`. For each mark that has become safe it takes the positions from `Stat`, and records the files in the transaction that also deletes their row. A row has about 5,000 files, also those in packs, so a mark can have several.
4. At most 500,000 files may be announced and not recorded. Then the job calls `Drain`. It must not look at `Spool` until that changes, because a tape that has not started waits for more files.
5. At the end it calls `Drain` and records the rest. Then it unmounts, mounts again and reads everything back. Only that makes a file count as archived.

The bar of the job shows what the tape has. How much waits in the spool is in `job.Job.Spool`, for the page. So the rule that a job stops after three failures "at the same place" also means what it says.

`SpoolOptions.Total` is what the job expects to send in this mount. It is an estimate, because what the plan has chosen can change on the NAS. If it is too high, the tape starts later, and if it is too low, the spool does not guess any more; nothing else depends on it.

**After an interruption** there is one way for everything that can happen, and it is that of today: mount, `Begin`, then `adopt`. `Begin` puts what is left in the spool on the tape. `adopt` records the files that are on the tape and in a row, removes those that are in no row and still wait on the NAS, and deletes all rows. Everything else is sent again.

So the checksum of every file in front of a mark is stored before the tape can have the file for good, and once the connection is gone, the agent writes nothing after the last mark. One case is left, as today: a file after the last mark that the tape got before the interruption. Nobody knows its checksum, so `adopt` removes it and it is sent again. That is at most one interval, and only if the spool was almost empty. **What else was possible:** a receipt with the checksum that the agent keeps until the main program has confirmed it. That would put a part of the catalog on a second computer, and would not know what is in a pack.

**`ErrNoSpace`**, when it comes late: the job calls `Drain` once more, asks `Stat` for each file that waits, and records those that are there. The first one that is missing is the one that did not fit, and its item goes to the next tape as in `full`. **`ErrMedia`:** the job records up to `Safe`; `broken` deals with the rest as today.

**A pause** stores the row, calls `Mark` and `Stop`, records what the tape has, and unmounts. The spool keeps the rest, and the job keeps the rows, for `Begin` and `adopt` when it goes on. **A cancelled job** does the same, but does not wait for the file in hand, and its rows are deleted. The next job has another key, so its `Begin` drops what is left. **When tapeshelf itself stops,** the job stores the row, calls `Mark` and `Leave`, and the agent goes on alone. **After every other error** the job calls `Stop`, because otherwise the `Unmount` after it would wait for the whole spool.

**How long that takes.** None of these waits for the spool, but some wait for the tape:

| What | At worst |
| --- | --- |
| A pause | the rest of the file that comes from the NAS, or 30 seconds if the spool takes nothing of it; then the rest of the file that the tape gets, and an index |
| A cancelled job | an index. The tape drops the file in hand, and gets it from the NAS again if another job wants it |
| tapeshelf stops | a transaction. The drive goes on alone |
| Each of them, while `Begin` writes what an earlier mount has left | the rest of the file that the tape gets, and an index |

**Copies, rebuilt tapes and moves** (`internal/collection/relay`) do the same without a table. After an interruption, the folder in `/staging` or the old tape says what the files on the new one are. With two drives, the old tape is read again from the last place that is recorded, because the spool keeps its files only for a job that sends the same ones again.

## When something breaks

"Sent again" always means from the NAS, which still has every file that does not count as archived.

| What happens | The main program | The agent | Sent again |
| --- | --- | --- | --- |
| The connection breaks while a file is sent | sees `ErrDriveGone` at once, or after 30 seconds if nothing answers. The job waits for the drive | drops that file and what came after the last mark. If the tape was running, it writes up to the last mark, syncs and unmounts. If it had not started, the spool waits. When a new connection comes first, it only finishes the file in hand, syncs and unmounts (`Leave`, then `Stop`) | from the last mark on |
| The main program is killed, or the NAS loses power | at its start: mount, `Begin`, `adopt`. After a power cut of the NAS it asks first, as today | the same | from the last mark on |
| It is killed after it stored a row and before the mark | finds the row. Its files are on the tape or not, and `adopt` looks | has no mark, so it drops what is not on the tape | what is not on the tape |
| It is killed after a mark is safe and before that is recorded | records these files in `adopt`, with the stored checksums | nothing to do | nothing |
| The agent is killed while files arrive | a drive that is gone | at its start: it unmounts what is left of LTFS, and reads the journal. It touches the tape only when the main program mounts it and calls `Begin` | what came after the last mark |
| The agent is killed, or its computer loses power, while the tape is written | the same. Because the list of the drives has another start of the computer, it asks like after a power cut of the NAS, if a tape was mounted for writing | the same. The tape is as at its last index or later. `Begin` skips what it has, and writes the rest | what came after the last mark |
| The network is slow | `Write` takes longer | the tape goes on until the spool is empty, and then waits until it is full again | nothing |
| The network or the peer hangs | both notice within 30 seconds; then as for a broken connection | the same | as there |
| The computer of the agent sleeps | a drive that is gone after 30 seconds | at waking, the connection is dead. Late requests find no one who answers `ready`. Whether the drive and LTFS survive it is not known; if not, the volume is lost as after a power cut | from the last mark on |
| The computer is switched off properly | a drive that is gone | finishes the file in hand, syncs, unmounts, keeps the spool. Docker must give it 10 minutes for that, as for tapeshelf today. A file that needs more than five of them is aborted (`Stop` with a context), and the tape gets it from the spool later. A `Sync` or an `Unmount` that runs already goes on with the spool, but for no more than these five minutes either | from the last mark on |
| The spool is full | `Write` waits | reads nothing until an index has made room. Other calls work | nothing |
| Another program fills the disk of the spool | `Write` waits | goes on with less room. If nothing waits any more and there is still no room for a file, the volume is lost with `ErrDriveGone` and a message about the disk. The job tries three times, and then stops with that message | the file |
| The disk of the spool loses a file | `ErrDriveGone` with the reason | the sum is wrong: it aborts the file on the tape, drops it and everything after it, and syncs | these files |
| The tape ends early | a late `ErrNoSpace`; see above | drops what did not fit, syncs | these files, to the next tape |
| The tape or the drive fails | a late `ErrMedia`; see above | drops the spool | everything after `Safe`, to the next tape |
| Break before `go` of an Erase or Format | asks again | does nothing | — |
| Break after `go` | a drive that is gone, and then the job looks at the tape. It never repeats it by itself | finishes it, then offers the drive | — |
| Break during a check or a restore | the job goes on after the last stored place | ends the reading, unmounts | — |

## Reading a tape back

After writing, and at each check, the whole tape is read and compared. Over a network that is slower than the drive that would take longer, and in any case keep the network busy for hours. 1 Gbit/s is slower than every drive from LTO-5 on. So the agent reads and hashes, and only the hashes travel. `Digester` above is the interface, and it is optional too. Its comments are the contract.

- `pipeline.Verify` asks for whole files, 1,000 in one call. It compares the hashes itself, with those of the catalog. Of a file that is longer than it should be, it asks only for as much as it would read beside the drive.
- `pack.Read` without a writer asks for the content of each file in the pack, and for the bytes of the headers in front of it (`Range.Content`), which it checks as beside the drive. If the tape cannot be read at a place, it ends the call and goes on behind it, with the same steps.
- The agent does not get the expected hashes. It cannot say "correct" by mistake because it has them, and it stays without a catalog. The main program also compares each answer with what it has asked for: one for a range that nobody has asked for, or of another size, ends the connection.
- **Only a whole answer counts.** If the connection breaks, every range without one is unknown, and the job reads it again.
- **The tape does not wait.** The agent reads ahead, up to 64 blocks of 1 MiB, while another goroutine hashes. It takes that memory only as far as the hash is slower than the tape. Ranges that follow each other without a gap, as in a pack, are read in one go. If the tape cannot be read in one of them, those behind it are left out, because a drive can try for minutes at each.
- **The progress** comes once a second, and with each answer. Beside the drive it comes with each block.
- The proof is the same as today: unmount, mount again, and everything comes from the tape. The spool is empty then, because `Unmount` has emptied it. If something waits there all the same, `Open` and `Digest` write it to the tape first. They never read from the spool.
- **Only the volume of the main program's side is a `Digester`.** A drive beside the program, and the one inside the agent, are read with `Open`. There the bytes come fast, and reading and hashing them is the same work in the same process, so a second way would save nothing and could only differ from the first.
- Restores and copies always travel, because the files have to come to the NAS.

**What travels** is about 120 bytes for a file, and 2 kB for one in a pack, because of its headers. So a pack of files of 300 kB moves 0.6 % of its bytes, and one of files of 10 kB about a fifth. A tape with large files moves next to nothing. **What it costs:** with a drive that takes no time, one check runs at more than 2,000 MB/s and needs 0.4 seconds of computing for each GB, both sides together, on an Apple M5 Pro. An LTO-9 drive gives 400 MB/s. Without the instructions of the processor for SHA-256, the same computer needs 3.4 seconds for each GB, so one core hashes about 300 MB/s. That is enough up to LTO-7; a faster drive would stop now and then during a check, as it does beside the program. Older processors need a measurement.

**What else was possible:** to send the list of expected hashes and get back what is wrong. It saves nothing worth having: a hash is 32 bytes for a file or a pack of many megabytes.

## Two drives

Nothing here assumes that there is one drive. An agent can offer several, each with its own spool of the configured size and its own mounts, over the one connection. A function in `internal/tape/drives` joins the source for the drives of the NAS with that of the agents; if one of them cannot say anything, it repeats its last answer, so the drives of the other one stay. Which drive gets which job is decided by `internal/job` without asking where the drive is. Two jobs at once share the network.

A copy from one drive to another always goes through the NAS, also if both drives belong to one agent.

## Configuration

The agent has no database and no web page. It needs a few variables; `compose.agent.yml` is an example.

| Variable | Default | Meaning |
| --- | --- | --- |
| `TAPESHELF_AGENT_SERVER` | none | the address of tapeshelf, such as `https://tapes.example.org`. It may have a path, for a reverse proxy that serves tapeshelf below one. tapeshelf itself does not start with it |
| `TAPESHELF_AGENT_TOKEN_FILE` | none | a file with the token, which has the scope `drive` |
| `TAPESHELF_AGENT_SPOOL_DIR` | `/spool` | the folder for the spool; each drive gets a folder in it, named after its serial number |
| `TAPESHELF_AGENT_SPOOL_GB` | `200` | how large it can become, for each drive. 1 GB of the disk always stays free |
| `TAPESHELF_DRIVE_DEVICE` | `auto` | as for tapeshelf |
| `TAPESHELF_AGENT_POWEROFF_DIR` | none | a folder of the computer for the request to switch it off. Without it, tapeshelf cannot do that |
| `TAPESHELF_DEV` | `false` | a simulated drive in place of the real ones, for developers |

With `http://`, the agent logs a warning at each start: everybody in the network can read the token and the files. The page Drives says the same on the card of the computer. It is allowed for a home network.

The agent connects again after a broken connection or a refusal: after 5 seconds, then less often, at most once a minute. A refusal, such as a revoked token, another version or a drive that is already there, is logged once and again only when it changes; the main program keeps the last one for the page Drives. When Docker stops the container, the agent finishes what runs, so that LTFS writes its index: `stop_grace_period: 10m`, as for tapeshelf. The health check of the image says whether the agent has a connection or tries to get one; a refusal makes it unhealthy, so the page of the NAS and `docker ps` show it.

The size belongs to the computer with the disk, so only the agent has it. Whether the tape waits for everything is a setting of the main program, because it belongs to the jobs: "as soon as it can run without stopping", which is the default, or "when everything is there" (`TAPESHELF_SPOOL_START`). A folder for the spool that is missing, cannot be written or has room for less than ten seconds of the tape does not switch off the drive: the volumes are then without a spool, and the job uses the buffers of the NAS. `spool.Drive.Room` says the reason, for the log and the page Drives.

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

`internal/tape/remote` itself, on the same day and the same busy Mac, with both sides in one process and a drive that takes no time (`go test -run=- -bench=Content ./internal/tape/remote`):

| Direction | Speed | Computing time, both sides together |
| --- | --- | --- |
| to the tape | 1,000 to 1,800 MB/s | about 1.1 s for each GB |
| from the tape | 1,300 to 1,900 MB/s | about 1.0 s for each GB |

An LTO-9 drive needs 400 MB/s. At that speed, the connection needs less than half of one core of this Mac for both sides together. The processor of a NAS is several times slower, and SHA-256 and the spool come on top.

These numbers say nothing about two computers with a network between them, the processor of a NAS, sleep, and the spool, which came later; see "Assumptions".

## Assumptions

Only a real drive or the real computers can confirm these. Each is in the notes of the issue that measures it.

| Assumption | If it is wrong | Issue |
| --- | --- | --- |
| A sync takes about a minute or less | marks must be further apart, and the spool holds more without an index. The rule "a third of the spool" changes, the interface does not | `tapeshelf-ebk.7` |
| Mount and unmount take a few minutes together, also on a tape that is nearly full | a short break of the network is expensive. Then the agent should keep the tape mounted for a new connection | `tapeshelf-ebk.5` |
| The tape runs without stopping as long as the next file is in the spool. 256 MB of files are in memory ahead, so a disk with gaps does not matter | between small files the tape stops anyway, because LTFS needs time for each | `tapeshelf-ebk.6` |
| The speeds of the data sheets are those of the drive, 47 to 140 MB/s with LTO-5 | a slow disk or network is judged too strictly or too mildly. The numbers are in `internal/tape/generation.go` | `tapeshelf-ebk.6` |
| A hard disk can be written and read at once, fast enough for the drive. An SSD can | the spool measures it and takes turns. The tape still runs without stopping, and a tape takes up to twice as long | `tapeshelf-ebk.6` |
| The network brings what its name says, so about 110 MB/s with 1 Gbit/s, also with the processor of the NAS | the tape stops more often. For example, with a spool of 200 GB, 110 MB/s that come and 140 that go, it runs for about 870 GB between two stops | `tapeshelf-cqg.7` |
| `Usage.Free` is right to about 0.5 % | `ErrNoSpace` comes late more often, which costs the way over the network and nothing else | `tapeshelf-ebk.8` |
| After a power cut of only the drive's computer, the tape is as after one of everything | the question after a power cut and the repair need another text | `tapeshelf-ebk.7` |
| The drive or LTFS does not survive sleep | if it does, nothing changes. If LTFS hangs instead of failing, the agent must notice sleep and unmount by force | `tapeshelf-ebk.5` |
| LTFS through its mount stays the way to write | nothing: the design is above `tape.Volume` | `tapeshelf-ebk.9` |

## What is built where

| Issue | What |
| --- | --- |
| `tapeshelf-63w.2` (built) | `Spooled` and `As` in package `tape`, and `internal/tape/spool`: a drive around any other drive that gives its volumes a spool |
| `tapeshelf-63w.5` (built) | the write job, copies, rebuilt tapes and moves use `Begin`, `Mark`, `Drain`, `Stop` and `Leave`; the setting for the start of the tape |
| `tapeshelf-63w.3` (built) | `internal/tape/remote`: both halves of the protocol over a connection, with `tapetest` |
| `tapeshelf-63w.6` (built) | the command `drive-agent`, the route, the scope, the source for the registry, configuration, and the tests with two processes |
| `tapeshelf-63w.7` (built) | `Digester`: comparing a tape on the side of the agent |
| `tapeshelf-63w.4` (built) | The page Drives with the computers and their spools, the slowest part of the way (`buffer.Way`, `internal/web/pages/elsewhere`), the card and the message about waiting jobs, `GET /api/v1/drive-agents`, `spool` of a job, the computer of a drive in the catalog, and `docs/install.md`, "A drive in another computer" |

Not planned: Windows on the computer with the drive, switching it on over the network, and a transport for more than one main program. Several computers with drives are not forbidden by anything here, but nobody tests that.
