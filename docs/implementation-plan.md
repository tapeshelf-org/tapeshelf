# tapeshelf — implementation plan

One Go binary, SQLite, server-rendered HTML (templ + htmx 4 + SSE), with the reference LTFS tools and media tools run as subprocesses, in a Debian-slim container. The choice optimises for two things only: long-term maintainability by one person, and implementation speed with AI coding agents. The API is specified separately in [api.md](api.md); what the product does is in [product.md](product.md).

Library facts were checked on the web on 2026-12-18. [dependencies.md](dependencies.md) has the version and the licence of everything that we use, and the day on which each was checked.

## Stack

| Area | Choice | Licence, status |
| --- | --- | --- |
| Language | Go 1.26+ | BSD-3 |
| HTTP | stdlib `net/http` (`ServeMux`), no framework | — |
| UI | [templ](https://github.com/a-h/templ), htmx 4.0 with the `hx-sse` extension (one vendored `htmax.min.js`), SortableJS for drag reorder | templ MIT, v0.3.1118, pinned in `tools/templ`; htmx 0BSD, 4.0.2; SortableJS MIT, 1.15.7; see [dependencies.md](dependencies.md) |
| Database | SQLite in WAL mode via [modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite) (pure Go, no cgo) | BSD-3, v1.64.0 |
| Data access | [sqlc](https://github.com/sqlc-dev/sqlc) typed queries, plain SQL migrations | MIT, v1.31.1, pinned in `tools/sqlc` |
| Jobs | own `jobs` and `job_steps` tables, one worker per drive | no library |
| LTFS | [LinearTapeFileSystem/ltfs](https://github.com/LinearTapeFileSystem/ltfs/releases): `mkltfs`, FUSE mount, `ltfsck` as subprocesses | BSD-3, v2.4.9.0 |
| MAM, TapeAlert, serials | native `SG_IO` ioctls via `golang.org/x/sys/unix` (READ ATTRIBUTE, LOG SENSE 0x2E, INQUIRY) | about 300 lines of own code |
| Previews | `exiftool` (embedded JPEG from RAW, EXIF), `vipsthumbnail`, `ffmpeg` for video frames, all subprocesses | packages of Debian 13: exiftool Artistic or GPL, libvips LGPL-2.1+ with GPL libraries, ffmpeg GPL-2+; see [dependencies.md](dependencies.md), also for what publishing the image needs |
| Label PDF | [signintech/gopdf](https://github.com/signintech/gopdf), bars and QR modules drawn as vector rectangles; QR matrix from [boombuler/barcode](https://github.com/boombuler/barcode), Code 39 in own code | MIT, gopdf v0.39.1 and barcode v1.1.1; see [dependencies.md](dependencies.md) |
| Notifications | [nicholas-fedor/shoutrrr](https://github.com/nicholas-fedor/shoutrrr) as a library for ntfy and the extra URLs; own code on `net/smtp` for email | MIT, v0.18.0; see [dependencies.md](dependencies.md) |
| API contract tests | [santhosh-tekuri/jsonschema](https://github.com/santhosh-tekuri/jsonschema), in tests only | Apache-2.0, v6.0.3 |
| Browser tests | [chromedp](https://github.com/chromedp/chromedp) with the Chrome or Chromium of the machine; only in tests and tools, never in the server | MIT, v0.24.8 |
| Container | multi-stage build: LTFS compiled from source, runtime `debian:stable-slim` | needs `/dev/fuse`, `SYS_ADMIN`, device cgroup rules, and no AppArmor profile that forbids mounts |

Reasons for the less obvious choices:

- **Subprocesses over cgo.** A RAW or video decoder that crashes on a malformed file costs one preview, not a six-hour job. ARM cross-builds stay trivial.
- **RAW previews** extract the JPEG the file already contains. On a modest NAS CPU that is far cheaper than demosaicing; libvips RAW decoding is the fallback.
- **Previews in a second SQLite file.** The catalog stays small and is cheap to copy to tape (`VACUUM INTO`, then zstd).
- **gopdf, not go-pdf/fpdf**, because fpdf was archived in 2025.
- **htmx 4.0.** Built-in morph swaps (no lost focus or scroll in tables and the photo grid), `fetch()` instead of XHR, explicit attribute inheritance (`:inherited`), `<hx-partial>` for multi-target updates, SSE via the `hx-sse` extension over `fetch` + `ReadableStream`. Watch out: on npm 4.0 is tagged `next` until early 2027, and coding agents know 2.x better. So AGENTS.md carries an htmx 4 cheat sheet, and CI runs the `upgrade-check` of the npm package `htmx.org`, pinned in `tools/htmx`, on the templates to catch 2.x syntax (npm in checks only, never in the build).
- **One label layout function** produces both the on-screen SVG preview and the PDF, so they cannot drift.

## Alternatives considered

Go with an SPA came closest; it lost on maintenance, not capability.

| Stack | Where it wins | Why it loses |
| --- | --- | --- |
| Go + React/Svelte SPA | photo grid with 48k items, API "for free" | a second toolchain and an npm tree that won't build untouched in 5–10 years; the mockups are plain HTML, so porting to templ is mechanical |
| Rust (axum + rusqlite) | Proxmox Backup Server already has tape code (SG, MAM, TapeAlert) | slower to implement: compile times, async plumbing for subprocess orchestration, no shoutrrr equivalent; only three SCSI commands are needed |
| Python (FastAPI) | fastest to a demo; Apprise, ReportLab, pyvips | interpreter and dependency drift in the image, weaker compile-time checks on agent-written code, harder to keep a 300 MB/s hash-and-copy pipeline steady |
| TypeScript full-stack | one language | ioctls, FUSE supervision and multi-hour streaming are its weakest areas |

The SSR weak spot, the photo grid, is one vanilla-JS component fed by JSON. The same component is needed anyway for `index.html` on every Photos tape.

Prior art: [yatm](https://github.com/samuelncui/yatm) (BSD-2) is a Go tape manager that writes through an LTFS mount and reads cartridge memory itself. Its front end (React + gRPC) is not worth copying.

## Architecture

One Go process: the HTTP server, the scheduler, the scanner pool and one worker per drive are goroutines. Web and API call the same `app` layer.

```
            Browser (via reverse proxy, Remote-User)      Scripts / Home Assistant (API token)
                          │                                            │
  ┌───────────────────────┼──────── tapeshelf container · one Go process ───────────────┐
  │                 web (templ + htmx, SSE)                       api (/api/v1)          │
  │                          └──────────────► app (use cases) ◄───────┘                  │──► /data
  │                                  │             │             │                       │    catalog.db
  │                               scan           job          preview                    │    previews.db
  │                          scanner pool   worker per drive  exiftool, vips, ffmpeg     │
  └──────────────────────────────────┼─────────────┼─────────────────────────────────────┘
                                     ▼             ▼
                              NAS /storage     LTO drives (LTFS FUSE, SG_IO)
```

**Write pipeline.** Reader (NAS, sha256 on the fly) → bounded RAM buffer of 1–4 GB → writer doing 1 MB writes into the LTFS mount. The tape starts only when the buffer is primed, so slow network shares cannot stop it. The buffer is filled again before the next write only if the tape had no data for more than a second; whether every file needs a full buffer is decided by the hardware runs. Sources below about 47 MB/s go through a buffer in `/staging`, which is filled before the tape starts and again while it runs. The package `internal/pipeline` does this, and its comment says what each failure leaves on the tape.

**The drive in another computer.** Some people want tapeshelf on a NAS that is always on, and the drive in a computer that runs only for backups. That is planned, in the epic `tapeshelf-63w`, and of it the folder on the disk of the other computer (`internal/tape/spool`), the protocol (`internal/tape/remote`) and the jobs that use that folder are built. [drive-agent.md](drive-agent.md) is the design. In short:

- A daemon on the other computer, `tapeshelf drive-agent`, is a tape drive for the main program: one more implementation of `tape.Drive` and `tape.Volume`, which the registry gets through `drives.Source`. Catalog, plan and queue stay in the main program. A computer that is off is a drive that is `gone`.
- The daemon opens one connection to the main program, also through the reverse proxy, and answers HTTP/2 requests on it.
- The daemon collects files in a folder on its own disk, 200 GB for example, and writes the tape from there while more arrive. "Copy everything first" is the same with another rule for the start.
- `Volume.Sync` would empty that folder every time. So a volume with such a folder has an optional interface, with which the write job asks for syncs in the background. Other backends stay as they are.

Until then: only `internal/tape`, the lab and the code that starts the program may know that a drive is in the same machine. Everything else uses the registry and the two interfaces, and expects that any call can end with `ErrDriveGone`.

**Surviving restarts.** Each job is a persisted state machine. Its steps are some of the nine in `internal/job/kind.go`, `summary`, `prepare`, `plan`, `format`, `read`, `write`, `verify`, `finalize` and `clean`, in the order of its kind; `docs/api.md`, "Jobs and queue", lists them for each kind. A job that has ended is `done`, `cancelled` or `failed`: these are states, not steps.

Every step and every written file is committed to SQLite only after an LTFS index sync. On start-up, jobs in `running` are reconciled: read the tape's index, compare with the catalog, resume from the last synced file.

**Waiting for a human.** Waiting for a tape is no step either, but the state `waiting` with `wait.reason` `tape` or `blank_tape`. The worker looks at what the registry knows about the drive, compares the cartridge number from the MAM and the LTFS volume UUID, and either proceeds, ejects the tape, or asks whether it may be erased. `internal/tape/blanktape` has the rules for blank tapes.

**Live progress.** An in-process event bus feeds one SSE endpoint; htmx swaps fragments. The JSON API reads the same service layer and the same events.

**Config.** `config` parses the environment variables once into a struct where every field carries its source (env, UI or default); the source drives the lock icons. `settings` adds the values changed in the UI, which are in the `settings` table.

## Repository layout

The core is organised by domain, not by layer: with `models/`, `services/`, `repositories/` every change touches three directories. The dependency direction is enforced: `web` and `api` → `app` → domains → `store`.

```
cmd/tapeshelf/main.go          # config, db, listener, signals; then server.Run
internal/
  server/                      # the wiring of everything, for the program and for test/e2e
  config/                      # env parsing; every field carries Source (env|ui|default)
  settings/                    # merges env, UI-owned values and defaults
  store/                       # the only package that touches SQL
    migrations/*.sql           # named by UTC time, see AGENTS.md
    queries/*.sql              # sqlc input, one file per domain
    gen/                       # sqlc output, never edited
  catalog/                     # files, versions, items, search, rebuild
    backup/                    # nightly backups, the copy for a tape
  collection/                  # Archive / Snapshot / Photos rules, item depth
    archiving/                 # the job kind write: summary, plan, format, write, verify, finalize
    describing/                # asks the exporters, and what stays of their answers
    restoring/                 # the job kind restore: plan, read, verify
  library/                     # tapes: numbers, barcodes, states, volumes, copies
  storage/                     # what is mounted under /storage, its speed, the folder tree
  scan/                        # walking the NAS, change detection, hashing
  plan/                        # bin-packing into volumes, thresholds (pure functions)
  job/                         # queue, state machine, per-drive worker, resume
  ontape/                      # names of files on a tape, /_tapeshelf/: README, manifest, catalog copy
  pack/                        # tar files with many small files: writing them, reading one file
  pipeline/                    # NAS -> buffer -> tape with sha256, staging, read-back
  tape/
    drive.go                   # Drive and Volume interfaces
    drives/                    # registry: known drives, their state, who uses one
    ltfs/                      # mkltfs / ltfs / ltfsck subprocess wrappers
    scsi/                      # SG_IO: MAM, TapeAlert, INQUIRY
    fake/                      # directory-backed drive for tests
    spool/                     # a folder on a disk in front of any drive, see drive-agent.md
    remote/                    # planned: a drive over a connection, see drive-agent.md
    selftest/                  # the job kind drive_test
    tapetest/                  # conformance suite for every implementation
  preview/                     # exiftool / vipsthumbnail / ffmpeg, previews DB
  summary/                     # the contract with exporters: the request, the reader of a bundle
  label/                       # sheet layout -> SVG and PDF from one function
  notify/                      # ntfy, email, shoutrrr, quiet hours, weekly summary
  events/                      # in-process bus (job progress, tape inserted)
  eventstream/                 # what the streams for pages and for scripts share
  app/                         # use cases: the ONLY thing web and api call
    simulator/                 # the drive of TAPESHELF_DEV=1 and its tapes
  fault/                       # errors that the user can act on, with the codes of the API
  guard/                       # calls to a share that may never return
  paging/                      # cursors and pages for long lists
  idempotency/                 # answers to requests with an Idempotency-Key
  requestid/                   # connects a response with the log
  schedule/                    # something that happens every day
  lab/                         # `tapeshelf lab`, the measurements for risks 1 to 4; deleted after them
  web/
    server.go  routes.go       # what all pages share; their routes are in screens_<area>.go
    demo/                      # TAPESHELF_DEMO=1: the pages with the sample data of app/fixture
    routes/                    # typed URL builders
    render/                    # pages, fragments and errors as responses
    ui/                        # primitives: pill, btn, box, tile, bar, tabs…
    layout/                    # shell.templ (sidebar), setup_shell.templ (wizard)
    format/                    # Bytes, Duration, RelDate, Count; pure and tested
    copy/                      # all user-facing wording
    sse/                       # the live fragments: page, action and stream use one function
    pages/
      overview/ jobs/ collections/ tapes/ files/
      photos/ labels/ settings/ setup/ recovery/
      devdrive/                # /dev/drive, only when TAPESHELF_DEV=1
        # each: handler.go vm.go page.templ fragments.templ handler_test.go
    devcatalogue/              # /dev/ui, only when TAPESHELF_DEV=1
    static/                    # tokens.css app.css fonts/ app.js htmax.min.js sortable.min.js photogrid.js
  api/                         # /api/v1 handlers, openapi.yaml
  access/                      # who may do what: proxy header, tokens, scopes
  token/                       # the API tokens
test/
  golden/                      # rendered HTML snapshots and their harness
  e2e/                         # whole jobs on tape/fake
  browser/                     # tests in a headless browser, and the screens for make screenshots
  vm/                          # VM with virtual drives (mhvtl), for make test-vtl
  exporters/                   # copies of exporters of tapeshelf-org/exporters for the tests: kit/, sample/ and romm/
design/                        # the 56 mockups, frozen as reference
tools/lint/                    # custom lint rules
tools/screenshots/             # screens next to their mockups
AGENTS.md
```

Ten `pages/` packages cover the 56 screens; a screen is a file, not a package. `recovery/` covers rebuild, lost tape, migration and restore.

## Templates and UI

Templates have four layers, each importing only the one below. A template receives a ready view model and neither computes nor formats. The snippets show the idea and were not compiled; `/dev/ui` and "htmx" in `AGENTS.md` have what runs.

1. **Shell** (`layout`): sidebar with the numbers next to Jobs and Drives, the single SSE connection.
2. **Page** (`pages/x/page.templ`): one per screen, composes sections.
3. **Sections and fragments** (`pages/x/fragments.templ`): the units htmx replaces.
4. **Primitives** (`ui`): no domain knowledge, no htmx. The set matches the mockups: `Pill`, `Btn`, `Header`, `Box`, `H2`, `Tile`/`Tiles`, `Bar`, `Two`, `KV`, `Tabs`. The final list, with the patterns that the mockups repeat, is in `AGENTS.md`, "Primitives".

A primitive. `<progress>` instead of a sized `div` means the bar needs no inline `style`:

```go
package ui

type Tone string
const ( Muted Tone = "muted"; Ok Tone = "ok"; Warn Tone = "warn"; Bad Tone = "bad" )

templ Pill(text string, tone Tone) {
	<span class={ "pill", "pill--" + string(tone) }>{ text }</span>
}

templ Bar(pct int, label string) {
	<progress class="bar" max="100" value={ strconv.Itoa(pct) } aria-label={ label }></progress>
}
```

A page composed from primitives:

```go
package jobs

templ Page(vm PageVM) {
	@layout.Shell(vm.Shell) {
		@ui.Header(ui.HeaderProps{Title: copy.JobsTitle, Sub: copy.JobsIntro})
		@RunningCard(vm.Running)
		@Queue(vm.Queue)
	}
}
```

A fragment updated by buttons and over SSE:

```go
templ RunningCard(vm RunningVM) {
	<section id="jobs-running-card">
		@ui.Box() {
			@ui.H2(vm.Title, vm.Sub)
			@ui.Bar(vm.Pct, vm.Title)
			<p class="muted">{ vm.Progress }</p>
			@ui.ActionBtn(ui.Action{Label: copy.PauseAfterFile, URL: vm.PauseURL, Target: "#jobs-running-card"})
		}
	</section>
}

// sse/: the same component wrapped in <hx-partial>, sent as an unnamed message
templ partial(id string, fragment templ.Component) {
	<hx-partial hx-target={ "#" + id } hx-swap="outerMorph">
		@fragment
	</hx-partial>
}
```

One line registers the fragment with the events that change it. Its function builds the view model. Formatting ("1.46 TB", "about 9 h", dates) happens while building, never in the template:

```go
live.Add("jobs-running-card", access.Read, h.runningCard, events.JobProgress{}, events.JobUpdated{})

func (h *Handler) runningCard(ctx context.Context) (templ.Component, error) {
	st, err := h.app.RunningJob(ctx)
	if err != nil {
		return nil, err
	}
	return RunningCard(toRunningVM(st)), nil
}

func toRunningVM(s app.JobStatus) RunningVM {
	return RunningVM{
		Title:    copy.JobTitle(s),
		Pct:      s.Percent(),
		Progress: format.Bytes(s.Done) + " of " + format.Bytes(s.Total) +
			" · " + format.Rate(s.Rate) + " · " + format.About(s.ETA),
		PauseURL: routes.JobPause(s.ID),
	}
}
```

The shell opens one connection, which names the fragments of the page: `<body hx-sse:connect="/events?show=jobs-running-card,shell-job-badge" hx-swap="none">`. The `sse/` package listens to events, calls the same `runningCard`, and sends the result inside `<hx-partial hx-target="#jobs-running-card">`. First page load, button response and live stream share one render path. Verified with htmx 4.0.2 in a browser: `<hx-partial>` accepts `hx-swap`, also `outerHTML`. Fragments are swapped with `outerMorph` and not `outerHTML`, so that an update does not take away the focus, typed text or the scroll position.

After a lost connection htmx connects again with `Last-Event-ID`, and the bus sends what the page has missed. If it cannot, as after a restart, the stream sends `event: stale`, and the page loads itself again and morphs into the answer. "Live fragments" and "The event stream" in `AGENTS.md` have the rules.

## Rules that keep it tidy

Every rule here can be checked automatically or by grep; together they keep 56 screens consistent for years.

- **Three kinds of struct, never mixed.** `store/gen` rows stay in `store` and the domain packages. `app` returns domain structs. Templates receive only view models: strings, ints, bools and URLs.
- **Templates only lay out.** No SQL, no `app` calls, no arithmetic beyond `if` and `range`, no `format.*`. Missing a value → add a field to the view model.
- **One name in four places.** `jobs-running-card` is the element id, the `<hx-partial>` target in the SSE stream, the templ component `jobs.RunningCard`, and the endpoint `GET /frag/jobs-running-card`.
- **Routes.** Pages: `GET /jobs`. Fragments: `GET /frag/<name>`. Actions: `POST /<area>/<id>/<verb>`, returning the fragment they changed. API twin: `POST /api/v1/<area>/<id>/<verb>`. The UI HTML stream is `GET /events`; the JSON stream for scripts is `GET /api/v1/events`. All in `screens_<area>.go`, with typed URL builders so templates never concatenate paths.
- **`hx-*` attributes** appear only in `ui` helpers (`ActionBtn`, `LazySection`, `SortableList`) and on fragment roots. In htmx 4 nothing is inherited without `:inherited`, which we do not use.
- **Errors are fragments too.** htmx 4 swaps 4xx and 5xx responses, so an action handler returns a message for the place next to the fragment, never a bare error page. The fragment itself stays as it is, because the next progress event would replace a message inside it within a second.
- **One SSE connection, in the shell.** Unnamed messages carry `<hx-partial>`; named events (`event:`) are only for `hx-trigger="… from:body"` and small scripts; there are `stale` and `heartbeat`.
- **CSS: tokens plus one hand-written file, no Tailwind.** Tailwind would bring back npm, and utility strings are exactly the per-screen drift to avoid. The dozen colours from the mockups become custom properties in `tokens.css` (`--bg`, `--panel`, `--line`, `--accent`, `--archive`, `--snapshot`, `--photos`); `app.css` has one block per primitive plus a few layout classes (`.row`, `.stack`, `.two`). Target: a few hundred lines, zero `style=`.
- **HTML and JSON share `app`.** Every button calls one `app` method, and the API handler calls the same one. A test walks the routes and fails if an action has no API twin.
- **Wording lives in `web/copy`.** Constants and small functions (`copy.JobInsertTape`, `copy.NoticeInsertTape`) used by the pages and by `app` for the notifications. A later translation is then one package.
- **Minimal client state.** Our own JavaScript is in `app.js`, without a build step: the notice of a lost connection and what finds one, double clicks, dragging, and later selection. Only the photo grid gets a file of its own. Everything else is a server round trip, and no attribute of htmx that needs `eval` is used.

## Guardrails for AI agents

Agents produce consistent code when they have one example to copy and a CI that rejects deviations.

**AGENTS.md** contains:

1. The package map and allowed import directions.
2. The "add a screen" recipe: view model → templ → handler → route → golden test.
3. The primitive list, and the rule that a new primitive is its own change with a catalogue entry.
4. The naming conventions above and a short htmx 4 cheat sheet (`outerMorph`, `hx-sse:connect`, `<hx-partial>`, new event names), because agents default to 2.x syntax.
5. Commands: `make gen` (templ and sqlc), `make test`, `make lint`.
6. The forbidden list (below).

**Component catalogue `/dev/ui`** renders every primitive in every variant and every fragment with fixture view models. It is the agents' visual reference and the first page to look at in review.

**Golden tests.** Each page and fragment renders from a fixture view model and is compared with `test/golden/*.html`. `make golden-update` regenerates them, so every UI change shows up as an HTML diff. View-model builders get table tests; that is where "about 9 h" and "1.46 TB" are pinned.

**Lint in CI** fails the build when:

- `templ fmt` or `gofmt` produce a diff, or `go vet` / `staticcheck` fail;
- generated code is stale (`make gen` leaves changes);
- a `.templ` contains `style=`;
- `hx-` appears outside `ui/` and fragment roots;
- a hex colour appears outside `tokens.css`;
- `store/gen` is imported under `web/`;
- `format` is imported from a `.templ`;
- two fragments share a name;
- the `upgrade-check` of htmx 4 finds htmx 2 syntax;
- `htmax.min.js` or `sortable.min.js` differs from the pinned npm package.

The direction `web → app → domains → store` is enforced by a rule in `tools/lint`. "Lint rules" in `AGENTS.md` lists all rules.

### Porting the mockups

1. The shell, all primitives and `/dev/ui`, compared with the mockups until they match.
2. One screen by hand, end to end: Jobs, because it has SSE and actions. AGENTS.md points to it as the pattern.
3. Then one screen per agent task. Input: the mockup file and the recipe. Output: view model, templ, handler with fixture data, golden file. Done only when a screenshot matches the mockup and lint passes.
4. A first pass on fixtures only, so all screens are clickable before the backend exists. Then fixtures give way to `app` calls, area by area.
5. If a mockup needs something no primitive offers, stop and extend the set deliberately instead of adding local markup.

## Testing without a drive

About 90% of the logic is tested in plain `go test` on a fake drive; a real drive is needed only for a manual pre-release checklist.

1. **`Drive` and `Volume` interfaces with a directory-backed implementation** (`tape/fake`). Covers planning, packing, catalog, jobs and UI; runs in any CI.
2. **[mhvtl](https://github.com/markh794/mhvtl) in a throwaway VM** for the SCSI layer. It needs a kernel module, so it won't run in hosted CI containers. Until the first release it runs on the owner's Mac. Its releases are rare and the last one crashes, so `test/vm` pins a commit. [CERN CTA](https://eoscta.docs.cern.ch/v5/dev/setup/mhvtl) uses it this way.
3. **Whole jobs in that VM**, `make test-vtl`, started by hand: `mkltfs`, write, `kill -9` mid-write, resume, verify.
4. **The real drive** only for the manual pre-release checklist.

Reference LTFS 2.4.9.0 formats, mounts, writes, checks and repairs tapes on mhvtl, so the fallback, QuadStor VTL, is not needed. "Virtual drives" in `AGENTS.md` says what the VM does and how it differs from a real drive.

## Risks and the first two weeks

The first four risks need the real HP Ultrium 3000 and come first; only the first can change the architecture. `docs/hardware-runs.md` describes these runs.

1. **Write throughput through FUSE.** Measure MB/s and repositioning with a slow source and different buffer sizes. If LTFS can't keep the drive streaming, the fallback is writing straight to `/dev/nst` and giving up LTFS.
2. **Resume after power loss.** What LTFS guarantees at a sync point, how to force a sync from outside, and how long `ltfsck` takes on a full tape.
3. **SG_IO while LTFS holds the drive.** Whether MAM and TapeAlert reads work alongside the mount, and whether reading TapeAlert clears flags LTFS needs.
4. **LTFS in the container.** Source build on current Debian, FUSE permissions, HP LTO-5 with its actual firmware.
5. **Catalog scale.** 5 million synthetic rows; time folder listing, "where is this sha256", and export to tape. Measured with `make test-scale`: every request well under 100 ms, the export in 8 s, 322 bytes for each file; `docs/performance.md` has the numbers.
6. **Preview throughput.** 1,000 NEF files and 100 videos on the target CPU.
7. **One screen end to end** (Jobs with live progress) to fix the templ, htmx and SSE conventions before agents produce the other 34, including `hx-sse:connect` with `<hx-partial>`.

## Anti-patterns

This list goes straight into AGENTS.md.

- A `utils` or `helpers` package; it becomes the junk drawer.
- sqlc rows or domain structs passed straight into templates.
- Formatting in templates, or a second formatter in JS.
- A generic "render any table" component driven by reflection or config; write the three or four real tables.
- Fragments that swap large page regions "to be safe"; swap the smallest named unit.
- Out-of-band swaps scattered through handlers; if several places must change, emit an event and let SSE do it.
- A second SSE connection per widget; keep the one in the shell.
- Business rules in handlers (thresholds, "can this tape be closed"); they belong in `plan`, `collection` or `job`.
- API handlers that compute things themselves instead of calling `app`.
- Agents adding dependencies or primitives as a side effect of porting a screen.
- Editing generated code, or committing without re-running `make gen`.
