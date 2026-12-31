# Project Instructions for AI Agents

# tapeshelf

Self-hosted manager for a home LTO tape archive: one Docker container on a NAS that plans, writes, verifies, copies and restores LTFS tapes, and keeps a catalog of every file ever archived.

**Status:** UI design is finished (56 mockups), the stack and API are decided, and the application is built; `README.md`, "What tapeshelf does", describes it. The remaining work is planned as beads issues (`bd ready`).

The owner writes to you in Polish; answer in Polish. Everything in the repo (code, UI text, docs, commit messages) stays in English.

## Read first

Before you write code, read `AGENTS.md`: package map, import directions, conventions, forbidden list and anti-patterns.

1. `docs/product.md` — what the product does and every decision made so far. Wins over the mockups when they disagree.
2. `design/README.md` — index of the 56 screens. Open `design/screens/index.html` in a browser, or view the PNGs in `design/screenshots/`.
3. `docs/implementation-plan.md` — stack, architecture, repo layout, template conventions, guardrails, risks.
4. `docs/api.md` — `/api/v1`: conventions, resource structs, every endpoint. Written for people who write scripts.

## Decisions that are settled

- One instance = one household. No users; sign-in via a reverse proxy (`Remote-User` from `TAPESHELF_TRUSTED_PROXY`); API tokens with scopes for scripts. A second library = a second instance with another tape-number prefix.
- Collection kinds: Archive, Snapshot, Photos. One collection per tape. Items never split across tapes (only a single file bigger than a tape is split). Small files packed into tars.
- Every tape is LTFS and self-describing (`/_tapeshelf/`: README, manifest, catalog copy, previews for Photos).
- Config from docker-compose env vars wins over the UI and shows locked. Secrets only via `*_FILE`.
- No encryption and no tape libraries in v1.
- Stack: Go, stdlib `net/http`, templ + htmx 4 (with `hx-sse`) + SSE, SQLite via modernc + sqlc, LTFS and media tools as subprocesses, `SG_IO` for MAM/TapeAlert, gopdf for labels, shoutrrr for notifications, Debian-slim container.

## Conventions

They live in `AGENTS.md`, sections "Package map" to "Anti-patterns". `AGENTS.md` is not loaded automatically; open it. Sections that appear in both files are copies, so change both.

## Working on the design

- Mockups are standalone HTML with inline styles in `design/screens/`. Edit them directly; the sidebar and `<style>` block are repeated in every file. After a change, regenerate the matching PNG in `design/screenshots/` if you have a headless browser.
- Keep sample data consistent across screens. Canonical "everyday" state, Dec 18, 2026: one LTO-5 drive (HP Ultrium 3000) writing job #57 to T008.

  | Tape | Contents |
  | --- | --- |
  | T001 | PS5 Vol. 1, Dec 2025, copy 2 is T101 at Family house |
  | T002 | PS4 Vol. 1, copy 2 is T102 at Family house |
  | T003 | Photos Vol. 1 (2010–2021) |
  | T004 | PS4 Vol. 2, copy 2 missing (needs a blank tape) |
  | T005 | Photos Vol. 2 (2022–Sep 2026) |
  | T006 | PS5 Vol. 2, copy 2 → T106 queued |
  | T007 | Retro Games Vol. 1 (2,046 items, 1,832 on T007) |
  | T008 | PS5 Vol. 3, open, in the drive |
  | T009 | Projects & docs snapshot chain |

  Queue: Family archive Vol. 1 → T010, Retro Games Vol. 2 → T011, copy T006 → T106 (about 9 h), snapshot Dec 30. 3 blank tapes, 11.8 TB on tape, 1.3 TB waiting. PS4 has one item kept for later (38 GB, new since Dec 2; 341 items in all), and nothing else is. Migration examples use LTO-7 tapes T012–T015.
- The setup screens are a separate scenario (a fresh install): Projects & docs becomes T001.

## Open points

- Answered: `<hx-partial>` accepts `hx-swap`, also `outerHTML`. We use `outerMorph`, which keeps focus and typed text. See "htmx" in `AGENTS.md`.
- Answered: versions and licences are checked and listed in `docs/dependencies.md`. The image has the licence texts, and `make image-sources` collects the source. Both are published for each version, since v1.0.0-rc1; see "Passing on the image" there.
- Answered: the API choices are confirmed by the owner: restore only via `POST /jobs`; scope names `read`/`queue`/`manage`/`admin`; `GET /previews/{id}` returns an image.
- Answered: reference LTFS works on mhvtl, with a fixed commit and not with its release 1.8-0. `make test-vtl` uses it; see "Virtual drives" in `AGENTS.md`. It runs by hand on the owner's Mac until the first release, and nothing runs at night by itself.

## First two weeks (when implementation starts)

Prototype against the real drive first; only item 1 can change the architecture.

1. Write throughput through the LTFS FUSE mount with a slow source (buffer sizes, repositioning). Fallback: raw `/dev/nst` without LTFS.
2. What survives a power cut at an LTFS index sync; how long `ltfsck` takes on a full tape.
3. `SG_IO` MAM and TapeAlert reads while LTFS holds the drive.
4. LTFS built in the container on current Debian with the HP LTO-5.
5. Catalog with 5 M synthetic rows: folder listing, sha256 lookup, export.
6. Previews: 1,000 NEF and 100 videos on the NAS CPU.
7. The Jobs screen end to end (templ + htmx 4 + SSE) to fix conventions before porting the other 34.


<!-- BEGIN BEADS INTEGRATION v:1 profile:minimal hash:1105d646 -->
## Beads Issue Tracker

This project uses **bd (beads)** for issue tracking. Run `bd prime` to see full workflow context and commands.

### Quick Reference

```bash
bd ready              # Find available work
bd show <id>          # View issue details
bd update <id> --claim  # Claim work
bd close <id>         # Complete work
```

### Rules

- Use `bd` for ALL task tracking — do NOT use TodoWrite, TaskCreate, or markdown TODO lists
- Run `bd prime` for detailed command reference and session close protocol
- Use `bd remember` for persistent knowledge — do NOT use MEMORY.md files

**Architecture in one line:** issues live in a local Dolt DB; sync uses `refs/dolt/data` on your git remote; `.beads/issues.jsonl` is a passive export. See https://github.com/gastownhall/beads/blob/main/docs/core-concepts/sync-concepts.md for details and anti-patterns.

## Agent Context Profiles

The managed Beads block is task-tracking guidance, not permission to override repository, user, or orchestrator instructions.

- **Conservative (default)**: Use `bd` for task tracking. Do not run git commits, git pushes, or Dolt remote sync unless explicitly asked. At handoff, report changed files, validation, and suggested next commands.
- **Minimal**: Keep tool instruction files as pointers to `bd prime`; use the same conservative git policy unless active instructions say otherwise.
- **Team-maintainer**: Only when the repository explicitly opts in, agents may close beads, run quality gates, commit, and push as part of session close. A current "do not commit" or "do not push" instruction still wins.

## Session Completion

This protocol applies when ending a Beads implementation workflow. It is subordinate to explicit user, repository, and orchestrator instructions.

1. **File issues for remaining work** - Create beads for anything that needs follow-up
2. **Run quality gates** (if code changed) - Tests, linters, builds
3. **Update issue status** - Close finished work, update in-progress items
4. **Handle git/sync by active profile**:
   ```bash
   # Conservative/minimal/default: report status and proposed commands; wait for approval.
   git status

   # Team-maintainer opt-in only, unless current instructions forbid it:
   git pull --rebase
   git push
   git status
   ```
5. **Hand off** - Summarize changes, validation, issue status, and any blocked sync/commit/push step

**Critical rules:**
- Explicit user or orchestrator instructions override this Beads block.
- Do not commit or push without clear authority from the active profile or the current user request.
- If a required sync or push is blocked, stop and report the exact command and error.
<!-- END BEADS INTEGRATION -->


## Build & Test

You need Go 1.26 or newer, `make` and `git`, and on Linux a C compiler for the race detector. `make ci` also needs `npm` and Python 3 (from 3.9 on), for one lint check, for the tests of the exporters and for the test of the text of a release, `zstd` and `sqlite3`, because a test follows the README of a tape, and `curl`, because tests run the examples of the page for API tokens, of `docs/exporters.md`, of `docs/user/restore.md` and of `docs/user/another-computer.md`. The tests of the previews need `exiftool`, `vipsthumbnail` and `ffmpeg`: `brew install exiftool vips ffmpeg` on macOS, `apt install libimage-exiftool-perl libvips-tools ffmpeg` on Debian. The browser tests and `make screenshots` need Google Chrome or Chromium 132 or newer. Docker is needed only for the container.

```bash
make build   # compile to bin/tapeshelf
make run     # build, then serve on http://localhost:8420
make test    # all tests, with the race detector and the test cache
make lint    # formatting, go vet, staticcheck and the rules of this project
make gen     # regenerate generated code (sqlc, templ); needs no installed tools
make golden-update   # write the HTML that the templates render now to test/golden
make screenshots     # render screens next to their mockups in test/screenshots/index.html
make screenshots-site   # the same without the box "Demo data", in test/screenshots-site, for the product site
make screenshots-year   # the same on a real server with the data of TestAYear, in test/screenshots-year/index.html
make ci      # the gating suite: gen check, lint and all tests; must pass before a task is done
make ci-linux   # the same on Debian, in a container
make test-extended   # the checks that do not fit into make ci, without those that need hardware

docker compose -f compose.dev.yml up   # the same server in a container, without LTFS
make image                             # the production image, with LTFS, as tapeshelf/tapeshelf; compose.yml names the published one
make image-sources                     # the source of everything in that image, to publish beside it
```

- `TAPESHELF_LISTEN` sets the listen address (default `:8420`): `TAPESHELF_LISTEN=127.0.0.1:9000 make run`. For the container, set the host port with `HOST_PORT` instead.
- `make run` keeps its data in `.dev/`, which git ignores, and sets `TAPESHELF_DEV=1`. That turns on the component catalogue at http://localhost:8420/dev/ui and the simulated drive at http://localhost:8420/dev/drive. Delete `.dev/` to start afresh. The development container keeps its data in a volume; `docker compose -f compose.dev.yml down -v` deletes it. `docs/install.md`, "All variables", lists all variables.
- `TAPESHELF_DEMO=1 make run` serves the screens with the sample data of the mockups and touches nothing real. `docs/product.md`, "Demo mode", describes the seven scenarios. http://localhost:8420/dev/screens lists every mockup with a link to its page; `docs/ui-differences.md` says where a page differs from its mockup on purpose.
- `make screenshots-year` runs `TestAYear` of `test/e2e` once more, keeps what it leaves in `.year/`, starts the program on that with the simulated drive, and puts each page of `test/browser/screenshots/year.go` next to its mockup and to demo mode. It takes about a minute and is not part of `make ci`. The program counts from today, so dates of the year may be in the future or long ago. To click through the same data: `env $(grep -v '^#' .year/TestAYear/tapeshelf.env) TAPESHELF_LISTEN=127.0.0.1:9000 bin/tapeshelf` after `make build`. "Scenarios" in `AGENTS.md` says how to keep another scenario.
- `make run` has no sign-in and warns about it. To try tokens, create one: `curl -d '{"name":"test","scopes":["read"]}' localhost:8420/api/v1/tokens`, then send `-H "Authorization: Bearer ts_…"`.
- `make ci` fails when `make gen` changes a file. It leaves the regenerated files in place; review and commit them.
- `make ci-linux` needs only Docker, git and `make`. Run it when a change starts programs, or depends on files, rights or time zones, because macOS and Linux differ there. The `Makefile` says how to run a single test that way, or as root. Linux gives a new file the inode number of one just deleted, and takes file times from a clock that moves only every millisecond or so; in the container, the temporary folders of the tests are in the container's own files (`NoContainer` in `storage.Config` counts them as mounted from the host).
- A golden test fails when a template renders other HTML than before. If the change is intended, run `make golden-update` and review the diff.
- The browser tests start a browser of their own without a window; they never touch one that is open. `CHROME_PATH` names the program if it is not found or if you want another one. Without a browser, `make ci` fails.
- New behaviour comes with its tests in the same change. Tests listen on port 0, never on a fixed port.
- The full test suite must never take more than 15 minutes. `make ci` fails above 12 minutes; the limits are in `test/budget.yml`, and raising one is the owner's decision. `AGENTS.md`, "Test budget", says what to do with a check that does not fit. Until the first release, the owner's Mac is the reference machine. GitHub Actions runs the same tiers on Debian for each push to main and each pull request, in several jobs with the limits of `test/budget-github.yml`; `AGENTS.md`, "Where it runs", says how to repeat one of them.

## Architecture Overview

One Go process holds the HTTP server, the scheduler, the scanner pool and one worker per drive. The web UI and the API call the same `app` layer. The HTTP server, the drive registry, the job engine and the scanner exist today. Details: `docs/implementation-plan.md`, "Architecture".
