# tapeshelf API v1

This is the reference of the API of tapeshelf, version 1, with which scripts and home automation do everything that the buttons of its pages do. If you want to begin, read [Scripts and the API](user/scripts.md) first: it makes a token and has examples.

- An address in this reference, such as `GET /jobs`, is `http://<address of the NAS>:8420/api/v1/jobs`.
- `GET /api/v1/openapi.yaml` returns the same endpoints for programs, with every field of every request and answer.
- [product.md](product.md) is the specification of tapeshelf. This page names a part of it where that has the rules behind an answer in more detail. You do not need it to send a request.

## Conventions

| Topic | Decision |
| --- | --- |
| Base path | `/api/v1`. Only `/healthz` is outside, at the root, for Docker |
| UI auth | `Remote-User` header, accepted only from `TAPESHELF_TRUSTED_PROXY`; grants all scopes. See "Access" |
| Script auth | `Authorization: Bearer ts_…`; tokens skip the proxy and carry scopes |
| Scopes | `read` (the event stream and all GETs without another scope below) ⊂ `queue` (jobs, eject, answering problems) ⊂ `manage` (collections, tapes, places, trips, labels, plan; it may set `pre_command` of a snapshot collection, so it can run commands in the container) ⊂ `admin` (settings, tokens, catalog recovery, setup, drive roles, migration replace). `drive` stands apart: only `GET /drive-agent` needs it, it includes no other scope and none includes it, and a token with it has no other scope |
| JSON naming | `snake_case`; unknown request fields → 400. A missing body is the same as `{}` |
| Responses | every field is always there (the examples below leave some out): `null` where a field has no value, `""` and `[]` for an empty string or list. 201 for something new, 204 where the tables say "none" |
| Units | bytes (`*_bytes`), seconds (`*_seconds`), bytes per second, RFC 3339 UTC timestamps; never formatted strings |
| Pagination | `?limit=` (default 100, max 1000) and `?cursor=`; response `{"items": [...], "next_cursor": "…"}`, null = end. A `limit` outside 1 to 1000, or a cursor from another list → 400. The lists whose response is "page of …" in the tables below come in pages. Every other list is a plain array with all entries in one answer, and stays so in v1. The months of photos have a `cursor` without a `limit`, see there. A page can have fewer entries than `limit`, even none; the list ends only where `next_cursor` is `null` |
| Errors | `{"error": {"code", "message", "details", "request_id"}}` with stable machine codes. `details` is `{}` when there is nothing to say; `details.field` names a wrong field or parameter. If several settings are wrong, `details.problems` has all of them; see "Changing settings". `request_id` is also in the header `X-Request-Id` of every response, and leads to the server log |
| Idempotency | `Idempotency-Key` header on any POST; the first response is replayed for 24 h, with the header `Idempotency-Replayed: true`. See "Repeating a request" |
| Long actions | `202` with a `Job`; `?dry_run=true` returns the plan (tapes needed, sizes, estimates) with `200` and without queueing. An endpoint without a dry run answers `400`, and so does any other query parameter on a request that changes something, so that a typing error never starts the real action. A GET ignores a query parameter that it does not know |
| Concurrency | editable resources carry `version`; PATCH with a stale `version` → `409 conflict` with the current one in `details.version`, and without a `version` → `400`. Versions start at 1 |

### Repeating a request

A client that did not get the answer to a POST sends it again with the same `Idempotency-Key`. An action never runs twice for one key:

| What happened to the first request | Answer to the next one with the same key |
| --- | --- |
| it was answered, also with `500 internal` | the same answer again |
| it was refused: any error except `internal` | it is treated as new, also with a corrected body, because a refused request changed nothing |
| it is still running | `409 request_in_progress`; try again |
| it had another path, query or body | `422 idempotency_key_reused` |
| the server stopped before the answer was stored, or the answer holds a secret or is larger than 1 MB | `409 answer_unavailable`; check whether it took effect, then use a new key |

A key is 1 to 255 characters long and belongs to the caller. An action with a key goes on when the client disconnects. A dry run does not use up the key.

### Access

There are no accounts. Every request is judged when it arrives, by the first row that fits. A page, a button and the API get the same decision; only the form of a refusal differs. "The proxy" is an address in `TAPESHELF_TRUSTED_PROXY`, and only the address of the connection counts, never `X-Forwarded-For`.

| # | Request | Result |
| --- | --- | --- |
| 1 | `/healthz` or `/static/…`, whoever sends it, and the files of a summary, `/collections/{id}/summary/view/{key}/…`, with the right key | answered. Only the page Summary knows the key; see "Summaries" in [product.md](product.md#summaries) |
| 2 | with a valid token, from anywhere | the scopes of the token, also if the proxy names a user as well |
| 3 | with a token that is wrong or revoked, or with `Authorization` twice, from anywhere | `unauthorized`, also if the proxy names a user as well |
| 4 | from the proxy, with one user in the header | that user, with all scopes, but see "Other websites" |
| 5 | from the proxy, with no user, an empty one or the header twice | `unauthorized`, also with `TAPESHELF_PROXY_ONLY=false`: the proxy has let somebody through who did not sign in |
| 6 | from elsewhere, while `TAPESHELF_PROXY_ONLY` is true and there is a proxy | `unauthorized`; a user header is ignored |
| 7 | from elsewhere, with `TAPESHELF_PROXY_ONLY=false` | open: nobody's name, with all scopes, but see "Other websites"; a user header is ignored |
| 8 | from anywhere, while no proxy is set, as on a fresh install | the same as 7 |

`TAPESHELF_PROXY_ONLY=true` without a proxy does not start: nobody could sign in, and ignoring it would leave an instance open that its owner believes to be closed. The same goes for a proxy network that contains every address. In the rows 7 and 8, the API is as open as the buttons, because closing it would protect nothing. The server log has a warning at every start.

The answer is `401 unauthorized` if the row says so, and `403 forbidden_scope` if the scope of a token is too small, with the needed one in `details.scope`. Both come before anything else is looked at, so they do not say whether something exists. The API answers in JSON, a button with a fragment and a page with a page. The log says why a request got 401.

**Other websites.** A page on the internet can make the browser of the owner send requests to tapeshelf. The sign-in of the proxy would be added to them, and an open instance needs none. So in the rows 4, 7 and 8:

- A request that changes something is `unauthorized` if the browser says that it comes from another website (`Sec-Fetch-Site`, or else `Origin` compared with `Host`). Scripts do not send these headers and are not affected. If tapeshelf is opened through the proxy with `http://`, the proxy has to pass on the header `Host`.
- In the rows 7 and 8, every request must also use a name in `Host` that no website can have: an IP address, a name without a dot, a name that ends in `.local`, `.lan`, `.home`, `.home.arpa`, `.internal` or another private ending, or one from `TAPESHELF_HOSTS`. Otherwise a website could give its own name the address of tapeshelf and then read and do everything (DNS rebinding).
- No website may show tapeshelf in a frame.

**Tokens.** The secret is shown once, when the token is created. A scope includes the smaller ones, so `["queue"]` becomes `["read", "queue"]`. `drive` is for the agent on a computer with tape drives ([drive-agent.md](drive-agent.md)); it must be alone, so `["drive", "read"]` is `bad_request`. A user of the proxy or an open instance has all scopes but this one, so only such a token connects a drive. Names are unique. `last_used_at` is up to a minute old. A revoked token stops working with the next request, and an open event stream ends with its next heartbeat. The same goes for everybody whom a change of the sign-in shuts out.

**Who did it.** `added_by` of a job is the user or the name of the token. It is empty for an open instance, and for a job that tapeshelf added by itself, which has `automatic`.

### IDs

| Resource | ID | Example |
| --- | --- | --- |
| Tape | its number, assigned at first write, never reused | `T007` |
| Collection | slug fixed at creation; the display name may change | `retro-games` |
| Volume | collection + number | `/collections/ps5/volumes/3` |
| Job, trip, problem, item, file | integer | `57` |
| Drive | serial number | `HU10427XJK` |
| Place | slug | `family-house` |
| Token | short random string | `tok_8fk2m7zp` |

**Creating jobs.** `POST /jobs` with a `kind` is the single primitive. For one resource there are shortcuts (`POST /collections/{id}/archive`, `POST /tapes/{id}/check`, …); a shortcut is `POST /jobs` with `kind` and target filled in. Restore spans tapes and collections, so it exists only on `POST /jobs`.

The other fields of `POST /jobs` are the parameters of the kind, which checks them. A kind that this version does not know is `bad_request`, and the message names the known ones. If the shortcut of a kind needs a larger scope than `queue`, `POST /jobs` needs it for this kind too; otherwise it would be a way around the scope. So `drive_test` and `catalog_rebuild` need `admin`.

### Event stream

`GET /api/v1/events` (SSE, scope `read`, supports `Last-Event-ID`). Each event's `data` is the full resource as `GET` returns it, at the moment when the event is sent, so clients never patch.

| Event | Data |
| --- | --- |
| `job.updated` | `Job` (state or step change) |
| `job.progress` | `Job` (at most once a second while running) |
| `queue.changed` | the IDs of all unfinished jobs, in the order of `GET /jobs` |
| `drive.updated` | `Drive` (tape in or out, TapeAlert, new drive found) |
| `tape.updated` | `Tape` |
| `label_layout.updated` | `LabelLayout` (changed, or a print has used labels of the sheet; also of the form that was just chosen for the cases) |
| `places.changed` | `[]Place`, all places as in `GET /places` (one was added, changed or deleted; not when only its number of tapes is another one) |
| `blank_tapes.changed` | `{count}`, as in `GET /inventory/blank-tapes` (somebody has counted them, or one was formatted) |
| `collection.updated` | `Collection`, as in `GET /collections` (also once at the end of a scan that has found changes in it) |
| `snapshot.taken` | `Snapshot`, the new one (it was read back, and its tape describes it) |
| `summary.updated` | `Summary` of a collection (its exporter is being asked, or that has ended, well or not, or some of its pictures were made) |
| `scan.progress`, `scan.done` | `ScanStatus` |
| `previews.progress` | `CatalogStatus`, when the work on the previews begins and ends, and at most once a second in between; also while a job loads some from a tape, and when some were deleted |
| `problem.opened`, `problem.resolved` | `Problem` (resolved also means that the question went away without an answer; then `action` is empty). Not for a folder that a scan could not judge: that has no number, and is in `problems` of `scan.done` |
| `trip.updated` | `Trip` (somebody has changed or packed it, or a tape on it has arrived; not for a proposal, which changes with its tapes) |
| `catalog.backed_up` | `CatalogStatus` (a backup has ended, also one that failed) |
| `setup.updated` | `SetupState` (also after a change of the plan, and when `/data`, `/staging` or a mount under `/storage` answers again after it did not, or that mount is no longer there; not when one stops answering) |
| `buffer.updated` | `Buffer`, as in `GET /storage/buffer` (a tape has waited for data, told with the next sync, or somebody has answered the question about a buffer, or `/staging` answers again after it did not) |
| `settings.updated` | `Settings` (somebody has changed one of them) |
| `tokens.changed` | `[]Token`, as in `GET /tokens` (one was made or revoked; not when one was only used). Only for `admin`, which that request needs too |

Two more events are not about a resource. Their data are `{}`:

- `stale`: tapeshelf cannot say what you have missed. Load the state that you need, then go on with the events that follow.
- `heartbeat`: the stream works, and you have missed nothing up to its `id`.

How to use the stream:

- A script connects, gets `stale`, loads what it needs with `GET`, and follows the events. Nothing is lost between loading and following, because the stream is open already.
- After a lost connection, send the `id` of the last event as `Last-Event-ID`; `EventSource` does it by itself. The stream then begins with `heartbeat`, and the events that you have missed follow. It begins with `stale` instead if the ID is missing, too old (about 1,000 events) or from before a restart of tapeshelf. `stale` has no `id`, so you get it again if the connection is lost before you have loaded everything.
- `stale` can also come later, if tapeshelf could not load a resource.
- `heartbeat` comes every 25 seconds. If you get nothing for 60 seconds, connect again. It is an event and not a comment, because most clients hide comments from the script.
- Several events about the same resource that wait for you are sent as one, with the `id` of the last one. If one of them was `job.updated`, so is this one. So you see every last state, but not every state in between.
- An event about something that was removed in the meantime is not sent. A job that was removed is missing in `queue.changed`, and a collection that was deleted in `GET /collections`. A drive that is switched off stays, with the state `gone`.
- The stream ends when the server stops, when its token is revoked, at the latest with the next heartbeat, and when the client takes nothing for too long.
- All events need only `read`, as the `GET` of their resources does, except `tokens.changed`: a client with a smaller scope than `admin` does not get it.

## Resource model

These are the resources that most scripts need, in the notation of the language Go:

| Here | In JSON |
| --- | --- |
| a name, such as `SizeBytes`, `ID`, `NASStatus`, `SaveGPS` or `SHA256` | the same in small letters, with `_` between the words: `size_bytes`, `id`, `nas_status`, `save_gps`, `sha256`. Where it is another name, a comment says so |
| `string`, `bool`, `int`, `int64`, `float64` | a text, `true` or `false`, a number |
| `time.Time` | a text such as `"2026-12-18T19:00:00Z"` |
| `[]Folder` | a list |
| a `*` before the type | the value can be `null` |
| `struct{ … }`, or the name of another resource | an object |
| `Setting[string]` | an object with `value`, `source` and `env_var` |
| what follows `//` | a comment, often with all values that are possible |

Other types are described in words or with an example where their endpoint is, such as `SetupState`, `Suggestion`, `Overview`, `RecoveryPlan`, `RecoveryState` and `MigrationPlan`. The complete list of the fields of every request and every answer, with their types and which of them can be `null`, is `openapi.yaml`, which `GET /api/v1/openapi.yaml` returns. This page has the rules that a list of fields cannot say. Secrets (SMTP password, ntfy token) are never returned and can only be set through `…_FILE` variables.

In `Settings`, `notify.extra_urls` returns only the service of each URL (`["gotify://…"]`), because the rest usually contains a token. For the same reason it can be set only by a variable, and a PATCH gets `bad_request`. `notify.rules` has no variable and no `source`. Events missing from a PATCH of it return to their default rule. In a PATCH, `null` returns a setting to its default. [product.md](product.md#notifications), "Notifications", says what each event sends and when.

```go
type Collection struct {
    ID, Name   string
    Kind       string     // "archive" | "snapshot" | "photos"
    State      string     // "active" | "later" | "stopped"
    Version    int
    Folders    []Folder   // {id, path, include_subfolders, size_bytes, mount_kind}
    Copies     int        // 1..3
    CopyPlaces []string   // place IDs for copy 2, 3; "" for a copy without one
    LabelName  string
    Color      string     // on labels: "magenta" | "blue" | "orange" | "violet" | "green" | "teal" | "red" | "gray"
    Archive  *ArchiveSettings  // archive and photos
    Snapshot *SnapshotSettings // snapshot only
    Photos   *PhotoSettings    // photos only
    // {address, time_limit_minutes, max_bundle_bytes}; archive and photos; null without one
    Exporter *ExporterSettings
    Stats    CollectionStats   // on_tape_bytes, waiting_bytes, later_items, later_bytes, items, files, volumes
    Volumes  []Volume
    TooLarge *[]TooLargeItem   // {path, size_bytes, room_bytes}; only in GET /collections/{id}
}
type ArchiveSettings struct {
    ItemDepth          int   // 1..3; .tapeshelf-item markers always win
    PackBelowBytes     int64 // 0 = off
    PackMaxBytes       int64
    StartVolumeAtBytes int64 // 0 = any amount
    KeepOpenAboveBytes int64
    FillGaps           bool
    NewItems           string // "now" | "later": what a new item is until the user chooses
}
type SnapshotSettings struct {
    EveryMonths int    // 1 | 3 | 6
    Mode        string // "incremental" | "full"
    PreCommand  string
    ChainTapes  int    // 1..32: how many tapes one chain may take
    NextAt      *time.Time // null while nothing is scheduled
}
type PhotoSettings struct {
    PreviewPx int    // 96 | 160 | 256 | 400
    KeepLocal string // "all" | "10y" | "5y" | "1y" | "none"
    SaveGPS   bool
}

type Volume struct {
    Collection string; Number int
    State      string // "planned" | "open" | "closed" | "replaced"
    FirstVolume *int // of a tape with several volumes the first one, and Number is the last one; else null
    UsedBytes, CapacityBytes int64
    PlannedBytes, MissingBytes *int64 // see "Volumes"; null where nobody makes a plan
    Copies, OlderCopies []Copy // OlderCopies: old tapes that have a part of it and still count
}
// planned|queued|written|lost. Complete: everything on it was read back; only then does it protect the volume
type Copy struct { Number int; Tape string; Place string; State string; Complete bool }
type Tape struct {
    ID, Barcode, Generation string // "T007", "T00007L5", "lto5"
    Collection string; Volume, CopyNumber int
    State string // open|full|check_due|lost|damaged|destroyed|replaced|retired|standby
    Suspect bool // it must be checked before restores rely on it; next_check_at is the time when that was found out
    NoEnd bool // it has no end of data after a power cut, so it never counts again and is never written again
    Version int
    Place string; Trip *int // Trip: the one on which it is on the way
    UsedBytes, CapacityBytes int64
    OwnBytes *int64 // the part of UsedBytes in /_tapeshelf/, see "Contents of a tape"; null if nobody knows it yet
    WrittenAt, LastCheckAt, FailedCheckAt, NextCheckAt *time.Time
    LabelPrinted bool; ReplacedBy string; Note string // LabelPrinted: the one for the cartridge
    MissingFiles int64 // what a rebuilt tape lacks
    FirstVolume *int; OlderCopyOf string // as for Volume; the tape that has all that is on this one and maybe more
    // the note on an old tape. State: waiting|later|writing|done|partly; Missing: chip, file
    Mark *struct { State, Text string; Missing []string; At time.Time }
}
type Place struct { ID, Name string; HasDrive bool; DistanceKm *int; Tapes, Version int }
type Trip struct {
    ID int; From, To string; Date string // date only, "" for none; after packing the day of that
    State string // "planned" | "packed" | "arrived"
    Tapes []TripTape // {tape, ready, arrived_at}
    Proposed bool // nobody has changed or packed it yet
    Suggested, BringBack []string // tapes that should go the same way, and back
    Version int
}
type Exposure struct {
    Volumes int; Bytes int64     // with every copy in one place
    OfVolumes int; OfBytes int64 // everything on tape
    Places []PlaceExposure       // {place, volumes, bytes}
    AfterNextTrip struct { Volumes int; Bytes int64 }
}

type Item struct {
    ID int; Collection, Path string
    Status string // as in FolderNode
    SizeBytes, Files, GoneFiles int64
    WaitingBytes, WaitingFiles, LaterBytes, LaterFiles int64 // what no tape has; only two of them can have a value
    Choice *string // "now" | "later"; null if everything is on tape
    ChangedAt time.Time // the newest time that a file of it ever had
    Volume *int // the one that has most of it
    OnTapes []TapeShare
}
type FolderNode struct { // a folder in the catalog, with everything below it
    Name, Path string; ItemID *int; HasFolders bool
    // "waiting": a file waits for a tape | "later": all that no tape has is kept for later | "on_tape" |
    // "gone": none of its files is at its path on the NAS any more; MovedFiles of them are somewhere else
    Status string
    SizeBytes, Files, WaitingBytes, WaitingFiles, LaterBytes, LaterFiles, GoneFiles, MovedFiles int64
    OnTapes []TapeShare
}
type TapeShare struct { Tape string; CopyNumber int; Condition string; Files, SizeBytes int64 }
type FolderEntry struct { Folder *FolderNode; File *File } // one of them is null
type TapeEntry struct { Folder *FolderNode; File *File; Version *int; Location *Location }
type ItemEntry struct { // of the list of items; one of them is null
    Folder *struct { Path string; SizeBytes int64; Files, Items int; Now, Later ItemAmount }
    Item   *Item
}
type ItemAmount struct { Items int; Bytes int64 } // of what no tape has
type Choice struct { // the result of a choice, saved or not
    Version       int    // of the collection, for the next choice
    Now, Later    ItemAmount // Now is what waits
    WasNowBytes   int64  // before this request
    ChangedItems  int64  // were later and go on tape now, or the other way round
    TapesNeeded   *int   // null without a drive that writes
    Jobs          []int  // queued jobs that follow the choice
    RemovedJobs   []int  // queued jobs that have nothing left to write
}
type File struct {
    ID int; Collection string; ItemID *int; Path string
    SizeBytes int64; ModifiedAt time.Time; SHA256 string
    NASStatus  string // "present" | "deleted" | "moved" | "left": its folder was taken out of the collection
    MovedTo    string // the new path, or ""
    TapeStatus string // "on_tape" | "queued" | "waiting" | "later" | "only_copy" | "lost"
    Versions []FileVersion
    Meta *FileDetails // null if nothing is known
}
type FileDetails struct {
    Owner *struct{ UID, GID int } // null together with mode ""
    Mode  string // "0644"; the first digit has setuid, setgid and sticky
    MIME  string // from the contents, or ""
    Xattrs []struct{ Name string; SizeBytes int } // without the values
    XattrsLeftOut int // how many were too large or too many to keep
    // What a photo or a video in a Photos collection says about itself. Otherwise null, "" and 0
    // "2019-12-31T23:30:00": what a clock showed there, so it has no time zone; null if the file does not say
    // it
    TakenAt          *string
    UTCOffsetMinutes *int    // of that clock, east of UTC, if the file says it
    Camera string; DurationSeconds int64 // at least 1 for a video, 0 for a photo
    GPS *struct { Latitude, Longitude float64 } // null unless the collection has save_gps
}
type FileVersion struct {
    N int; SHA256 string; SizeBytes int64; ModifiedAt time.Time
    WrittenAt *time.Time; Job *int // of the first tape; null if it was never written
    Locations []Location
}
type Location struct {
    Tape string; CopyNumber int; Condition string
    Counts bool  // it was read back, and the tape counts
    Pack string; Offset int64; Partition string; StartBlock int64
    PartOffset, SizeBytes int64 // a file larger than a tape has several parts
    WrittenAt time.Time; VerifiedAt *time.Time
}
type Snapshot struct {
    ID int; Collection string; Tape string; TakenAt time.Time
    Chain string   // the tape with which the chain begins
    Needs []string // the other tapes of the chain that have files of it, the earliest first
    Kind string // "full" | "changes"
    SizeBytes int64; Files int
    New, Changed, Deleted int // compared with the snapshot before
    LeftOut int // files that could not be read or have changed since the scan
    Copies []SnapshotCopy // {copy, tape, chain, needs, kind, size_bytes, lacks}: the same snapshot on the other chains
}
// "local" | "on_tape": only there | "none"; URL is "" unless it is local
type Preview struct { FileID int; Px int; URL string; Available string }
type Photo struct {
    File File; Preview Preview
    Day string // "2019-12-31": when it was taken, or else when the file was changed; its month is that of the list
}
type MonthBucket struct { // the photos of one month that are on the same tape, or on none
    Month string // "2019-12": when they were taken, or else when the file was changed
    Tape  string // that of the first copy that counts; "" while no tape has them
    Files int; SizeBytes int64
    GoneFiles int  // of these, the ones that the NAS does not have any more
    Version   int  // another one after each change of these photos
    Previews string // as in Preview: "local" if some have one here, and "none" until there is a first one
    PreviewsTape string // the tape for POST …/previews/load, or ""
}

type Job struct {
    // write|snapshot|snapshot_copy|copy|check|restore|rebuild|migrate|load_previews|catalog_rebuild|drive_test|
    // clean|drive_check
    ID int; Kind string
    Title string; Collection string; Tapes []string; Drive string
    SecondDrive string // that reads for it while Drive writes, or ""
    // that may run it next, by role and generation; empty: none may, until a role changes; null: it has ended
    Drives *[]string
    Blocked string  // why none of the drives may run it, and what would help, as a sentence; "" if one may
    TapeIndex, TapeCount int // at which of how many tapes the job is, from 1 on; 0 if it does not count them
    State string // scheduled|queued|waiting|running|pausing|paused|stopped|done|cancelled|failed
    // {reason: tape|blank_tape|drive|source|cleaning|decision, tape, generation, wrong_tape, wrong_tape_number,
    // ejected_tape, ejected_tape_number, since, snoozed_until, drive, also: {reason, tape, drive}}
    Wait *JobWait
    Position int; AddedBy string; Automatic bool
    // {name: summary|prepare|plan|format|read|write|verify|finalize|clean, state:
    // pending|running|done|cancelled|failed, started_at, finished_at, detail, warning, rate_bytes_per_second}
    Steps    []JobStep
    Progress *Progress // {done_bytes, total_bytes, rate_bytes_per_second, eta_seconds, files_done, files_total}
    Problem *int; CreatedAt time.Time; StartedAt, FinishedAt, ScheduledAt *time.Time
    // only while it writes on a drive in another computer with a spool: {waiting_bytes, room_bytes, writing,
    // stops, idle_seconds, disk_alone_bytes_per_second, disk_both_bytes_per_second, disk_takes_turns,
    // source_bytes_per_second}; a speed is 0 while it is not measured
    Spool *JobSpool
    // what is collected for the tape before it starts, in that spool or in /staging; null if the files go to
    // the tape directly: {arrived_bytes, waiting_bytes, room_bytes, starts_at_bytes, starts_in_seconds,
    // tape_runs, stops, rate_bytes_per_second}; the two about the start are null while the tape runs and while
    // nobody can say; progress has only what is on the tape
    Buffer *JobBuffer
    QuietSince *time.Time // since when the NAS has not answered a read of the job, for more than a minute; or null
}
type Drive struct {
    ID, Vendor, Model, Generation, Device, Firmware string
    Computer string // another computer that has the drive, also while it is "gone"; "" for one in this computer
    SwitchedOffAt *time.Time // since when tapeshelf has switched that computer off; null if it is on, or off for another reason
    // "all" | "new_volumes" | "finish_volumes" | "read_only"; "" for one that gets no jobs, because nobody has
    // chosen it or another one has replaced it
    Role   string
    Version int   // for PATCH
    Dismissed bool // a new drive about which nobody wants to be asked
    State  string // "new" | "idle" | "busy" | "needs_cleaning" | "gone" | "unusable"
    // {tape, blank, write_protected, ltfs, foreign, used, refusal, stay, ejects_at, kept, stuck}; used: a job
    // has worked with it since it was inserted, or may have
    Loaded *LoadedTape
    Job *int               // that uses the drive now; not one that only waits for a tape
    Cleaning bool          // a cleaning cartridge is at work; the state is "busy" then
    // the names in the SCSI standard, e.g. "Clean Now"; null if the drive has not said which are active
    TapeAlerts *[]string
    PowerOnHours, Loads *int // null if the drive does not say them
    // {celsius, limit_celsius, read_at}: the last one that the drive has said, and its own limit, null if it
    // names none; null if the drive says no temperature, or is "gone"
    Temperature *DriveTemperature
    LastCleanedAt *time.Time // when tapeshelf noticed the last cleaning; null if it is not known
    AddedAt *time.Time     // null for a drive that tapeshelf cannot use
    TapesWritten int       // of the library, with files that this drive has written
    // of the last 90 days: {counted_since, uses, corrected, failed}; null if no job had a tape in the drive yet
    Reads *DriveReads
    // whether it can read the tapes of other drives: {files_per_tape, job, next, checked: [{tape, readable,
    // files, unreadable, checked_at}], left}; null if nobody has asked for it
    Check *DriveCheck
    CalibratingSince *time.Time // since when it has been measuring a new LTO-9 tape, or null
    Refusal string // why it is "unusable", for the user, or ""
}
type Mount struct {
    Path, Filesystem, Source, SourcePath, Subvolume string
    Kind     string // "network" | "local" | "cloud"
    ReadOnly bool
    Freeze   string // "btrfs" | "zfs" | "": what can keep its files unchanged during a job
    State    string // "available" | "unreachable"
    // {state: not_measured|waiting|measuring|measured|too_little_data|failed, bytes_per_second, measured_at}
    Speed    MountSpeed
    BackupsAt string    // where it shows the folder for the backups of the catalog by another path, or ""
    Advice   []string   // slower_than_drive|through_staging|cannot_freeze|writable|has_backups
}
type TreeNode struct {
    Name, Path string
    SizeBytes, Files *int64 // null until a scan has seen the folder
    Collection string; CollectionsInside []string
}
type ScanStatus struct {
    State  string  // "idle" | "walking" | "reading"; idle: the rest is about the last scan
    Result *string // "complete" | "incomplete" | "cancelled" | "interrupted" | "failed"; null while it runs
    StartedAt, FinishedAt *time.Time
    Found, ToRead, Read   Amount // {files, bytes}; to_read and read are for the state "reading"
    ExpectedFiles *int64         // what the scan before has found; null if nobody knows
    WaitsForJob   *int           // the job that has to end before the scan reads on
    Folder        *string        // where the scan is now; null if it looks into none
    QuietSince    *time.Time     // since when nothing has come from there; null in the first minute
    Changes struct{ New, Changed, Returned, Moved, Deleted int }
    Emptied []struct{ Path string; Files int; Bytes int64 } // folders without a file, and nothing is wrong with that
    // {path, reason, message, at, deletion}; at most 100. at: when the scan has found it, or null after an update
    // reason: unreachable|forbidden|missing|not_mounted|other_mount|empty|mostly_gone|changed
    // deletion: {files, bytes, not_on_tape: {files, bytes}, version} or null
    Problems []ScanProblem; MoreProblems int
    // folders in no collection that could not be read; no problems. Reason: unreachable|forbidden
    // Pattern is the pattern of names that leaves the folder out, or null
    NotRead []struct{ Path, Reason string; At time.Time; Pattern *string }; MoreNotRead int
    Unread Amount     // files in collections that nobody has read yet
    NextAt *time.Time // the next scan by itself; null if it is switched off
}
type Exclusions struct {   // what no collection gets; see "Names that are always left out" in product.md
    Paths    []string      // folders left out on purpose
    // names at any depth, in their order: "node_modules/" for folders, "*.tmp" for files; at most 100
    Patterns []string      // a new catalog has some; product.md lists them
    LeftOut  struct {      // what the patterns left out at the last scan that ended complete or incomplete
        CountedAt *time.Time // when it began; null before the first one
        Patterns  []struct{ Pattern string; Files, Bytes int64 } // without a pattern that was added since
        Skipped   []string // patterns that left out a folder with snapshots: no scan looks into it, so they are not in Patterns
        Unread    []string // patterns whose numbers are too low: a folder that they leave out could not be read
    }
}
type Changes struct {
    ScannedAt *time.Time
    ChangeAmounts
    NotInCollection struct {
        Files int; Bytes int64
        Folders []UnassignedFolder // {path, whole, files, bytes, scanned_at}; at most 100
        MoreFolders int
        Loose Loose // {files, bytes} directly in the storage folder
    }
    // {collection, name, kind, state, copies, scanned_at, since, later_items, later_bytes, volumes} and
    // ChangeAmounts
    Collections []CollectionChanges
}
type ChangeAmounts struct {
    NewOrChanged struct{ Items, Files int; Bytes int64 }
    Moved, Deleted, DeletedNotOnTape Amount // {files, bytes}
}
type ChangedFile struct {
    ID int; Collection, Path string
    Change  string    // "new" | "changed" | "moved" | "deleted"
    FoundAt time.Time // when the scan began that found the last change
    MovedTo string
    SizeBytes int64; ModifiedAt time.Time; Version int
    TapeState string  // "saved" | "copies_missing" | "unverified" | "older_version" | "lost" | "never"
    OnTapes []OnTape  // {version, tape, copy_number, condition, written_at, verified}
}
type Problem struct {
    // erase|power_cut|source_unreachable|write_error|verify_failed|tape_unreadable|tape_too_small|
    // only_copy|tape_failed_check|tape_no_end|drive_dirty|drive_gone|command_failed
    ID int; Kind string
    Job *int; Tape, Drive string; Message string
    // the verbs accepted by /problems/{id}/resolve; empty when it is resolved, and while the job tries again
    Actions []string
    Action string    // the answer; "" if there was none
    OpenedAt time.Time; ResolvedAt *time.Time
    Erase *EraseQuestion // only for the kind erase
    Check *CheckFacts    // only for the kind tape_failed_check
    NoEnd *NoEndFacts    // only for the kind tape_no_end
    OnlyCopy *OnlyCopyFacts // only for the kind only_copy
}
type OnlyCopyFacts struct { // what exists nowhere else, as of the moment when the job has asked
    Files, SizeBytes int
    UnsureFiles int // of Files: the NAS or another tape should have them, but that is not certain
    MayHaveUnknownFiles bool // the catalog may lack files of the tape, so the numbers are not about all of them
    BlankTapeEndsChain bool  // the tape has snapshots, and with use_blank_tape the snapshot is a full copy
}
type CheckFacts struct { // as the check has found it
    Files, Unreadable, OnNAS, OnTapes, Lost int // each unreadable file is in one of the last three
    DescriptionDamaged bool // of the folder _tapeshelf on the tape
}
type NoEndFacts struct { // where the files of the tape are now
    FoundAt time.Time
    Counted bool // false for the first moments, while every number is still 0
    Files, SizeBytes int // on the tape, as far as the catalog knows; each file is in one of the next three
    OnNASFiles, OnNASBytes, OnTapesFiles, OnTapesBytes, OnlyFiles, OnlyBytes int
    // what counts as on the NAS, although no scan has found it there since the catalog came back from the tapes
    NotSeenFiles, NotSeenBytes int
    MayHaveUnknownFiles bool // the catalog may lack files of the tape, so the numbers are not about all of them
}
type UnreadableFile struct {
    Path, SHA256 string; SizeBytes int
    PartOffset, PartSizeBytes int // not the whole file only if it is larger than a tape
    OnNAS bool
    Tapes []struct { Tape, Place string; VerifiedAt *time.Time; Suspect bool }
}
type EraseQuestion struct { // the tape that would be erased
    Name, Cartridge, Generation string
    Files, SizeBytes *int // null if LTFS cannot read the tape
    Folders []string      // the first ones at the top of it
    Tapeshelf bool; Number, Collection string // if a tapeshelf has written it, this one or another one
    State string          // "destroyed" | "retired" if it was in this library, or ""
    OnlyFiles, OnlyBytes int // what exists nowhere else, as far as this catalog knows
    // what counts as on the NAS, although no scan has found it there since the catalog came back from the tapes
    NotSeenFiles, NotSeenBytes int
    MayHaveUnknownFiles bool // the catalog may lack files of the tape, so the numbers are not about all of them
}

type CatalogStatus struct {
    SizeBytes int64 // of the database
    Collections, Items, Files, GoneFiles int // files on the NAS; files deleted from it or moved
    Backup   CatalogBackup
    // {collection, size_bytes, summary_pictures_bytes}; null if this instance makes none, as the demo
    Previews *[]PreviewUsage
    PreviewProgress *PreviewProgress // {state "idle|making", files, done, waits_for_job}; null like previews
}
type CatalogBackup struct {
    Dir string; Keep int     // from the settings
    Running bool             // also while one is about to begin
    NextAt time.Time         // when the next one begins by itself
    LastAt *time.Time        // the newest backup has the catalog as it was then
    FailedAt *time.Time; Problem string // of the last try; null and "" if it did not fail
    OnDataDisk bool          // the folder is on the disk with the catalog
    Files *[]BackupFile      // {name, size_bytes, made_at}, the newest first; null if the folder cannot be read now
}

type Setting[T any] struct { Value T; Source string; EnvVar string } // source: "env" | "ui" | "default"
type Settings struct {
    Version   int // for PATCH; one for all settings together
    Access    struct{ TrustedProxy, UserHeader Setting[string]; ProxyOnly Setting[bool] }
    Notify    NotificationSettings
    // "plus_100" | "next_free"
    Numbering struct{ Prefix Setting[string]; Digits Setting[int]; CopyScheme Setting[string] }
    Catalog   struct{ BackupDir Setting[string]; BackupKeep Setting[int]; KeepOwner, KeepMime, KeepXattrs Setting[bool] }
    Checks    struct{ EveryMonths Setting[int] }
    Scan      struct{ At Setting[string] } // "03:00" | "off"
    // eject_after_minutes, 0: a tape stays in the drive until somebody ejects it; or 5 to 1440.
    // poweroff_after_minutes, 0: a computer with drives stays on until somebody switches it off; or 10 to 1440
    Drives    struct{ EjectAfterMinutes, PoweroffAfterMinutes Setting[int] }
    // buffer_mb, stage_below_mb_s (-1: the lowest speed at which a drive writes the tape), staging_gb,
    // sync_every_gb, stage_always: ["/storage/movies"], spool_start: "in_time" | "complete" (when the tape
    // starts in a drive on another computer)
    Writing   struct{
        BufferMB, StageBelowMBps, StagingGB, SyncEveryGB Setting[int]
        StageAlways Setting[[]string]; SpoolStart Setting[string]
    }
    Web       struct{ BaseURL Setting[string] } // base_url, "https://tapes.example.org"
}
type NotificationSettings struct {
    // ntfy_url, smtp_url, mail_to, extra_urls
    NtfyURL, SMTPURL, MailTo Address; ExtraURLs Setting[[]string]
    QuietFrom, QuietTo Setting[string] // "23:00"
    // {event, phone, email, min_job_seconds}, with one of these events:
    // tape_needed|problem|job_finished|check_or_copy_due|exporter_failed|tape_ejected|buffer_needed|
    // weekly_summary
    Rules []NotifyRule
    WeeklySummary Setting[bool]        // false: none, whatever its rule says
}
// set: there is one; below admin the value is "https://ntfy.example.org/…", "smtps://…@smtp.example.org:465",
// "…@example.org"
type Address struct { Setting[string]; Set bool }
// the answer of POST /tokens, and no other one, has "secret" too
type Token struct { ID, Name string; Scopes []string; CreatedAt time.Time; LastUsedAt *time.Time }

type LabelLayout struct {
    Kind string; WidthMM, HeightMM float64; Columns, Rows int
    // the last four are gap_x_mm, gap_y_mm, shift_x_mm and shift_y_mm
    TopMM, LeftMM, GapXMM, GapYMM, ShiftXMM, ShiftYMM float64; Barcode bool; NextFree int
    SpineMM float64; SpineUp bool // only for an insert: the width of its spine, and the direction of the text on it
    Version int // a print changes it too, because it moves NextFree
}
type LabelSheet struct { Layout LabelLayout; Cells []LabelCell } // {index, state: used|now|free, tape, lines, url}
type PlanPreview struct {
    Folders []PreviewFolder // Path; Known "files|totals|part|nothing"; ScannedAt *time.Time
    Estimated bool
    // Each is null if it is not known.
    Files, Bytes, WaitingBytes, LaterBytes, Items, MarkedItems, LargestItemBytes *int64
    PackedFiles, Packs, TapesNeeded, TooLargeItems *int64
    TapeGeneration *string // "lto5"
    Chain *ChainOutlook    // only of the kind snapshot, else null
}
type ChainOutlook struct { // what the settings mean for the chains of a snapshot collection
    ChainTapes int; TapeGeneration string; AssumedGeneration bool // assumed: no drive writes
    FullCopyBytes int64; FullCopyTapes int; TooLarge bool
    FullCopyFitsFrom *string // "lto7"
    // Each is null if it is not known.
    ChangeBytes, RoomBytes *int64
    Snapshots, FullCopyEveryMonths, NewTapeEveryMonths *int; MoreSnapshots bool // more than Snapshots
}
type Buffer struct {
    // State: available|missing|read_only|unreachable
    Folder struct{ Path, State string; OwnMount bool; Kind, Filesystem string; FreeBytes int64; Speed BufferSpeed }
    SizeBytes, StageBelowBytesPerSecond int64; StageAlways []string                             // from the settings
    Sources []BufferSource
}
type BufferSpeed struct { // of the disk, written and read at the same time
    State string // not_measured|waiting|measuring|measured|too_little_room|failed
    WriteBytesPerSecond, ReadBytesPerSecond *int64; MeasuredAt *time.Time
    NeededBytesPerSecond *int64 // for reading; null without a drive
}
type BufferSource struct {
    Path string; BytesPerSecond *int64
    State string       // unknown|steady|buffered|stops|expected
    Reason *string     // no_folder|unusable|too_small|same_disk|slow_disk|switched_off|gaps
    Remedies []string  // mount_folder|repair_folder|other_disk|make_room|raise_size|stage_below|stage_source
    Ask bool; Answer *struct{ Answer string; At time.Time } // not_now|never
    Proposal *BufferProposal; Last, Before *JobFlow
}
type BufferProposal struct {
    TapeGeneration string; TapeBytes int64; SizeBytes, RoomBytes *int64; DiskBytesPerSecond int64
    Without, With struct{ Stops int; Seconds *int64 } // for a full tape
    Measured, Worth bool
}
type JobFlow struct {
    Job int64; Source string; At time.Time; TapeGeneration string; TapeBytes int64
    Bytes, StagedBytes, NotStagedBytes int64; Obstacle *string // no_folder|no_room|same_disk|slow_disk|unusable
    Seconds int64; Stops int; StopsPerHour *float64; IdleSeconds int64; Refills int; RefillSeconds int64
    BytesPerSecond, DiskBytesPerSecond *int64; NeededBytesPerSecond int64
}
type Plan struct {
    Order []PlanRow; Later []string; Suggested bool; Version string
    // "lto5"; null without a drive that writes, and then nobody knows the numbers
    TapesNeeded int; TapeGeneration *string
    BegunTapes, BlankTapes, TapesToBuy int  // TapesToBuy has one to spare
    TotalBytes int64; WriteSeconds int      // writing and reading back, at the speed of the drive
}
type PlanRow struct {
    Collection string; SizeBytes int64; FirstTape, LastTape int // counted from 1 in the plan; 0 for none
    MissingBytes int64 // how much more has to wait before the first tape begins by itself
}
```

## Endpoints

Scope: R = read, Q = queue, M = manage, A = admin. Of two, the first is for GET and the second for the rest. "→ Job" means `202` with a `Job`.

### Setup

| Method and path | Purpose | Body → response | Scope |
| --- | --- | --- | --- |
| GET `/setup` | wizard state | → `SetupState{step, done, checklist}` | R |
| POST `/drives/{id}/test` | drive self-test | → Job | A |
| GET `/storage/mounts` | mounts, kind, speed | → `[]Mount` | R |
| POST `/storage/mounts/check` | re-probe mounts | → `202` `[]Mount` | A |
| GET `/storage/buffer` | which sources stop the tape, why, and what a buffer would change | → `Buffer` | R |
| POST `/storage/buffer/check` | look at the folder again and measure its disk | → `202` `Buffer` | A |
| POST `/storage/buffer/answer` | do not ask about a source: `not_now` for 30 days, `never`, or `null` to forget the answer | `{source, answer}` → `Buffer` | M |
| GET `/storage/tree?path=` | browse `/storage` | → `[]TreeNode` | R |
| GET `/scan`, POST `/scan` | scan status; start a scan | `{include_cloud}` → `202` `ScanStatus` | R / Q |
| POST `/scan/cancel` | end the scan that runs | → `202` `ScanStatus` | Q |
| POST `/scan/confirm-deleted` | the files of an empty folder were deleted on purpose | `{path, version}` → `202` `ScanStatus` | M |
| GET `/setup/suggestions` | suggested collections, and a guess for each folder without one | → `[]Suggestion` | R |
| POST `/setup/suggestions/{id}/accept` | create the collection as suggested | → `201` `Collection`, or `200` if it was accepted before | M |
| DELETE `/setup/suggestions/{id}/accept` | remove that collection again | none | M |
| GET, PUT `/storage/exclusions` | folders left out on purpose, and the patterns of names that are always left out, with what these left out at the last scan; PUT replaces a whole list, and leaves one that it does not have as it is | `{paths?, patterns?}` → `Exclusions` | R / M |
| GET `/plan` | first-archive plan | → `Plan` | R |
| PUT `/plan` | order and "Later" | `{version, order: [ids], later: [ids]}` → `Plan` | M |
| POST `/plan/reset` | back to the suggested order | → `Plan` | M |
| POST `/setup/complete` | end setup | `{start_first_tape: bool, collection?}` → `{job}`, with `null` if none was started | A |
| POST `/setup/checklist/hide` | hide the first-day card | none | M |

**Before the setup has ended**, an action that needs a finished setup answers `409 setup_incomplete`, with the step in `details.step`. Every `GET` of the API is answered at any time. What works before that are the steps and what they lead to, such as the test of the drive with its job, the folders, the collections, the places, the settings, the labels and the recovery. `POST /jobs` accepts only `drive_test`, `clean` and `catalog_rebuild` until then.

`SetupState` has `step`, `done` and `checklist`:

- `step` is where the setup goes on: `drive`, `storage`, `data`, `plan` or `first_tape`, and `null` when it has ended. It is not stored, but follows from what somebody has done: a drive test leads to `storage`, a folder that is left out to `data`, a collection to `plan`, and an order of one's own, something for later or counted blank tapes to `first_tape`. Every step can be opened at any time. While the catalog comes back from tapes, it is `recovery`, whatever else was done.
- `done` never becomes `false` again.
- `checklist` is `null` except on the first day, from the end of the setup until the first files count as on tape. It has `hidden` and `items`, each with an `id` and `done`: `notifications` when a test message got through, `labels` when the tapes of the plan that are there have one, `blank_tapes` when there are enough for the plan and one to spare. Nobody can tick an item. `labels` and `blank_tapes` are missing while the plan needs no tape.

`setup.updated` is sent whenever one of these changes, or the plan.

In `POST /setup/complete`, `start_first_tape` adds the job for the first collection of the plan and ends the setup in one step, or changes nothing:

- With a tape that has data in the drive, the job begins too, and asks what to do about it, as every job does: it waits for a `decision` with a problem of the kind `erase`, and writes nothing before the answer.
- It is `conflict` if no drive that writes has a blank tape or one about which the job would ask, if `collection` is not the one that the first tape is for any more, if a job cannot write it, or if the library has a tape already. It is `no_drive` if no drive writes new tapes.
- Of a plan with several collections, the first one that gets a tape is taken. If each has too little for a volume to begin by itself, the first one with anything is taken all the same, as with `force`.
- The same request again returns the same job, as long as the job has not ended.
- It works after the end of the setup too, if nobody has started a tape yet.

Without `start_first_tape`, the setup always ends, also when it has ended already.

In `PUT /plan`, `order` and `later` together have every collection of the plan once; anything else is `bad_request`. A collection in `later` gets the state `later`, and one in `order` the state `active`. Three things are `conflict`, and then nothing has changed:

- The `version` is not the current one; `details.version` has it. The version stands for the collections, what is for later, and the order that the user has chosen. A scan that only changes sizes does not change it. So of two tabs that change the plan at once, the second one is refused.
- A collection for which a job has not ended goes to `later`; `details.job` has the number.
- A collection that has a tape number, also one that a job was only promised, gets another place. The order of jobs is changed with `POST /jobs/{id}/move`.

`first_tape` and `last_tape` are places in the plan, not tape numbers. The numbers on the tapes are given to jobs, and the plan never changes one that was given.

`POST /storage/mounts/check` answers at once with the mounts as they are, and then measures how fast each one can be read, one after the other. There is no Job, because a job belongs to a drive. Every change sends `setup.updated`; without the event stream, ask for `GET /storage/mounts` again until no `speed.state` is `waiting` or `measuring`. A second request starts nothing twice. While a job other than a drive test runs, the answer is `409 conflict` with `details.job`.

`GET /storage/buffer` is for a script as much as for the pages; [product.md](product.md#a-buffer-for-slow-sources), "A buffer for slow sources", has the rules:

- **`sources`** has an entry for every mount. Only one with `ask` needs a question. `reason` says why the tape stops, and `remedies` what to do, in this order. `raise_size`, `stage_below` and `stage_source` are settings, so `PATCH /settings` does them. The others need a change on the host.
- **A source with the state `stops` and no `remedies`** waits for its next job. If the state is then `buffered` or `steady`, `before` has the job in which the tape stopped too often, so both can be compared.
- **`folder.speed`** comes from `POST /storage/buffer/check`, or from the start of the server if a job has needed a buffer. The test writes a file of 1 GB at most, for five seconds alone and for five while it reads it again. It is `conflict` while a job runs, with the number of the job in `details.job`, and a job that begins ends it.
- **`POST /storage/buffer/answer`** for a source that is not in the list is `not_found`.

`GET /jobs/{id}/flow` has the numbers of one job, for every job that writes files to a tape. They are stored with each sync, so they may be some minutes old while it runs.

A suggestion has the action `create`, `add`, `leave_out` or `none`, and only one that can be accepted has an `id`. The `id` stands for the name, the folders and the settings. If one of them would be another one now, accepting it is `409 conflict`, and nothing is created. Undo is `409 conflict` as soon as the collection has a tape or a job, or somebody has changed it. [product.md](product.md#setup-and-first-day), "Suggestions", has the rules.

In `GET /storage/tree`, a path outside the storage folder is `bad_request`, one that does not exist or goes through a symbolic link is `not_found`, and one that cannot be read is `source_unreachable`.

### Overview and changes

| Method and path | Purpose | Response | Scope |
| --- | --- | --- | --- |
| GET `/overview` | tiles and advice; the rows are `GET /collections` | `Overview` | R |
| GET `/changes` | what the NAS has and the tapes do not know yet: new, moved, deleted, unassigned | `Changes` | R |
| GET `/changes/files?change=new_or_changed\|moved\|deleted&collection=&path=&cursor=` | the files behind it | page of `ChangedFile` | R |
| GET `/exposure` | bytes with every copy in one place | `Exposure` | R |

[product.md](product.md#what-changed), "What changed", says what each number of `GET /changes` counts and from when on. What it does not say:

- **`GET /overview`** is for a script or a widget on a dashboard: numbers and codes, without sentences. [product.md](product.md#what-overview-says), "What Overview says", explains them.
  - `on_tape` is `{bytes, volumes, copies}`; `copies` are those beyond the first of each volume. `waiting` is `{bytes, collections, volumes}`; `volumes` are the new ones in the queue. `later_bytes` stay off tape for now.
  - `collections_not_scanned` is how many collections, without those that are stopped, have a folder that no scan has gone through yet; its `size_bytes` is `null` in `GET /collections`. Nobody knows what is in it, so `waiting`, `later_bytes` and the blank tapes needed for what waits can be too low. Only if `waiting.bytes` and `collections_not_scanned` are both 0 is it certain that nothing waits.
  - `one_copy` is `{volumes, too_few}`; `too_few` of them are in collections that want more copies. `one_place` is the sum of `GET /exposure`.
  - `blank_tapes` is `{count, for_jobs, for_waiting, for_copies, to_buy, spare}`. `spare` says how many of `to_buy` are only to have one left over. `count` and `to_buy` are `null` if nobody has counted the blank tapes.
  - `missing_copies` are `{volume, copy, from}`, copies that no job makes yet, with the tape that has the files. A copy that a job has begun and that no job finishes is one of them.
  - `tape_changes` are `{job, due, in_seconds, tape, blank, volume, copy, trip}`. `due: true` is a job that waits for the tape now. `in_seconds` is the earliest time for any other, or `null` if nobody can say. `tape` is the number that a blank one gets. `trip` is the date on which the tape leaves, or `null`.
  - `not_in_collection` is `{folders, files, bytes}`; the folders are in `GET /changes`. `first_day` is `true` until the first tape is complete.
- **Scans.** Everything is as of the last scan. `scanned_at` at the top is the newest one that went to its end, and `scanned_at` of a collection the last one that saw all its folders. If that is older or `null`, `GET /scan` has the reason in `problems`, or the folder is new.
- **`since`** is when a tape of the collection was written the last time, or `null`. `moved` and `deleted` count from there.
- **What waits for a job** is in `volumes`: a copy with the state `queued` has the number that its tape gets. A copy 2 that is `planned` is missing, and nobody makes it yet. Which job writes is in `GET /jobs`.
- **`not_in_collection.folders`** has the topmost folders, at most 100, the largest first. One with `whole: false` is above a folder of a collection or one that is left out, and has only the rest. `files` and `bytes` are `null` for a mount that no scan has listed; `POST /scan` with `include_cloud` does it.
- **`not_in_collection.loose`** is `{files, bytes}` of the files directly in the storage folder. No collection can have them there and they cannot be left out, so they are not among the folders. `files` and `bytes` beside it have both together.
- **`later_items` and `later_bytes`** of a collection are what is kept for later. They are not among `new_or_changed`, neither of the collection nor of everything, and the list of files does not have them. `GET /collections/{id}/items?show=later` does.
- **The list of files** has new and changed files first, by collection and folder, then moved ones, then deleted ones, the newest scan first. `path` is a folder with everything below; a part of a name is for `GET /search`. A cursor is for the same `change` and `path`.
- **`tape_state`** is the first of these that fits: `saved` (as many copies as the collection wants), `copies_missing` (at least one), `unverified` (written but not read back completely), `older_version` (only an earlier version is on a tape), `lost` (only on tapes that do not count any more), `never`.

### Collections

| Method and path | Purpose | Body → response | Scope |
| --- | --- | --- | --- |
| GET `/collections` | list | → `[]Collection` | R |
| POST `/collections` | create | `Collection` without ID → `Collection` | M |
| GET `/collections/{id}` | one, with volumes | → `Collection` | R |
| PATCH `/collections/{id}` | name, label name, color, kind, state, settings, copies, places | partial + `version` → `Collection` | M |
| POST `/collections/preview` | dry-run item, pack and tape counts for unsaved settings | `{collection, kind, folders, archive, snapshot}` → `PlanPreview` | R |
| POST `/collections/{id}/folders`, DELETE `/collections/{id}/folders/{fid}` | add or remove a folder | `{path, include_subfolders}` → `Folder` | M |
| POST `/collections/{id}/folders/batch` | add several folders, or none | `{folders}` → `[]Folder` | M |
| POST `/collections/{id}/stop` | stop archiving; tapes remain | none | M |
| DELETE `/collections/{id}` | only when nothing is on tape | none | M |
| POST `/collections/{id}/archive` | queue what is waiting; `?dry_run=true` says what the job would write | `{force: bool}` → `Job`, or `ArchivePlan` | Q |
| GET `/collections/{id}/summary` | what the exporter has said, and whether it is being asked | → `Summary` | R |
| GET `/collections/{id}/summary/entry?path=` | one entry with everything, its tapes, and the versions of the same thing | → `SummaryEntryDetails` | R |
| GET `/collections/{id}/summary/pictures/{hash}?v=` | the picture of an entry; its address is in `SummaryEntry.picture` | → `image/jpeg` | R |
| POST `/collections/{id}/summary/update` | ask the exporter now | → `Summary` | Q |
| POST `/collections/{id}/summary/test` | ask an exporter who it is | `{address}` → `{ok, detail, exporter, exporter_version, contracts}` | M |
| POST `/collections/{id}/snapshot` | snapshot now | → Job | Q |
| GET `/collections/{id}/volumes` | volumes and copies | → `[]Volume` | R |
| GET `/collections/{id}/snapshots` | snapshot chain | → `[]Snapshot` | R |
| GET `/collections/{id}/snapshots/files?as_of=&only=&path=&q=&cursor=` | what a snapshot had in a folder, or what changed there | page of `PastFiles` | R |

What [product.md](product.md#collections), "Collections", does not say:

- **Create.** Only `name` and `kind` are required. `folders` has the entries of `POST /collections/{id}/folders`. `id`, `version`, `stats` and `volumes` cannot be sent.
- **The id** is made from the first name: "Zdjęcia 2010–2021" becomes `zdjecia-2010-2021`. Letters of other scripts than Latin are left out, and without any usable letter it is `collection`. If the id is taken or is a word that the URLs need, such as `preview`, it gets a number: `games-2`.
- **`name`** is refused with `bad_request` if another collection has it, when a collection is created and when its name changes. `details.field` is `name`, and `details.collection` the id of the other one. [product.md](product.md) says which names are the same. A PATCH that sends the name the collection already has is never refused for it.
- **`color`** is a name, not a hex value. Without it, a new collection gets a colour that no other one has, as long as there is one. Any other name is `bad_request`.
- **PATCH** changes the fields of a settings block one by one. A block of another kind is refused with `bad_request`. The answer has the same `version` if nothing has changed. Folders do not change the version, and `folders` is not a field of this request.
- **Kind.** `409 kind_immutable` as soon as the collection has a tape, also one that is empty, lost or destroyed. `409 conflict` while a job of the collection has not ended, except one that is only scheduled. The new kind gets its defaults, and the settings that it does not have are lost. For a snapshot, the choice of the items is lost too.
- **Stop** sets the state `stopped`. The jobs of the collection stay: one that writes comes to its end. `PATCH` with `"state": "active"` goes on.
- **Delete** is refused with `409 conflict` when the collection has a tape, as for the kind, and while a job of the collection has not ended, except one that is only scheduled. That one leaves the queue.
- **Folders.** `path` is an existing folder inside the storage folder, and no part of it is a link; otherwise the answer is `bad_request`. Without `include_subfolders` it has them. Who gets the files of folders inside each other is in [product.md](product.md). `409 conflict` if the folder is in a collection already or is left out, and if a job is writing a collection that would lose files. `POST /collections/{id}/folders/batch` takes several such entries in `folders`: if one of them is refused, none is added, and the message names it.
- **`copy_places`** has the places of copy 2 and copy 3, in this order, whatever `copies` says. `""` is a copy without a place, and what is left out at the end has none. An unknown place is `bad_request`. `size_bytes` of a folder is `null` until a scan has gone through all of it.

- **`next_at`** of a snapshot collection is when the next snapshot begins by itself. [product.md](product.md#taking-a-snapshot), "The schedule of the snapshots", has the rule. It cannot be sent. It is `null` before the first snapshot, while a job takes one, and while the collection is stopped, kept for later or without files.
- **`POST /collections/{id}/snapshot`** is `POST /jobs` with `kind: "snapshot"`. If the next snapshot is scheduled, the answer is that job, which begins now, before the rest of the queue. Otherwise it is a new job at the end of the queue. `409 conflict` with `details.job` if one has joined the queue or runs already.
- **`GET /collections/{id}/snapshots`** has the complete ones, the newest first. Those with the same `chain` are a chain; `tape` is the tape that lists the snapshot. If `chain_tapes` is above 1, a chain can go on on the next tape. `needs` has the other tapes with files of the snapshot, the earliest first, and is an empty list for a chain on one tape. `copies` has the tapes of the other chains that have the same snapshot, each with its own `chain` and `needs`; `lacks` is how many of its files such a chain does not have. A restore asks for as few tapes as it can and also uses other chains, so its plan (`dry_run`) can name fewer tapes than `needs`. It is `404 not_found` for another kind.
- **`GET /collections/{id}/snapshots/files`** has the folders and files directly in a folder as a snapshot had them. `as_of` chooses the snapshot as for a restore, and without it, it is the newest one. `only` leaves a part: `new`, `changed` and `left_out` compare the snapshot with the one before, `deleted` and `replaced` with the next one, so what they list can come back from this snapshot. They are `bad_request` for the newest one. `folder` has the totals of the whole folder, and for the storage folder these are the numbers of `GET /collections/{id}/snapshots`. `q` lists files in all folders below. What was left out is in the list with `left_out: true` and without a size.

```json
[{"id":2,"collection":"projects-docs","tape":"T009","taken_at":"2026-09-30T00:00:00Z","kind":"changes","size_bytes":31000000000,"files":22240,"new":312,"changed":1204,"deleted":88,"left_out":0,"copies":[{"copy":2,"tape":"T109","kind":"full","size_bytes":340000000000,"lacks":2}]},
 {"id":1,"collection":"projects-docs","tape":"T009","taken_at":"2026-06-30T00:00:00Z","kind":"full","size_bytes":322000000000,"files":22016,"new":22016,"changed":0,"deleted":0,"left_out":0,"copies":[]}]
```

- **Preview.** Send `collection` with what changes, or `kind` and `folders` for a collection that does not exist. `folders` replaces all folders. The numbers count everything on the NAS, also what is on tape, except `waiting_bytes`, `later_bytes` and `tapes_needed`. `later_bytes` is what is kept for later; files that would be new in the collection follow `archive.new_items`. `marked_items` is a part of `items`. The numbers are exact if `estimated` is `false`, which needs a complete scan of every folder. `known` says for each folder what there is instead: `totals` from the first three levels of the storage folder, the `part` that a scan has found so far, or `nothing`. A number that cannot be told is `null`: with `totals`, that is always `marked_items`, `items` when they begin below the third level, and `packs` when the limit for small files is none of 0, 64 KiB, 1 MiB and 16 MiB. `tapes_needed` follows the rules of "Filling tapes" in [product.md](product.md#filling-tapes) for everything that waits, whether enough waits or not, and counts only new tapes. With `estimated` it goes by size. `too_large_items` are the items that fit on no tape.
- **Preview of a snapshot collection.** `chain` says what the block `snapshot` means: how much room for changes a chain of `chain_tapes` tapes has after the full copy, how many snapshots it gets, and how often there is a new full copy and a new tape. [product.md](product.md#taking-a-snapshot), "What the number of tapes means", has the rules. `snapshots` is also how many of them can lack files if one tape is lost. Without a drive that writes, the numbers are for LTO-5 and `assumed_generation` is `true`. If `too_large` is `true`, the collection gets no snapshot, and `tapes_needed` says how many tapes a full copy would take. `chain` is `null` for the other kinds and as long as `bytes` is `null`.
- **Exporter.** The block `exporter` is `{address, time_limit_minutes, max_bundle_bytes}`, for the kinds `archive` and `photos`. It is `null` without an exporter, and `"exporter": null` in a PATCH removes it. [exporters.md](exporters.md) says what an exporter is, and [product.md](product.md#summaries), "Summaries", what tapeshelf does with it. After a change of the block, a write job in the queue gets or loses its step `summary`.
- **`GET /collections/{id}/summary/entry?path=`** is the panel of an entry on the page Summary. `path` is below the storage folder, exactly as the summary has it, and a path without an entry is `404 not_found`. `on_tapes` has every tape with something of the files, also one that is lost: first those that count, and `counts` says which. `restore_tapes` are those for which a restore of the path asks, in its order, by the rules of `POST /jobs`; it is empty if `restorable` is `false`. Of a folder, the sizes are an estimate, as on the page Find and restore. `versions` are the entries of the same group with this one, in the order of their editions, at most 200; it is empty for an entry that stands for itself. To restore it, send `POST /jobs` with `file_id` and `version` in `files`, or with the collection and the path of the folder, with the storage folder before it, in `folders`.
- **`POST /collections/{id}/summary/update`** answers `202` before the exporter does; `running` in the answer says so, and `summary.updated` comes at the end. It is `409 conflict` without an exporter, and while the exporter is being asked already, also by a write job. It needs `queue`, like `POST /scan` and `archive`: it begins work that changes no setting and nothing of the user.
- **`POST /collections/{id}/summary/test`** asks `GET /` of the exporter and stores nothing. An exporter that does not answer within 10 seconds is no error of the request: `ok` is `false`, and `detail` says why. It needs `manage`, because it opens a connection to any `address` that the body has, and only who may set the address may do that too. Without `address`, it is the one of the collection.
- **A summary** is `{collection, exporter, running, last, failure}`. `last` is the last good answer and stays when a run fails; then `failure` is `{at, reason, took_seconds, message}`, until a run is good. `reason` is `write` or `update`.

```json
{"collection":"retro-games","exporter":{"address":"http://romm-exporter:8080","time_limit_minutes":10,"max_bundle_bytes":8589934592},
 "running":null,
 "last":{"at":"2026-12-18T18:00:00Z","reason":"update","took_seconds":48,"exporter":"romm","exporter_version":"0.1",
   "generated_at":"2026-12-18T18:00:00Z","entry_one":"game","entry_many":"games","entries":1790,"kept_entries":0,"things":1594,"pictures":1716,
   "picture_files":{"ready":1500,"waiting":200,"left_out":1,"missing":0,"trouble":null},
   "entries_without_path":0,"left_out_entries":0,"items_without_entry":256,"problems":[{"line":null,"file":"pictures/12.png","reason":"it is not a JPEG, PNG or WebP"}],"more_problems":0},
 "failure":null}
```

- **`things`** is how many things the entries describe, also the kept ones, if all versions of one thing count as one. Without versions it is the sum of `entries` and `kept_entries`.
- **`picture_files`** is how far the small pictures are that tapeshelf makes after an answer. It counts different pictures, while `pictures` counts entries. `ready` are there, and `waiting` will be made soon; if nobody works on them, `trouble` is a sentence that says why. `left_out` cannot be used, and `problems` says why. `missing` were lost and come with the next answer. It is `null` for a moment after an answer and after a start, and if this instance makes none, as the demo.

- **Volumes** are those that a job has begun or is going to write. `GET /collections/{id}` and `GET /collections/{id}/volumes` also have those that are only planned for what waits, without a job. Their state is `planned`, `capacity_bytes` is that of a tape that the drives write, and the copies are `planned`. `planned_bytes` is what a volume gets, also an open one, and `missing_bytes` is how much more has to wait before that happens by itself: "needs 37 GB more". `too_large` lists the first 100 items that fit on no tape. `GET /collections`, the answers to a change and the event `collection.updated` make no plan, because it goes through all items that wait: there `planned_bytes`, `missing_bytes` and `too_large` are `null`. A plan is made for each answer and stored nowhere. Nothing is planned without a drive that writes, for a collection that is stopped or for later, and for snapshots.
- `stats.volumes` counts only those that have a tape. `used_bytes` and `capacity_bytes` are those of the first copy that counts. A copy is `queued` as soon as a job has a number for its tape, also while the tape that it replaces is lost; `GET /tapes/{id}` still says so. It is `written` as soon as its tape is formatted; until the first files on it count, `written_at` of the tape is `null`, and `on_tape` of Overview and the exposure leave the volume out. The tape of a `lost` copy is lost, damaged or destroyed.

- **Archive.** `POST /collections/{id}/archive` is `POST /jobs` with `kind: "write"`; see "How a write works". Two requests at the same time make one job, and the second one is `conflict` with `details.job`. With `?dry_run=true`, nothing is stored, and the answer is what the job would write at this moment, or the same error that the request without it gives:

```go
type ArchivePlan struct {
    Collection, Title string // the title of the job
    Volume ArchiveVolume     // what the job writes first
    NextVolumes    []ArchiveVolume // the same job writes them afterwards, because enough waits for each of them
    WaitingVolumes []ArchiveVolume // not enough waits for them; see MissingBytes
    Later    ItemAmount      // left out, because it is kept for later
    TooLarge []struct { Path string; SizeBytes, RoomBytes int64 } // left out, because no tape has room; the first 100
    MoreTooLarge, TapesNeeded int
    BlankTapes *int          // null if nobody has counted them
}
type ArchiveVolume struct {
    Number int; FirstVolume *int; Tape *string; New bool; Items int
    Bytes, SizeOnTapeBytes, MissingBytes, WriteSeconds, VerifySeconds int64
    Closes bool // nothing more is added to it afterwards
}
```

### Scans

- **`POST /scan`** during a scan starts nothing twice and returns the one that runs. If that one waits for a job (`waits_for_job`), the new one takes its place. With `include_cloud`, another scan follows one that runs without it. The answer to a wrong path, a share that is gone or a folder without permission is not an error of the request: `problems` has it.
- **Progress.** `found` grows while the state is `walking`, and `expected_files` is what the scan before has found, so "about 80%" is possible from the second scan on. `to_read` is exact as soon as the state is `reading`. `folder` is where the scan is now, and `quiet_since` is there when nothing has come from it for a minute, so a slow scan and one that hangs can be told apart.
- **A second try.** Before a scan ends, it lists each share again that did not answer, if it answers now. For that, `state` goes back from `reading` to `walking`. If the share answers, `found` loses what the first try had counted there, and `to_read` can grow.
- **`emptied`** has the folders whose last files count as deleted since this scan, because tapes have all of them or because the user has confirmed it. The files are in `changes.deleted` too. The next scan does not repeat it.
- **`not_read`** has the folders in no collection that could not be read, with the time `at` when the scan tried. They need no answer and do not make a scan `incomplete`. First come at most 100 about which nobody has decided, and `more_not_read` counts the others of these; then at most 100 that are left out, on purpose or by a `pattern`. A folder of a collection is in `problems`.
- **`deletion`** of a problem is there if no file is left in a folder and tapes do not have all of them, with the reason `empty`, or `missing` if the folder itself is gone. It is also there with `mostly_gone`: the catalog came back from the tapes, and no scan has found at least half of its files in that folder since, whether tapes have them or not. Nothing counts as deleted then. `POST /scan` looks again. `POST /scan/confirm-deleted` with the `path` of the problem and the `version` of its `deletion` says that the files were deleted on purpose. It begins a scan, which marks them if everything is still the same. Afterwards `GET /changes/files` has them with the `tape_state` `never` or `older_version`, or `lost`.
- **A confirmation that comes too late** is refused with `409 conflict`, and no scan begins: there is a file again, something else is mounted, another tape has a file or one was lost, or the last scan has no such problem. While a scan runs, it is `409 conflict` as well, and `503 source_unreachable` if the share does not answer. If something changes after the answer, the scan marks nothing and has the problem again, with a new `version`. An answer is not kept: after a scan that was cancelled or interrupted, send it again.
- **`changes.moved`** counts files with a new path. They are also in `new` or `returned`, because the new path is.
- **`result`.** With `incomplete`, everything that could be judged is recorded, and the rest of the catalog stays as it was. After `cancelled`, no file counts as deleted, except those that were marked in the last moment before it. A scan that the server has interrupted is repeated when it starts again, but only once.

### Items, files, search

| Method and path | Purpose | Response | Scope |
| --- | --- | --- | --- |
| GET `/collections/{id}/tree?path=` | the folders directly in a folder, with counts | page of `FolderNode` | R |
| GET `/collections/{id}/files?path=&status=&cursor=` | folders, items and files directly in a folder | page of `FolderEntry` | R |
| GET `/tapes/{id}/files?path=&order=folder\|written&cursor=` | contents of one tape | page of `TapeEntry` | R |
| GET `/files/{id}`, GET `/items/{id}` | versions and locations | `File`, `Item` | R |
| GET `/collections/{id}/items?path=&show=not_on_tape\|waiting\|later\|on_tape\|all&q=&cursor=` | the items in a folder, and the folders above items, with their choice | page of `ItemEntry` | R |
| POST `/collections/{id}/choice` | keep items for later, or tick them | `{version, changes}` → `Choice`; `?dry_run=true` | M |
| GET `/summaries?q=&collection=&tape=&cursor=` | search in what the exporters say: titles, descriptions, tags, fields | page of `SummaryEntry` | R |
| GET `/search?q=&collection=&include_deleted=&cursor=` | catalog search | page of `File` | R |

- **What a list shows.** `path` is an absolute path, and without it the list is that of the storage folder. First come the folders, then the files, both by name in the order of the bytes. An item that is a folder is a folder with an `item_id`. Folders of which neither the NAS nor a tape has anything are left out. A folder that the collection never had is `not_found`.
- **Counts** are files and not items, with everything below. `files` are on the NAS; `waiting_files` and `later_files` are two parts of them, and `gone_files` are not. `moved_files` of a folder are the part of `gone_files` that was moved and is not lost: the content is at another path of the collection, or on a tape that counts. If both numbers are the same, the folder was moved or renamed as a whole, and `moved_to` of its files says where they are. If a folder has both parts, its `status` is `waiting`, because something is still to be written.
- **`status`** of `GET /collections/{id}/files` is `not_on_tape`, `later`, `only_on_tape` or `deleted`; without it, the list has everything. [product.md](product.md#looking-at-the-catalog), "Looking at the catalog", says what they mean. A folder is in the list if a file anywhere below it matches.
- **`queued`** is a file that waits and that a job is going to write, and an item with such files, also where it is shown as a folder. Until the job begins to write, these are the items that it would take as things were when it was queued or when somebody last changed the choice. What a scan finds afterwards is `waiting`, although the job takes it too if there is room. A folder that only contains items is `waiting`.
- **`on_tapes`** says what the tapes have of this path, with earlier versions and deleted files, also if it was not read back yet or the tape is lost. `condition` and `copy_number` are there for that reason. Files that a tape has under another path count too, because they were moved or have the same content as one that was written, so a folder that was renamed has its tapes under both names. The old name of a file that was moved before anything was written there has none, and empty files count only where they were written. `GET /tapes/{id}/files` is about what is on the tape, so it has only what was written under the path.
- **Contents of a tape.** `order=folder` (the default) is the list above with only what was written to the tape, and the newest version of each file there. `order=written` has every file below `path` in the order of its place, with each version, and no folders. Both show a file at the path that it had when it was written. `/_tapeshelf/` is not in them. How large it is says `own_bytes` of the tape: the files that describe the tape now, except for the small `tape.json`. Descriptions that newer ones have replaced still take room on the tape and are not counted. It is null for a tape from before tapeshelf kept this number, until a job writes to the tape or a check reads it.
- **`pack`** is the number of the tar file in the catalog, or empty. 
- **`meta`** has what the settings `keep_owner`, `keep_mime` and `keep_xattrs` let tapeshelf keep, see "Owner, type and extended attributes" in [product.md](product.md#owner-type-and-extended-attributes). Each part can be missing on its own. The owner is two numbers, because tapeshelf does not know the users of the NAS. The values of extended attributes are not in any answer: they can be secret, and a token that may only read should not be a way to get them. Of a photo or a video in a Photos collection it also has what the file says about itself.
- **Pages.** One request reads only a part of the catalog. With a filter or in a search, a page can therefore be short or empty although there is more: go on until `next_cursor` is `null`. Files that a scan adds or removes meanwhile never make an entry come twice or go missing.
- **Search.** [product.md](product.md#looking-at-the-catalog), "Looking at the catalog", has the rules. `q` has at most 200 characters, and at least one that is not a space; otherwise the answer is `bad_request`. An absolute path works too. Files that are not at their path on the NAS any more need `include_deleted=true`. The results are files, in the order in which tapeshelf found them on the NAS; `item_id` leads to the item.
- **Search in summaries.** `GET /summaries` has the same rules for `q`, and looks in the title, the subtitle, the year, the description, the tags, the edition and the fields. The entries come by collection and then by path, also those whose file is gone from the NAS. `file_id` is `null` for a folder. To restore what an entry is about, send `POST /jobs` its `file_id` as one of `files`, or else its `collection` and `path` as one of `folders`. `group` is the same for all versions of one thing.

  ```json
  {"items":[{"collection":"retro-games","path":"/storage/games/retro/psx/Tomba! (USA)","file_id":null,"title":"Tomba!","subtitle":"PlayStation","year":1998,
    "group":"psx Tomba!","edition":"USA","picture":"/api/v1/collections/retro-games/summary/pictures/5f1c…?v=0a7d",
    "tapes":[{"tape":"T007","name":"Retro Games Vol. 1","condition":"ok"}],"on_nas":false,"kept":true}],"next_cursor":null}
  ```
- **Names that are not UTF-8** have U+FFFD in place of the wrong bytes. Such a file has its `id`, and a search finds it, but a folder with such a name cannot be opened with `path`.

**Choosing items.** [product.md](product.md#choosing-what-goes-on-tape), "Choosing what goes on tape", has the rules. What it does not say:

- **The list** is for one folder: first the folders that have items inside, by name, each with the sums of everything below (`now` waits for a tape, `later` is kept back), then the items directly in it, the newest `changed_at` first. An entry is `{folder, item}`, and one of the two is `null`. Without `path` it has the folders of the collection, whatever `show` is. With `q` it has no folders, but all items in the folder and below whose own name contains the text.
- **`show`** is `not_on_tape` without a value: every item with something to choose. `waiting` and `later` are the two parts of it. An item that is completely on tape is in `on_tape` and `all` only, and its `choice` is `null`.
- **`changes`** is a list of `{item, choice}`, `{path, choice}` for everything in a folder, and `{all: true, choice}`, with `choice` being `now` or `later`. They apply in their order, so "everything later, then this folder" is two entries. `q` with `path` or `all` limits an entry to the names that the filter of the page shows. At most 1,000 entries. Either all of them are stored or none. The list can be empty or missing with `dry_run`, which then says how it is, and with `new_items`.
- **`?dry_run=true`** stores nothing and returns what the choice would give. The page uses it for "With this choice".
- **`version`** is that of the collection, which every saved choice raises if it changes something. With an old one the answer is `409 conflict`, also to a dry run, so that two open pages do not overwrite each other. A scan does not raise it. An item that a scan finds in the meantime is no conflict: an entry for its folder or for everything is for it too. If an item of the list is gone or has become another one, the answer is `409 conflict` with the numbers of all such items in `details.items`. A choice for a Snapshot collection is `bad_request`.
- **`tapes_needed`** goes by the size of `now` alone, less the free space of the open volumes. It does not matter whether enough waits to begin a volume; `GET /collections/{id}/volumes` says that. Without a drive that writes it is `null`.
- **`jobs`** are the jobs that follow the choice, because they have not begun to write. Their title and their size are those of the new choice. `removed_jobs` are those that had nothing left to write: one in the queue is gone, and one that was waiting for its tape is `cancelled`.
- **What a job is writing** is left alone, like an item that is completely on tape. It stays in `now`, and its `choice` stays `now`.
- **`new_items`** in the choice, `now` or `later`, sets `archive.new_items` in the same step, for a page that has both. Who sends the choice without it leaves the setting as it is.
- **`archive.new_items`** of `PATCH /collections/{id}` sets what new items are, and does not change those that are there. `POST /collections` takes it too; with `later`, every item of the new collection starts as later.

### Photos and previews

| Method and path | Purpose | Body → response | Scope |
| --- | --- | --- | --- |
| GET `/collections/{id}/photos/months?tape=&q=&cursor=` | month buckets with counts and tape | → page of `MonthBucket` | R |
| GET `/collections/{id}/photos?month=&tape=&q=&cursor=` | photos in a bucket | → page of `Photo` | R |
| GET `/previews/{file_id}?px=&v=` | the image itself | → `image/jpeg` | R |
| POST `/collections/{id}/previews/load` | read the previews back that only a tape has | `{tape}` → Job | Q |
| DELETE `/collections/{id}/previews` | delete the previews that a tape has too | none | M |

Preview size, retention and GPS are set with `PATCH /collections/{id}` (the `photos` block).

- **The order** is from the newest to the oldest, of the buckets and of the photos in them. In a month with several buckets, the one without a tape comes first.
- **Each photo counts once**, whatever the number of copies. [product.md](product.md#photos-and-previews), "The page Photos", says which files are there. Photos that only a tape still has are included, with `nas_status` `deleted` or `left`. A collection of another kind has no such list: `not_found`.
- **`tape=none`** means the photos that no tape has yet. `q` works as in the search: each word is somewhere in the path, and accents and capital letters do not count.
- **The counts** of the buckets are exact for the same `tape` and `q`, because the grid computes the height of each month from them. Without `q`, all buckets come at once. With `q`, one request compares only a part of the files: then `next_cursor` is not `null`, and the next page can have the same bucket again with more photos. Add them up until `next_cursor` is `null`. Only `files`, `size_bytes` and `gone_files` are parts then; `version` is that of the whole bucket.
- **`previews_tape`** of a bucket is the tape for `POST …/previews/load`: one that has the previews that are missing here. Of several, it is one that nobody doubts, then the one in a drive, then one at home. It is also there for photos that are gone from the NAS if nobody knows what the tapes of their volume have, as after `previews.db` was lost. It is empty if nothing is missing that a tape can have.
- **The pages of one month** have every photo once. If the photos of this month change in between, because somebody has read a date, or a tape has them now, the next page is `409 conflict`: begin again without a `cursor`. Without `month`, the list goes on after such a change, and a photo that has moved can come twice or not at all.
- **`meta`** of a photo is that of the version that the list shows. If only an earlier version is on a tape and the file is gone, that is the earlier one.
- **`GET /previews/{file_id}`** answers with a JPEG, whatever the photo was. It has no metadata, so it never says where a photo was taken. Each collection has one size, so `px` changes nothing; it only has to be 96, 160, 256 or 400. The `url` in a `Preview` has a tag of the picture in `v`. With the current one, a browser may keep the picture for ever (`Cache-Control: private, max-age=31536000, immutable`); otherwise it has to ask each time (`private, no-cache`), and gets `304` if its `If-None-Match` has the `ETag`.
- **Loading previews** is a job of the kind `load_previews`; `POST /jobs` with `collection` and `tape` adds the same. It is `409 conflict` if all previews of the tape are here, if another job loads them already, or if the tape is lost or was replaced.
- **`DELETE …/previews`** deletes only what is safe on a tape; [product.md](product.md#photos-and-previews), "Which previews stay here", says what that means. It answers `204` when the previews are gone, and the disk gets the room back some moments later. It is `409 conflict` if there are previews but none of them can go, and while a job loads previews of the collection.
- **Both are followed** with `previews.progress`: the buckets and the photos have another `available` then, and `GET /catalog` other numbers.
- **Without a preview** the answer is `404 not_found`, and `details.reason` says why: `not_made` yet, `not_possible`, only `on_tape`, or `no_photo`. A file that does not exist has no `reason`.

### Tapes

| Method and path | Purpose | Body → response | Scope |
| --- | --- | --- | --- |
| GET `/tapes`, GET `/tapes/{id}` | list, one | → `Tape` | R |
| PATCH `/tapes/{id}` | note, place | partial + `version` → `Tape` | M |
| GET, PUT `/inventory/blank-tapes` | blank tapes on the shelf, as somebody has counted them; 0 before that | `{count}` → `{count}` | R / M |
| POST `/tapes/{id}/check` | read-back check | → Job | Q |
| GET `/tapes/{id}/unreadable?lost=true&cursor=` | what the last check could not read, and where else it is | page of `UnreadableFile` | R |
| POST `/tapes/{id}/copy` | the next copy that is missing, or one more | `{copy?: 2\|3, place?}` → Job, or `CopyPlan` with `?dry_run=true` | Q |
| GET `/tapes/{id}/recovery-plan` | where each file still exists | → `RecoveryPlan` | R |
| POST `/tapes/{id}/lost` | mark lost, damaged or destroyed; `conflict` while a job that needs it is in the queue or at work | `{reason?: lost\|damaged\|destroyed, version?}` → `Tape` | M |
| POST `/tapes/{id}/found` | undo "lost" | `{version?}` → `Tape` | M |
| POST `/tapes/{id}/keep` | a replaced tape counts again, as one more copy | `{version?}` → `Tape` | M |
| POST `/tapes/{id}/rebuild` | rebuild the volume | `{wait_for_copy: bool}` → Job | Q |
| GET `/tapes/{id}/missing?cursor=` | what a rebuilt tape lacks, and where else it is | page of `UnreadableFile` | R |
| POST `/tapes/{id}/retire` | what happens to an old tape; `later` marks the tape the next time it is in the drive | `{disposition: keep\|later\|discard, missing_files?, give_up_unknown_files?, version?}` → `Tape` | M |

- **The list** has every tape that was ever formatted, by number. The number that a queued job has is not a tape yet; it is in the volumes of its collection.
- **`state`** is explained in [product.md](product.md#states-of-a-tape), "States of a tape". `check_due` hides whether the tape is open or full.
- **`no_end`** is `true` if the tape has no end of data, as after a power cut while it was written. [product.md](product.md#a-tape-without-an-end-of-data), "A tape without an end of data", says what that means. It stays so for good. The `state` becomes `damaged`, or `retired` if nothing on the tape ever counted. A tape that is `lost` or `replaced` keeps its state, and is `damaged` after `found` or `keep`.
- **`place`** is the id of a place. Only a tape that does not exist any more can have none, so `""` is refused. A change of the place means that the tape is there now, as with `/tapes/{id}/arrive`; "Places and trips" has the rules. To send the place that the tape has already changes nothing.
- **`trip`** is the trip on which the tape is on the way, or `null`. `place` is where it was last seen until somebody confirms its arrival.
- **`recovery-plan`** works for every tape, also for one that counts: then it says what would be lost with it. Each file on the tape is in exactly one of `on_nas`, `on_tapes` and `nowhere`. It looks at every file, so ask for it once and not in a loop. `on_nas` is as of the last scan, which compares most files only by size and date; whoever copies a file compares it with its sha256 again.
- **What speaks against these numbers** is in it too. `not_seen` has the folders of the collection that the last scan could not judge: their files count in `on_nas`, but nobody knows whether they are there. `other_tapes` has the tapes behind `on_tapes`; `away` says that somebody has to bring one of them. `rebuild_refused` is why `/tapes/{id}/rebuild` would be refused now. It is empty if nothing speaks against it, and while there is a `rebuild_job`.
- **`damage`** in it says what a tape still has that is damaged or has failed its check: `{"read_at": "2026-12-15T18:02:11Z", "percent": 71, "readable": {"files": 10763, "bytes": …}, "unreadable": …, "not_read": …, "on_nas": …, "on_tapes": …, "only_here": …, "nowhere": …, "other_tapes": […]}`. It comes from the last check, also from one that was cancelled, and never needs the tape again. `read_at` is when that check began, and `percent` how far along the tape its first unreadable file is. Each file on the tape is in one of `readable`, `unreadable` and `not_read`. Each one of the last two is also in one of `on_nas`, `on_tapes`, `only_here` (not read, and nothing else has it) and `nowhere` (unreadable, and nothing else has it). It is `null` for every other tape, and if nobody has read the tape since something happened to it; `check` does that then.
- **How long a rebuild takes** is in it too: `rebuild_reads` are the sources that the job reads into `/staging` first, in its order, each with `tape` (empty for the NAS), `bytes`, `seconds` and `away`, and `write_seconds` and `verify_seconds` are for the new tape. One drive does one after the other, also with two, so the job takes about the sum, without the tapes that are `away`: those are read only with `wait_for_copy`. Each is `0` if nobody knows. [product.md](product.md#rebuilding-a-volume), "Rebuilding a volume", says how each is counted.
- **`snapshots`** in it is for a tape of snapshots, and `null` for every other one: `{"on_tape": 3, "also_elsewhere": 1, "tapes": ["T109"], "newest_on": [{"tape": "T109", "lacks": 2}], "begins_again": true, "next_at": "2026-12-30T01:00:00Z", "job": null, "refused": "", "chain": null}`. Such a tape is never rebuilt, so `rebuild_refused` always says so. If `newest_on` is empty, no other tape has the last state of the folders: `POST /collections/{id}/snapshot` puts what is on the NAS on a tape at once, unless `refused` says why not, and `next_at` is when that happens by itself. Nothing writes the older snapshots again; `also_elsewhere` says how many of them are on `tapes` with all of their files.
- **`chain`** in `snapshots` is for a chain on several tapes, and says what is left of it without this one, before the tape is marked and afterwards: `{"tapes": ["T009", "T010", "T011"], "place": 2, "needed_by": ["T011"], "whole": 3, "lacking": 4, "gone": 0, "lacks": {"files": 214, "bytes": 5200000000}, "lacks_elsewhere": {"files": 180, "bytes": 4100000000}}`. Each snapshot of the chain is in one of `whole`, `lacking` and `gone`, also those on other tapes than this one, and `needed_by` are the later tapes that need it. `lacks` counts a file that several snapshots have as it was once, and `lacks_elsewhere` is the part of it that a tape of another chain still has. For a chain on one tape, `chain` is `null`.
- **`keep`** is for a tape with the state `replaced` that was found, or that can be read after all. It becomes the first copy of its volume that nobody has or makes, 2 or 3, gets no more files, and its check is due at once. It is refused with `conflict` for every other tape, for one that was never complete, that has snapshots or whose files are in another volume now, and if the volume has every copy. If the tape in its place has other volumes too, or still gets files, `older_copy_of` names that one.
- **`retire`** decides about a tape in whose place there is another one, and never erases anything. `keep` is the same as `/keep`: a tape that was marked as damaged before another one took its place is `damaged` again, and counts only after a check that reads all of it. `later` puts off the note on the tape until it is inserted the next time. `discard` makes it `retired`; no old tape becomes that by itself. It is `conflict` for a tape that nothing has replaced, and `discard` also while a job needs the tape (`details.job`), and if `missing_files` is not the number of files on it that are neither on the NAS nor on another tape that counts; `details.missing_files` has that number. Without `missing_files`, it is 0. Files count as on the NAS after a recovery until a scan has looked, and `discard` does not refuse that. So look at `not_seen` in `GET /tapes/{id}/recovery-plan` first.
- **What `discard` also refuses** with `conflict`, as the button "Nobody needs it" does; the message says what helps instead:
  - No newer tape with the same volumes counts any more, so this one may be all that is left, also if every file is on the NAS now. Make a new tape first.
  - The tape has a snapshot that is on no other tape that counts.
  - Snapshots on later tapes of the same chain need files of the tape. `details.needed_by` has these tapes.
  - The catalog may lack files of the tape, for example because the list on it was damaged when the catalog was recovered. Then `missing_files` cannot be about all of them. Check the tape first; one with the state `replaced` needs `keep` before that. Or send `"give_up_unknown_files": true` to give up these files too. The field is only for this case: it changes nothing if the catalog knows every file, and none of the other refusals goes away with it.
- **`mark`** is the note on an old tape that says what has become of it, or `null` for a tape that needs none: `{"state": "partly", "text": "PS5 Vol. 2 · replaced by T012", "missing": ["file"], "at": "2027-01-09T21:14:00Z"}`. tapeshelf writes it by itself. [product.md](product.md#old-tapes-after-the-replacement), "Old tapes after the replacement", has the rules.
- **`check`** adds a job that reads the whole tape; "Jobs and the queue" says how it works. It is refused with `conflict` for a tape without anything on it, for one that is lost, destroyed, replaced or retired, if no drive can read it, and while there is another check of it. A tape in another place is not refused: the job waits for it.
- **`copy`** adds a job that copies a full tape to a blank one. [product.md](product.md#copying-a-tape), "Copying a tape", says what it does and when it is refused with `conflict`: `details` has `needed_bytes` and `free_bytes` if the staging folder has not enough room, and `job` if one makes this copy already. tapeshelf adds the jobs for the copies that a collection keeps by itself. With `?dry_run=true`, nothing is stored, and the answer is a `CopyPlan`:

  ```go
  type CopyPlan struct {
      Title, Tape string   // "Copy 2 of PS5 Vol. 1", "T001"
      Copy int
      Wanted bool          // the collection keeps that many copies
      NewTape string       // the number that the copy gets
      Continues bool       // it goes on with a tape that an earlier job has begun
      Place string         // where the copy belongs, or ""
      TwoDrives bool       // straight from one tape to the other, so NeededBytes and ReadSeconds are 0
      Files, Bytes int64
      Staging struct { NeededBytes, FreeBytes int64 }
      ReadSeconds, WriteSeconds, VerifySeconds int64
      BlankTapes *int      // null if nobody has counted them
  }
  ```
- **`unreadable`** has the files that the last check could not read, in the order in which they were written. Each one says whether the NAS has the same content now, and which other tapes that count have it: their number, their place, when the file was read back there, and whether that tape is `suspect` itself. A file that is larger than a tape has one entry for each part; then `tapes` has all that are needed for that part. With `lost=true`, the list has only files that are nowhere else. A check that can read a file again takes it off the list.
- **`version`** in `lost` and `found` is that of the tape on which somebody has decided it. If the tape has another one by now, the answer is `conflict` with `details.version`, as for a `PATCH`. A script can leave it out.
- **`lost`** only records what happened, and never queues a job. "Mark lost and rebuild" records it and opens the plan, from which `/tapes/{id}/rebuild` starts the job. It is refused while a job needs the tape. "Damaged" is undone by a check without errors, not by `found`.
- **`rebuild`** adds a job that makes a new tape in place of a lost, damaged, destroyed or suspect one. [product.md](product.md#rebuilding-a-volume), "Rebuilding a volume", says what it does and when it is refused with `conflict`: `details` has `needed_bytes` and `free_bytes` if the staging folder has not enough room, and `job` if one rebuilds the volume already. Without `wait_for_copy`, the new tape is made without the files that are only on tapes which are away. It is the same as `POST /jobs` with `{"kind": "rebuild", "tape": "T001", "wait_for_copy": false}`. The `tapes` of the job are the old one and the new one, and `recovery-plan` has it as `rebuild_job`. A tape that counts and has `missing_files` gets no new tape: the job looks once more for these files and adds them to it, and its `tapes` has only that one. `POST /jobs` then needs `"missing_only": true`, which `POST /tapes/{id}/rebuild` finds out by itself. tapeshelf adds such a job by itself when a tape that has some of the files is in a drive.
- **`missing`** has what a rebuilt tape lacks, with the same fields as `unreadable`. A file with `"on_nas": false` and no `tapes` does not exist any more. `missing_files` of a tape is the length of the list.
- **`written_at`** is the last time, and `null` while the tape has no files. `last_check_at` is `null` until the whole tape was read back once more after it was written. `failed_check_at` is when the last check began that has failed after `last_check_at`; it is `null` if there is none, also after a check that has passed since, and after something has happened to the tape that makes nobody know what the check has found, such as a write error. `next_check_at` is `null` for a tape that does not count any more.

### Places and trips

| Method and path | Purpose | Body | Scope |
| --- | --- | --- | --- |
| GET, POST `/places`; PATCH, DELETE `/places/{id}` | places (names only) | `{name, distance_km}`; PATCH also `has_drive`, with `version` → `Place` | R / M |
| GET `/trips`, GET `/trips/next` | history, next trip | → `[]Trip`, `Trip` | R |
| PATCH `/trips/{id}` | from, to, date, tapes | partial + `version` → `Trip` | M |
| POST `/trips/{id}/pack` | tapes left the house | `{tapes?, version?}` → `Trip` | M |
| POST `/trips/{id}/arrive` | confirm all, or some | `{tapes?}` → `Trip` | M |
| POST `/tapes/{id}/arrive` | the tape is here | `{place?}` → `Tape` | M |

[product.md](product.md#where-a-tape-is-and-where-it-belongs), "Where a tape is and where it belongs" and "Trips", has the rules. What it does not say:

- **Places.** The id is made from the first name, as for collections, and never changes. Names are different from each other, also without regard to capital letters, and have at most 60 bytes. `distance_km` is 0 to 20000, or `null` if it is not known. `"has_drive": true` takes the drive away from the other place; `false` is refused. `409 conflict` for a DELETE says what is still there, and `details.tapes` has the tapes.
- **`GET /trips`** has every trip that somebody has changed or packed, the newest first. `GET /trips/next` is the planned one, or a proposal (`"proposed": true`) with the id that it will have. The first PATCH or pack stores it. Without a second place, `to` is `""`.
- **PATCH** with another `from` or `to` gives the trip a new proposal of tapes, unless `tapes` is there too. `tapes` replaces the list. A new `from` that is the `to` of the trip, without a new `to`, turns the trip around, and so does a new `to` in the same way. After packing, only `tapes` can change, and an empty list undoes the packing: the answer is then the next trip.
- **pack** without `tapes` takes those that are ready, and is refused if there are none. With `tapes`, each of them must be ready, or nothing changes. Send the `version` that you have shown to a person: if somebody has changed the trip since, the answer is `409 conflict`.
- **arrive** without `tapes` confirms everything that is still on the way. A tape that has arrived already is not an error; one that is not on the trip is.
- **`POST /tapes/{id}/arrive`** without `place` means where the trip of the tape goes, or else where the tape belongs, or else where it is already. Send the place if you know it, as the page `/tapes/{id}` behind the code on the case does.
- **Exposure** has `places` only for places where something has its only copies. A volume can be in two of them: an older tape can have files that the newer one lacks, and be somewhere else. So `volumes` of the places can add up to more than `volumes`; `bytes` never do.

### Labels

| Method and path | Purpose | Body → response | Scope |
| --- | --- | --- | --- |
| GET, PUT `/labels/layouts/{kind}` | sheet geometry; `cartridge`, `case`, `insert` or `old_tape` | `LabelLayout` | R / M |
| GET, PUT `/labels/case-form` | whether the cases get stickers (`case`) or paper inserts (`insert`) | `{form}` | R / M |
| POST `/labels/sheet` | what would be printed where | `LabelRequest` → `[]LabelSheet` | R |
| POST `/labels/pdf` | the PDF; marks tapes printed and advances "start at" | `LabelRequest` → `application/pdf` | M |
| POST `/labels/test-print` | alignment sheet, records nothing | `{kind?}` → PDF, without `kind` one page for each sheet in use: cartridges, the chosen form for the cases, and the stickers for old tapes while there is an old tape | R |

`LabelRequest` = `{select: "unprinted" | "all" | "tapes" | "next_blank", tapes?, count?, kinds: ["cartridge","case","insert","old_tape"], start_at?}`, such as `{"select": "unprinted", "kinds": ["cartridge", "case"], "start_at": {"cartridge": 5}}`. [product.md](product.md#labels), "Labels", says which tapes these are and when a label counts as printed.

- **The same request to `/labels/sheet` and `/labels/pdf`** gives the same labels in the same places, as long as nothing changes in between. The PDF has the sheets with a cell in the state `now`, those for cartridges first, then those for cases and inserts. An insert has a sheet of its own.
- **`old_tape`** is the sticker for a tape that has a `mark`. `unprinted` and `all` are those tapes for it, any other tape is `conflict`, and `next_blank` is `bad_request`. With `"select": "tapes"`, a choice of old and other tapes gives the old ones only `old_tape` and the others only the other kinds, as the page Print labels does. Old tapes alone get every kind that is asked for.
- **`start_at`** is the first free label on the sheet of a kind, for this request. Without it, it is `next_free` of the layout. The PDF stores the label behind its last one as `next_free`.
- **A lost answer of `/labels/pdf`:** repeat the request with the same `Idempotency-Key` within 24 hours. The PDF is small enough to be kept, except for stickers together with inserts for more than about 150 tapes, and nothing is printed twice. Without a key, or if the server stopped in between, name the tapes (`"select": "tapes"`, or the same `next_blank` again) and where the print began (`start_at`). That gives the same PDF again and leaves everything as it was after the first one.
- **PUT** needs all fields of the layout, and `version`. The version changes with every print, so nobody sets `next_free` back without having seen the print. Until the first change, the layout is that of the most common sheets, with the version 1.
- **Refused** with `conflict`: nothing to print, a destroyed tape, and cartridge labels with a barcode for `next_blank`. At most 200 tapes in one request; more are `bad_request`.
- **`url`** of a cell is the address in the QR code, or empty if there is none.

### Jobs and queue

| Method and path | Purpose | Body → response | Scope |
| --- | --- | --- | --- |
| GET `/jobs/not-queued` | what waits without a job, and why | → `[]NotQueued` | R |
| GET `/jobs?state=&cursor=` | running, queue, history; `state` is one or more states, separated by commas | → page of `Job` | R |
| GET `/jobs/{id}` | detail | → `Job` | R |
| GET `/jobs/{id}/log` | the newest 500 log lines, the oldest first | → `[]{at, text}` | R |
| GET `/jobs/{id}/flow` | how often the tape has waited for each source | → `[]JobFlow` | R |
| POST `/jobs` | create any job; `?dry_run=true` for a restore says what it needs | `{kind, …}` → `Job`, or `RestorePlan` | Q |
| POST `/jobs/{id}/pause`, POST `/jobs/{id}/resume` | pause after the current file | → Job | Q |
| POST `/jobs/{id}/cancel` | cancel a running job | → Job | Q |
| DELETE `/jobs/{id}` | remove a queued job | none | Q |
| POST `/jobs/{id}/move` | reorder | `{to: "front" \| "up" \| "down"}` → Job | Q |
| POST `/jobs/{id}/run-now` | start a scheduled job early | → Job | Q |
| POST `/jobs/{id}/skip` | leave it waiting, run the next | `{since}` → Job | Q |
| POST `/jobs/{id}/snooze` | delay the reminder | `{seconds, since}` → Job | Q |

How the queue works:

- One job runs per drive. A free drive takes the first job of the queue that is for it. `drives` has the drives that may run a job next: their role allows it, and they can read or write the tape that it needs. If the list is empty, the job waits in the queue, and the others go on. Then `blocked` says why and what would help, in a sentence such as "Only the drive HU1 can do this job, and its role does not allow that. Give it another role on the page Drives." It also says so if the only drive for a copy is not connected. Otherwise it is empty. [product.md](product.md#two-drives-at-work), "Two drives at work", says which of two drives gets a job. `position` counts the queue from 1, then the scheduled jobs in the order of their time; all other jobs have `0`.
- A copy can use two drives at once: `drive` writes, and `second_drive` reads the original. `second_drive` is empty for every other job, and when the copy does not need it any more. If such a job waits for tapes, it keeps no drive. Then `wait.drive` is the drive for the tape of the wait, and `wait.also` is `{"reason": "tape", "tape": "T001", "drive": "HU2"}` if the other drive needs one too, and otherwise null. [product.md](product.md#a-copy-with-two-drives), "A copy with two drives", has the rules.
- A job that waits or is paused keeps its drive, so nothing else starts there. `skip` frees the drive for the next job. A skipped job that waits goes on before the whole queue when a drive is free and what it needs is there. If its tape is inserted while the next job waits for another one, it gets the drive, and that job returns to its place in the queue.
- `pause` works on a running job, which is `pausing` until the current file is done, and on a waiting one. `resume` continues on the same drive, or at the front of the queue if the job was skipped or has `stopped`. While a job is `pausing`, `resume` takes the pause back.
- `cancel` works on every job that is not finished. A running one ends a moment later. `DELETE` is for a job that has never started.
- `move` changes the order of the queue. Moving the first job up or the last one down does nothing. Scheduled jobs join the end of the queue at their time, and `run-now` puts them to the front.
- `snooze` changes only `wait.snoozed_until`, which becomes `null` again at that time. `seconds` is 1 to 604800.
- `since` of `skip` and `snooze` is optional. It is `wait.since` of the job as you have seen it. If the job waits for something else by now, nothing changes, and the answer is `conflict`. The buttons of the web UI always send it.
- An action that does not fit the state of the job, such as removing a running one, is `conflict`, and the message says what the state is. The same happens if the job has begun since you read it.
- A step that has failed or has met a problem has the message in `detail`. A job has no other field for it: the reason why a job has `failed` is the `detail` of its step with the state `failed`.
- What a step asks for, such as a blank tape, is in `detail` only as long as the job waits for it. A step that is `cancelled` has a `detail` only if it says what the job has left behind.
- `warning` of a step that is `done` means that it could not do what it should, and the job went on; `detail` says what was wrong. The step `summary` has one if the exporter gives no new summary, and the step `verify` of a check if something on the tape is wrong.
- `rate_bytes_per_second` of a step is how fast it has moved its data, and stays in the history; `0` means that it has not measured anything. It is the average over the transfer alone, without formatting, mounting, positioning and the final sync. Because of that, the last part of a write may still be in the buffer of the drive (256 MB to 1 GB), and a short write looks a little faster than the tape is. The field of the same name in `progress` is the current rate of the last 30 seconds.
- `GET /jobs` lists first the unfinished jobs, then the history, the newest first. Jobs that finish while you read the history page by page do not shift it. Read all unfinished jobs in one page, because they can change their order.

The steps of each kind, in their order. A job that writes several tapes, or has to do something again, has some steps more than once, so `steps` can grow while it runs:

- `write`: `summary` if the collection has an exporter, `plan`, `format` for a new tape, `write`, `verify`, `finalize`, and from `plan` on once more for each further volume. See "How a write works".
- `snapshot`: `prepare`, `plan`, `format` for a new tape, `write`, `verify`, `finalize`.
- `snapshot_copy`: `plan`, `format` for a new tape, `write`, `verify`, `finalize`.
- `copy`: `read`, `format`, `write`, `verify`, `finalize`. With two drives there is no `read`, because the copy is written while the original is read. If only one of them is left after `format`, `read` comes then, before `write`. A copy that goes on with a tape that an earlier job has begun has no `format`.
- `rebuild`: `read`, `format`, `write`, `verify`, `finalize`. With `missing_only` there is no `format`.
- `migrate`: for each new tape, `read`, `format` and `write` for each old tape that goes onto it, then `verify` and `finalize`. `format` comes once for each new tape. With two drives, `read` comes only for what the old tape could not give.
- `restore`: `plan`, `read`, `verify`.
- `check` and `drive_check`: `verify`.
- `load_previews` and `catalog_rebuild`: `read`.
- `drive_test`: `format`, `write`, `verify`, `finalize`.
- `clean`: `clean`.

### Drives and migration

| Method and path | Purpose | Body → response | Scope |
| --- | --- | --- | --- |
| GET `/drives`, GET `/drives/{id}` | drives with health | → `Drive` | R |
| PATCH `/drives/{id}` | role | `{version, role}` → `Drive` | A |
| POST `/drives/{id}/eject` | eject | `{stay}`, optional: `loaded.stay` as you have seen it. Another tape in the drive is `conflict` and stays in | Q |
| POST `/drives/{id}/keep` | leave a tape in that would come out by itself | `{stay}`, optional, as for `eject` | Q |
| POST `/drives/{id}/clean` | wait for a cleaning cartridge | → Job | Q |
| POST `/drives/{id}/check` | read a few files of the tapes that other drives have written | `{tapes}`, optional → Job | Q |
| POST `/drives/{id}/adopt` | give jobs to this drive, in place of the others or next to them | `{mode: "replace"\|"add"}` → `Drive`, with `dry_run` → `DriveChange` | A |
| POST `/drives/{id}/dismiss` | hide the banner | → `Drive` | A |
| GET `/drive-agents` | the computers with drives that are connected, the last refusal and the last end of a connection | → `DriveAgents` | R |
| POST `/drive-agents/knocking/{id}/accept` | let a computer connect with the token that it has already; `id` is from `knocking` of `GET /drive-agents` | → `201`, the token without its secret | A |
| POST `/drive-agents/{token}/poweroff` | switch off a computer with drives; `token` is the name of its token | → 204 | M |
| GET `/drive-agent` | a computer with tape drives connects; see below | headers `Connection: Upgrade` and `Upgrade: tapeshelf-drive/1` → `101 Switching Protocols` | drive |
| POST `/migration/plan` | what-if; needs no drive | `{generation, keep_both, choices}` → `MigrationPlan` | R |
| POST `/migration/apply` | apply per-collection choices | `{version, generation, keep_both, choices}` → `MigrationPlan` | A |
| POST `/migration/collections/{id}/start` | copy a collection to new tapes | → Job (`migrate`) | Q |
| POST `/jobs/{id}/replace` | swap verified new tapes into the library | `{missing_files?, left_behind_files?, give_up_unknown_files?, keep_old?}` → `[]Tape` | A |

How a migration works:

- A plan is a function of what the library has and what somebody has chosen. `generation`, `keep_both` and `choices` may be missing; the answer has the suggestion for each, also for a choice that is not possible. `POST /migration/plan` changes nothing. The pages in the browser have the choices in their address instead, so they need no such request.
- `choices` is by collection: `finish_open` or `close_open` for an open volume, `start_at_amount` or `start_now` for the next one, and `new_chain` or `keep_chain` for snapshots. `options` of a collection has those that are possible. If it is empty, `choice` says what happens anyway.
- `apply` needs the `version` of the plan that you have read. If the drives, the tapes, the collections or the choices have changed since then, the answer is `conflict` with the new one in `details.version`. It is also `conflict` without a connected drive of the generation, and if the role of that drive does not let it begin volumes. With `keep_both: false`, it is `drive_busy` while a job works on the old drive. A choice that is not possible is `bad_request`.
- `apply` gives the new drive its jobs if it has none, in the same transaction, as `POST /drives/{id}/adopt` does. [product.md](product.md#the-plan-and-its-choices), "The plan and its choices", says how choices and roles work together and what happens to the jobs. Merging old tapes is not a part of `apply`; the plan only says with `can_merge` and `tapes_to_buy_if_merged` what it would need.
- Look at `only_old_drive_reads` before you give the old drive away: nobody can restore from these tapes without it.
- `start` copies everything on the old tapes of a collection to new ones, and reads these back. It has no body, and the answer is the job. `tapes` of it has the old tapes of the first new one, and that one at the end. [product.md](product.md#moving-a-collection-to-new-tapes), "Moving a collection to new tapes", has the rules. It is `conflict` in these cases, and the message says why:
  - no connected drive begins new volumes, nothing is on older tapes, or no drive here can read one of them
  - everything was moved already, and the new tapes wait
  - a collection of snapshots, or photos whose previews are only on the old tapes
  - another collection moves, or a job writes to this one or rebuilds a tape of it; the number is in `details.job`
  - the catalog may lack files of an old tape, because its list was damaged or was not read; `details.tapes` has it. Check that tape first. A copy and a rebuild of such a tape are `conflict` for the same reason
  - with one drive, not enough room in the staging folder; `details.needed_bytes` and `details.free_bytes` have both sizes
- A new tape has the state `standby` until something replaces the old ones, also during the job. It counts for nothing until then, and no file points to it. `GET /tapes/{id}/missing` lists what it lacks because nobody has the content any more; the job is `done` all the same. Meanwhile, nothing more of the collection is written: `GET /jobs/not-queued` has the reason `moving`, and a job for it is `conflict`.
- `replace` lets all new tapes of the collection count at once, or none. The answer has these and the old ones, as they are then. `keep_old` is `true` unless the request says `false`: an old first copy becomes copy 2 or 3 if the collection wants more copies than it has. [product.md](product.md#replacing-the-old-tapes), "Replacing the old tapes", has the rules. It is `conflict` in these cases:
  - the job is not `done`. Done means that every file on the new tapes was read back and has the `sha256` of the catalog
  - no new tape waits any more, for example because the same request came twice
  - an unfinished job needs the collection or one of its tapes; the number is in `details.job`
  - something on an old tape is on no new one that is good, or the catalog may lack files of an old tape; `details.tapes` has those old tapes
  - the new tapes lack files that nobody had, and `missing_files` is not their number; `details.missing_files` has it. Show the lists of `GET /tapes/{id}/missing` before you send it
  - an older copy that is marked as damaged has files that are neither on the NAS nor on a tape that counts, and `left_behind_files` is not their number. The job does not read such a tape, so these files are on no new one. `details.left_behind_files` has the number of all of them, 0 if there are none any more, and `details.tapes` the tapes
  - the catalog may lack files of such a tape, for example because the list on it was damaged when the catalog was recovered. Nobody can say how many these are. `details.tapes` has the tapes. If you can still read the tape, restore what only it has first, with `allow_damaged_tapes`; or send `"give_up_unknown_files": true`. The field is only for this case, as in `retire`: none of the other refusals goes away with it

How a computer with tape drives connects ([drive-agent.md](drive-agent.md) has the protocol after the upgrade):

- The answer is `101`, and the connection then carries HTTP/2 with the roles turned: tapeshelf sends the requests. Its drives join those of the NAS in `GET /drives`, and stay there while the connection lasts, also through a recovery of the catalog and during the setup.
- Without the upgrade it is `426 upgrade_required`, also when a reverse proxy has not passed on `Upgrade` and `Connection`; the message says so. With another number than the one in `details.protocol` it is `426` too, and the message names the version of both programs.
- `401` and `403` are as for every request. A token without `drive` gets `403`.
- Another connection with the same token is asked whether it still answers, for at most five seconds. If it answers, the new one gets `409 conflict` with its address. If not, it is closed, and the new one counts.
- A drive whose serial number another computer or the NAS itself has already is left out, and the other drives come.
- Revoking the token closes the connection within half a minute.
- tapeshelf keeps the last refusal and the last end of a connection, with the time, the address and the reason, for the page Drives. `GET /drive-agents` has them, and every computer that is connected: `{computers: [{name, token, address, program, connected_at, connecting, version, ltfs, scheme, sent_bytes, sent_seconds, drives: [{id, vendor, model, generation, device, spool_bytes, without_spool, disk_alone_bytes_per_second, disk_both_bytes_per_second, work, refusal}], power_off: {switching, at, job, problem}}], refused, ended, knocking}`, where `refused` and `ended` are `{at, token, address, computer, code, reason}` or null. `scheme` is `http` or `https`, that of the address through which the computer reaches tapeshelf, as it says itself, because TLS can end at a proxy; it is empty from an agent that does not say. With `http`, the page Drives warns that everybody in the network can read the token and the files. `sent_bytes` divided by `sent_seconds` is the speed of the network. `work` is what still runs in a drive because of an earlier connection; jobs get it afterwards. Nothing of it is kept over a restart.
- `knocking` has the computers that try to connect with a token that is not valid here, at most 8, each until five minutes after its last try: `[{id, name, program, address, proxy, address_before, code, first_at, last_at, revoked_at, accepted_at, token}]`. `name` and `program` are only what the computer says about itself. `address` is what the trusted proxy says if `proxy` is not empty. `code` is made from the hash of the token, and the log of the computer has the same one.
- `POST /drive-agents/knocking/{id}/accept` makes the token of such a computer count here, only with the scope `drive`; this saves making a new one after the catalog was lost. The computer connects at its next try, within about a minute. `id` stands for exactly what the list has said: if the computer has come from another address or with another name since, or has stopped trying, it is `not_found`, and nothing is accepted. It is `conflict` for a token that was revoked here, with the time in `revoked_at`, and for a computer that is accepted already. [drive-agent.md](drive-agent.md#a-computer-that-knocks), "A computer that knocks", has the reasons.
- `POST /drive-agents/{token}/poweroff` switches the computer off, and nothing here can switch it on again. It answers when the computer has agreed; its connection ends some seconds later, and `switched_off_at` of its drives has the time. It is `not_found` if no computer with this token is connected, `drive_busy` while a job works there, with the job in `details.job`, or while the computer itself finds that it is not safe, with the reason as the text, `no_drive` if the computer does not answer, and `conflict` if its settings do not allow it or its folder for the request cannot be used. A job that only waits is no reason to refuse.
- `power_off` is null for a computer that does not allow it. `switching` is true from its agreement until it is gone. `at` is when tapeshelf switches it off by itself if nothing needs it until then, with `drives.poweroff_after_minutes`, or null. `job` is the job that keeps it on, or null. `problem` is a sentence if something is wrong: it was asked and is still on, or it has refused, or its folder cannot be used. [product.md](product.md#a-computer-that-nothing-needs), "A computer that nothing needs", has the rules.
- A computer that is not connected is not in that list. Its drives are `gone` in `GET /drives`, and `computer` names it. Jobs that may run on no other drive wait; Overview and Jobs say "N jobs wait. Switch on the computer with the drive.", and after ten minutes the event `tape_needed` of [product.md](product.md#notifications), "Notifications", says the same.
- A job that writes on such a drive has `spool`: what waits there for the tape, how often the tape has stopped, and what was measured. The page Drives and Jobs compare these speeds with the network and the drive, and say which part is the slowest.

How drives work:

- `GET /drives` lists every drive that was ever connected, also one that is `gone`. After them come the drives that are connected but cannot be used, such as an LTO-4 drive: `state` is `unusable`, and `refusal` says why. tapeshelf remembers nothing about them, so one that is disconnected is not in the list any more. Every other endpoint answers `not_found` for them.
- `refusal` of `loaded` says why tapeshelf never writes to this kind of tape in this drive, such as "This is an LTO-4 tape. tapeshelf keeps everything in LTFS, which needs LTO-5 or newer." The pages, the jobs and the log have the same sentences.
- A new LTO-9 tape is calibrated when it is loaded for the first time, which usually takes 40 minutes and can take two hours. `calibrating_since` has the time when tapeshelf noticed it, `state` is `busy` and `loaded` is null. `drive.updated` tells you when it begins and ends. A job that waits for a blank tape goes on waiting, and goes on by itself afterwards. `eject` is `drive_busy` meanwhile.
- A drive that gets jobs has a role. Every other one is `new`, has the role `""` and gets none until `adopt`. A drive gets the role by itself only if it is the first and only one that the instance has ever seen.
- The roles are `all`, `new_volumes`, `finish_volumes` and `read_only`; [product.md](product.md#two-drives-at-work), "Two drives at work", says what each one does. A new role counts for the next job of the drive, and for one that waits for a tape and has written nothing: if its drive may not do it any more, it is `queued` again, and asks for its tape in another drive. `PATCH` needs the `version` that you have read; an old one is `conflict`.
- `adopt` with `mode: "add"` lets the drive work next to the others. An older drive with `all` gets `finish_volumes`, because new volumes go on the newest generation. No job that has begun to write is touched, so it works also while one runs. One that waits for a tape and has written nothing follows the new roles. `roles` of `?dry_run=true` has every role that changes.
- `dismiss` is for a new drive that shall get no jobs for now. It sets `dismissed`, which ends the question on Overview. `adopt` works as before.
- `adopt` with `mode: "replace"` takes the jobs from every other drive, which is `new` from then on, also if it comes back. [product.md](product.md#another-drive-takes-over), "Another drive takes over", says what happens to each job and tape. The same request again changes nothing. The answer is `drive_busy` while a job works on the old drive, with its number in `details.job`, and `no_drive` if this one is not connected.
- `adopt` with `?dry_run=true` answers with what would change: `{"replaces": ["HU10427XJK"], "roles": [{"drive": "CZ17HK2041", "role": "all"}], "writes": [], "only_reads": ["T001", "T008"], "cannot_read": [], "closes": ["T008"], "count_blank_tapes": true}`. The lists have the tapes that count. `count_blank_tapes` means that the drive cannot write the blank tapes that were counted for the old one, so `GET /inventory/blank-tapes` is 0 afterwards, until somebody counts again.
- What a drive does not say is `null`, never 0. `reads.corrected` are the read errors that the drive has put right by itself; some drives do not count them, and the numbers of two makers do not compare. `reads.failed` is what tapeshelf has noticed: files that could not be read or came back wrong. Both begin with the first job that had a tape in the drive, at `counted_since`.
- `eject` answers when the tape is out, which can take some minutes. If you stop waiting, the drive goes on, and `drive.updated` tells you the result. Without a tape it does nothing.
- `clean` adds a job before all others in the queue, with the one step `clean`. It ejects the tape that is in the drive, waits with the reason `cleaning`, and is done when the drive has counted the cleaning. It is the same as `POST /jobs` with `kind: "clean"` and `drive`. It is `drive_busy` while a job holds the drive, also one that waits or is paused, and `conflict` while another cleaning of the drive is not done; `details.job` names that job. A cleaning cartridge also works without it, at any time when no job uses the drive.
- `check` finds out whether a drive can read what others have written, usually once after `adopt`. The job reads the index and 20 files of each tape. `tapes` are the ones to check; without it, they are all in `check.left` of the drive. The job asks for one of them, takes whichever is inserted, and other jobs get the drive while it waits. `GET /drives/{id}` has each result at once, in `check.checked`, so cancel the job whenever you like: the next one has only those that are left. It is the same as `POST /jobs` with `kind: "drive_check"`, `drive` and `tapes`. It is `conflict` while another check of the drive is not done, with its number in `details.job`.
- `eject` is `drive_busy` while a job uses the drive, with the job in `details.job`, and while another `eject` runs. It is allowed while a job only waits for a tape. A drive that is gone, or that has not answered for six minutes, is `no_drive`.
- With `drives.eject_after_minutes`, a tape that no job needs comes out by itself. `loaded.ejects_at` says when, and is null while a job needs the tape. [product.md](product.md#a-tape-that-no-job-needs), "A tape that no job needs", has the rules. After `keep`, it stays in, and `loaded.kept` is true. `loaded.stuck` is true if the drive did not give it out, which is not tried again. `keep` is `conflict` while the setting is 0 or the drive is empty, and `drive_busy` once the tape is on its way out.

How a drive test works (`POST /drives/{id}/test`, the same as `POST /jobs` with `kind: "drive_test"` and `drive`, the serial number):

- Steps: `format` waits for a blank tape and formats it, `write` writes 2 GB that cannot be compressed, `verify` mounts the tape again and compares the sha256, `finalize` erases the tape. The measured rates are in `rate_bytes_per_second` of `write` and `verify`.
- It is refused with `drive_busy` while a job holds the drive, also one that waits or is paused, or while another test of the drive is not done; `details.job` names it. Jobs in the queue do not matter. A drive that is gone answers `no_drive`, and one without the role `all` `conflict`.
- A tape that is not certainly blank is ejected unchanged, or the job asks about it; see "How a job gets a blank tape".
- If the tape of the test was taken out in the meantime, the job waits with the reason `tape`. This tape has no number, so `wait.tape` is empty, and `detail` of the step has the number of the cartridge.
- A test that fails or is cancelled leaves the tape with the test data on it, so it is not blank, and no later test erases it. The log says so, and `detail` too if the test was at work.

How a job gets a blank tape, in the step `format`:

- It takes a tape only if the drive has proved that it is blank. [product.md](product.md#which-tape-a-job-takes), "Which tape a job takes", has the whole table.
- A tape that counts in the library stays in the drive unchanged until somebody ejects it (`POST /drives/{id}/eject`); one that is write-protected, cannot be identified or cannot be written by the drive is ejected unchanged. The job goes on waiting with `blank_tape`. `wrong_tape` has the name of that tape, and `wrong_tape_number` its number if it is in the library.
- A tape of the catalog that a job has used since it was inserted is no wrong one. The next job ejects it too, and then `ejected_tape` and `ejected_tape_number` have its name and its number, and `wrong_tape` is empty. The same goes for every other job that needs another tape. After a restart, nobody knows whether the same tape was out of the drive in between, so it counts as used.
- For any other tape that is not blank, the job waits with `decision`, and `problem` is the question. The tape stays in the drive. `GET /problems/{id}` says what is on it. To erase it, resolve the problem. To use another one, eject it and insert that; the job takes it by itself.

How a write works (`POST /jobs` with `kind: "write"`, `collection` and optionally `force: true`, which is the same as `POST /collections/{id}/archive`):

- It writes one volume after the other: what the plan of the collection (`GET /collections/{id}`) has for the volumes that start. `force` begins one however little waits. The answer is `conflict` with the reason if nothing waits, too little waits, the collection is stopped or one of snapshots, no drive can write it, or another write job of the collection is not done (`details.job`).
- tapeshelf adds such jobs by itself, with `automatic: true`, as soon as enough waits and nothing is in the way. "When something starts by itself" in [product.md](product.md#filling-tapes) has the rules, and `GET /jobs/not-queued` what they still hold back.
- A job for a new volume has its tape number from the beginning, in `tapes`. The number is free again if the job ends before it has begun to format.
- Steps: `plan` looks again at what waits, `format` waits for a blank tape and formats it, `write` writes the items, `verify` mounts the tape again and compares every new file with its sha256, `finalize` writes `/_tapeshelf/` and reads it back. For an open volume there is no `format`. If nothing is left to write, only `finalize` follows, and no tape is touched.
- If something is left for another volume, `finalize` is followed by `plan` again, and the same steps come once more. So `steps` grows, and the steps of the present volume are those from the last `plan` on. `tapes` has all tapes of the job; the last one is the present one, or the next one that it waits for. `tape_index` is which one that is, from 1 on, and `tape_count` how many the job is going to write as far as it is known now. Both are 0 for kinds that do not count tapes.
- What is left has to be enough by itself to start another volume, unless the job has `force`. Otherwise the job ends.
- A file counts as archived from `verify` on, whole items at once. `progress` counts the bytes of `write` and then of `verify`.
- Any tape that is not certainly the right one is left unchanged: a tape of the catalog stays in the drive until somebody ejects it, any other one is ejected. The job waits with `tape`, and `wrong_tape` and `wrong_tape_number` say which one it was. For a blank tape, see above. If the tape is the right one but lacks a file that the catalog has on it, or a newer version of tapeshelf has described it, the job fails and writes nothing.
- A file that changes, cannot be read or is gone is left out after a second try, and goes on waiting for another job; the log names the first 20. If another file of the collection has the same content, the job reads that one instead, and then neither is left out. A file that is larger than a tape is not tried twice. If the share of the collection is not mounted, or many files in a row fail, the job waits with `source` and has the problem `source_unreachable`.
- A tape that is full or damaged earlier than planned is closed. The item that did not fit is taken off it, or stays there without being counted if the tape takes no change any more, and the job writes it as a whole to the next one. If it was damaged, the tape is `suspect`, and the job is `stopped` with the problem `write_error` until somebody answers.
- Files that were not right when they were read back are written to the same tape once more: after `verify` come `write` and `verify` again. If that does not help, the tape is closed and `suspect`, and the job is `stopped` with the problem `verify_failed`.
- A file that is larger than a tape and whose hash the catalog does not know is read once in the step `plan`, with `progress` in bytes of the file. No tape is needed for that.

How a snapshot works (`POST /collections/{id}/snapshot`, or `POST /jobs` with `kind: "snapshot"` and `collection`, and no other parameter):

- It is a write job, so everything above about tapes, waiting, interruptions and reading back is true for it as well. "Taking a snapshot" in [product.md](product.md#taking-a-snapshot) has the rules. The differences are here.
- The answer is `conflict` with the reason if the collection is stopped or of another kind, nothing is in its folders, no tape has room for a whole copy of them, or another job of the collection that writes is not done.
- The job of the next snapshot is in the queue with the state `scheduled` and its `scheduled_at`, and follows the collection. It may have no tape in `tapes` as long as it needs a new one.
- The first step is `prepare`. It runs the `pre_command` of the collection, if there is one, and then scans the storage folder. `plan` freezes what that scan has found, and decides between the open tape and a new one.
- If the command fails or takes longer than an hour, the job is `stopped` with the problem `command_failed`, and nothing was written. The log of the job has the end of its output.
- `detail` of `prepare` says when the job waits for another one that reads files, because a scan does. It waits with `source` as long as one of the folders is not mounted, or empty although it had files.
- A file that has changed since the scan, or cannot be read, is not in the snapshot. The log names the first 20.
- If the last tape of the chain has no room for the snapshot, a new one begins. It gets only the changes if `chain_tapes` lets the chain go on, and else a full copy.
- If the tape turns out to have no room for the whole snapshot, it is closed, and `plan` comes again for a new one. If the chain may go on, what the job has written stays, and the new tape gets the rest. Otherwise it is taken off, and the new tape gets a full copy. If a new tape is too small as well, the job is `failed`.
- If the last tape has no room and nothing has changed since the last snapshot, the job is `done` without a snapshot, and its log says so.
- The snapshot exists as soon as `finalize` has described the tape. A job that is cancelled, fails or is finished without the files leaves no snapshot.

How the second copy of a snapshot works (`POST /jobs` with `kind: "snapshot_copy"`, `collection` and `copy`, which is 2 or 3):

- It is a write job for a chain of its own, and writes the newest snapshot of the collection from the NAS. "The second copy of snapshots" in [product.md](product.md#the-second-copy-of-snapshots) has the rules. tapeshelf adds such jobs by itself, with `automatic: true`, after each snapshot.
- The answer is `conflict` if there is no snapshot yet, if the collection does not keep that copy, if a tape of it that counts has the snapshot, or if another such job of the collection is not done. A job of the kind `snapshot` can be there besides.
- The steps are those of `snapshot` without `prepare`: no command runs, and nothing is scanned or frozen. If there is a newer snapshot when the job begins to write, it writes that one.
- A file that is not any more as it was in the snapshot is not written. The snapshot stays as it is, and `lacks` in its `copies` counts it.
- While the job waits for its tape, it does not keep the drive, like a job after `POST /jobs/{id}/skip`. A tape of the first chain stays in the drive; `detail` says so.
- If the job is cancelled or fails, no other one comes by itself for this snapshot. The next snapshot begins with both copies again.

How a restore works (`POST /jobs` with `kind: "restore"`; see "Worked examples"):

- **What:** `files` are files, each with an optional `version`; without it, it is the current one. `items` and `folders` come back with everything that is or was in them, each file in the last version that a tape has. A path that a file has left, and under which nothing was ever written, is not among them. As the only one in `files` it is `409 conflict`, with the path where the file is now in the message; "Finding and restoring files" in [product.md](product.md#finding-and-restoring-files) has the rule. `photos` are the photos of whole months that a tape has, `{"collection", "first_month", "last_month", "tape", "except"}`, as the buckets of "Photos and previews" count them; everything but `collection` can be left out, and `except` has the ids of photos that stay out. There are at most 10,000 entries together with these ids, and a folder or a range of months counts as one. What is selected twice comes back once.
- **Where:** `to` is a folder in the storage folder, and every file comes back below it with its path there. The storage folder itself means the places where the files were. Without `to`, it is `restore/<date>`. "Finding and restoring files" in [product.md](product.md#finding-and-restoring-files) says which folders are refused with `bad_request`, and which with `conflict` because nothing can be written there now. In both cases, `details.field` is `to`.
- **`on_conflict`** is `rename`, `skip` or `overwrite`. The default is `rename`: the file that comes back is `x.restored`, or `x.restored-2`. `skip` reads nothing for a file that is there. `overwrite` replaces only files, not folders or links.
- **`as_of`** is a time. `files`, `items` and `folders` of one collection of the kind Snapshot come back as the last snapshot at that time or before has them, so a time to come means the newest. The `taken_at` of a snapshot means exactly this one, also if the clock was wrong and a later snapshot has an earlier time. `null` or nothing means the last versions, as above. Not with `version` or `photos`. Without `to`, the folder is `restore/<collection>-<date>-<time>` with the time of the snapshot.
  - `bad_request` with the `details.field` `as_of`: the collection is of another kind, has no snapshot yet, or its first one is later, or the request has several collections.
  - `conflict` with the same field: the snapshot has nothing of what is selected.
  - A folder can have `only` with `new`, `changed`, `deleted` or `replaced`: then only that part of it comes back, as `GET /collections/{id}/snapshots/files` lists it. `bad_request` with the field `only` if it needs a next snapshot and there is none.
  - The numbers are exact. Only if two entries ask for different parts of the same folder are they estimated, because a file can be in both. The answer of a dry run names what was there and is not in the snapshot. "Restoring a snapshot" in [product.md](product.md#restoring-a-snapshot) has the rules.
- **`allow_damaged_tapes`** with `true` means that the job also reads tapes that are marked as damaged. Without it, it never does, and the answer is `conflict` if only such tapes have what is selected. `details.tapes` names them. The field says that you know what this means: some files may not be readable, each file is compared with its checksum, and nothing counts as archived again until it is archived anew.
  - The job reads from a damaged tape only what no tape that counts has, or could not give. The tape stays damaged, and nothing is written to it.
  - If the last version of a file cannot be read there, the last older one comes back that a tape has that counts. If `files` names the file, no other version takes its place.
  - If LTFS cannot open a damaged tape, the job goes on without it, and does not stop because of that. If the tape only needs a repair, the job waits once until it is inserted with its write-protect tab closed, as for any other tape.
  - Lost, destroyed, replaced and retired tapes are not read with it either.
  - A dry run says in `only_damaged` how much only damaged tapes have, also without the field.
- The answer is `conflict` if no tape that counts has any of it, and if there is certainly not enough room; then `details` has `free_bytes` and `needed_bytes`.
- Steps: `plan` makes the list of files and tapes, `read` reads one tape after the other, in its order, and `verify` checks the files that were in parts. All others are checked while they are read, before they get their names.
- The job waits with `tape` for one tape after the other, but takes each that it still needs. `POST /jobs/{id}/skip` lets other jobs run meanwhile, as for every job that waits. `tapes` has all of them in the order in which they are read, those that are done first. `tape_index` says which one the job reads or asks for now, from 1 on, and `tape_count` how many there are. If somebody inserts a later one first, the order changes. The same goes for `drive_check`.
- A job that is done says in its last step and in its log how many files came back, got another name, were left out or could not be read. It becomes `stopped` if the disk is full or the share is gone, and `resume` goes on.

How a check works (`POST /jobs` with `kind: "check"` and `tape`, which is the same as `POST /tapes/{id}/check`):

- It has the one step `verify`. It mounts the tape so that nothing can be written, reads every file once in the order of the tape, and compares it with the sha256 that the catalog has. The folder `/_tapeshelf/` is compared with its list of checksums. A pack is read as one file, and each file in it is compared. Files that the writing has never read back are not compared; they go on waiting anyway.
- It waits with `tape` for that tape, as a restore does, and goes on at the same place after a pause or a restart.
- The first file that cannot be read makes the tape `suspect` and closes it at once. From then on, the file on this tape does not count as a copy any more. In a pack, only the files that cannot be read are on the list, but the pack does not count as a whole, as after the writing.
- A check that has read everything sets `last_check_at`. The tape is not `suspect` or `damaged` any more, every file counts again, and an open `tape_failed_check` is over. A tape that was closed stays closed.
- A check of a tape with `no_end` never counts as one that has read everything: it changes neither `last_check_at` nor the `state`.
- A check that has not read everything opens `tape_failed_check`, and the job is `done` all the same.
- If the catalog may lack files of the tape, the check adds them. [product.md](product.md#checking-a-tape), "Checking a tape", says when that is so and what counts then.
- Files on the tape that the catalog does not have are only in the log of the job. If LTFS cannot open the tape although it is the right one, nothing on it can be read.

With `?dry_run=true`, nothing is stored, and the answer is:

```go
type RestorePlan struct {
    Title, To, OnConflict string
    Files, Bytes int64
    Estimated bool   // about right: the catalog has only totals for folders
    Missing int      // entries of the request of which no tape has anything
    FreeBytes *int64 // where the files go; null if that is on several disks
    // in the order in which the job asks for them; CannotRead: no drive here can, so what only this tape has
    // does not come back. If that is so for all of them, a restore is refused with `conflict`, but not this
    // request. Damaged: it is marked so, and is only here with allow_damaged_tapes
    Tapes []struct { ID, Place string; InDrive, CannotRead, Damaged bool; Files, Bytes int64 }
    // what only tapes have that are marked as damaged; in Files, Bytes and Tapes only with allow_damaged_tapes
    OnlyDamaged struct { Files, Bytes int64; Estimated bool; Tapes []string }
    Seconds int64    // about how long it takes, without fetching the tapes
    OwnFolder, OriginalFolder string // "to" for a folder of its own, and for where the files were

    // Only for a restore with as_of; otherwise null, 0 and empty.
    AsOf *time.Time       // when the snapshot was taken that counts for the time
    LeftOut int64         // files that were there, but could not be read or changed while it was taken
    LeftOutFiles []string // up to 100 of them, with their absolute paths
    OnNoTape int64        // files of the snapshot that no tape that counts has any more
}
```

What is not queued (`GET /jobs/not-queued`):

```go
type NotQueued struct {
    Kind, Collection string // the kind of the job that is missing: "write", "snapshot_copy", "copy" or "check"
    Tape string   // for a copy or a check; for a copy, the original, and for a snapshot_copy the tape of copy 1
    Copy *int     // for a copy, its number
    // soon|stopped|later|too_little|cancelled|failed|nothing_written|unreachable|first_tape|scan|not_seen|
    // blank_tape|no_drive|too_large|moving,
    // for a copy also staging|suspect, for a snapshot_copy also away, and for a check check_due|suspect
    Reason string
    // MissingBytes is how much more has to wait for too_little, cancelled, failed, nothing_written and
    // unreachable
    WaitingBytes, MissingBytes int64
    Later ItemAmount
    Job *int64    // the one that has ended, if that is the reason
    CanForce bool // POST /collections/{id}/archive with force writes it now
    CannotRead bool // only for a check: no drive here can read the tape, so the check is refused
}
```

- It has every collection with something that no tape has, unless a write job of it is not done. "When something starts by itself" in [product.md](product.md#filling-tapes) explains the reasons. `soon` means that the job is there in a moment.
- Then come the newest snapshots that copy 2 or 3 of their collection does not have. `can_force` means that `POST /jobs` with the kind `snapshot_copy` adds the job now.
- Then come the copies that are missing. `WaitingBytes` is what is on the original, and `can_force` means that `POST /tapes/{tape}/copy` with `copy` adds the job now.
- After them come the tapes to check that have no job for that, the suspect ones first: `POST /tapes/{tape}/check` adds it. tapeshelf never does that by itself. The numbers of bytes are 0, and `can_force` is false.
- The order is that in which jobs are added. Load it again after `scan.done`, `collection.updated`, `job.updated`, `queue.changed`, `tape.updated`, `trip.updated`, `drive.updated` and `blank_tapes.changed`.

### Problems

| Method and path | Purpose | Body | Scope |
| --- | --- | --- | --- |
| GET `/problems?open=true&cursor=`, GET `/problems/{id}` | list, the newest first; one | → page of `Problem`, `Problem` | R |
| POST `/problems/{id}/resolve` | answer it | `{action, confirm}` → `Problem`. `action` is one of the problem's `actions`: `erase`, `continue`, `retry`, `finish_without`, `use_blank_tape`, `check_again`, `later` | Q |

Erasing a tape that has data has no endpoint of its own. The job waits with the reason `decision`, and `POST /problems/{id}/resolve` needs `{"action": "erase", "confirm": "ERASE"}`:

- Without exactly that word, the answer is `400 confirm_required`, and nothing has changed.
- The question belongs to one cartridge, for as long as it stays in the drive. If it was taken out, also if it is back, the answer is `409 wrong_tape`, or `409 conflict` as soon as the job has noticed it. The job asks again about the tape that is there now.
- A question can be answered once, and only while its job waits for it. After a skip, a pause, a cancel, a restart of the server or an earlier answer it is `409 conflict`.
- The answer comes before the tape is erased. `GET /jobs/{id}` says how it goes on. The job checks the tape again and erases nothing if it is not the same one any more.
- The answer is for what `erase` of the problem said. If more files can be lost by the time the job erases the tape, it erases nothing and asks again, with a new problem and the new numbers. So look at `only_files`, `not_seen_files` and `may_have_unknown_files` before each answer.

The other kinds, with their `actions`:

- **`source_unreachable`**: `retry`, `finish_without`. The job waits with `source`, tries again every 15 minutes and is `stopped` after 6 hours; the problem stays the same one. `retry` tries now. `finish_without` ends the job with what it has; a snapshot is then not taken at all. The files go on waiting, and `GET /jobs/not-queued` has the reason `unreachable` if they would be enough for a job.
- **`write_error`**, **`verify_failed`**: `use_blank_tape`. The job is `stopped`, and its tape is closed and `suspect`. The answer puts the job into the queue again, and it asks for a blank tape. If nothing is left to write, there is no problem; the tape is `suspect` all the same. To clean the drive first, send `POST /drives/{id}/clean` before the answer: the cleaning stays before the job.
- **`tape_unreadable`**: `retry`, `use_blank_tape`. The job is `stopped`, because LTFS cannot read its tape. The tape can be damaged and the drive can be dirty, so nothing has changed on the tape so far. `retry` mounts it again; to clean the drive first, send `POST /drives/{id}/clean` before. With `use_blank_tape`, the job goes on without this tape. Then the tape is `suspect`, but not closed, and no job adds anything to it until a check has read all of it. The same happens if the job is cancelled or ends in another way.
- **`tape_too_small`**: `use_blank_tape`. The job is `stopped` before it takes a blank tape, because the collection has an empty one, `tape`, on which nothing of what waits fits. After the answer, no job asks about the same tape again. It stays open for what fits later.
- **`only_copy`**: `continue`, `use_blank_tape`. The job is `stopped` before it mounts `tape` for writing, because files on it exist nowhere else, and a power cut meanwhile could take the whole tape away as a copy. `only_copy` in the problem has the numbers. Every doubt counts as "nowhere else", and `unsure_files` says how many files are in the number only because of one. With `continue`, the job adds to the tape, and no job asks about this tape again. With `use_blank_tape`, the tape is closed without being mounted, and the job goes on with the next volume; for a tape with snapshots, the chain ends, and the snapshot is a full copy. A rebuild with `missing_only` takes only `continue`, because its tape is closed already. After a cancel, nothing has changed on the tape, and the next job asks again. [product.md](product.md#before-something-is-added-to-the-only-copy), "Before something is added to the only copy", has the rules.
- **`drive_gone`**: `continue`. The job is `stopped` after the drive was gone, or LTFS ended too early, three times at the same place. `message` says which of the two it was.
- **`command_failed`**: `retry`. The job of a snapshot is `stopped` because the `pre_command` of its collection has failed or took longer than an hour. Nothing was written. `retry` runs the command again, also another one that was saved meanwhile.
- **`power_cut`**: `continue`, `later`. `later` takes the problem away and leaves the job `stopped`, until `POST /jobs/{id}/resume`. Only a job that had its tape mounted for writing asks, and only if the computer was started anew; after a restart of tapeshelf alone, a job goes on by itself.
- **`tape_failed_check`**: `check_again` adds a job of the kind `check` for the tape. It is over without an answer when a later check reads everything, or when the tape is marked as lost or destroyed or another one takes its place. `check` in the problem has the numbers as the check has found them: `files`, `unreadable`, and how many of those are `on_nas`, else `on_tapes`, else `lost`. `description_damaged` says that the folder `_tapeshelf` on the tape cannot be read completely, also if every file can. `GET /tapes/{id}/unreadable` has the files.
- **`tape_no_end`**: none, and there is no `job`. A damaged tape has no end of data after a power cut, and has something that is nowhere else. Nothing repairs the tape, and nothing is written to it. `no_end` in the problem says where its files are now: `on_nas_files`, else `on_tapes_files`, else `only_files`, each with its bytes. The numbers change when a scan or a job changes them, and are 0 until `counted` is `true`, a moment after the problem has opened. To bring back what only this tape has, send `POST /jobs` with a restore and `allow_damaged_tapes`. It is over when nothing is only on this tape any more, or when the tape is marked as destroyed or retired, or another one takes its place. If something is only on this tape again later, as when files are deleted from the NAS, it is a new problem.
- **`drive_dirty`**: none, and there is no `job`. It is over when the drive does not ask any more.

Answers:

- An action that is not in the list of the kind is `400 bad_request` with `details.field` = `action`. For a kind without actions, every answer is `409 conflict`.
- An answer is stored in the same transaction that changes the job. If the problem is over, because somebody has answered it, has cancelled, resumed or skipped the job, or because the job goes on by itself, it is `409 conflict` and changes nothing.
- `POST /jobs/{id}/resume` of a job that has stopped with a problem goes on in the usual way: it tries again, or uses the next blank tape. The problem is over then, with an empty `action`.
- The queue decides when a stopped job gets its drive after the answer. If the same thing happens again then, it is a new problem with a new id.

A resolved problem stays readable under its id, and in `GET /problems` without `open`.

`message` is for scripts and notifications.

A job that waits for something else or has stopped without a problem, and a folder that the last scan could not judge, are on the page without a stored problem: their buttons use `/jobs/{id}/…`, `POST /scan` and `POST /scan/confirm-deleted`.

### Catalog and recovery

| Method and path | Purpose | Body → response | Scope |
| --- | --- | --- | --- |
| GET `/catalog` | size, counts, backups, preview usage | → `CatalogStatus` | R |
| POST `/catalog/backup` | back up now | → `202` `CatalogStatus` | A |
| GET `/catalog/backups/{name}` | download a backup | → `application/zstd` | A |
| GET `/recovery` | state when `/data` was lost | → `RecoveryState` | R |
| POST `/recovery/read-tape` | read the catalog from the inserted tape | → Job (`catalog_rebuild`) | A |
| POST `/recovery/skip-tape` | carry on without a tape | `{tape}` → `RecoveryState` | A |
| POST `/recovery/start-fresh` | abandon recovery | `{confirm: "FRESH"}` → `RecoveryState` | A |

`RecoveryState` has `needed`, `read`, `found`, `tapes_seen`, `tapes_missing`, `job`, `ready`, `match`, `matched`, `waiting`, `folders_not_found` and `problem`. [product.md](product.md#recovering-the-catalog), "Recovering the catalog", has the rules.

- `needed` is true while the catalog comes from tapes, or could: there is none, and a tape that looks like one of tapeshelf is in the drive. Until the setup has ended, `step` in `GET /setup` is then `recovery`.
- `read` is the newest copy of the catalog that was read: `tape`, `name`, `written_at`, `tapes`, `files` and `collections`, or null.
- `found` is the tape in the drive: `kind` is `unread`, `read`, `foreign`, `other_library`, `damaged`, `newer` (than this version of tapeshelf) or `blank`. A tape that is of no use is no error: the job ends with a warning, and `kind` says why. `other_library` is for every tape of tapeshelf that is not added: it belongs to another tapeshelf, another tape has its number here, or nothing says where it belongs. The `detail` of the step of the job says which.
- A tape in `tapes_seen` has the `state` `source` or `older`, and one in `tapes_missing` is `wanted`, `skipped` or `damaged`. They appear only after a tape was read.
- `read-tape` reads whatever tape is in the drive, also if another one is asked for. It is the same as `POST /jobs` with `catalog_rebuild`.
- **Follow `GET /recovery` and not the job.** When no tape is `wanted` any more, everything stops for a moment and starts again with the recovered catalog. The event stream ends and can be opened again, and the jobs are those of that catalog, so the number of the job may belong to another one, or to none.
- `ready` is true as soon as the recovered catalog is in use. Then a scan begins by itself and compares it with the NAS. `match` says how far that is: `waits`, `running`, `done`, or `stopped` if somebody has cancelled it or it has failed; `POST /scan` begins it again. After `done`, `matched` has the files on the NAS that are on a tape, and `waiting` those that go on one after the setup. `folders_not_found` has the folders in which no scan has found at least half of the files of the catalog: nothing there counts as deleted, and nothing goes on tape by itself. `GET /scan` has the same as problems with the reason `mostly_gone`, or says that a share is missing.
- `POST /setup/complete` with `{"start_first_tape": false}` ends the recovery, also while `match` is `running`. It is refused with `conflict` while a tape is read or `wanted`. No job for a write, a copy, a snapshot or a check begins by itself before that.
- After the setup, `read-tape` adds the files of a tape that was left out, or of one that the catalog does not know. `found.kind` is `read` then, until the tape leaves the drive, also if the job ends with a warning because not every file could be added. If several drives have a tape, `found` is the first one that the catalog does not know. A tape whose number a job keeps for a new one is not added: cancel that job, and read the tape again. `skip-tape` and `start-fresh` are refused with `conflict` then.

`POST /catalog/backup` answers at once, with `running` true. There is no Job, because a job belongs to a drive. `catalog.backed_up` is sent when a backup has ended, **also when it has failed**: then `failed_at` and `problem` say so, and `last_at` stays. Without the event stream, ask for `GET /catalog` until `running` is false. A request during a backup adds one more after it, because the running one may lack the last changes. A backup folder that does not work is never an error of these two requests.

`GET /catalog/backups/{name}` answers with the file itself. `name` is one of `backup.files` in `GET /catalog`; anything else is `not_found`, also if a file with that name is in the folder. It needs the scope `admin`, because a backup has the names of all files and the settings; [product.md](product.md#backups-of-the-catalog), "Backups of the catalog", says what is in it. A folder that cannot be read or does not answer is `source_unreachable`. There is no time limit. A backup that is deleted during its download arrives completely. If the folder fails in the middle, the connection is closed before the last byte, so compare the size with `Content-Length`, as `curl` does. `Range` with `If-Range` goes on where a download has stopped.

### Settings, tokens, meta

| Method and path | Purpose | Body → response | Scope |
| --- | --- | --- | --- |
| GET `/settings` | everything, with `source` per field; the addresses for messages only in part below `admin` | → `Settings` | R |
| PATCH `/settings` | change UI-owned fields; an env-owned field → `409 locked_by_env`. See "Changing settings" | partial + `version` → `Settings` | A |
| POST `/settings/notifications/test` | send a test | `{channel: "ntfy" \| "email" \| "extra"}` → `{ok, detail}` | A |
| GET `/tokens` | list, no secrets | → `[]Token` | A |
| POST `/tokens` | create; secret shown once | `{name, scopes}` → `Token` | A |
| DELETE `/tokens/{id}` | revoke | none | A |
| GET `/me` | caller and scopes; `via` is `proxy`, `token` or `open`, and `user` is the name of the token or empty for `open` | → `{user, via, scopes}` | R |
| GET `/events` | SSE stream | | R |
| GET `/healthz` | liveness, no auth, not under `/api/v1` | `{ok}` | none |
| GET `/version` | the build of tapeshelf and the LTFS version, `null` when LTFS is not installed or does not answer | → `{version, ltfs_version}` | R |
| GET `/openapi.yaml` | spec | | R |

**The addresses for messages** are whole only for a caller with `admin`, who may change them. Everybody else gets where messages go and not more: the topic of `ntfy_url`, the user of `smtp_url` and the part of `mail_to` before the `@` are `…`, and `set` says whether there is an address. On ntfy.sh the topic works as a password: whoever knows it reads every message and can send some. A token with `read` is the kind that a dashboard gets, which needs none of them. `settings.updated` in `/events` has the settings as `GET` has them for the same caller.

#### Changing settings

A PATCH has the settings to change in their groups, with the plain values, and the `version` that `GET /settings` returned. The answer is all settings with the new version.

```json
{"version": 3, "numbering": {"digits": 4}, "notify": {"mail_to": "you@example.org", "quiet_from": null}}
```

- What is not there stays as it is. Either everything in the request is stored or nothing.
- `null` returns a setting to its default. `""` is a value like any other: it switches off `trusted_proxy`, `ntfy_url`, `smtp_url` and `mail_to`, and all others refuse it.
- An unknown setting, one in the wrong group, and a group that is not an object or is empty are `bad_request` with the name in `details.field`, such as `notify.sms` or `notify`. A PATCH with nothing but the `version` changes nothing and answers `200`.
- If several settings are wrong, `message` has a sentence for each, and `details.problems` is a list with `field`, `message` and, for a locked one, `env_var`. The code is `locked_by_env` if one of them is locked, and `details.field` names that one.
- All settings have one `version` together. It changes with every PATCH that changes something, and not when a variable changes.
- A setting is locked while its variable is set. A value from before comes back when the variable is gone.

A new value counts from the next time that tapeshelf needs it, without a restart. Three things do not change afterwards: the number of a tape that has one, the memory, the detour through `/staging` and the size of that buffer of a file transfer that is under way, and an event stream, which is checked again with its next heartbeat. `settings.updated` says that somebody has changed a setting.

**Nobody can lock themselves out.** A change of `access` is refused with `bad_request` if the same request would not be let in after it. Without this, the owner of a fresh install who opens tapeshelf directly and sets a trusted proxy would get nothing but `401` from then on. There are two ways to turn the sign-in on:

- Open tapeshelf through the proxy and set `trusted_proxy` there. The request then proves that the proxy works.
- If tapeshelf does not know the name that the proxy uses yet, or if you are connected directly: send `"access": {"trusted_proxy": "172.20.0.5", "proxy_only": false}`, open tapeshelf through the proxy, and set `proxy_only` to `true` there.

A request with a token is always let in, so a script can change everything. If nothing else helps, the variables win over every stored value.

## Worked examples

`GET /api/v1/collections/retro-games`:

```json
{
  "id": "retro-games", "name": "Retro Games", "kind": "archive", "state": "active", "version": 7,
  "folders": [{"id": 4, "path": "/storage/games/retro", "size_bytes": 2100000000000, "mount_kind": "network"}],
  "copies": 1, "copy_places": [], "label_name": "Retro Games", "color": "magenta",
  "archive": {"item_depth": 2, "pack_below_bytes": 1048576, "pack_max_bytes": 1073741824,
              "start_volume_at_bytes": 200000000000, "keep_open_above_bytes": 50000000000, "fill_gaps": true, "new_items": "now"},
  "stats": {"on_tape_bytes": 1470000000000, "waiting_bytes": 630000000000, "later_items": 0, "later_bytes": 0, "items": 2046, "files": 412906, "volumes": 1},
  "volumes": [
    {"collection": "retro-games", "number": 1, "state": "closed", "used_bytes": 1470000000000,
     "planned_bytes": 0, "missing_bytes": 0,
     "copies": [{"number": 1, "tape": "T007", "place": "home", "state": "written", "complete": true}]},
    {"collection": "retro-games", "number": 2, "state": "planned", "used_bytes": 0,
     "planned_bytes": 630000000000, "missing_bytes": 0,
     "copies": [{"number": 1, "tape": "T011", "place": "home", "state": "queued", "complete": false}]}
  ],
  "too_large": []
}
```

`POST /api/v1/jobs` with an `Idempotency-Key` header:

```json
{"kind": "restore", "files": [{"id": 88213}, {"id": 88214}, {"id": 88219, "version": 2}], "items": [], "folders": [],
 "as_of": null, "to": "/storage/restore/2026-12-19", "on_conflict": "rename"}
```

Without `version`, it is the current one. A folder is `{"collection": "retro-games", "path": "/storage/games/retro/psx"}`. All photos of 2019 on T003 but one are `"photos": [{"collection": "photos", "first_month": "2019-01", "last_month": "2019-12", "tape": "T003", "except": [88214]}]`. Files come back below `to` with their paths in the storage folder.

A folder as it was on a date is `{"kind": "restore", "folders": [{"collection": "projects-docs", "path": "/storage/docs"}], "as_of": "2026-09-30T23:59:59Z"}`.

Everything that was deleted between June 30 and September 30, as it was before, is `{"kind": "restore", "folders": [{"collection": "projects-docs", "path": "/storage", "only": "deleted"}], "as_of": "2026-06-30T23:59:59Z"}`.

Response `202`:

```json
{"id": 62, "kind": "restore", "title": "Restore 3 files", "state": "queued", "position": 4,
 "tapes": ["T003"], "added_by": "nas-cron", "automatic": false,
 "steps": [{"name": "plan", "state": "done"}, {"name": "read", "state": "pending"}, {"name": "verify", "state": "pending"}],
 "progress": {"done_bytes": 0, "total_bytes": 144703488},
 "created_at": "2026-12-19T08:14:02Z"}
```

A script that tests the drive and watches it. `curl` does not connect again by itself:

```bash
api=http://nas:8420/api/v1; auth="Authorization: Bearer $(cat token)"
job=$(curl -fsS -H "$auth" -H "Idempotency-Key: $(uuidgen)" -d '{"kind":"drive_test","drive":"HU10427XJK"}' $api/jobs | jq .id)
curl -fsSN -H "$auth" $api/events | sed -un 's/^data: //p' |
  jq --unbuffered -r --argjson job "$job" 'select(type == "object" and .id == $job) | "\(.state) \(.progress.done_bytes // 0)"'
```

SSE event:

```
id: 48211
event: job.progress
data: {"id":57,"kind":"write","state":"running","collection":"ps5","tapes":["T008"],"drive":"HU10427XJK",
data:  "steps":[{"name":"plan","state":"done"},{"name":"write","state":"running","detail":"item 2 of 2"},
data:           {"name":"verify","state":"pending"},{"name":"finalize","state":"pending"}],
data:  "progress":{"done_bytes":64424509440,"total_bytes":103079215104,"rate_bytes_per_second":113246208,"eta_seconds":341}}
```

`POST /api/v1/settings/notifications/test` with `{"channel": "ntfy"}`:

```json
{"ok": false, "detail": "ntfy.sh has refused the connection. Check the port, and whether the service is running."}
```

The message goes to the address in the settings, and a request cannot name another one. So a token with the scope `admin` cannot use it to reach other addresses in the home network, unless it changes the settings first. The answer is `200` also when the message did not get through, or when the channel is not set up; `detail` then says what to check. It is for people and never has a secret in it. `ok` means that every service of the channel has accepted the message, not that it has arrived. The answer takes up to 15 seconds.

Error `409`:

```json
{"error": {"code": "locked_by_env",
           "message": "notify.ntfy_url is set by TAPESHELF_NTFY_URL and cannot be changed here.",
           "details": {"field": "notify.ntfy_url", "env_var": "TAPESHELF_NTFY_URL"},
           "request_id": "req_01JF3K"}}
```

The error codes of v1. Each one always comes with the same HTTP status. New codes can come within v1, so treat a code that you do not know by its status:

| Code | Status | Means |
| --- | --- | --- |
| `bad_request` | 400 | the request is wrong; `details.field` names the field or parameter |
| `confirm_required` | 400 | an action that loses something needs a word in `confirm`: `ERASE` for the answer `erase` to a problem, `FRESH` for `POST /recovery/start-fresh` |
| `unauthorized` | 401 | no sign-in or no valid token; see "Access" |
| `forbidden_scope` | 403 | the scope of the token is too small; `details.scope` has the one that is needed |
| `not_found` | 404 | there is no such resource, or no such endpoint |
| `method_not_allowed` | 405 | the endpoint exists, but not with this method |
| `conflict` | 409 | the state of something does not allow it now; the message says why, and `details` may have `job` or `version` |
| `locked_by_env` | 409 | a setting is set by a variable; `details.field` and `details.env_var` name both |
| `kind_immutable` | 409 | the kind of a collection that has a tape |
| `wrong_tape` | 409 | another tape than the expected one is in the drive |
| `tape_not_blank` | 409 | the tape in the drive is not blank |
| `drive_busy` | 409 | the drive is busy, for example with a job; `details.job` names the job if there is one |
| `no_drive` | 409 | the drive does not answer or is not connected, or no drive can do it |
| `setup_incomplete` | 409 | the setup has not ended; `details.step` has the step |
| `request_in_progress` | 409 | a request with the same `Idempotency-Key` still runs |
| `answer_unavailable` | 409 | the answer to an earlier request with the same `Idempotency-Key` was not kept |
| `idempotency_key_reused` | 422 | the same `Idempotency-Key` with another path, query or body |
| `upgrade_required` | 426 | `GET /drive-agent` without the upgrade, or with another version of the protocol |
| `internal` | 500 | something went wrong in tapeshelf; the log has it under `request_id` |
| `source_unreachable` | 503 | a share or a folder does not answer or cannot be read |

## Versioning and v1 boundaries

The contract of v1 is frozen: a script that works with one version of tapeshelf works with every later one that has `/api/v1`, if it follows the rules below. Frozen does not mean that nothing comes.

What can still change within v1:

- New endpoints, new fields in answers, new optional fields and query parameters in requests, new events and new error codes can come. So can new values where a field has one of a list, such as a new `kind` of a job or a new `reason`, and new steps of a job.
- Texts for people can change at any time: `message` of an error, `title`, `detail`, `blocked` and similar sentences. Compare `code`, `kind`, `state` and the names of steps, never a sentence.
- The order of the fields in an object can change, and that of a list if this page does not name one.

What cannot change within v1:

- An endpoint, a field, a query parameter, an event, an error code or a value of a list does not go away and gets no other name or meaning.
- A field keeps its type, its unit and the format of its IDs. One that is always there stays, and one that is never `null` does not become `null`.
- A request that is accepted now does not need a new field, and an endpoint does not need a larger scope.
- An error code keeps its HTTP status. A list that is a plain array stays one, and a list in pages stays in pages.

So a script has to:

- ignore fields and events that it does not know, instead of refusing the whole answer. If you make a client from `openapi.yaml`, see that it does so too;
- expect values that it does not know, and do something harmless with them, such as showing them as they are;
- treat an error code that it does not know by its status.

The other way round there is no promise: an older tapeshelf refuses a request with a field that only a newer one knows, with `400`. `GET /version` says which one runs.

- A change that breaks one of these rules needs `/api/v2`; both run side by side for at least one release.
- `openapi.yaml` is the contract. The tests of tapeshelf compare it and the tables of this page with the program, so an endpoint that is here exists, and real answers have the fields that are there.
- The on-tape format (`/_tapeshelf/` manifest and catalog copy) has its own `format_version`, independent of the API.
- Two other interfaces have version numbers of their own, and the rules of `/api/v1` are not theirs. The protocol of a computer with tape drives is `tapeshelf-drive/1` in the header `Upgrade` of `GET /drive-agent`; both programs must speak the same version, see [drive-agent.md](drive-agent.md). An exporter follows contract 1 of [exporters.md](exporters.md), which never changes.

Not in v1: users and roles, tape encryption, tape libraries and changers, several libraries in one instance, uploading data through the API, webhook subscriptions, bulk-edit endpoints and GraphQL, addresses or coordinates for places.
