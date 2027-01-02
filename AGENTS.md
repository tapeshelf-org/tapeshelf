# Agent Instructions

# tapeshelf

Self-hosted manager for a home LTO tape archive: one Docker container on a NAS that plans, writes, verifies, copies and restores LTFS tapes, and keeps a catalog of every file ever archived.

**Status:** UI design is finished (56 mockups), the stack and API are decided, and the application is built; `README.md`, "What tapeshelf does", describes it. The remaining work is planned as beads issues (`bd ready`).

The owner writes to you in Polish; answer in Polish. Everything in the repo (code, UI text, docs, commit messages) stays in English.

## Read first

1. `docs/product.md` — what the product does and every decision made so far. Wins over the mockups when they disagree.
2. `design/README.md` — index of the 56 screens. Open `design/screens/index.html` in a browser, or view the PNGs in `design/screenshots/`.
3. `docs/implementation-plan.md` — stack, architecture, repo layout, template conventions, guardrails, risks.
4. `docs/api.md` — `/api/v1`: conventions, resource structs, every endpoint. Written for people who write scripts.

The package map, conventions, forbidden list and anti-patterns are only in this file. Sections that also appear in `CLAUDE.md` are copies, so change both.

## Decisions that are settled

- One instance = one household. No users; sign-in via a reverse proxy (`Remote-User` from `TAPESHELF_TRUSTED_PROXY`); API tokens with scopes for scripts. A second library = a second instance with another tape-number prefix.
- Collection kinds: Archive, Snapshot, Photos. One collection per tape. Items never split across tapes (only a single file bigger than a tape is split). Small files packed into tars.
- Every tape is LTFS and self-describing (`/_tapeshelf/`: README, manifest, catalog copy, previews for Photos).
- Config from docker-compose env vars wins over the UI and shows locked. Secrets only via `*_FILE`.
- No encryption and no tape libraries in v1.
- Stack: Go, stdlib `net/http`, templ + htmx 4 (with `hx-sse`) + SSE, SQLite via modernc + sqlc, LTFS and media tools as subprocesses, `SG_IO` for MAM/TapeAlert, gopdf for labels, shoutrrr for notifications, Debian-slim container.

## Build & Test

You need Go 1.26 or newer, `make` and `git`, and on Linux a C compiler for the race detector. `make ci` also needs `npm` and Python 3 (from 3.9 on), for one lint check, for the tests of the exporters and for the test of the text of a release, `zstd` and `sqlite3`, because a test follows the README of a tape, and `curl`, because tests run the examples of the page for API tokens, of `docs/exporters.md` and of `docs/user/restore.md`. The tests of the previews need `exiftool`, `vipsthumbnail` and `ffmpeg`: `brew install exiftool vips ffmpeg` on macOS, `apt install libimage-exiftool-perl libvips-tools ffmpeg` on Debian. The browser tests and `make screenshots` need Google Chrome or Chromium 132 or newer. Docker is needed only for the container.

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
make released-databases VERSION=v1.0.0 # what that version leaves in a data directory; see "Databases of a release"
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

## Test budget

The full test suite never takes more than 15 minutes, for the life of the project. `make ci` runs the gating suite through `tools/testbudget`, which times every tier and every Go package and prints both tables on each run. The same numbers go to `test/budget-report.json` (git-ignored).

All limits are in `test/budget.yml`. `make ci` fails when one is exceeded, even if every test passed:

| Limit | Value | What happens |
| --- | --- | --- |
| whole suite, budget | 12 minutes | fails; the message names the slowest packages |
| whole suite, ceiling | 15 minutes | all processes are killed and the run fails |
| one Go package | 3 min 30 s | fails; a hung test is stopped and prints its goroutines |
| `e2e` tier | 3 minutes | the tier is killed and fails |
| `browser` tier | 2 minutes | the tier is killed and fails |

**Where it runs.** The owner's Mac is the reference machine until the first release: the limits are meant for it. `make ci` runs there before a task is done, and the extended tiers run there too. Both are started by hand, and nothing runs at night by itself.

GitHub Actions runs the same tiers for each push to main, for each pull request and for the tag of a version (`.github/workflows/ci.yml`). A runner has 4 slow processors, so several jobs divide the tiers, and `test/budget-github.yml` has other limits, only for them:

| Job | Tiers | Limits |
| --- | --- | --- |
| `lint` | `gen`, `lint`, `rules` | 15 minutes for the job |
| `unit-collection` | the part of `unit` with `internal/collection`, which has the jobs that write, copy and restore | 15 minutes for the job, 8 minutes for one package |
| `unit-catalog` | the part of `unit` with `internal/catalog`, `job`, `library`, `ontape`, `recovery` and `store` | the same |
| `unit-rest` | the part of `unit` with all other packages | the same |
| `e2e` | `e2e` | the same |
| `browser` | `browser` | the same |
| `make ci` | none | passes only if all the others have passed, so it is the one check to require |
| `image` | none; only on main, after `make ci` | 45 minutes, which do not count for `make ci`; see "The image" |
| `notes`, `release`, `published`, `github-release` | none; only for the tag of a version, and `release` only after `make ci` | 10, 75, 30 and 5 minutes, which do not count either |

- The last lines of a red job say whether a test failed or a limit was exceeded. Each job keeps its report as the artifact `budget-report-<job>-<attempt>`.
- To repeat a job, take its tiers: `make ci-linux LINUX_RUN="make ci TIERS='gen lint rules' LIMITS=test/budget-github.yml"`. Without `LIMITS`, the limits of `test/budget.yml` apply.
- `test/budget-github.yml` has no list of tiers, so there is only the one in `test/budget.yml`. It splits `unit` in three, only for GitHub: on the Mac, the packages of one tier run at the same time, but tiers one after another. A new package belongs to `unit-rest`. If one part becomes much slower, move packages, or add a part there and its job in `ci.yml`. The limits of single tiers do not apply on GitHub.
- `packages_at_once` of a part says how many of its packages are compiled or tested at the same time (`go test -p`). Without it there are as many as processors. `unit-collection` and `unit-catalog` have 2: the slowest package, `internal/collection/archiving`, uses several processors by itself, and with four packages at once it came close to the limit for one package. In a container with 4 processors, 2 took a third off that package and made the whole job a sixth longer. `test/budget.yml` cannot have this setting, so nothing changes on the Mac.
- Only runs of main save the Go caches, also when they fail: one from `lint`, and one from `unit-rest` that all jobs with Go tests use. Pull requests use the newest ones.

Rules:

- Raising a limit in `test/budget.yml` or `test/budget-github.yml` is the owner's decision, never a side effect of another change. If your change does not fit, make it faster or ask.
- A test that needs more than a few seconds uses the fake clock ("Time in tests" below) or smaller data. It does not sleep: the `time.Sleep` calls with constant arguments in one test file may add up to 100 ms, not counting those on the fake clock.
- A check that cannot fit moves to an extended tier and leaves a fast stand-in in the gating suite. Example: the 5-million-row catalog run is in `scale`, and the gating suite asserts that the queries use their indexes.
- A test file uses no build tags except those of the tiers in `test/budget.yml` and the platform ones (`linux`, `darwin`, `unix`, `amd64`, `arm64`). Another tag would mean that no tier runs the file.
- `t.Skip` is not a way around a missing tool. Fail with a message that names the tool.
- Outside `internal/store`, open every database in a test through `storetest`, and start the test with `t.Parallel()`. `storetest` gives SQLite memory with several locks instead of one (`memory.go` has the reason); without it, parallel tests with databases wait for each other most of the time. A test whose cases run in parallel needs its own `t.Parallel()` too, also if the rig calls it for each case: otherwise the next test waits until all cases have ended. `make lint` finds such tests. If a package is slow although its tests are parallel, look at `go test -mutexprofile` before you make the tests smaller.
- A test that starts the whole program calls `storetest.Prepare` for its data directory first, as `runWithLog` in `cmd/tapeshelf` does. Otherwise the program runs all migrations, which takes more than 3 seconds of computing under the race detector.
- A test that changes something that others use cannot be parallel: a variable of a package, the environment, the working directory, `time.Local`. Neither can one that counts what happens in real time. Say so above the test, in a line that begins with `Not parallel:` and gives the reason. `make lint` then accepts parallel cases in it. Such a test runs before the parallel ones go on, so it disturbs none of them.
- Do not let days pass on the fake clock while a server or the job engine runs and nothing happens: they look into the database every few seconds of that time. Stop them, let the time pass, and start them again, as the rig of `internal/collection/snapshotting` does in `to`.
- Ask for the same thing only once. A test that visits many pages keeps the answers, as `TestEveryLinkStaysInItsScenario` does. A regular expression over a whole page takes longer under the race detector than making the page, unless it begins with a longer fixed text.

`tools/testbudget/testfiles_test.go` checks the sleep and build tag rules.

### The image

`docs/release.md` has the steps of a release. **Every public image has its sources, and the sources are there before the image.** "Passing on the image" in `docs/dependencies.md` has the reasons. So GitHub publishes only versions, and no image of another commit. The first version was v1.0.0-rc1, on 2026-12-31. `compose.yml`, `compose.agent.yml`, the setup and `docs/install.md` name the published image; what we build ourselves is `tapeshelf/tapeshelf` and never has the name of the published one.

For each push to main, the job `image` of `.github/workflows/ci.yml` builds the production image for linux/amd64 after `make ci` has passed, and runs `make test-image` on it. It pushes nothing. Pull requests and forks never get there.

A pushed tag of git such as `v1.0.0-rc1` or `v1.0.0` runs `make ci` for its commit too. Meanwhile, the job `notes` makes the text of the GitHub release, and fails if `CHANGELOG.md` is not finished. After both, the job `release` does this, and stops at the first problem:

1. It checks the tag: annotated (`git tag -a`), on a commit of main, and exactly what `git describe` puts into the image. If a commit has two tags, that is the newer one.
2. It asks GitHub whether `ghcr.io/tapeshelf-org/tapeshelf` has this version already. A version is never overwritten.
3. `make image`, `make test-image` and `make image-sources`, all for the same image.
4. It pushes the sources as `<version>-sources`, compares their digest, and only then pushes the image as `<version>`.

The job `published` then pulls both without a login and compares the digests. It has no rights and is a job of its own, so that "Re-run failed jobs" repeats only this check. That is needed if GitHub makes the new package private: its documentation says in one place that a new package is private, and in another that it takes the visibility of the repository. The message of the job says what to click, and nothing is deleted. At the end, the job `github-release` makes the GitHub release; see "The text of a release".

- **If `release` fails before the image is pushed**, repeat the job, or correct the mistake and tag again. Sources without an image may stay behind; the next run for the same tag replaces them.
- **If it fails after that**, the version is used up. Make a new one.
- **There is no `latest`.** An older version does not open the database of a newer one, and the server and the drive agent should have the same version, so people should name one.
- **Rights:** only `release` may write packages, and only `github-release` may write to the repository, both with the token of the run. There is no secret of ours. `tools/workflow` has the tests for all these rules; change them together with the workflow.

**Licences and sources.** The build puts the licence texts of everything in the binary into `/usr/local/share/doc/tapeshelf` (`tools/licences`); it fails for a Go module without a licence file. `make image-sources IMAGE=<image> SOURCES=<new folder>` collects the source of everything in an image as an OCI artifact (`tools/imagesources`). It needs a commit without changes, the internet and about 1.5 GB of disk, and pushes nothing. "The steps to publish" in `docs/dependencies.md` says what a person does.

`TAPESHELF_TEST_IMAGE=<image> make test-image` tests an image that exists already.

### The text of a release

**People read the first lines of commits.** Each `feat`, `fix` and `perf` is a line in the GitHub release of the next version. So write there what is different for somebody who uses tapeshelf, in words that they know, and give a change that they cannot notice another type, such as `refactor` or `test`. The numbers of the issue tracker go into parentheses at the end, such as `(tapeshelf-gho.112, .113)`, and are cut out. `!` before the colon marks a change that breaks something. Only the first line counts.

`make release-notes VERSION=v1.0.0-rc2` prints the text, also before there is a tag: the section of `CHANGELOG.md`, which a person writes, and below it the list of [git-cliff](https://git-cliff.org). `tools/releasenotes` puts them together and decides which version is the one before; `cliff.toml` there says what is in the list and how a line looks. No tool chooses a version or makes a tag, because every tag publishes an image; the owner does.

- **A first line can be from a stranger.** Markdown in it is escaped, and `@name` and `#1` reach nobody. In the workflow, the text goes only through files and variables of the environment, never into a script or the log.
- **Two jobs, for the smallest rights.** `notes` runs git-cliff, npm and our own code, and may only read. `github-release` may write to the repository, and runs nothing but the `gh` of the runner. A release that is there stays as it is, because a person may have edited it.
- **git-cliff comes from npm**, pinned in `tools/releasenotes/package.json`. The lock file has the SHA-512 of the package for each system, so `make ci` on the Mac and on Debian and the workflow run the same version without another installed program. The test runs the real git-cliff on a repository that it makes, and fails if npm cannot get it.

### Time in tests

The fake clock of this project is [`testing/synctest`](https://pkg.go.dev/testing/synctest). Application code uses the `time` package directly: `time.Now`, `time.Sleep`, timers, tickers and `context.WithTimeout`. There is no clock interface, so do not add one. Code that only formats or compares a date takes the current time as an argument, which needs no fake clock.

```go
func TestRetriesEvery15Minutes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Create everything in here. Time stands still while code runs.
		start(t)
		time.Sleep(15 * time.Minute) // returns at once; timers that are due have fired
		synctest.Wait()              // until every goroutine waits for something
	})
}
```

- In such a bubble it is 2000-01-01 UTC. To test a certain date, `time.Sleep` until then before you start anything.
- Time moves only when every goroutine of the bubble waits for a timer, a channel, a `sync.WaitGroup` or a `sync.Cond`. Waiting for a mutex, a socket or a process does not count. So never hold a mutex while you wait for something, and call handlers directly or through `net.Pipe`; a server on a real port stops the clock.
- Create stores, drives and workers inside the bubble, and stop every goroutine before the test ends. The test fails if one is left.
- `t.Run` and `t.Parallel` do not work inside a bubble. Call them outside, with one bubble for each subtest.
- A ticker runs for the whole jump, so a jump over a year with a 5-second ticker takes 6 million rounds. Leave pollers out of such a test, or start it shortly before the date.

### Gating tiers

`make ci` runs them in this order and goes on after a failure, so one run shows every problem.

| Tier | Runs |
| --- | --- |
| `gen` | `make gen-check` |
| `lint` | `make lint-tools`: the standard tools of `make lint` |
| `rules` | `make lint-rules`: the rules of this project, the rest of `make lint` |
| `unit` | unit and golden tests: every Go package that no other tier names |
| `e2e` | `test/e2e`: whole jobs on the fake drive; see "Scenarios" |
| `browser` | `test/browser`: behaviour that needs a real browser; see "Browser tests" |

Gating tests run with the race detector, because workers, the scheduler, the scanner and SSE share state, and no assertion finds a data race reliably. It makes tests several times slower and adds one second to every package; the budget counts that. `make test` uses it too, so a failure in `make ci` can be repeated there. Extended tiers run without it, because some of them measure speed.

`go.mod` names a toolchain for the sake of the race detector, so do not set `GOTOOLCHAIN=local` with an older Go. Two faults of Go are the reason:

- Before 1.27, also in 1.26.12, two timers of one `synctest` bubble that fire at the same time could crash the test binary: `SIGSEGV`, `SIGBUS` or `ThreadSanitizer: CHECK failed`, on every system and without a failed test (go.dev/issue/76691). `TestTimersOfABubble` in `tools/testbudget` crashes with such a Go.
- With Go 1.26.0 to 1.26.4 on a Mac, some starts of a program hung or crashed (9 of 39,000 in a trial that did nothing else), between the fork and the program itself (go.dev/issue/79804), and a test that runs `curl` then stood still without an output.

The images of Go in `Dockerfile`, `Dockerfile.dev` and `test/linux/Dockerfile` do not download a toolchain. Change them together with `go.mod`, so that the tests run with the Go that builds the program.

The engine of SQLite, the package `modernc.org/sqlite/lib`, is compiled without the race detector (`raceFlags` in `tools/testbudget/suite.go`). It is C that was translated to Go, and checking each of its memory accesses took most of the time: `internal/store` needs 22 seconds instead of 73, `internal/catalog` 32 instead of 72. What is lost is a race between our code and the inside of the engine, for example a byte slice that is changed while a query still reads it. All other code is checked as before. `go test -race` without this flag works too and takes longer.

`modernc.org/libc` and `modernc.org/memory`, which the engine calls all the time, keep the race detector. Only the checks of unsafe pointers are off in them, which `-race` adds to every package: C code computes with pointers everywhere. A long scenario needs a fifth less computing time without them.

Never compile other packages without the detector. One that contains generic code of the standard library, such as `modernc.org/libc` or `modernc.org/sqlite`, brings its own copy of it without the detector, and the linker can use that copy for the whole program. Then the detector reports races that do not exist (30 of 30 runs of `test/e2e` with `modernc.org/...`, 0 of 45 with the engine alone) and can miss real ones.

`make ci` does not use the Go test cache, because a cached result hides the real duration. `make test` does.

### Extended tiers

They are outside the gating suite on purpose. Each has its own build tag and its own time limit, at which it is killed. The report goes to `test/extended-report.json`.

| Target | Build tag | Limit | What belongs there |
| --- | --- | --- | --- |
| `make test-scale` | `scale` | 30 minutes | the 5-million-row catalog and other checks of volume and speed |
| `make test-image` | `image` | 20 minutes | building the container image and the one of the public demo, and a smoke test of each |
| `make test-vtl` | `vtl` | 2 hours | the production image with the real LTFS on virtual drives in a VM; see "Virtual drives" |
| `make test-hw` | `hw` | 12 hours | the real drive: the manual checklist before a release |
| `make test-extended` | | | all of the above except `hw`, which needs hardware |

A tier without tests prints "no checks yet" and does not claim to have passed.

### Virtual drives

`make test-vtl` starts a throwaway Debian in QEMU with three drives of [mhvtl](https://github.com/markh794/mhvtl), builds the production image there, and runs it with `compose.yml`. The drives are an HP LTO-5, an IBM LTO-9 and an IBM LTO-10. Only `TAPESHELF_DRIVE_DEVICE` is added, and the image is the one that was built there, with `pull_policy: never`. The tests are in `test/vm`: what a drive says, a drive that another program has open, the conformance suite with a full tape, reading the drive while LTFS writes, a write job that is killed with `SIGKILL` and goes on by itself, one that goes on after a restart of the container, which has to wait until LTFS has unmounted the tape, one that asks after a reset of the whole VM, one that repairs a tape whose index partition has lost its index (`unmount_test.go`, which makes that state by hand), a restore from its tape, a tape with a summary that is replaced three times (`summary_test.go`, with the sample exporter), tapes of several sessions that are read without LTFS (`direct_test.go`, see below), snapshots on a chain of three tapes that come back with the commands of a README (`chain_test.go`), a write-protected tape, and a tape that is full too early. What the jobs wrote is read back without tapeshelf and compared by checksum.

- **Where it runs:** on an ARM Mac and on Linux x86-64 with KVM. Only the Mac was tried; the Linux VM was started once under emulation, without the tests. On any other computer, and without QEMU or KVM, the tier fails and says what is missing. It needs no root, 20 GB of free disk and 4 GB of memory.
- **The VM** is `test/vm/vm.sh`, with `up`, `ssh`, `down` and `clean`; `guest.sh` sets it up from inside. Its disk and the download stay in `test/vm/.cache` for the next run; `TAPESHELF_VM_DIR` names another folder. The tests use a VM that runs already and leave it on, so start it with `test/vm/vm.sh up` while you work on them.
- **The hand of the user** is mhvtl: `mktape` buys a tape, `vtlcmd 11 load` and `unload` insert and eject it, and `edit_tape -w on` moves its write protection. `vtlcmd` can also damage what is read or written (`inject`), which no test uses yet.
- **Pinned** are the build of Debian and the commit of mhvtl. Debian deletes old builds; `vm.sh` then says so, and the top of it says where the newer ones are. The release 1.8-0 of mhvtl crashes with an HP LTO-5 drive.

What differs from a real drive: a tape has 393 MB, so tapeshelf finds each one full too early. No virtual drive has the log pages for TapeAlert flags (12h) and repositions (34h), so `TestRealDrives` of `internal/tape/scsi` cannot pass, and tapeshelf goes on without them. The HP drive gives no early warning before the end of a tape; then LTFS refuses every change of a full tape, also a removal. The IBM ones give it. Speed, wear, firmware and what a power cut does to the drive itself need the real one; see `docs/hardware-runs.md`.

**The end of the data** ("A tape without an end of data" in `docs/product.md`):

- All three drives list log page 17h and have parameter 0203h for both partitions. mhvtl computes it from what it has stored, so the end is always marked. That was seen with all three after an unmount and after LTFS was killed during a write, with the IBM LTO-9 also after a kill during the unmount, and with the HP after a reset of the whole VM during a write.
- So the virtual drives cannot show a tape that has lost its end, nor a drive that cannot say it, and no job there leaves its tape for that reason. The simulated drive does both. Before the reset, the test also ends mhvtl properly, because mhvtl loses its own list of blocks otherwise. What a real drive loses at that moment, only the real one can show.
- `direct_test.go` uses `tapeshelf lab direct` instead, which reads any tape without LTFS. On the HP and the IBM LTO-9 drive, it reads every file of a tape that the application and the real LTFS have written in several sessions, with packs, a replaced summary and files in several pieces, in the order of the tape and backwards. It compares the checksums with what LTFS reads, also after LTFS was killed in the middle of another session. Then `byhand_test.go` reads some files with the commands of the README for a tape that LTFS refuses, with `mt` and `dd` alone.
- No test may start `ltfsck` with a deep recovery. `noDeepRecovery` looks for it in the whole log of the application before its container goes, and in what the containers print that run a single command.
- `vtlcmd` cannot eject a tape while LTFS holds it or after LTFS was killed, until a program of LTFS has ended properly.

### Adding to a tier

- **A unit or golden test** needs nothing: the `unit` tier finds it.
- **A lint rule** goes into `tools/lint`; see "Lint rules" below.
- **The first test of an empty tier:** put it in the tier's directory, or start the file with the tier's tag, such as `//go:build scale`. Then remove `no_checks_yet` from that tier in `test/budget.yml`; the run fails until you do. Without that line, the run also fails if the tier ever loses its tests.
- **A tagged tier** runs the whole package that contains a tagged test, so give slow tests a package of their own. Write them as `Test` functions: benchmarks do not run.
- **A new tier** is an entry in `test/budget.yml`, where the comments explain the fields, and a row in the tables above. A gating tier also needs a job in `.github/workflows/ci.yml`; a test fails until exactly one runs it. An extended tier also needs a `test-<name>` target in the `Makefile`.

## Package map

Packages are organised by domain, not by layer. These exist today:

| Path | Contains |
| --- | --- |
| `cmd/tapeshelf` | `main.go`: what the program has and a test has not (signals, the network, the store, the installed programs, the simulated drive), then `server.Run`; the subcommands `version`, `healthcheck`, `lab`, in `agent.go` `drive-agent` for a computer with a drive (see "Drives in another computer"), and, in `exporter.go`, `exporter check`, which also has the tests of the exporters in `test/exporters`; `routes_test.go` compares the user interface with the API, `access_test.go` tests who may do what |
| `internal/server` | the wiring: `Run` creates every part of the application, connects them, and stops them in the right order. The program and `test/e2e` use it, so a new part goes there. `RunDemo` serves demo mode, without any of them |
| `internal/app` | use cases: the only thing `web` and `api` call. `errors.go` says what the user may know about an error |
| `internal/app/fixture` | the sample data of the mockups, in place of `app.App` for demo mode, golden tests and `make screenshots`. See "Sample data and demo mode" |
| `internal/app/simulator` | the simulated drives and their tapes for `/dev/drive`: what a person does with the hardware, and the faults |
| `internal/api` | `/api/v1`: `routes.go` with every endpoint, handlers by area, `openapi.yaml`; `api.go` has what all endpoints share |
| `internal/access` | who may do what: `gate.go` finds out who sends a request, `access.go` has the scopes and the `Caller`; `accesstest/` lets tests do without a gate. See "Access" |
| `internal/token` | the API tokens: creating, checking and revoking them |
| `internal/fault` | the error type for everything that the user can act on, with the codes of the API |
| `internal/attachment` | a large file as a download, without a time limit and without having it in memory |
| `internal/guard` | calls that may never return, such as those to a share whose server is gone: they take turns, and the caller gets an error in time. `storage` and `catalog/backup` use it. `Reader` ends a long copy with its context |
| `internal/media` | which files are photos, RAW photos and videos, by their names |
| `internal/paging` | cursors and pages for long lists |
| `internal/idempotency` | the answers to requests with an `Idempotency-Key` |
| `internal/requestid` | the id that connects a response with the log |
| `internal/config` | `fields.go` declares every `TAPESHELF_*` variable and setting; the `Settings` structs, the checks and the `Secret` type |
| `internal/settings` | the settings in effect: environment, then values changed in the UI, then defaults |
| `internal/events` | the in-process event bus: a type for every event of the API, replay, the limit for progress events. `KeepLooking` is the loop of everything that looks again after some of them |
| `internal/eventstream` | what `/events` and `/api/v1/events` share: continuing after `Last-Event-ID`, heartbeats, the check of access, slow clients, the end of the server |
| `internal/job` | the queue, the states of a job, one worker for each drive, recovery after a restart; `jobtest/` has a kind, a list of drives, a drive that interrupts a job, one with a spool and one for a job that only reads, tapes that are written by hand, and questions about a job, for tests |
| `internal/job/words` | numbers and lists for the log and the steps of a job |
| `internal/label` | lays out labels for cartridges and cases, and the paper inserts of cases, on A4 sheets; one list of shapes becomes the SVG of the preview and the PDF. Its package comment says how, `insert.go` has the insert, `code39.go` the geometry of the barcode, `colour.go` the palette of the collections |
| `internal/label/printing` | which labels are printed, on which place of the sheets, and what was printed; the layouts of the sheets; what an insert says about the tape (`contents.go`). The preview and the PDF come from its function `plan` |
| `internal/storage` | what is mounted under the storage folder, how fast it reads, the advice about it, the folder tree, how a file comes back to it (`newfile.go`), how fast the disk of the staging folder is (`diskspeed.go`, the only place that writes there for a test), and whether the data, the staging and the storage folder are apart from one another and the backup folder from the first two (`apart.go`), which `cmd/tapeshelf` asks before it starts and `app` when the backup folder changes; `backups.go` finds a mount that shows the backup folder by another path, and says so only when it is certain. Its package comment says how it deals with a share that does not answer and with symbolic links; `storagetest/` takes pictures of a folder tree and compares them, to prove that a job has left the NAS as it was |
| `internal/notify` | sends a message through ntfy, by email or to a service of shoutrrr; `explain.go` has a sentence for each kind of failure; `notifytest/` records messages in tests. See "Notifications" |
| `internal/notify/notices` | when the user is told something: the quiet hours, the morning, what was told already, and new tries of a channel. Its package comment has the rules. `app.Notices` has the list of the events. See "Notifications" |
| `internal/ontape` | the format of the tapes: the names of the files, and the folder `/_tapeshelf/` with README, manifest, catalog copy and `tape.json`, and the previews on a tape with photos, written and read. `docs/tape-format.md` is the specification. See "The description of a tape" |
| `internal/pack` | tar files with many small files: how they are written, how one file is read back by its offset, their names. Its package comment has the format and the commands to unpack one by hand. See "Packs" |
| `internal/filemeta` | owner, mode, type and extended attributes of a file: which are kept, how they are stored and written, and `Apply`, which gives them to a restored file. Its package comment has the limits; `filemetatest/` sets attributes in tests. See "Owner, type and extended attributes" |
| `internal/pipeline` | moves files from the NAS to a volume through a buffer in memory, with SHA-256 and the detour through staging, and reads them back to compare them. `rules.go` has the rules that `internal/tape/spool` shares. See "Write files to a tape" |
| `internal/problem` | what waits for an answer of the user, in the table `problems`. Its package comment says who opens and closes one, and `kinds.go` has the only list of the kinds, with what each does to its job and which answers it takes |
| `internal/summary` | the contract with exporters: asks an exporter, reads its bundle as foreign input with limits, writes `summary.jsonl` for a tape. `docs/exporters.md` is the specification, also for views; a test compares its tables with the code. It is a promise, so only add to it. `summarytest/` has an exporter for tests, in memory or on a port, and starts those in Python |
| `internal/tape` | the interfaces `Drive` and `Volume` with their contract, errors, LTO generations. `Spooled` is for a volume that collects files on a disk of its own; get it with `tape.As`, because volumes are wrapped. `Digester` is for one that hashes next to the drive, because the way to the caller is slow |
| `internal/tape/blanktape` | finds the blank tape for every job that formats one, and is the only place that erases the tape of somebody else, after the word ERASE. Its package comment has the rules |
| `internal/tape/cleaning` | the job kind `clean`, and the watcher that stores as a problem that a drive asks for cleaning |
| `internal/tape/drives` | the registry of the drives: which ones there are, their state, who may use one; see its package comment |
| `internal/tape/marking` | writes the note on an old tape, in its chip and in `REPLACED.txt`, when it is in a drive that nobody needs. It is the only code that writes to such a tape. Its package comment has the rules, and `library.Mark` is what is known about the note |
| `internal/tape/noend` | the watcher that records in the library that a tape has no end of data, as soon as a drive says so. `library.Tx.NoEnd` has what becomes of the tape. It also has the files of such a tape counted again after each scan and each job, for its problem; see `library.CountNoEnd` |
| `internal/tape/ejecting` | ejects a tape that no job needs any more, if the user has switched that on. `job.NeedsTape` decides whether one does, next to how the queue chooses a job. Its package comment has the rules |
| `internal/tape/switchoff` | switches off a computer with a drive agent that nothing needs any more, if the user has switched that on and the computer allows it. `job.NeedsOne` decides whether a job does. Its package comment has the rules |
| `internal/tape/fake` | simulated drives and tapes in a directory, with faults; see its package comment |
| `internal/tape/spool` | a drive around any other one that gives its volumes a spool: files wait on a disk next to the drive. Its package comment has when the tape runs and what can fail, and `docs/drive-agent.md` what it is for. The jobs that write can use it; the drives of `tapeshelf drive-agent` have one |
| `internal/tape/remote` | a drive in another computer, over one connection: `Agent` is the side with the drives, `Connection` that of the main program. Its package comment has the protocol, and `docs/drive-agent.md` what it is for. A new error in package `tape` needs a code in `wire.go`. `Hub` is the side of the main program for every computer at once, and `Reach` how the command `drive-agent` gets its connection; see "Drives in another computer". `remotetest/` puts the drive of a test into another computer. Whatever reads a tape back is tested in both ways, because the code in between differs |
| `internal/tape/selftest` | the job kind `drive_test`; its package comment says when it may erase a tape |
| `internal/tape/tapetest` | the conformance suite that every implementation of `Drive` must pass |
| `internal/lab` | `tapeshelf lab`: the measurements on real hardware of `docs/hardware-runs.md`. A prototype that will be deleted; nothing else uses it |
| `internal/buffer` | whether the tape keeps running while files are written, kept for each job and source, and what a buffer in the staging folder would change. `advice.go` is the only place that decides when the tape stops too often, and what is news about it; `spool.go` does the same for the spool of a drive in another computer, with the same model. See "Write files to a tape" |
| `internal/catalog` | collections, folders, items, files with their versions, and where each is on tape; the lists of files and the search. `catalogtest/` fills a catalog with realistic files: `Fill` one collection, `FillHousehold` four with past versions, deleted and renamed folders and second copies. See "Catalog" and "Lists and search" |
| `internal/catalog/backup` | the backups of the catalog, every night and on request, and the same export for a tape. Its package comment says what is in one and how it deals with a share that is gone. See "Backups of the catalog" |
| `internal/schedule` | runs something every day at the same time, also after a night when the server was off, and the date that is some months after another one |
| `internal/collection` | the rules for collections: settings of each kind, ids, which folder belongs to whom, what is not possible any more when there is a tape; which files are an item, and what goes into a pack; what to suggest for folders without a collection. It has no tables. See "Who a folder belongs to" and "Items and packs" |
| `internal/collection/restoring` | the job kind `restore`, which brings files back from the tapes. Its package comment has from which tape a file is read, and what an interruption leaves. See "Restore files" |
| `internal/collection/describing` | asks the exporters of collections, for a write job or on request, and has the answers stored. Whatever an exporter does, the last good answer stays. Afterwards it has small pictures made. See "Summaries" |
| `internal/collection/archiving` | the job kind `write`, which puts what waits on one tape after the other, the kind `snapshot`, which is the same one with another plan (see "Snapshots"), the kind `snapshot_copy`, which writes a snapshot to the chain of copy 2 or 3, and `Automatic`, which adds write jobs. Its package comment has what is true on the tape and in the catalog at every moment |
| `internal/collection/snapshotting` | keeps the job for the next snapshot of each collection in the queue. `Collections.SnapshotTimes` says when that is. See "Snapshots" |
| `internal/collection/copying` | the job kind `copy`, which makes another copy of a full tape, through the staging folder or straight from one drive to another, and which copies are missing. Its package comment has the way of the files and what is true after an interruption. See "Copy tapes" |
| `internal/collection/rebuilding` | the job kind `rebuild`, which makes a new tape for a lost or damaged one out of everything that still has its files, and adds later what was missing then; and the job kind `migrate` (`moving.go`), which brings the tapes of a collection to those of a newer generation, as one rebuild after the other. Its package comment has the order of the sources and what is true after an interruption. See "Rebuild tapes" |
| `internal/collection/relay` | what `copying` and `rebuilding` share, also for a move to a newer generation: files go from one tape to another, through the staging folder with one drive, or straight with two (`straight.go`). The folder of a job, writing the new tape and reading it back, and what happens when a tape is of no use |
| `internal/plan` | which items go on which volume, when a volume starts and when it is closed, and how much fits on a tape; pure functions. Its package comment has the rules. See "Planning volumes" |
| `internal/library/checking` | the job kind `check`, which reads a whole tape and compares it with the catalog. Its package comment has what is compared and what is stored. See "Check tapes" |
| `internal/library/checking/drivecheck` | the job kind `drive_check`, which reads a few files of the tapes that other drives have written; `Results` has what came of it |
| `internal/library/worktape` | what every job that writes checks about its tape: is it blank, or its own, or somebody else's. `spool.go` is how such a job uses a drive with a spool, and `only.go` is the question before something is added to the only copy of files |
| `internal/library` | the tapes: numbers and barcodes, states, the volumes of a collection and their copies; places, trips, and what has every copy in one place. See "Tape registry" and "Places and trips" |
| `internal/preview` | previews and details of the photos and videos in Photos collections, through `exiftool`, `vipsthumbnail` and `ffmpeg`; `previewtest/` makes small photos for tests, and programs that misbehave. `entries.go` makes and keeps the pictures of the entries of summaries. See "Previews" and "Summaries" |
| `internal/preview/loading` | the job kind `load_previews`, which brings previews back from a tape. Its package comment says what it reads, and what a damaged file costs |
| `internal/setup` | what the setup and the first day have to remember: whether the setup has ended, the list of what is left to do, and whether a test message got through. `StepOf` says where it goes on, from what the user has done. `setuptest` ends it for tests |
| `internal/slug` | makes the ids of collections and places from their names |
| `internal/recovery` | brings the catalog back from the tapes after the data folder was lost, with the job kind `catalog_rebuild`. Its package comment has the steps and why they survive a power cut. See "Recover the catalog" |
| `internal/scan` | compares the storage folder with the catalog, every night and on request, and reads new files in between. Its package comment says when a file counts as gone and what uses the disk. See "Scans" |
| `internal/store` | the only package that touches SQL: opening the database, `migrations/`, `queries/` (sqlc input), generated code in `gen/`; `storetest/` gives tests a database, and SQLite memory without a lock that all of them share |
| `internal/tape/ltfs` | the real tape drive: `Device` runs the LTFS programs, `Drive` and the mounted volume implement the contract of `internal/tape` with them and with `scsi`, `direct.go` reads a tape without an end of data with `scsi` alone, `Discover` finds the drives in sysfs by their serial numbers. Its package comment says what can change a tape; `defaults.go` has every value that only a measurement can settle |
| `internal/tape/ltfs/ltfsindex` | an LTFS volume without LTFS: the files in an index with the places of their data, and their bytes from the blocks of a tape. It has no drive in it. `testdata/tape.py` makes its sample tape with the real LTFS |
| `internal/tape/scsi` | SCSI commands through `/dev/sg*`: drive identity, cartridge memory (MAM), TapeAlert, drive statistics. The package comment says when a command is safe |
| `internal/web` | the routes of the user interface: `routes.go` with what all pages share, `screens_<area>.go` with the pages of each area; `server.go` with start and graceful shutdown: no client can delay it for more than a few seconds or make it fail; `body.go` with the limit for a body that does not come |
| `internal/web/demo` | `TAPESHELF_DEMO=1`: the same pages with sample data, one user interface for each scenario. `screens.go` maps every mockup of `design/` to its page and scenario, or says why it has none |
| `internal/web/routes` | a typed builder for every URL; imports only `static`, so everything below `web` can use it |
| `internal/web/ui` | the primitives that screens are composed from; imports nothing of the application |
| `internal/web/devcatalogue` | `/dev/ui`, every primitive in every variant, and a demo of live updates; only with `TAPESHELF_DEV=1`. Also `/dev/screens`, the list of the mockups with their pages, which only demo mode has |
| `internal/web/layout` | the shells: the sidebar, the wizard for setup and recovery, `LightShell` without scripts for a phone, and `TapeTabs` and `FileTabs`, which the three pages about tapes and the three about files share |
| `internal/web/pages/<area>` | the pages of one area: handler, view models, templates. `jobs` is the example for all of them; see "Add a screen". Its `of_collection.go` has the words for what a job is doing, for the pages that show a job of a collection or of a drive. `collection_state.go` says why a collection is where it is, and `volume_state.go` how a volume and its copies are: every page that shows one takes the words, the colour and the button from there, and decides only where they stand. The others are `overview`, `tapes`, whose `facts.go` has the lines about the copies and the last check of a tape for every other page, `tapecopy` for a copy of one tape, `itemchoice` for what of a collection goes on tape (a choice that only the page has until somebody saves it; every request sends it, and the answer is the whole form), `settings` with the frame, the tabs and the saving that all of its pages share (see "A form with settings"), and with the page Drives (`drives.go`) and the one about a buffer, which have their own entry in the menu, `askbuffer` for the card about a buffer, which `jobs` and `overview` have as a fragment and whose texts the page in `settings/buffer.go` shares, `elsewhere` for a drive in another computer: the card that asks to switch that computer on, which `jobs` and `overview` have as a fragment, and the slowest part of the way of the files, which `jobs` and `settings/computers.go` show, `collections` with the dialog that chooses folders, which the setup opens too, `setup` with the steps of the wizard, `files` for the folders of a collection and of a tape and for Find and restore, `refused` for a request without access, `devdrive` for `/dev/drive`, `tapecase` for the code on the case of a tape, `trips` for places and trips, `snapshots` with the form that restores folders as they were (see "Snapshots"), `summaries` with the frame for the view of a summary (see "Summaries"), `migration` for a new generation of tapes, the plan of the moves and the page about each moved collection, `recovery` for a tape that is lost, the plan to rebuild it, and the catalog that comes back from the tapes, `photos` with the frame around `photogrid.js` and the JSON for it, and `phototape`, which is no page of the application but `index.html` on every tape with photos |
| `internal/web/pages/fetch` | `Get`, with which a handler loads several things and checks the error once |
| `internal/web/render` | writes pages, fragments and the messages of errors as responses |
| `internal/web/sse` | the fragments that stay current: one registration for the page, the answer of an action, `GET /frag/<name>` and the stream `/events`. See "Live fragments" |
| `internal/web/format`, `internal/web/copy` | all formatting; all wording |
| `internal/web/static` | `tokens.css`, `app.css`, `app.js`, `photogrid.js` for the photos by month, which also goes on tapes and so knows nothing of the application, `phototape.js`, which is only on tapes and finds the photos there, `summaryview/` with the page that shows a summary in its frame and on tapes, the fonts, the icon, and the copies of htmx and SortableJS, embedded in the binary |
| `test/browser` | the `browser` tier, and the helpers for its tests in `browser_test.go` |
| `test/browser/chromium` | starts the browser, opens tabs and records their problems. Only tests and tools import it, and chromedp |
| `test/browser/screenshots` | the list of screens for `make screenshots`, and in `year.go` for `make screenshots-year`, and the page that compares them with the mockups |
| `test/e2e` | the `e2e` tier: scenarios with the whole application, simulated drives and the fake clock. See "Scenarios" |
| `test/golden` | the golden test harness and the expected HTML |
| `test/userdocs` | the checks of the docs for users in `docs/user`, and `Commands`, which reads the commands of a page for a test; see "Docs for users" |
| `test/scale` | the `scale` tier: what a catalog with hundreds of thousands of files must still do |
| `test/image` | the `image` tier: builds the production image and runs it with `compose.yml` |
| `test/vm` | the `vtl` tier: the VM with virtual tape drives, and the tests that run the production image in it |
| `test/exporters` | no package: copies of exporters of [tapeshelf-org/exporters](https://github.com/tapeshelf-org/exporters), where they are made, for the tests of the contract. `kit` is the Python file with which an exporter is a function (Python 3.9, only the standard library, because other people copy it), and the image that `test/vm` builds; `sample` reads a table and has nothing to do with games; `romm` describes the games of a RomM server, and `madeup.py` plays RomM: the first part of an address, such as `/endless`, says what it does wrong. Nothing in Go knows RomM, except for the tests. Change an exporter there and copy it here unchanged. `summarytest.Exporters` finds the folder, and `TAPESHELF_TEST_EXPORTERS` names another one: that repository tests its exporters against a pinned version of tapeshelf with `make test-exporters EXPORTERS=<its checkout>`, so a new test that runs an exporter goes into the list of that target |
| `tools/screenshots` | the command behind `make screenshots`, `make screenshots-site` and `make screenshots-year`; for the last, it starts the program on the data that a scenario has kept |
| `tools/scsiredact` | removes serial numbers and names from recorded SCSI commands before they become fixtures |
| `tools/testbudget` | runs the test tiers within the limits in `test/budget.yml` |
| `tools/workflow` | only tests: what `.github/workflows` may publish, and when; see "The image" |
| `tools/releasenotes` | `make release-notes`: prints the text of a GitHub release, and pins git-cliff, which lists the changes; see "The text of a release" |
| `tools/licences` | writes the licence texts for the binary, in the image build; see "The image" |
| `tools/imagesources` | `make image-sources`: collects the source of everything in an image as an OCI artifact; see "The image" |
| `tools/lint` | `make lint`: runs the standard tools and the rules of this project |
| `tools/sqlc`, `tools/templ`, `tools/staticcheck` | separate modules without code that pin the versions of sqlc and templ for `make gen`, and of staticcheck for `make lint` |
| `tools/htmx` | pins the npm packages of htmx and SortableJS, for the upgrade check and the comparison of the copies in `make lint` |

`docs/implementation-plan.md`, "Repository layout", has the full tree, also with what is planned. Create a package when the task that needs it arrives, with that name and purpose.

### Import directions

```
web, api  →  app  →  domains  →  settings  →  store
```

- A package imports only what is to its right, never to its left. Domains are `catalog`, `collection`, `library`, `scan`, `plan`, `job`, `pack`, `pipeline`, `tape`, `preview`, `label`, `notify`, `idempotency`, `setup`, `storage` and `token`.
- `web` and `api` call only `app`, and do not import each other.
- `web/copy` and `web/format` are the only packages under `web`, besides `web/routes`, that `app` may use: it writes the notifications, and these have the words, numbers and links of the pages.
- `access`, `attachment`, `eventstream`, `fault`, `guard`, `media`, `paging`, `requestid`, `schedule` and `summary` import nothing from the chain, so any package may use them.
- `config` and `events` are outside this chain. They never import `web`, `api` or `app`, and `config` imports no other package of the application, so any package may use its types.
- `pipeline` is a domain that may import only `tape` and `config`, because it must not know about jobs or the catalog.
- `app/fixture` may be imported only by `web/demo`, by tools and by tests, so sample data never gets into the real application. Only `server`, tools and tests import `web/demo`.
- `lab` is outside too. It uses `tape` and its subpackages and `preview`, and only `cmd/tapeshelf` imports it.
- Only `store` touches SQL. Rows from `store/gen` stay in `store`, `settings` and the domains.
- `server` wires everything together, so it may import every package except `lab` and `store/gen`. Only `cmd/tapeshelf` and the packages under `test/` import it.
- `cmd/tapeshelf` may import any package. Nothing imports it.
- Tests may import everything to the right, to set up what they test, and the packages under `test/`. Only `store/gen` stays forbidden under `web`.

`make lint` checks this. `web` and `api` may use types and constants of a domain, because `app` returns them, but no functions. Packages on the same place, such as two domains, may import each other, and a package below another one, such as `tape/scsi`, has its place. A new package directly under `internal` or `internal/web` fails the check until somebody decides what it may import: add it to the package map and to `groups` in `tools/lint/imports.go`.

## Configuration

A setting gets its value from the environment, else from the user interface, else from its default, and says which. `main.go` calls `config.Load` once. After that:

| Call | Use |
| --- | --- |
| `settings.Get(ctx)` | the settings in effect, each a `config.Setting` with `Value`, `Source` and `EnvVar`. Call it when you need a value and do not keep the result, because the user can change settings. |
| `settings.Update(ctx, version, settings.Changes{"numbering.digits": 4}, nil)` | stores changes, all or none; `nil` as a value returns a setting to its default. `version` is the one from `Get`. Errors: `*config.LockedError`, `*config.InvalidError` and the conflict of a stale version. The UI and the API go through `app.ChangeSettings`, which also keeps the user from locking themselves out. |
| `cfg.DataDir.Value`, `cfg.StorageDir.Value`, … | what cannot change while the process runs |
| `cfg.Secrets.NtfyToken.Reveal()` | a secret, only where it is sent to its service |

`settings` in the table is the `*settings.Service` from `server.Run`. In tests, use `config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir(), …})` with `storetest.New(t)`.

### Add a setting

1. Add a `config.Setting[T]` with a JSON name to its group in `internal/config/settings.go`.
2. Declare it in `settingsFields` in `internal/config/fields.go`: name, variable, default and check in one line. Use `processFields` and a field of `Config` for something that the UI must not change, and `devFields` if only tools for developers need it.
3. Add a line to `settingCases` and a malformed value in `internal/config/config_test.go`, and the variable to the table in `docs/install.md` and, as a comment, to `compose.yml`. Tests fail when one of these is missing.
4. Add it to the schemas `Settings` and `SettingsChange` in `internal/api/openapi.yaml`, with the limits of its check, to `TestGetSettings` in `internal/api`, and to the struct in `docs/api.md`. The handlers need no change. Tests fail without the schemas.

Rules:

- The name is the path in the JSON form and the key in the `settings` table. Do not rename it; the stored values would be lost.
- A check must accept everything that an earlier version accepted. A stored value that fails its check stops start-up.
- Settings that only make sense together are compared in `Config.WithUI`, as `AccessSettings.check` does. The start and `settings.Update` then refuse a wrong combination.
- The error of a check says what is expected and never quotes the value or the error of a parser: the value may be a secret in the wrong place.
- A secret comes from a `*_FILE` variable (`secretFile`) and goes into `Config.Secrets` as a `config.Secret`, which refuses to be printed or serialised. Never put a revealed secret into a log, an error or the database.

## Tape drives

Code that uses a tape works with `tape.Drive` and `tape.Volume` only. Their comments are the contract; read "What is on the tape" and "Failures" in `internal/tape/volume.go` before you write to one. The rules that are easy to miss:

- Nothing counts as written before `Volume.Sync` returned nil, even if `Write` and `Close` succeeded. After a failed `Sync` or a power cut, compare `List` with the catalog: the tape can be ahead of it.
- `Unmount` after every successful `Mount`, also after an error. `Abort` a file that you do not `Close`.
- Space is never regained. After `ErrNoSpace` not even `/_tapeshelf/` fits any more, so keep room for it.
- Replace a file that must never be missing with `Rename`, as `internal/ontape` does, and never with `Remove` and `Create`.
- `Erase` is the only call that destroys data.
- A tape whose `Tape.End` is `EndMissing` is never written again: everything that writes, except `Erase`, fails with `tape.ErrNoEnd`, which is not a `tape.ErrNeedsRepair`. Mounted read-only, it has the files of its last proper `Unmount`, without what was synced later. A job that only reads mounts with `library.Library.MountToRead`, which passes on what the library knows as `tape.ReadNoEnd`, so nobody has to close the tab, also in a drive that cannot say it. `EndUnknown` means that the drive does not say it, so never treat or show it as fine.
- `Tape.LabelUUID` is for a tape without an end of data on which no index can be trusted: its label still says which volume it has, and its `Content` is `ContentUnknown`. Use `Tape.KnownUUID` to name a tape, to find it in the catalog or to keep off it. Use `Tape.Volume` for everything that is about a volume which can be mounted.

Tests and `TAPESHELF_DEV=1` use `internal/tape/fake`, which takes as long as a real drive: writing a tape of 1 MB takes three hours. Use it on the fake clock, or set `DriveOptions.Speed`.

```go
shelf, err := fake.Open(t.TempDir())
drive, err := shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5})
blank, err := shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: 1_000_000})
err = drive.Insert(blank)
err = drive.Load(ctx) // waits until the tape is ready
drive.LoseEnd() // the next power cut during a mount for writing leaves the tape without an end of data; one in Unmount after the index leaves the new files
drive.PowerOffAfter(5000)
err = blank.LoseIndex() // for a volume: only its label can be read, and nothing can be mounted
```

A change of the contract needs a check in `internal/tape/tapetest`. `internal/tape/ltfs` runs that suite four times: in `make ci` on fakes of LTFS and of the SCSI commands, in `make test-image` with the real LTFS programs and a directory as the tape, in `make test-vtl` on virtual drives of two makers, and in `make test-hw` with a real drive.

Rules for `internal/tape/ltfs`:

- `Drive` sends no SCSI command while a volume is mounted. `Status` answers from memory then. Only the temperature and the TapeAlert flags are newer: `health.go` reads their log pages through an attribute of LTFS, at most twice a minute. Read nothing else that way without a measurement, and never the cartridge memory, which takes long enough to slow the writing, or the page 2Eh, which clears the flags.
- A tape is blank only if the drive reports the end of the data at the beginning of every partition. Any doubt is `ContentUnknown`, and so is a tape with the label of LTFS, no end of data and no index that the chip proves. A command that the drive answers with `scsi.ErrMoving` was not carried out: something else still moves the tape, and what is read then says nothing about its beginning.
- No program of LTFS starts for a tape whose `End` is `EndMissing`, except `mkltfs` for `Erase`, and `Drive` never repairs with `FindEnd`, which is for `tapeshelf lab powercut verify --repair` alone. `identify` asks the drive for the end (log page 17h) after the tape has moved and before the first program can run. It asks right behind the label, because neither it nor the direct volume reads further on an index partition without an end: a real drive has searched there for 16 minutes.
- Change files on the tape only through the `tree`, which holds the root folder open. After an unmount, a path below the mountpoint is a directory on the disk of the NAS.
- A call that LTFS has to answer can hang. Make it through `do` or `change`.
- `/dev/sg*` is opened with `O_EXCL`, as LTFS does it, so two programs never move the same tape. If another program was first, the error is `tape.ErrInUse`, never `tape.ErrDriveGone`. Only an operation waits for the other program, and before each attempt it looks at the tape again.
- Nothing opens a device file that sysfs does not call a tape drive at that moment: the disks of the NAS have `/dev/sg*`, too. Open it only through `finder.open` and the function of `finder.opener`.

### Get a drive

Application code gets a `tape.Drive` only from the registry in `internal/tape/drives`, and only for the time of one call:

```go
err := registry.Use(ctx, serial, job.ID, func(drive tape.Drive) error {
	if err := drive.Load(ctx); err != nil {
		return err
	}
	// … nobody else uses the drive until this function returns
})
```

- `Use` does not wait for another user. It fails with `fault.DriveBusy`, or with `tape.ErrDriveGone` when the drive is not connected; the function was not called then. Do not call it inside `WriteTx`.
- The registry asks every drive for its state, a simulated one every two seconds and a real one every ten, but not during `Use`: a question to the drive could disturb LTFS. While a volume is mounted, it asks for the `Status` once a minute, which every backend answers without disturbing what runs. What `drive` does and learns in the function shows up in the registry.
- The job engine calls `Use` for every job. A kind of job gets the drive from `run.Drive()` and never calls `Use` itself.
- Code that waits for a person, for example for another tape, must return from the function first. Otherwise nobody can eject the tape. `registry.Status(serial)` has the last answer of the drive without asking it; look there every few seconds, because events can be lost.
- `List` and `Get` return a `drives.Drive` with the state and the loaded tape in the words of the API. A busy drive is not a lost one: check for `drives.StateGone`. `Loaded.Tape` is looked up in the tape registry at every call, so it is right also after a job has made a tape of a blank one.
- The first drive gets the jobs. Only a person gives them to another one, instead of the first or next to it: `App.AdoptDrive`. Every other drive has the state `new` and no role. `App.SetDriveRole` changes what a drive gets; ask `Role.Allows` and `drives.Adds`, and compare no roles. Plan for `drives.ChosenOf(list)`, not for every drive of `List`. Ask `drives.NoneReads(list, generation)`, in a page `App.CannotRead(tape)`, before something is offered for which a tape has to be read. `docs/product.md`, "Two drives at work" and "Another drive takes over", has the rules.
- A job can get another drive whenever it waits, is paused or has stopped. The new one can be of another generation, and the tape can be gone for good. So a step asks `run.Drive()` and `library.Tape` each time what is possible, and `Look` returns `job.Right` when the tape that the job asks for is of no use any more. `archiving/leave.go` is the example.
- What a drive does not say is nil in `tape.Status` and `drives.Drive`, and `AlertsKnown` is false. Show it as unknown, never as 0 or as healthy.
- When a job gives the drive back, the registry stores the read errors and which volumes were written. A job that reads a file and finds other content than it should have calls `drives.ReadWrong(drive)`; failed reads are counted without it.
- A job that ejects a tape because it needs another one calls `run.Another`, and says nothing itself: only the registry knows whether somebody has inserted a wrong tape, or whether it is the one of the job before. A job that only reads its own tape says so with `drives.Uses(drive)`; mounting for writing and formatting do it by themselves.
- There may be no drive at all. That is a normal state.
- A new LTO-9 tape is calibrated for up to two hours. `Drive.Calibrating` says since when, and `Load` waits for it. Give no other time limit to a tape that gets ready.
- What cannot be used, a drive or a tape, is decided by `tape.Refusal` alone, which has a sentence for each reason. Show that sentence. `Generation.Reads` and `Writes` know only generations, and not WORM or M8.
- No number is right for every generation. Ask `tape.Generation` (`Native`, `Slowest`, `Calibration`) or `internal/plan`, or take a share of the capacity.

`TAPESHELF_DRIVE_DEVICE=auto` connects all real drives, and `/dev/sg1` only that one, except with `TAPESHELF_DEV` or `TAPESHELF_DEMO`. `TAPESHELF_DEV=1` connects one simulated drive, 60 times as fast as a real one. The test of the drive writes a 500th of the capacity of a simulated tape, and 2 GB on a real one. It is LTO-5, or what `TAPESHELF_DEV_DRIVE_GENERATION` says. `/dev/drive` connects more drives, one of each generation, creates tapes, inserts them and triggers every fault of `internal/tape/fake`, such as a power cut that leaves the tape without an end of data; a switch there makes it a drive that cannot say so. The tapes are in `TAPESHELF_DEV_DRIVE_DIR`; delete that directory while the server is stopped to start afresh.

### Drives in another computer

`tapeshelf drive-agent` serves the drives of another computer to tapeshelf on the NAS; `docs/drive-agent.md` has the design. What code on the NAS has to know:

- Such a drive is a `tape.Drive` like any other, in the registry next to those of the NAS: `drives.Join` joins `remote.Hub.Beside` (the NAS) with `Hub.Drives` (the agents). A drive with a serial number that came earlier is left out, and so is one in which an earlier connection still works. Never ask where a drive is, except for what `tape.As`, `tape.SpoolSpeed` and `tape.BootOf` say.
- `tape.BootOf(drive, boot)` is the start of the computer with the drive. Compare that, never `server.Options.Boot` alone, to learn whether the power was gone; `worktape.PowerWasGone` does it. A kind that sets `worktape.Job.Power` gets a `tape.ErrNoEnd` if its tape has lost its end of data, and must leave that tape; `internal/collection/archiving/noend.go` shows how, and `internal/collection/relay/noend.go` does it for a copy, a rebuild and a move.
- A kind that adds to a tape which it has not formatted itself sets `worktape.Job.Only`, so that `Mount` asks before it adds to the only copy of files, and calls `worktape.Answered` at the beginning of `Step`. `scan.OnlyOn` counts these files, and `scan.DoubtsOf` says what the last scan could not find out; every doubt counts as "only here". A test that changes or deletes files on the NAS and adds to the same tape gets the question too: the rig of `archiving` answers it, unless the test sets `asks`.
- `GET /api/v1/drive-agent` is a stream with the scope `drive`, which no other scope includes and which stands alone in a token. After `101` the connection belongs to the `Hub`, which `server.Run` makes once for the process: it lives through a recovery of the catalog, and the setup does not close it. `net/http` does not close a hijacked connection at `Shutdown`, so `Hub.Close` does.
- The `Hub` keeps the last refusal and the last end of a connection for the page Drives, and looks at the token of each connection every 25 seconds.
- Only the agent switches its computer off, and only it decides whether that is safe: `poweroff.go` in `internal/tape/remote`. A new call that uses a drive goes through `begin`, so it counts as a reason to stay on. The two units in `systemd/` do the rest on the computer; read the reasons in `docs/drive-agent.md`, "Switching the computer off", before you change them. Never try them on a computer, only in a container with systemd.
- A change of the protocol changes `testdata/protocol-1.txt`; read the comment of `TestNamesOnTheConnection` first. The e2e scenarios in `test/e2e/agent_test.go` run a real agent with a spool over the route, and kill either side.

### Write files to a tape

Every file that goes to a tape goes through `internal/pipeline`, and so does reading it back. Its package comment has the table of what each failure leaves on the volume. A kind of job keeps one `pipeline.New()` for each drive as long as the process runs, because it remembers the speed of the shares and which read hangs.

```go
o := pipeline.Configured(current.Writing, cfg.StagingDir.Value) // current is from settings.Get
o.Stop = run.PauseRequested
o.Progress = func(p pipeline.Progress) { run.Progress(job.Amount{Bytes: before + p.Bytes, Files: int64(p.Files)}, total) }

stats, err := p.Write(ctx, volume, files, o, func(r pipeline.Result) error {
	switch { // no file is open now, so volume.Sync() is allowed
	case errors.Is(r.Err, pipeline.ErrUnreachable):
		return r.Err // ends Write; wait for the NAS
	case r.Err != nil:
		again = append(again, r.File) // changed or missing: try once more at the end
	default:
		written = append(written, r) // into the catalog, but only after volume.Sync()
	}
	return nil
})
```

- `files` is an `iter.Seq[pipeline.File]`. It is read ahead on another goroutine, so it must not depend on results. It may wait for the next file if it ends soon after `Write`, and then `Info.Waited` says how long it did, so that a slow source is noticed. `pipeline.Disk` is a file under `/storage` or a part of one, and `pack.Pack` is a pack; see "Packs".
- A file is on the volume only if it has a `Result` without an error, never in part. Its name is free otherwise, so pass it to `Write` again.
- `Write` also ends with `pipeline.ErrStopped`, with the error of the context, or with a `*pipeline.TapeError`, in which `errors.Is` finds `tape.ErrNoSpace` or `tape.ErrDriveGone`.
- **Whoever writes a tape counts how steadily the files come.** Set `Options.Meter` and `File.From`, and give `Meter.Take()` to `buffer.Records.Keep` after each sync and at the end, also after an error. `pipeline.Flow` says what each number means; a wait that is meant, such as a sync, is no stop. An error there never fails a job.
- **Files of a slow source go through a buffer on a disk**, which the pipeline fills and empties at the same time; `pour.go` says how. Nothing counts as written because of it, so whoever calls `Write` need not know. Set `File.Files` for a pack, because it limits the memory, and `Options.Total` if the files are known, so that the end of a job does not wait for a full buffer.
- `Read` is `Verify` with a writer for each file, for a restore. What the writer got counts only when `done` has no error. A slow disk stops the tape seldom: it goes on when half of the buffer is free.
- `Verify` compares files with `r.Expected()`. Call `Sync` and `Unmount` and mount the volume again before it. Otherwise the content can come from a buffer instead of the tape.

## Events

`internal/events` tells the event streams that something changed. An event has only the id of the resource; the subscriber loads the state.

```go
bus.Publish(events.DriveUpdated{Drive: "HU10427XJK"}) // after WriteTx returned, never inside it

progress := events.NewProgress(bus, events.JobProgress{Job: 57}) // one for each run of a job or scan
progress.Report()                                                // as often as you like
progress.Done(events.JobUpdated{Job: 57})                        // the last event, sent at once

sub := bus.Subscribe() // or bus.SubscribeAfter(lastEventID)
defer sub.Close()
for m := range sub.C { … } // m.ID, m.Event
```

- `C` is closed when a subscriber falls 256 events behind; `sub.Dropped()` then returns true. End the stream, so that the client connects again.
- `SubscribeAfter` continues after the given id, or reports that it cannot: the id is too old or from before a restart. The client must then load its state again. `LastID` is the id to continue after, for state that is loaded next. "The event stream" says how the pages use both.
- One change often has several events. Who looks at a large state after each of them uses `sub.Rest`, which waits a moment and takes all of them together.
- Events can be lost, also in a restart. What must not be missed, such as a notification or the next step of a job, is decided from the database; an event may only be the reason to look.

## Jobs

Everything that takes longer than a moment is a job. `internal/job` keeps the queue, gives each drive one job at a time, and carries on after a restart. `state.go` has the table of states and transitions and the function `after`, which decides what follows a step; `fleet.go` decides which job a drive takes. Change the rules only there.

A button or an endpoint that starts long work has a method of `app` that calls `QueueJob` with a `job.Spec`. It returns at once, and fills in who has added the job. A job that nobody asked for has `Automatic: true`.

### Add a kind of job

A kind is a type with the five methods of `job.Kind`, in the package of its domain, or in one below it if it needs several files. There are two examples: `volumes` in `internal/job/volumes_test.go` is small, with several tapes, a pause and a power cut. `internal/tape/selftest` is a real one, and shows how to treat a tape that somebody may have changed. `internal/collection/archiving` is the one that works with the catalog.

1. Write the kind and its tests.
2. Register it in `server.Run`, before `jobs.Start`, under its name in the API: `jobs.Register(selftest.Name, selftest.New(registry, blank))`.
3. Add a method to `app` for its button, such as `TestDrive`, which calls `QueueJob`. If that endpoint needs another scope than `queue`, add the kind to `kindScopes` in `internal/app/jobs.go`, because `POST /jobs` creates every kind.
4. Describe its parameters in `docs/api.md`, and in `openapi.yaml` under `POST /api/v1/jobs`. The handler needs no change.

| Method | What it does |
| --- | --- |
| `Describe` | checks the parameters and returns title, steps, tapes, size and `Access`. Nothing is changed yet. A job that no drive would ever get, for example because its only drive is new, must be refused here, or it stays in the queue for good |
| `Step` | does the work of `run.Step()` and returns how it ended |
| `Resume` | corrects the checkpoint when the last call could not finish: the process ended, or the drive was gone. If every step finds out by itself what is on the tape and can be repeated, `return job.Continue(), nil` is enough |
| `Look` | says whether what a waiting job needs is there. Quick, and without any change. It gets the last answer of the drive, not the drive |
| `Cleanup` | frees staging space and the like after the job has ended, in whatever way |

| `Step` returns | Meaning |
| --- | --- |
| `job.EndWithWarning(…)` | the step is over and could not do what it should, but the job goes on. The text becomes the detail of the step |
| `job.End()` | the step is over. `job.End("format", "write")` also replaces the steps that are still pending, for example with those for the next tape |
| `job.WaitFor(job.Wait{Reason: …})` | the user or the NAS must do something first. The job keeps the drive until the user skips it |
| `WaitFor` with `.Aside()` | the same for a tape, but other jobs get the drive at once, as if the user had skipped the job. It goes on when its tape is inserted and no job runs. The user is asked for the tape all the same |
| `job.Pause()` | the answer to `run.PauseRequested()`, which a step asks after every file |
| `job.Stop(message, problem)` | the user must decide. The drive is free meanwhile |
| `job.TryAgain(job.Retry{…})` | something outside is gone that comes back by itself, such as a share. The job waits and calls `Step` again every few minutes, also after a restart, and stops after some hours. The problem stays the same one, until the step ends in another way or calls `run.Solved()` |
| `WaitFor`, `Stop` or `TryAgain` with `.Opening(problem.New{…})` | the same, with a question that the user answers with `POST /problems/{id}/resolve`. The engine stores it in the same transaction, and closes it when the job does anything else. `Engine.Answer` gives the answer to the job, in `run.Wait.Answer`, for one call of `Step` |
| an error | the job has failed for good. The user sees the message of a `*fault.Error`, and only the log sees any other error |

A job that must not be added next to another one, such as a second test of a drive, sets `Description.Refuse`. The engine calls it with all unfinished jobs in the transaction that adds the new one. A check anywhere else lets two requests at the same time pass. Code that adds a job because of something it has seen before, sets `Spec.Still`, which looks again in that transaction. `Engine.DryRun` gives the description and the refusal of a job without adding it.

What a kind has to store together with a new job, such as the number of its tape, is the work of `Description.Added`, in the same transaction. A kind that has to clean up in the catalog implements `job.Ender`: `Ended` runs in the transaction that ends the job, in whatever way, or takes it out of the queue. Neither can use a drive.

A kind whose jobs do what there is to do when they begin, and not what there was when they were added, implements `job.Follower`. Whoever changes what there is to do calls `Engine.Follow`, which stores the new title and size of the job, or takes it out of the queue if nothing is left. `Description.Items` and `run.SetItems` say which items of the catalog a job is going to write. From the call with `fixed` on, the list stays as it is.

`Access` decides with the role of a drive which jobs the drive gets. A drive without a role, that is a new one, gets none.

| `Access` | Roles of the drives that can get the job |
| --- | --- |
| `job.ReadTape` | every one |
| `job.WriteNewTape`, for jobs that write only to tapes that they format | `all`, `new_volumes` |
| `job.AppendToTape` | `all`, `finish_volumes`, and `new_volumes` for a tape that no drive with the other two can write |

With several drives, the generation of the tapes counts too: `Description.Tapes`, or `Description.Next` if the job begins with only some of them. A job with a `Description.Drive` gets that one, whatever its tapes are, and a drive that only reads never gets one that writes. If the job is not about that drive, but has only chosen it, the kind implements `job.Chooser`, as `copying` and `rebuilding` do. Then the engine asks again when the roles change, and another drive can take over the job. `Job.Blocked` says why no drive can run a job.

**A job can use two drives at once**, one that writes (`run.Drive()`) and one that only reads (`run.Second()`). `docs/product.md`, "A copy with two drives", has the rules, and `internal/job/pair.go` how they are kept. The kind implements `job.Pairer` and says with `run.SetPair` what the two are for, before it ends the step after which it needs them.

- The job gets both drives in one transaction or none, and gives both back. Never let a step wait for a drive while it has another one, or two jobs can wait for each other; `TestNoTwoJobsWaitForEachOther` looks for that.
- To wait for a tape, return `WaitFor(…).InBoth(serial, also)`: the serial number is that of the drive in which the tape belongs, and `also` is what is missing in the other one. `LookAtBoth` answers for both.
- `run.Pair()` is nil when the engine has decided that the job goes on with one drive, which it does only if `Pairer.Alone` allows it. That holds to the end of the job. Without a pair that a kind asks for, nothing is different from a job with one drive.
- `SetPair(nil)` gives the second drive back after the step. An error of the second drive is `job.SecondGone`.
- A page that shows what a job does with a drive asks `Job.Holds(serial)`, and shows `Wait.Drive` and `Wait.Also`.

**What a job needs can change on its way.** When a step knows what comes next, it calls `run.SetNext(access, tapes…)`: `archiving` when it has chosen a volume, and `copying` when everything is in the staging folder. If the drive cannot do that and another one can, the engine gives the job to the other one after the step. So `Step` may return `WaitFor` with a tape that only another drive reads, and `Look` must not call that `Right`; `restoring` does so. What the role was when the job got its drive is `run.Role()`, and it holds until the job leaves the drive. A job that has not begun to write has the role of now instead; `fleet.begun` says which one that is. Whoever changes roles does it inside `Engine.ChangeRoles`, or in `TakeOver` if a drive loses its jobs, so that no waiting job goes on asking for a tape in the wrong drive.

The engine calls `Step` and `Resume` inside `Use` of the drive registry, so nobody else can use the drive then. When one of them returns because the job waits, is paused or has ended, `Use` is over, `run.Drive()` does not work any more and a person can eject the tape.

After a wait, a pause or a stop, the engine calls `Step` again for the same step. So every step begins like this:

```go
func (k *Write) write(ctx context.Context, run *job.Run) (out job.Outcome, err error) {
	var c checkpoint
	if err := run.Load(&c); err != nil { // what the last Save stored, if anything
		return job.Outcome{}, err
	}
	// Is the right tape in the drive? Look may have said so, but check again.
	// If not: return job.WaitFor(job.Wait{Reason: job.ReasonTape, Tape: "T008"}), run.Drive().Eject()
	v, err := run.Drive().Mount(ctx, tape.ReadWrite)
	if err != nil {
		return job.Outcome{}, err
	}
	defer func() { err = errors.Join(err, v.Unmount()) }()
	// For each file: write, v.Sync(), then run.Save(c, also). also adds the files
	// to the catalog in the same transaction as the checkpoint.
```

Rules:

- A call leaves nothing in memory and nothing mounted. The next one may come days later, in another process and with another tape in the drive.
- `Status` has no tape while the drive still loads one, as after a restart or a power cut. Call `Load` if the state is `StateMoving`, or the step ejects the right tape. Do not call it without a tape: it pulls the one in again that was just ejected.
- A person can put any tape into the drive while a job waits, is paused or the server is stopped, and can have used the right one for something else. Compare the cartridge and the UUID of the volume, not the number or the name. Before `Erase`, do it in the same call, and look for files that do not belong there. If you cannot tell whose data it is, leave the tape alone.
- Save before a change that cannot be recognised afterwards, such as the cartridge number before `Format`, and save the result after `Sync`. A crash can come between any two lines: then `Resume` is called with the last checkpoint and finds out what is on the tape.
- When the context ends, return soon with the tape in a safe state and the error of the context. It does not matter whether the user has cancelled the job or the server stops. `run.Save` still works then. The server waits 5 seconds and leaves the rest to `Resume`. Only while a tape is mounted, formatted or erased does it wait longer, up to 9 minutes, so that LTFS can finish; see `awaitEnd` in `internal/job/engine.go`. So do nothing else with the tape after the end of the context than to bring it into a safe state.
- Work that a cancel must not cut short, because what the job has done counts only with it, runs under `job.ThroughCancel(ctx)`. That context ends only when the server stops. The write job describes a tape so; see `finalize.go` in `internal/collection/archiving`.
- After a cancel nothing of the kind runs any more except `Cleanup`, which can say nothing to the user. So tell them in advance what stays behind: with `run.Log` before the change, and with `run.Detail` before a step returns the error of the context. The detail of a step that waits says what to insert and why.
- A job that was cancelled gets no `Resume`. So the tape can be ahead of the catalog, and the next job for that tape must compare them.
- `tape.ErrDriveGone` is not a failure. Return it like any error; the job waits for the drive, and then `Resume` is called. `tape.ErrProgramEnded` is one of them: LTFS has ended too early, and the drive may be there. Only the message after three times is another one. `EndLTFS` of the simulated drive does that.
- A job that knows from the beginning which tapes it takes calls `run.CountTapes(done, left)` before it reads a tape or asks for one, with that tape first in `left`. `Job.PresentTapes` is then the tape that the pages name, and somebody puts that one into the drive. A job that learns its next tape on the way uses `run.SetTapesAt`, which stores the tapes and the place among them at once, and the last tape is the present one. A job that does not count its tapes, such as a copy, a rebuild or a move, names all of them with `run.SetTapes`, because they are kept for it, and implements `job.Presenter`, which says from the last checkpoint which of them it uses now. The engine stores that together with the step, also when the job begins, so nobody sees a step with the tapes of another one. `run.SetPresent` is for a change within a step. The card of the job names these: `Job.TapesInUse`. They decide nothing about the drives; that is what `run.SetNext` and `run.SetPair` are for.
- `run.Measured` sets the rate of a step for the history: the bytes divided by the time of the transfer alone. The comment of `job.Step` says what does not count.
- `run.Progress` and `run.Detail` cost nothing and may be called for every file. `run.Log`, `run.SetTapes` and `run.SetTitle` are transactions, and so is `run.Save`.
- Keep the checkpoint small. A list of files belongs into a table. For a list of items there is one: `run.SetItems` and `run.Items`.
- Find the tape in the drive with `tape.Inside`. A kind that formats gets its tape from `Finder.Find` in `internal/tape/blanktape`, and calls it again right before `Format`. No kind has a rule of its own for what is blank or may be erased.
- A goroutine that a kind starts must not panic. The engine can only catch a panic in the methods themselves.

### Test a kind

Run the engine on the fake clock with `storetest.New(t)`, a fake drive in a `jobtest.Drives`, and `events.New()`. `jobtest.Drives` answers at once; `internal/job/registry_test.go` shows how to use the real registry instead. Wait with `jobtest.Settle()` and not with `synctest.Wait()`, which can return while SQLite sleeps for a moment between two tries, or while somebody gathers events with `sub.Rest`. `storetest.AfterCrash(t, st)` returns the database as the next process would find it; start a second engine on it. `drive.OnPowerOff` is the place to call it for a power cut in the middle of a sync.

SQLite is slower under the race detector, even without it in the engine: a query takes about 0.2 milliseconds, and opening a store about 15. So do not ask for the state of a job every second, but wait for `events.JobUpdated`, and give a simulated drive a `Speed` of 10 or more if the test does not measure time. Otherwise the engine also looks at its queue hundreds of times. `follow` and `with` in `internal/tape/selftest/rig_test.go` show both.

The rigs of the kinds share what is the same for all of them. `jobtest.NewTape` writes a tape by hand, as an earlier job would have done, and `catalogtest.Scan` lets a scan find files. `jobtest.Until`, `Says` and `WantSays` wait for a job and look at what it tells the user. `jobtest.ReadOnly` is a drive that fails the test if a job that only reads could change a tape.

Interrupt a job twice for every operation of the drive: in the middle of it, and between its end and the `run.Save` after it. `jobtest.Watch(drive)` is a drive for the registry that knows both moments:

```go
watch := jobtest.Watch(drive)
begun := watch.Begins(2) // closed when the second operation from now on begins
// or:
held, release := watch.HoldAfter(2) // closed when it has ended; the job does not know that yet
defer release()
// … queue the job
<-held
found := storetest.AfterCrash(t, st) // a power cut: first the copy, then the drive
drive.PowerOff()
release()     // the old process gets only tape.ErrDriveGone now
engine.Stop() // then change the tape, drive.PowerOn(), and start an engine on found
```

`PowerOn` takes time, as with a real drive: for two minutes the drive starts and is `StateMoving`, also without a tape. Call `AwaitStart` before a test ejects the tape by hand.

Then put each of these into the drive: the same tape, the same cartridge with a volume of somebody else, and another cartridge. Give the foreign volumes the name and the files that the job expects, so that only the UUID or the cartridge number can tell them apart. `interruptAfter` in `internal/tape/selftest/selftest_test.go` does all this. Afterwards, break every condition in front of a write, `Format` or `Erase` once on purpose, and see that a test fails.

A kind that formats or erases also needs a wrapper around the fake drive that checks every `Format` and `Erase`, and tests with a foreign tape and with interruptions at every moment. `internal/tape/selftest/rig_test.go` has both.

A kind that writes much also has to work with a drive that has a spool, where a file is on the tape long after it was closed: see "The write job" in `docs/drive-agent.md`. `jobtest.WithSpool` is such a drive, and `jobtest.StopAt` stops the job and the tape at any of the moments between a mark and its index. `TestSpoolInterrupted` in `internal/collection/archiving` shows both. `TAPESHELF_TEST_SPOOL=300000 go test -count=1 ./internal/collection/…` puts a spool under all tests. Some fail then, because they count the calls.

These tests are for the cases of one kind. What a kind does together with the rest of the application, such as the scanner, the catalog and the API, belongs into a scenario.

### Scenarios

A scenario in `test/e2e` runs the whole application, as `cmd/tapeshelf` does, with simulated drives, a NAS folder and a data directory of its own, on the fake clock. It does what a user does:

```go
func TestJobGoesOnAfterAPowerCut(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 3)
		games := s.collect("Games", collection.Archive, "games")
		s.scan() // the files wait for a tape now
		s.insert(s.blank())
		job := s.archive(games)
		s.wait(job, "verify")
		s.cutPower()
		s.wait(job, "done")
		s.wantArchived(games)
	})
}
```

A scenario that writes a collection ends with `s.wantArchived(id)`, or at least with `s.checkTapes()`.

| Call | What happens |
| --- | --- |
| `s.nas.games`, `photos`, `projects`, `write` | files on the NAS: an archive with small files, photos, a tree for snapshots, one file. `s.nas.path` is for `os.Rename` and `os.Remove` |
| `s.collect`, `s.scan`, `s.queue(kind, object{…})`, `s.tell(job, "pause")` | what a user or a script does, through the API. For everything else there are `get[T]` and `send[T]`, with the structs of `internal/api` |
| `s.blank()`, `s.tape(options)`, `s.insert(tape)`, `s.drives[1].insert(tape)`, `s.drive.eject()` | what a person does with tapes. A blank tape has 10 MB |
| `s.wait(job, "write")`, `s.waitUntil(job, what, func)` | waits for a state, for the beginning of a step, or for anything else in the job |
| `s.pass(time.Hour)` | lets time pass |
| `s.restart()` | stops the application as `docker stop` does, and starts it again |
| `s.cutPower()` | cuts the power of the server and of all drives now, and starts everything again |
| `s.drive.PowerOffAtSync(2, fake.AfterIndex)`, then `s.awaitPowerCut()` | the same at a moment inside a write or a sync. All faults of `internal/tape/fake` are there. With `s.drive.LoseEnd()` before it, the tape has no end of data afterwards; `no_end_test.go` has what follows, and `setup{silent: true}` makes drives that cannot say it |
| `s.answer(s.problem(job, problem.PowerCut), problem.Continue)` | what the user does after a power cut while a write job had its tape mounted. `s.finish(job, tapes)` does all of it until the job is done |
| `s.archive(id)` | queues the job that writes what waits in a collection now, however little that is |
| `s.wantArchived(id)` | nothing waits any more, `s.checkTapes()` finds nothing, and what each tape says about itself in `/_tapeshelf/` is true |
| `s.snapshot(id)`, `s.wantSnapshots(tape, want…)` | queues a snapshot; puts every snapshot of a tape together again with nothing but the tape, and compares it with what `s.nas.content` has returned. `s.restoreAsOf` does that for a folder with the job |
| `s.checkTapes()` | compares the tapes with the catalog, file by file, also in packs. Its comment says what it finds |

- After a power cut, the next process has the transactions that were committed and the files of the last sync. Nothing that the old process does after that moment counts, and it can change nothing on the NAS any more (`server.Options.Power`).
- `play` runs the scenario in parallel with the others, so do not call `t.Parallel`. Use the `t` that the function gets, not the one outside.
- **To keep what a scenario leaves**, name a directory in `TAPESHELF_E2E_KEEP`, and choose the scenario with `-run`: `TAPESHELF_E2E_KEEP=$PWD/.year go test -count=1 -run '^TestAYear$' ./test/e2e`. Each scenario then has a directory there with its name, emptied at its beginning, with the NAS (`nas/`), the tapes (`shelf/`), the folders of each process (`run1/`, and one more after each power cut) and `tapeshelf.env`, the variables of a server on the last of them, with the simulated drive in place of the first one, which gets its serial number for that. `make screenshots-year` does this with `TestAYear`. Nothing else changes, and without the variable everything is temporary, as before.
- An action of the harness ends when what it starts at that moment has happened: the application answers before a drive has its job, and starts before it has looked for its drives. `send`, `s.process.request`, `s.press`, `s.wait`, `s.pass`, `s.restart` and `s.cutPower` do that with `jobtest.Settle`. A new helper that changes something in another way has to end with it too. Without it, the scenario runs at the same time as the application, and the speed of the computer decides what it sees, also on the fake clock.
- A failed scenario prints all jobs with their steps and logs, the drives, the files on the tapes and the end of the log of the server.
- A scenario takes less than a second. What costs time is the number of queries, not the fake time itself: the application looks at its drives every two seconds, so an hour of waiting is 1,800 rounds. Drives are 100 times as fast as real ones; `setup{speed: 1000}` makes them faster.
- `setup{generation: 8}` gives drives and tapes of another generation than LTO-5, and `onTwoGenerations` in place of `play` runs a scenario with both. Use it for what the capacity or the speed of a tape can change.
- `setup{begins: date}` gives the scenario its date; without it, it is January 1, 2000. The zone is Europe/Warsaw on every computer, so the clocks change. Do not let days pass while the application runs: stop it, sleep, and start it again, as `goTo` in `a_year_rig_test.go` does.
- `setup{share: 38e6}` gives the NAS a speed in bytes per second, for what depends on how steadily the files come. Use tapes of `longTape` with it, and let hours pass before `s.wait`.
- **`TestAYear`** plays a whole year of one household, and is the only scenario that may take longer: about as long as the rest of the package, next to which it runs. Each of its phases brings features together that have their own scenarios, and `year.compare` then looks at everything: what the tapes really have, the number of copies, the messages, the pages, the errors in the log. A new feature that can get in the way of another one belongs into one of its phases, not into a new one. When it fails, read the first phase that it names.
- Do not test here what a test of one package can show. The whole tier has three minutes.
- With `setup{drives: 2}` both drives get jobs from the beginning. `s.connect(id, generation)` plugs one in that nobody has chosen, `drive.adopt()` gives it jobs next to the others, `drive.setRole(role)` changes which ones, and `drive.breaks()` switches off only one. `two_drives_test.go` has the examples.

## Notifications

`app.Notices` in `internal/app/notices.go` is the only list of what the user is told. Each event has its rule in the settings, and a method that returns what is so now as `notices.Notice` values. `notices.Watcher` asks these methods after every event of the bus, every ten minutes and when something is due, and compares the answer with the tables `notices` and `notice_sends`. So it finds out by itself what is new, and what is over and need not be sent any more.

**Tell something new:** return one more `notices.Notice` from the method of its event. `NotBefore` is for what nobody should hear of at night although there are no quiet hours.

- Its `Key` says which occurrence it is, such as `problem/12`, and must stay the same as long as it is so. That is what keeps the message from being sent twice. Set `Returns` if the same key can be something new later.
- Ask the source that the page asks, such as `app.Problems`. Never store a second time what is due.
- What a finished job may claim about its files says `app.ProofOf`, for the message and for the page Jobs. A new kind claims nothing until it is in its list.
- Several notices of an event at once are one message, whose title `Event.Several` writes. One that it must not count with the others, such as a computer to switch on among tapes to insert, sets `Apart`.
- The words come from `internal/web/copy/notices.go`, and the link from `internal/web/routes`.
- Add a case to `internal/app/notices_test.go`. `internal/notify/notices/notices_test.go` has the rules about time, and `test/e2e/notices_test.go` the whole way.

A new event needs a value in `internal/config` with its default rule, its name in `copy/settings.go`, its value in `openapi.yaml`, and an entry in `app.Notices`. `config.Settings.Occurs` hides one from the pages that cannot happen with the present settings.

The table `channel_messages` has the last message of each channel for the settings, also a test. It is separate from `notice_sends`, whose rows go away, and it is not in the copies of the catalog.

`notify.Sender` sends one `notify.Message` with a title, a text, a priority and a link through the channels that it is given, and returns a result for each one. In tests, use `notifytest.Recorder`; a scenario takes one as `setup{told: …}`.

- `Send` returns after 15 seconds at the latest. Do not call it in a transaction or in the worker of a drive.
- `internal/notify` has no text of another error in a result or in the log, because such texts contain addresses with tokens. A new kind of failure gets its own sentence in `explain.go`. Never log an error from shoutrrr or from a request to a service.
- Every HTTP service of shoutrrr uses the transport in `shoutrrr.go`, which has the time limit and follows no redirect. `TestEveryServiceOfShoutrrr` fails when an upgrade brings a service that does not, or one without a URL in the test.

## Database

The catalog is the SQLite file `catalog.db` in the data directory. `store.Open` creates it and applies missing migrations. Domain packages use the generated queries through a `*store.Store`:

| Call | Use |
| --- | --- |
| `s.Read().ListSettings(ctx)` | one query that reads |
| `s.ReadTx(ctx, func(q *gen.Queries) error { … })` | several queries that must see the same state |
| `s.WriteTx(ctx, func(q *gen.Queries) error { … })` | every write; commits when the function returns nil |

- A connection keeps its queries compiled (`statements.go`), so a loop of single-row queries is fast, above all in one transaction. Give values as parameters; a text that differs each time is compiled each time.
- When the context ends, no further query begins and no further row comes. A query that is slow before its first row also stops in the middle, except the first time that it is slow, and except in `WriteTx`.
- Only one write transaction runs at a time, and readers never wait for it. Do not read files, wait or call `WriteTx` inside `WriteTx`.
- Inside `ReadTx` and `WriteTx`, read only with the queries that the function gets, so call `library.In` and `settings.In` there and not `Get`. `Read` takes a second connection, and transactions that hold all of them and wait for another one never end.
- A commit survives a power cut, because it is synced to disk, and that sync takes time. Write many rows in one transaction, for example a few thousand in a scan, but not so many that other writers wait long.
- In tests, `storetest.New(t)` returns an empty database with all migrations in a few milliseconds.
- Nothing else in the process may open `catalog.db`, not even to copy it: closing it would drop SQLite's locks. Use `Store.CopyTo`, or `Backups.Export` for a compressed copy.

The reasons for the connection settings are in `openPool` in `internal/store/store.go`.

**`previews.db` is a second database.** `store.OpenPreviews` opens it, and `*store.Previews` has `Read` and `WriteTx` like the store. It is in `internal/store` too, and not in `internal/preview`, so that "only `store` touches SQL" has no exception, and both share the code for connections, migrations and damaged files. Its migrations are in `internal/store/previews/migrations`, its queries in `internal/store/previews/queries`, and the generated code in `store/gen/previews`; the rules below are the same.

- It has nothing that cannot be made or loaded again, except the picture of an entry that only a tape still has. So it is in no backup, a commit is not synced to disk, and a damaged file is replaced. Whoever deletes what something was made from calls `Sync` first.
- `entry_pictures` and `entry_images` are only for the pictures of entries. The same bytes can be a photo too, and then they are there twice, so nobody can delete what the other one needs.
- **Never delete a picture from `images` yourself.** Set `previews.image_id` to NULL or replace it: triggers then note the picture in `dropped` and keep the sums in `usage` right. `Previews.Clean` deletes what is noted and gives the room back to the disk, in steps, because SQLite writes every page of a picture that it deletes.
- Measured on an Apple M-series computer: 300,000 previews of 2 kB go in 3.4 s, and others wait for 53 ms at most. The 1,576 steps of `Clean` take 4.9 s more, and the file shrinks from 617 to 49 MB. 60,000 of 12 kB go in 0.4 s; `Clean` takes 3.6 s, from 696 to 22 MB. One step takes 0.2 s, at most 0.6 s. Deleting the pictures at once held others up for 1.2 s.
- It knows a photo by its SHA-256 and the id of the collection, and the catalog does not know it at all. No transaction covers both. What the catalog does not have any more is deleted from it after the next scan.

### Add a migration

1. Create the file with the current UTC time in its name. Take the time from the command; do not make one up.

   ```bash
   touch "internal/store/migrations/$(date -u +%Y%m%d%H%M)_add_tapes.sql"
   ```

2. Write plain SQL. A new table needs a decision whether it belongs into the backups and into the copy on every tape: add it to `inCopies` in `internal/store/copy_test.go` with the reason, or to `notInCopies` in `copy.go`. Make tables `STRICT`, and store times as `INTEGER` Unix seconds unless you need more precision.
3. Run `make gen` and commit the migration with the generated code.

Rules:

- The name is the identity of a migration. Every migration that a database lacks is applied in the order of the names, even if later ones already were. So branches can be merged in any order, and nobody has to pick the next number.
- Because of that, a migration may build only on migrations that were on `main` when you created it. If `main` gets one that changes the same table while you work, or one that yours needs, rename yours to the current time before you merge.
- Never edit, rename or delete a migration that is on `main`; add another one. `store.Open` refuses a database whose applied migration has changed. In your own branch you may do all three; delete your development database afterwards.
- All missing migrations run in one transaction, and a failure undoes all of them. So a migration must not contain `COMMIT`, `ROLLBACK`, `VACUUM` or `PRAGMA foreign_keys`.
- Foreign keys are not enforced while migrations run, and are checked at the end. To change a table in a way that `ALTER TABLE` cannot, create a new table, copy the rows with named columns, drop the old table and rename the new one.
- In a trigger, write `ON CONFLICT DO NOTHING` or `DO UPDATE` behind the statement, never `OR IGNORE` or `OR REPLACE`. A trigger takes over how the statement that started it treats a conflict, and an upsert aborts, so `OR IGNORE` does nothing below one. For the same reason, a query with `OR …` may not write to a table that has triggers. `TestTriggersKeepTheirConflicts` checks both.
- What a migration makes of old rows needs a test. `TestAnUpgradeKeepsWhatAReleaseHasWritten` fails if a row of a release is gone or different afterwards; see "Databases of a release".
- There are no down migrations. An older binary refuses a newer database; going back means restoring a backup.

### Databases of a release

From version 1.0.0 on, an upgrade keeps the database. `internal/store/storetest/released/` has a `catalog.db` and a `previews.db` for each release that has new migrations, packed with gzip, about 150 KB together. `storetest.Released` puts them into a new data directory.

- **How they are made:** `make released-databases VERSION=v1.0.0` runs `TestAYear`, takes the data directory that it leaves, and adds an invented row to each table that the year leaves empty (`restOfTheCatalog` in `released_test.go`). It fails if a table is empty all the same, so a new table needs a row there.
- **What is tested:** `TestAnUpgradeKeepsWhatAReleaseHasWritten` opens them with the migrations of today, and compares every row of every table with what was there before. More tables, columns and rows are fine. `TestTheProgramStartsWithTheDatabasesOfARelease` in `cmd/tapeshelf` starts the program on them and reads settings, collections, tapes and jobs.
- **A change on purpose**, such as a column that goes away, goes into `changed` in `released_test.go` with its reason, and gets a test of its own for what becomes of the old rows.
- **A released migration never changes.** The databases have the name and the checksum of each, so `store.Open` refuses them, and the tests fail, if one of these files is edited, renamed or deleted.
- **They freeze with the tag of their version.** Until then they may be made again; after that, `make released-databases` refuses. Never edit or delete them to make a test pass. `docs/release.md` says when to run it.

### Add a query

1. Add it to `internal/store/queries/<domain>.sql`, one file per domain, with an [sqlc annotation](https://docs.sqlc.dev/en/latest/reference/query-annotations.html):

   ```sql
   -- name: SetSetting :exec
   INSERT INTO settings (key, value) VALUES (?, ?)
   ON CONFLICT (key) DO UPDATE SET value = excluded.value;
   ```

2. Run `make gen`. It creates the method `SetSetting` and its parameter struct in `internal/store/gen`. Query names are shared by all files there, so use names that say what they are about.
3. Call it from the domain package, and turn the generated rows into domain structs there.

If a merge conflicts in `internal/store/gen`, take either side and run `make gen`.

## Catalog

The tables are in the migrations `add_catalog`, `add_collection_settings`, `add_collection_color`, `add_scan_results`, `add_item_rules`, `add_gone_totals`, `add_search`, `add_item_choice`, `add_accepted_suggestions`, `add_file_metadata`, `add_write_holds`, `add_summaries`, `add_summary_groups`, `add_summary_group_index`, `add_summary_search`, `add_snapshots`, `add_snapshot_skips`, `add_snapshot_copies`, `add_snapshot_folders`, `add_left_out_patterns`, `add_system_folders_left_out`, `add_kept_files`, `add_chains_of_tapes`, `add_unreadable_needs` and, for `first_order`, `add_first_archive`, which have a comment for each. `internal/catalog` is the only package that uses them. `internal/collection` decides what may be stored in the first two rows of this table; it works in one `store.WriteTx` with `catalog.In(ctx, q)`, and asks `job.OfCollection(ctx, q, slug)` about jobs. So a rule and the change that depends on it are never apart, and each table still has one owner.

| Table | One row for |
| --- | --- |
| `collections`, `folders`, `scans` | a collection, a folder of the NAS that belongs to it, a run of the scanner |
| `exclusions` | a folder that is left out on purpose |
| `left_out_patterns` | a pattern of names that is always left out, at its place in the list |
| `first_order` | a collection in the order that the user has chosen for the first archive |
| `scanned_mounts` | what was mounted at a path when its files were last seen |
| `folder_stats` | the totals of a folder near the top of the storage folder, in a collection or not |
| `dirs` | a directory. Each collection has its own tree, whose root stands for the storage directory. `moved_files` are those of `gone_files` that are only somewhere else and not lost; the trigger `count_moved_files_of` counts them. `kept_files` are those of `gone_files` that a tape that counts has a version of, except `File.NeverHere`: what a move to new tapes keeps (`catalog.Tx.GoneOnTape`) |
| `items` | what stays together on one tape: a directory or a single file |
| `files` | a path, with its current version |
| `past_versions` | an earlier version that a tape has |
| `contents` | a SHA-256 in a collection |
| `owners`, `content_types`, `attribute_sets` | an owner with a mode, a type, and a set of extended attributes, each of them once. See "Owner, type and extended attributes" |
| `photo_details` | the date, camera, length and position of a photo or video |
| `packs`, `pack_members` | a tar file, and a content in it with its offset |
| `tape_files` | what lies in one place on a tape: a pack, a content, or a part of one |
| `dir_tapes` | how much of a directory was written to a tape, under the paths in it |
| `dir_moved_tapes` | how much of a directory a tape has that was written under another path: what was moved or renamed later, and what has the same content as something that was written. A restore can read both. The trigger `count_moved_file` defines it |
| `shared_tapes` | which tapes have a content that was written under another path than that of a file that has it now; `dir_moved_tapes` is made from it |
| `gone_totals` | what one scan found moved or deleted in a collection, as long as it is gone |
| `snapshot_skips` | when a collection of snapshots has missed its turn the last time, because the job was cancelled, has failed or was taken out of the queue |
| `write_holds` | a collection whose last write job has ended without its work, or was finished without files that could not be reached, so that no other one is added by itself |
| `snapshots`, `snapshot_changes` | a snapshot of a collection, and a file in which it differs from the one before. See "Snapshots" |
| `snapshot_copies`, `snapshot_holds` | a snapshot on a tape of copy 2 or 3, and one that gets no such copy by itself, because the job was cancelled or has failed. See "Snapshots" |
| `snapshot_needs` | a tape from which files of a snapshot are read, and how many. See "Snapshots" |
| `snapshot_folders` | a directory in a snapshot that differs somewhere below it from the one before: how many files it had, and how many were new, changed, deleted and left out |
| `unreadable_files` | a file on a tape, or in a pack there, that the last check could not read. See "Check tapes" |
| `tape_readings` | up to where the last check has read a tape, and when it began. See "Check tapes" |
| `restore_files`, `restore_reads` | what an unfinished job still has to bring back, see "Restore files" |
| `summaries`, `summary_entries` | what the exporter of a collection has answered last, and one thing that it has said about a file or a folder. Read the entries from the view `current_summaries`. See "Summaries" |
| `kept_files` | a file that `dirs.kept_files` counts. The triggers of `add_kept_files` ask the rule again for each file that a change touches, and compare the answer with this table |
| `total_changes`, `moved_tape_changes` | always empty outside a write transaction, see below |
| `search`, `search_progress` | the pieces of the paths of 64 files, and how far that index goes. See "Lists and search" |
| `summary_search` | the pieces of what an exporter has said about a file. See "Summaries" |
| `photos`, `photo_months` | a photo on the page Photos, and how many one month and tape have. See "Photos by month" |
| `photo_changes` | the files that may look different on the page Photos; always empty outside a write transaction |

- **Tapes hold contents, not paths.** Files and versions refer to contents. So a moved file, a duplicate in the same collection and a file that comes back are on tape without another write. Data that depends only on the bytes, such as the metadata of a photo, belongs to `contents`.
- **A row in `files` or `dirs` keeps its path for ever.** A move is a new row, and the old one gets `moved_to`. A tape may know the old path.
- **`File.NeverHere` is a path that the file has left, and under which nothing was ever written.** A tape can have its content, under another path. Leave such a file out of everything that can be restored or that a tape is said to have, and show it where somebody looks for a file. `docs/product.md`, "Finding and restoring files", has the rule.
- **The number of a version comes from the catalog that wrote the tape.** A recovery takes it from the manifest, so the numbers of a file can have gaps, and a file can have number 3 without any past version. `internal/catalog/described_version.go` decides where a version belongs that a tape describes, and with which evidence. Compare numbers, and never count them. They can change when an older version comes to light, so look for the content too, as `versionOf` in `internal/collection/restoring` does.
- **The list of a tape finds a path by the versions of the file,** not by the snapshots. A scan forgets a content that no tape has when it finds another one. So `catalog.Tx.PutSnapshotOnTape` makes what the snapshot has of each file known as a version again; otherwise the list would lack a file whose content came from a duplicate.
- **A copy of a tape has the same packs.** It adds one row to `tape_files` for each pack, not one for each file.
- **What left its collection stays if a tape has it.** `catalog.Tx.Leave` gives such files the status `left`, in the version that the tape has, and deletes the rest, so nothing of it waits for a tape. It takes about 12 seconds for a million files, in one transaction.
- **A row in `tape_files` needs a tape that is open and has the same collection.** Triggers refuse anything else. In tests, `catalogtest.Tape` adds such a tape.
- **Status is derived, not stored.** `catalog.Facts.TapeStatus`, `catalog.Copies`, `Totals.Status` and `catalog.Filter` in `status.go` are pure functions, and nothing else decides what a status means. Only `contents.archived` is stored, because lists filter by it.
- **`tape_files.readable` says whether a copy counts.** It is 0 until the copy was read back, and again while the tape is lost or replaced (`Tx.SetReadable`, which only `internal/library` calls). Nothing is deleted for a lost tape.
- **Totals are stored and cannot drift.** Triggers write every difference to `total_changes` or `moved_tape_changes`, and `store.WriteTx` adds it to all directories above before it commits. Never write to a total yourself. Random steps in `internal/catalog` compare the totals, and the page Photos, with what the files say. After a change of a trigger, try more orders and more steps than `make test` does: `go test ./internal/catalog -run NeverDrift -args -seeds 20 -steps 400`, which takes a few minutes.
- **What waits is defined once: the generated column `items.state`.** 0 waits for a tape, 1 is kept for later, 2 is completely on tape, 3 has no file on the NAS. The counters (`waiting_*` and `later_*` of items and directories), the plan, the lists and the changes all follow from it, and `TestEverythingAgreesOnWhatWaits` compares them. "Unsaved" is something else: what no tape has, whatever was chosen. For one file, `catalog.Facts.TapeStatus` is the only place that says `waiting` or `later`.
- **Only `catalog.Tx.Choose` changes the choice of items that exist.** It takes a whole folder in a few statements, because a trigger would have to add up the totals for each item. `catalog.Tx.IfChosen` says what it would give in a transaction that only reads. Measured with `make test-scale`: 3 to 5 seconds for a million items, in which nobody else can write, and a few milliseconds to foretell it and to read a page of `catalog.Tx.ItemsIn`. A filter by name goes through all items below, about a second for a million.
- **Photo details belong to a content**, in `photo_details`. Only Photos collections have them: `collection.change` deletes them when the kind changes, and the positions when `save_gps` is switched off. `Store.CopyTo` leaves positions out of the copy for a tape.
- **Not every file has a "last seen".** A scan without changes writes nothing for a file. Whoever is present was seen at `Source.ScannedAt` or later.

### Owner, type and extended attributes

`docs/product.md` has the rules under the same heading, and `internal/filemeta` everything that is the same for the scanner, the tapes and a restore.

- **Where it is.** The owner and the attributes belong to a file, and to a past version as they were then (`owner_id`, `attributes_id`). The type belongs to a content. Each distinct value is one row, because millions of files share a few. Triggers delete a set of attributes when nothing has it any more.
- **It is no change.** `catalog.Known.Differs` says whether a file needs `Batch.Details`, which writes none of `scan_id`, versions and totals.
- **Ask the switches** with the function `Keep` of `scan.Config` and `ontape.Writer`; `server.Run` makes it. They are read again for every scan and every description of a tape.
- **The type comes from bytes that are read anyway**: in `scan.hashOnce`, and in `internal/collection/archiving/metadata.go` for a file that a job reads first.
- **Values of attributes are secret.** Do not log them, show them or put them into an error. `catalog.ForgetAttributes` deletes them; it runs when the switch goes off, at the start, and before a scan and a description of a tape.
- **A restore** calls `filemeta.Apply` on the open file after its content is complete.

### Tape registry

`internal/library` owns the tables `tapes`, `volumes`, `printed_labels`, `places`, `copy_places`, `trips`, `trip_tapes` and `blank_tapes`. Its package comment explains the model, and `docs/product.md`, "Tape numbers" and "States of a tape", has the rules. A job changes the registry in the same transaction as its checkpoint:

```go
var changed *library.Tx
err := run.Save(checkpoint, func(ctx context.Context, q *gen.Queries) (err error) {
	if changed, err = tapes.In(ctx, q); err != nil {
		return err
	}
	begun, err = changed.Begin(run.ID, loaded) // the number is used from now on
	return err
})
if err == nil {
	tapes.Publish(changed) // after the commit
}
```

| Moment | Call |
| --- | --- |
| the job is queued, or needs its next tape | `Reserve`, which is also right to call again after a restart |
| right before `drive.Format` | `Begin`, which returns the name and the barcode for `tape.FormatOptions` |
| the volume exists | `Formatted`. `Tape.Row` is the tape for `catalog.RecordWritten` |
| after a sync | `Written`, and `Fill` when nothing more is added |
| everything was read back | `Complete`, so that a tape made in place of another one takes it |
| the tape has no end of data | `NoEnd`, which makes it damaged or retired. It never counts again, and a second call changes nothing |
| the job ends, also when it is cancelled or removed from the queue | `Release` |

- Never compute a number or a barcode from the settings. `Tape.ID` and `Tape.Barcode` are stored.
- `State` is for people. Code asks for `Condition` and `Full`, because `check_due` hides both.
- What somebody says about a tape goes through `Library.Mark`, which refuses it while a job needs the tape. `Library.Recovery` says where the files of a tape are without it. It looks at each of them: less than a second for 500,000, and up to ten if the NAS has none of them any more. So never call it for a list of tapes, and on a page only in a lazy section.
- A new change of the condition is a line in the table of actions in `states.go`, with a line in `TestConditions`.
- `Formatted` also takes the tape off the number of blank ones, so nobody else may do that. `blank.go` says what counts as blank. Only `app.TapesToBuy` says how many to buy.
- To recognise a tape in a drive, compare the UUID of the volume. `Library.Numbers` does it.

### Places and trips

`docs/product.md`, "Copies, places, trips", has the rules. They are in `internal/library` too, because the place of a tape, its trip and its volume change together:

- `places.go`: `Tx.moveTo` is the only function that changes the place of a tape, and only a confirmed arrival and an explicit change call it. `belongs` decides where a tape should be, `complete` whether it is a copy at all, and `mayLeave` whether it can go. Nothing else may decide any of them.
- `trips.go`: a proposal is computed and has no row. The state of a trip follows from its tapes and is not stored.
- `exposure.go` adds up volumes and tapes, never files. The only exception is `alone.go`: what an old tape has and the newer one lacks. It has to look at every file of these tapes, so the answer is kept until something changes on them (`keptAnswer`). `speakers` there chooses the tapes with whose files each volume counts: the newer one, or what is left on old ones if that is lost.
- `case.go` is what the page behind the code on a case says. Never change the address `/tapes/{id}`: it is printed on labels, and `printing.tapeURL` is the only function that builds it for them.

The places of the copies of a collection are written with `library.SetCopyPlaces`, which `internal/collection` calls in its own transaction.

### Who a folder belongs to

`docs/product.md`, "Folders", has the rule: the nearest folder above a file decides, whether it belongs to a collection or is left out. `nearest` in `internal/collection/folders.go` is its only implementation. Pages ask it about each folder near the top, so `Layout.index` finds a path at once: code that changes `sources` or `excluded` sets it to nil. After any change of folders or exclusions, `leave` applies it to the files that the catalog has. The collection that a folder goes to gets the files with the next scan. A folder that a pattern of names matches (`internal/collection/patterns.go`) ends the search as an exclusion does, but a change of the patterns changes nothing at once: the next scan notes what the catalog has of them, and `Collections.LeaveOut` takes it out after the walk. A scan lists what is left out, to count it, except where `Layout.Skipped` says that it is a folder with the snapshots of a NAS.

The settings of a kind are one JSON value in `collections.settings`, because only `internal/collection` looks into it. A new setting needs a field and a default in `settings.go`, and no migration. Read them through `Collections.Get`, never from the column.

### Items and packs

`docs/product.md`, "Items", has the rules. `internal/collection/items.go` has them as pure functions: `enter` decides about a folder, and `ItemRules.Split` groups the files of an item into packs. Nothing else may decide either of them.

- **The catalog is current after a scan.** `RecordScan` asks `collection.Owns` for the item of a file that is new or comes back. Everything else is `Collections.Arrange`: it goes through a collection after a marker, the depth or a folder has changed, and writes only the files that change their item. `collections.items_behind` is above 0 until that is done. Triggers count the markers; code that changes something else on which items depend calls `catalog.Tx.ItemsChanged`.
- **A job that writes a collection** calls `ArrangeFor(ctx, slug, run.ID)` before it makes its list of items. If the answer is not 0, it is the number of another job that is in the way, and the job stops and names it. From then on no file changes its item until the job ends. Two kinds can rest for weeks and are in nobody's way: a check, which has no list, and `snapshot_copy`, which only keeps the files that are on its list.
- **The choice goes with the item.** A new item has `archive.new_items` of its collection, which `collection.Owns` returns. One that takes files from other items, because it was renamed or the rules are others, is later if one of them was. `newItems` in `internal/catalog/choice.go` has the cases.
- **A queued job follows the choice** until its list is fixed. `Collections.Choose` returns the jobs of the kind `collection.WriteJob` for which that is so, and those with nothing left. `App.ChooseItems` calls `Engine.Follow` for all of them.
- **Items on a fixed list are out of reach of a choice.** `store.Choose` and `catalog.Tx.IfChosen` both leave them alone; a change of one of the two has to be made in the other one.
- **Which job writes an item** is in `collection.Item.Writer` and `FolderEntry.Writer`, with the number of the tape, and `Begun` is true from the moment when the list is fixed. The status `queued` comes from it. The query is `ListJobsWithItems`.
- **`items.written`** counts the entries in `tape_files` with something of the item. Above 0, its files stay in it. Triggers keep it.
- **Split gets only what waits.** It returns the packs and the files that are written under their own paths. Every path in the second list is one that a tape can hold (`tape.ValidatePath`). One that a tape cannot hold, or that could be mixed up with a pack or with `/_tapeshelf/` (`pack.Storable`), is always in a pack, even if it is larger than a pack. A job must report such a file if it is larger than a tape, because a pack is not split.
- Measured on an Apple M-series computer with 415,000 files (`make test-scale`): a preview takes 0.5 s, `Arrange` 0.4 s when no file moves and 4 s when every file does. Another writer waited for 84 ms at most.

### Packs

`internal/pack` makes the packs of `ItemRules.Split` and reads them. Its package comment has the format, which must never change for tapes that exist.

```go
names, err := ontape.NamesAfter(ctx, volume) // once for each mounted volume

p, err := pack.New(members) // in the order of Split; Source is a pipeline.Disk
file := pipeline.File{Name: names.Pack(item.Path), Source: p}

// in the function that pipeline.Write calls, where r.File.Source is the pack:
for i, m := range p.Results(r) {
	switch { // m belongs to members[i]
	case errors.Is(m.Err, pipeline.ErrUnreachable): // this file, or the whole share if r.Err has it too
	case m.Err != nil: // changed, gone or not allowed
		// Try again at the end: give Split the file with m.Source.Size, if that is known.
	default: // a catalog.PackMember with m.Offset, m.Size, m.SHA256 and m.Source.ModTime
	}
}
```

- **Only the members without an error are in the pack**, and it is a correct tar file without the others. If nothing is left, there is no pack: then `r.Err` is set, and every member has an error.
- **`Size()` is exact before anything is read**, and so is `pack.EntrySize` for a single file. A pack whose members have changed has the same size, with more zeros at its end.
- **Headers have a fixed length for a name**, or say how long they are if there are extended attributes. `pack.ExtraSize` gives the difference, and `Split` gets it in `ItemFile.Extra`.
- **An offset is always that of the first byte of the content**, in the catalog, in the manifest and here. The headers are in front of it.
- **To compare packs after writing,** `pipeline.Verify` takes them like any file, with the hash of the whole pack. Only for one that is wrong, call `pack.Read` with `nil` in place of a writer. It reads the pack once and says which files in it are bad.
- **To restore,** use `pack.ReadOne`, which reads only the headers and the bytes of one file, or `pack.Read` for several files of a pack in one pass. Write to a temporary file: the content counts only when the function has returned without an error.
- **Give the name under which the file was written** (`TapeEntry.File.Path`), not that of a moved file or a duplicate. The header is compared with it. The time is not compared, because the catalog can have a newer one for the same content.
- Measured with files of 20 kB whose source needs 1 ms for each of 7 steps: 133 files a second one after the other, and 974 with the 8 that a pack reads at the same time. From an SSD: 22,500 and 45,200.

### The description of a tape

`internal/ontape` gives files their names on a tape and writes `/_tapeshelf/`. `docs/tape-format.md` is the specification, for decades: tapes that exist cannot be changed. Read its "Versions of the format" before you change what is written. A test compares its tables with the code.

```go
folder, err := ontape.Open(ctx, volume) // before anything is written; stop at ontape.ErrNewer, go on at ErrNone

names.File(path)         // a whole file that Split gives under its own path
names.Part(path, offset) // a piece of a file that is larger than a tape
names.Pack(item.Path)    // a pack

// After the last Sync, RecordWritten and Verified:
info, err := writer.Write(ctx, volume, tape, ontape.Collection{ID: c.ID, Name: c.Name, Kind: string(c.Kind)})
// Unmount and mount again, so that the next call reads from the tape:
folder, err = ontape.Open(ctx, volume)
err = folder.Check(ctx)
```

- **`Write` takes everything from the catalog**, and the names from `volume.List` by their places. So call it only when the catalog has all files that were synced. It fails if the catalog has a file that is not on the tape. A file on the tape that the catalog does not know gets a line of the kind `unknown`.
- **A tape with snapshots goes through `WriteInChain`**, which also gets what only the job knows (`ontape.ChainState`). The lines of the kind `earlier` are about files on other tapes: `Folder.Manifest` leaves them out, so whoever wants them asks `Folder.Earlier`. Their names come from the column `tape_files.name`, because the other tapes are not in the drive. So whoever records something on a tape with snapshots sets `catalog.Written.Name` with `catalog.NameOnTape`.
- **An interruption is harmless.** Until the new description is whole, the old one is valid, and the next `Write` puts everything in order. Write one right after the format, so that a tape never lies around without any.
- **The README must be true.** `TestReadme` runs every command in it, so change both together. `ontape/ontapetest` runs them for tapes of other packages, and `ontapetest.Snapshot` changes the tapes when the README says so. The commands work in any `sh`, with the tools of GNU and of macOS.
- **A tape is foreign input.** Read it with `Folder`, which checks sizes, paths and hashes. `ErrDamaged` concerns the description only, not the files.
- **A copy of a tape** has every file for which `ontape.Own` is false, under the same name, and its own description.
- **Previews are extra.** `photos.go` writes them and the page for a browser after a description without them is whole, and only for Photos. Whatever goes wrong there costs previews and never the job, except an error of the tape itself. Pictures are never written twice, because a tape gives no space back, and what earlier jobs wrote is taken from the list on the tape, not from tapeshelf.
- **A summary is extra too.** `summary.go` writes it after the description and before the photos, for every kind of job, because it is part of `Writer`. `Summaries.Of` hands over what a tape gets, and `describing.OnTape` is the one that the server uses. Its own errors go to the log only, and the tape keeps the summary that it had. Files of it that are the same as on the tape are not written again; to find out, everything except for the pictures is made on the disk first.
- **Every file has a first name until the set is whole**: `NAME.new`, and `summary.new/NAME` for `summary/NAME`, because an exporter chooses those names. Get it from `first`. `finish` gives the files their own names, and `TestAnInterruptedWriteOfASummary` stops it at each step.
- **The page `index.html` runs from `file://`**, where it can read no file and may only load scripts. `internal/web/pages/phototape` renders it and `static.PhotoTape` makes its script and its style sheet. `internal/server` hands them to the `Writer`, because a domain cannot import a page. A name of a file reaches the page only as JSON in a script, and the document only as text. `TestThePageOnATapeWithPhotos` in `test/browser` opens it from a tape.
- Measured on an Apple M-series computer: 60,000 lines a second, 75 bytes for each. That is slower than a tape, so `Write` collects the manifest in `TempDir` first.

### Planning volumes

`docs/product.md`, "Filling tapes", has the rules, and `plan.Make` is their only implementation. `Collections.Plan` collects what it needs, so a job, a dry run and a screen get the same answer.

- **A job** calls `ArrangeFor`, then `Collections.Plan` with the capacity of the tape that is loaded, and writes the first volume that has `Starts`. Then it plans again for the next one: files, the space that is left and the threshold may have changed. `Volume.Items` are numbers of items in their order. Take the files of one item after the other with `catalog.ItemFiles`, not all at once.
- **`plan.Closes`** decides after a write whether to call `library.Fill`.
- **A file that is larger than a tape** comes as `Volume.Part`. The job writes it in pieces of `plan.Piece`, and records each with `WrittenContent`, `PartOffset`, `PartSHA256` and `HashState`; `catalog.Begun` says how far the tapes have it. The next plan goes on behind what was read back. If the tape with the first part is lost, the file begins again.
- **A tape that is mounted** knows best how much room it has: pass that in `Tapes.Usage`, as the write job does before it makes its list.
- **Never plan for a list or an event.** A plan reads a row for each item that waits. `App.Collection` and `App.Collections` do without, `App.PlannedCollection` makes one. `Collections.NotQueued` and `FirstArchive` are asked after events, so they keep their answers.
- **What takes space besides the files** is in `capacity.go`, one constant for each assumption, with its reason. Whoever writes something new to a tape, or changes how often a job syncs, changes it there. The job asks `plan.SyncEvery` for that, and keeps `Volume.Keeps` free.
- **The move to another generation of tapes** has no plan of its own. `app.PlanMigration` is a pure function that says what would change, and `App.ApplyMigration` stores the choices as two marks that every plan follows: `library.Tape.Leaving`, and `start_on` of a collection. Everything else comes from the roles of the drives. See `internal/collection/generations.go`.
- Measured with `make test-scale`: 2 ms for a collection with 415,000 files in 2,046 items, and 0.7 s for a million items. `Make` itself takes 0.05 s of it.

### Snapshots

- **A snapshot is a write job** with another answer to two questions: which files, and on which volume. `archiving.Kind` is registered twice, as `write` and as `snapshot`. The comment at the top of `internal/collection/archiving/snapshot.go` has the differences. Before you add another `if w.p.snapshot`, look whether a rule for both is possible.
- **`catalog.Tx.Freeze` decides what is in it**, from what the last scan has found. Nothing else says that a file is deleted. The table `snapshot_changes` has for each snapshot only what is not as in the one before.
- **A file stands for all others with its content only once it has given that content.** `archiving/stand_in.go` keeps the files that the job has passed over until then, and the checkpoint stays in front of a file that has failed (`writing.held`). It is the same for archives. Each file that stands in has a pass of its own, which costs next to nothing: `make test-scale` has a job with 10,000 files of one content that all fail, and that one takes 1 to 3 seconds of computing, with and without a spool, and no more time of the drive.
- **A snapshot counts when its `job_id` is NULL.** `SnapshotDone` sets that in the transaction that closes the tape. Show and restore only those that `Collections.Snapshots` returns.
- **`Collections.Plan` needs `Tapes.Snapshot`** for such a collection. The plan has the whole snapshot as one item, because an item is never divided. So there is no second rule for the room on a tape.
- **The numbers of a snapshot and the lists of its files come from the same rows**: the view `snapshot_differences` says for each file in `snapshot_changes` whether it is new, changed, deleted or left out, and the table `snapshot_folders` has the sums of every folder that has any, with everything below it. `PutSnapshotOnTape` fills it in, and the columns of `snapshots` are the sums of the top folder. Do not count in another way anywhere. `TestPastSnapshots` in `catalog` compares all of it with folders that a simple model has.
- **`Collections.Past` is a list of the past**, `Collections.SelectedPast` what a snapshot has of a selection without its tapes, and `SelectedAsOf` the exact plan. `catalog.Only` names a part of a snapshot. `deleted` and `replaced` compare with the next snapshot, so the files in every part are those that the snapshot itself has and that can come back from it. Files that a snapshot knows stay in the catalog after they leave the collection; otherwise the numbers would change later.
- Measured with `make test-scale` and 300,000 files in 41 snapshots, one of which changed 200,000: every page of a list takes 13 ms at most, and a search 30 ms.
- On the tape, the column `snapshots` of the manifest says it all; see "Tapes with snapshots" in `docs/tape-format.md`. `TestReadmeOfSnapshots` rebuilds each one with the README alone, and `TestReadmeOfAChain` does it on three tapes.
- **Copy 2 and 3 are chains of their own.** `docs/product.md`, "The second copy of snapshots", has the rules. The kind `snapshot_copy` writes the newest snapshot again from the same frozen list, and never changes `snapshots` or `snapshot_changes`: what a tape lacks is only in `snapshot_copies.lacks`. `Collections.ChainsDue` is the only place that says which are missing and why, and `archiving.AddSnapshotCopies` adds their jobs.
- **A volume of such a collection is only a number in one chain.** `Volume.Copies` has the tapes with that number, which can have other snapshots than each other, and it can lack copy 1. What protects a tape is in `Volume.Holders`: the tapes that have its newest snapshot whole, with every tape that it needs. If none is whole although tapes still count, `Volume.Broken` is set, and `Good` returns one tape at most. Several tapes of one chain are never several copies. `internal/library/chains.go` has that rule for places, trips and the data in one place.
- **Nothing rebuilds a tape of snapshots.** `docs/product.md`, "When a tape of snapshots is lost or damaged", says why. `library.Recovery.Snapshots` has what the other tapes have of it, and `app.RecoveryPlan.Again` the next snapshot, with why one would be refused now. The pages, the API and the links "What to do now" use these, so none of them may offer a rebuild. Its `Chain` has what a chain on several tapes loses without a tape, and `catalog.Tx.LacksWithout` counts it. `Tx.ChainGoesOn` ends the card of a failed check when a later chain has begun.
- **A chain is a full copy with the snapshots that build on it**, on one or more tapes; `catalog.Tx.Chains` returns those of one copy of a collection. `tapes.chain` names the first tape and is set when a tape is formatted. `catalog.Tx.SnapshotNeeds` says from which tapes of its chain a snapshot is read. The number of files in it never changes when a tape is lost, so a tape that is found brings everything back; `unreadable` is what the last check could not read, and `CountUnreadable` sets it. Never count that from the files, which takes seconds, and take a snapshot without an answer for an error, not for one that needs no tape.
- **What a snapshot gets on a tape follows from the chain, never from the tape alone.** `newestChain` in `internal/collection/chains.go` says whether the next one goes on the last tape, on a new tape with only what the chain lacks, or as a full copy on a tape that begins a new chain. `catalog.Tx.SnapshotItems`, `PutSnapshotOnTape` and `PutSnapshotCopy` judge by the same tapes. If one of them looked at one tape only, a snapshot on the second tape would lose every file that is on the first. While a job writes, the settings and the earlier tapes can change, so `Collections.ChainNow` answers the same question again, and `putOnTape` asks it in the transaction that completes the snapshot. `internal/collection/archiving/chain_tapes.go` has these questions of the job.
- **A restore does not use `SnapshotNeeds`.** `Collections.SelectedAsOf` looks up the files themselves and chooses as few tapes as it can, also from other chains, so `needs` in the API can name more tapes than a plan.
- **The view `snapshot_tapes` has each complete snapshot on each tape**, the first chain too. Use it for a question about tapes. `snapshots.volume_id` is only the first chain.
- The command before a snapshot and the log of these jobs are in `notOnTapes`.
- **`internal/collection/snapshot_schedule.go` is the only place that knows when the next one is.** It computes the date from the last snapshot and the table `snapshot_skips`, so nothing is stored that can be wrong after a restart. `Collection.NextSnapshot` is the same for the pages and the API. The scheduled job only follows it: `snapshotting.Schedule` compares the two after an event of the bus.
- A kind that is scheduled gets `job.Record.Scheduled` in `Ended` when a job leaves the queue before its time. `Engine.Reschedule` is for whoever has scheduled it.
- **The page Snapshots asks for the plan of a restore only when somebody wants it**, because the plan goes through all files of the snapshot, and everything else on the page comes from totals. Keep it that way: do not put a query about files into `app.App.Snapshots`. The button sends the time and the folder of the plan that is shown, from hidden fields, and not what the form above says by now. `files.PlanAsOf` is the same plan as on Find and restore.
- Tests of months use the fake clock and switch the server off in between (`r.to` in `snapshotting`), because the engine looks at the queue once a minute.

### When a job is added by itself

`docs/product.md`, "When something starts by itself", has the rules. `Collections.NotQueued` is their only implementation: it returns what waits without a job, each with its reason, and the page Jobs and the API show that list. `Collections.ToQueue` is the same list with the first snapshots in it. `archiving.Automatic` adds a job for those that are `NotYet`, so a page never gives another reason than the one that counts.

- **The decision is made twice.** `NotQueued` plans outside a transaction. `job.Spec.Still` then asks `Collections.StillDue` in the transaction that adds the job, and `Description.Refuse` looks for a second job there. Whoever adds jobs for another reason, such as copies or checks, does the same.
- **`Automatic` listens to the bus** and looks at everything again after an event. It keeps nothing, so it does not matter which event it misses: after a start it looks anyway. A new thing on which a reason depends needs its event there.
- **What a job leaves behind** when it was cancelled, has failed, has written nothing or was finished without files that could not be reached is a row in `write_holds`, stored in the transaction that ends it. A trigger deletes it when the state or the settings of the collection change, and `Collections.Choose` does the same.
- **The first tape is the user's.** `NotBegun` is the reason until the setup has ended and the library has a tape. `App.CompleteSetup` starts the first one, and `Collections.StillFirst` and `Setup.EndWith` are its check in the transaction.
- **It is quick.** The sums of the catalog answer for every collection that has too little. Only the others are planned, and `duePlans` keeps the answer until something changes on which the plan depends. `make test-scale`: 0.9 s for a million items, and under a millisecond afterwards.

### Restore files

`internal/collection/restoring` is the job. `docs/product.md`, "Finding and restoring files", has the rules.

- **Nothing writes below the storage folder except `storage.NewFile`.** Create gives a file a temporary name in its folder, Finish sets the time, the owner and the attributes, `Folders.Store` waits for the disk, and only `Folders.Settle` gives it its own name, in one step that cannot replace a file that appeared meanwhile. All paths are opened without following links. The scanner does not see temporary names. A job that writes there for another reason uses the same functions and cleans up in `Kind.Cleanup`. The one exception is the backup folder of the catalog, which is below the storage folder by default: `internal/catalog/backup` writes and deletes only its own files there. `test/e2e/untouched_test.go` compares the whole NAS before and after the jobs.
- **Rights in another folder** follow that folder: `storage.Creation.Follow` for the folders that Create makes, and `Details.Follow`, which calls `filemeta.Follow`, for a file. A restore to where the files were has neither. Use `filemeta.Chown` and never `Fchown`: it refuses the number that stands for unknown users in a user namespace, and notices a share that only says yes. Linux takes setgid away in `chmod` without an error if the process is not in the group, so the mode comes before the group, and `makeExactly` makes the folder where the group is inherited. Run the tests of it as root too, on Linux: `make ci-linux LINUX_USER=root LINUX_FLAGS='--security-opt seccomp=unconfined --cap-add SYS_ADMIN' LINUX_RUN='go test -run Rights ./internal/storage'`. Without these flags, `TestRightsWithoutPower` is skipped.
- **The list is in `restore_files` and `restore_reads`**, with the places in the order of each tape. `Collections.Chosen` returns the files of a selection page by page, so nothing has all of them in memory. Rows go when their files are done.
- **`FileVersion.Reads` decides from where a version is read.** The dry run and the page use `Collections.Selected`, which calls it too; both read the totals of folders, so they can say only "about". `App.DryRunJob` has all that the page shows about the tapes and the folder. It asks the drives and the disks, so it is a fragment of its own whose id and address come from the selection and the folder: a search that somebody types keeps it.
- **As of a snapshot, the catalog answers for each file.** `Collections.SnapshotAt` finds the snapshot for a time, and `Collections.SelectedAsOf` says exactly what comes back, what was left out, and from which tape. With `Selection.Snapshot`, `Chosen` and `FilesByID` return each file with the one version that it had then, and everything after that is the same job. `catalog.Tx.AsOf` finds that version by its content, because a file can be in a snapshot without a version of its own. Measured with `make test-scale`: about 1 s on a busy computer for the plan of 300,000 files with 40 snapshots.
- **A fault about the destination has `"field": "to"` in its details**, also one that is no mistake in the request, such as a full disk. The page shows it there with `render.FailField`.
- **To lead to a file or a folder from another page**, use `routes.RestorePath` with its path. It needs no number from the catalog.
- **A path in a field of a form** goes through `fieldPath` in `pages/files`, because a browser changes line breaks and bytes that are not UTF-8. `format.Path` is for showing one.
- **What only damaged tapes have is `Selected.Rest`**, and `FileVersion.InRest` for one file. `Amount` and `Tapes` never have it, so whoever asks what can come back, or what is safe, gets the same as for a lost tape. Only the plan and the job of a restore add the two, and only with `allow_damaged_tapes`. `FileVersion.ReadsDamaged` has the places of a damaged tape, and the job uses them after all others. A new condition of a tape that can still be read belongs there and nowhere else.
- **A restore changes no tape.** It mounts read-only, and the rig of its tests fails at anything else. `tape.ErrNeedsRepair` therefore never leads to a mount for writing.
- **Errors of the disk** go through `storage.WhyNot`. Only a reason that belongs to one file leaves this file out; with any other the job stops.
- **To test an interruption**, `Kind.reached` is called at each moment that matters.

### Check tapes

`internal/library/checking` is the job. `docs/product.md`, "Checking a tape", has the rules.

- **`tape_files.readable` is the only thing that says whether a place on a tape counts**, after a check too. `catalog.Tx.Checked` sets it, with the rows in `unreadable_files`, which only say which files these are. Do not ask that table whether something is safe.
- **`Tx.SetReadable` leaves out what a check could not read**, so a tape that is found again does not become better by that.
- **There is no time for each file.** `Tape.CheckedAt` holds for the whole tape.
- **`Tape.CheckFailedAt` is the only thing that says when the last check failed**: `checkFailed` in `internal/library/states.go` takes it from `tape_readings`, `unreadable_files` and the time of `Suspect`, so nothing else is stored. Pages and the API show it beside `CheckedAt`.
- **What a damaged tape still has is in `catalog.Reading`**, which `Library.Recovery` returns as `Damage`: everything up to the place in `tape_readings` that was once read back and is not in `unreadable_files`. `SumElsewhere` has this rule in SQL; whoever needs the files themselves uses the same one. It is nil if nobody knows.
- **A reading is void as soon as something happens to the tape.** `Tx.move` and `Tx.Suspect` call `catalog.Tx.ForgetReading`. Whoever adds another way in which a tape gets worse does that too.
- **`library.Tx.CheckFailed` and `CheckPassed` are the results for the tape.** The first one is called at the first file that cannot be read, so a cancelled check leaves the tape suspect. The last transaction of the job opens or closes the problem.
- **`library.Volume.GetsMore` says whether jobs add files to a volume.** Ask it instead of comparing the state with `VolumeOpen`: a suspect tape can be open, and gets nothing before its check, and neither does one that is `Leaving` for another generation.
- **`App.ChecksDue` has the tapes to check**, for Overview, the page Jobs and the API.
- **`library.Tape.Unlisted` says that the catalog may lack files of a tape**, from the table `recovery_tapes`. Ask it, and never whether the catalog has any files of the tape, before something says that everything is somewhere else or takes everything from a tape: `library.RefuseUnlisted` has the answer for a request, `internal/web/copy/unlisted.go` the words for a page, and `unlistedHelp` in `internal/web/pages/tapes` says what helps for each condition. A recovery writes the table, and `learning.go` in this package does when a tape turns out to be newer than the catalog. Only a check that has learned everything deletes the row (`Tx.SetUnlisted`).
- **`checking.Take` refuses such a tape** for every job but the check, because their plans were made without these files. A tape that is marked as damaged is taken as it is.
- **A check adds the files of a damaged tape too**, with `library.Tx.Learned`. A trigger refuses that for every tape that does not count and is not both damaged and in `recovery_tapes`. These places have `readable = 0`, as all others on such a tape, so nothing counts them; `SetTapeFileVerified` leaves them so.
- **What a check learns is `catalog.Described.Unseen`**: nobody has seen it on the NAS, so it counts as gone from there until a scan finds it.
- **The drive of the tests fails at anything but a read-only mount.**

### Copy tapes

`internal/collection/copying` is the job. `docs/product.md`, "Copying a tape", has the rules.

- **Reading the original is `checking.Take`**, with a taker that also keeps the files. So a copy and a check cannot come to different results about a tape.
- **`Kind.NotQueued` is the only place that says which copies are missing and why.** `archiving.Automatic` adds them after the write jobs, through its field `Also`, with `job.Spec.Still`. The schedule of the snapshots is there too.
- **A tape can become useless while the job rests**, because somebody marks it or another drive has the jobs. `relay.Base.Unusable` and `leave.go` decide that, for `Look`, `Resume` and each step.
- **A copy counts only when the tape is complete.** `library.HoldCopy` and the table `copy_holds` keep what a job leaves behind. Before the end, the sizes and hashes of both tapes are compared once more in the catalog (`Tx.SumToCheck`).
- **With two drives, `straight.go` takes the place of the folder.** It is the same check and the same pipeline, with a pipe between them. A file is complete on the copy only after the check has said that it is right. The checkpoint has the place on the original up to which everything is on the copy and in the catalog, not the one that was read. `Plan.Pair` says whether there are two drives for it, and `alone` goes over to the folder with what is left.
- **The staging folder** has one folder for each job, which `Kind.Cleanup` deletes. What belongs to no job is deleted once after a start, before the first copies are added. `relay.Needs` has the only formula for its room.
- **The drive of the tests fails at a mount of the original that is not read-only**, and `TestPowerCutAnywhere` cuts the power at every operation of the drive, as `TestPowerCutWithTwoDrives` does for both. Change their numbers of operations when the job does more.

### Rebuild tapes

`internal/collection/rebuilding` is the job. `docs/product.md`, "Rebuilding a volume", has the rules.

- **`missing_files` is the list of what the new tape still needs**, and what it lacks in the end. The checkpoint only says which sources were read. So nothing in the job has a list of files in memory, and a file that nobody has cannot be forgotten.
- **Everything gets into the staging folder through `relay.Folder`**, which compares the sha256 while it copies. Do not write there in another way.
- **The old tape is read by `checking.Take`**, and single files of it and of other tapes by `checking.Use`, which goes on after a file that cannot be read. A copy fails there instead.
- **What is added later is the same kind of job**, with `missing_only`. `Kind.Add` finds out from the catalog and the drives whether there is something to do, so nothing has to be remembered over a restart. A hold (`library.HoldCopy`) keeps it from coming back after somebody has cancelled it.
- **The old tape becomes replaced in the transaction that closes the new one**, in `relay.Work.Finalize`. `Kind.Whole` counts the files of both tapes before that.
- **`TestPowerCutAnywhere` and `TestPowerCutLater`** cut the power after every second operation of the drive, and `make test-scale` after every one. Change their numbers of operations when the job does more.
- **`unread.go` is for the pages before the job.** It finds the files for which the job would not ask for a tape (`lacks` says so afterwards, in the log). It must look at the same tapes as the job, so change both together. The search begins with `unreadable_files`, and is no part of `Plan`, which looks at every file.

### Move a collection to new tapes

`internal/collection/rebuilding/moving.go` is the job, and `moving_plan.go` what goes where. `docs/product.md`, "Moving a collection to new tapes", has the rules.

- **It is the rebuild once for each old tape**, and uses its lists, its sources and its steps. `relay.Joining` is what differs when several tapes become one. Do not write a third way to bring files from tape to tape.
- **The number of a version follows its age, not the order in which it comes.** `docs/tape-format.md` promises that the larger number was written for the newer version. Only the manifest says which one is the current one, because a file that is changed back is not written again. `relay/versions.go` asks the catalog how old each one is, and leaves numbers free for older ones that can still come: from an old tape of a later round, or from the list of what the tape lacks. A rebuild and `missing_only` use it too, and archiving leaves such numbers free as well (`skipLacking`). Whoever adds another way for files to come to a tape has to name them there.
- **A blank tape is formatted only when something can be written to it.** With one drive, a round that has found nothing ends before the step format, and `Spared` gives the new tape the lists of such rounds once it is formatted. With two drives, `probe` reads the old tape as a check until its first file is right; otherwise the round goes through the staging folder, as after the way straight.
- **A new tape is on `library.Standby`**: its condition is `ok`, and `moved_by` has the number of the job. Every query that counts what is on tape leaves such tapes out. A new query on `tape_files` or `tapes` has to do it too, and asks `Tape.InUse` only where the cartridge matters, as for labels and blank tapes.
- **Only `library.Tx.TakePlace` ends that state.** `Covered` has the tapes that it replaces. The recovery of the catalog does the same by itself for a tape that was complete.
- **`Mover.Replace` in `replacing.go` is the button**: everything it checks and changes is in one transaction. `leftByMove` says which files stay behind on damaged older copies, for the pages and for the button, which must not differ. What becomes of the old tapes is in `internal/library/older.go`, also for `/tapes/{id}/keep` and the recovery. `givingup.go` beside it has the rules for giving up an old tape: `Tx.Discard` is the only way, for the button "Nobody needs it" and for `/tapes/{id}/retire`. A new rule goes there, and `TestTheAPIAndTheButtonAgree` in `internal/api` gets a case. `part_of` of a tape means that it is an older copy: it counts, but every query for "the copy n of a volume" leaves it out.
- **`collection.Writable` refuses jobs for a collection with such tapes**, and `NotMoved` is the reason that the pages show.
- **`Mover.Moved` reads from the record of a job** what came from where. Keep old fields of the checkpoint readable, because the pages read those of jobs that are over.

### The first archive

`docs/product.md`, "The plan", has the rules. `internal/collection/first_archive.go` has the order, and `suggest` in it is the only place that guesses one. `App.FirstPlan` adds the hours.

- The order of the user is in `first_order`; without a row there, the order is the suggested one and follows the sizes. "Later" is the state of the collection. Triggers keep the two together, so it does not matter who adds a collection or changes its state.
- `FirstArchive.Version` is not a number in a column: it is made of who is in the plan, who is for later, and the order of the user.
- The tapes of each collection are kept until something changes on which they depend (`firstKey`), because Overview asks with every update. Whoever makes the plan depend on something new adds it there. `make test-scale` measures both: 0.9 s for the first plan of a million items, and under a millisecond afterwards.
- The same holds for what is not queued and for the tapes that it takes (`duePlans`, `dueKey`). While a scan runs, a plan that took long is kept for a while (`planned.recent`), because the numbers change with every file then.

### Overview

`App.Overview` asks the domains and has no formula of its own, except `BlankTapes.advise` for what to buy. Every open tab loads it once in a second while a job runs. The page loads it once for all its fragments, see `once` in `internal/web/pages/overview`. So nothing in it may read a table that grows with the files, unless the answer is kept until something changes. `make test-scale` fails if it does: with a million items it takes some milliseconds, also while a job writes and while a scan runs.

### Scans

`server.Run` creates one `scan.Scanner`, and `app` has `Scan`, `StartScan` and `CancelScan`.

- **What follows a scan** subscribes to `events.ScanDone`. `scan_id` of a file is the scan that found its last change, so `files.scan_id = scans.id` finds what is new, changed, back or gone. Files of which only the hash was filled in later do not count.
- **What changed** is `Collections.Changes` and `Collections.ChangedFiles`. `docs/product.md`, "What changed", says what counts: what no tape has, and what moved or went since a tape of the collection was written. Every file that is gone is in `files_gone`, an index by scan, and triggers keep `gone_totals`. So both the sums and the pages are quick, however many files there are. A job that writes files of the NAS must call `library.Tx.Written`, or the count begins too early.
- **Folders outside of collections** have no files in the catalog. `catalog.FolderStats` has their totals by age, size and extension, down to the third level. A home can have tens of thousands of such folders: never ask the catalog about each of them or compare each with all others, and take `Tx.FolderSums` where the totals are enough. `TestManyFolders` in `test/scale` measures the pages. Suggestions are made from that, anew for every request: `internal/collection/guess.go` has the rules and `suggestions.go` what follows. A new rule needs a `Reason`, its place in `rules`, cases in `TestRules`, a text in `internal/web/copy/suggestions.go`, a value in `openapi.yaml` and a line in `docs/product.md`.
- **A folder after a recovery** can have lost most of its files because the NAS is not complete. `region.lacksMost` makes a question of that, with the reason `mostly_gone`; see "Recover the catalog".
- **The hash of a new file** can be missing for a while (`File.SHA256` is nil), and on a cloud mount for good. Whoever reads the file anyway records its hash: `RecordWritten` does.
- **A folder without any file** is judged in `internal/scan/emptied.go`, and only there. `catalog.Unsaved` says what no tape has, also of items that are kept for later, because they would be lost as well.
- **Whatever a scan finds out about a place belongs into its `tally`**, or `run.reset` in `internal/scan/again.go` has to remove it. Otherwise it counts twice when a share answers only at the second try.
- **The disk belongs to jobs.** The scanner asks `App.JobWithFiles` every two seconds, so a job need not tell it anything.
- **Never record what a long walk has found without `Batch.Belongs`.** The user can change the folders of a collection meanwhile. It also gives new files their items.

### Previews

`server.Run` creates one `preview.Service`. `preview.Tools` runs the programs for one file, and the service decides for which. `docs/product.md`, "Photos and previews", has the rules.

- **The files are of unknown origin.** `start` in `internal/preview/run.go` is the only place that starts a program: with a timeout, a process group that is killed as a whole, a limit for the output, and an environment of its own. On Linux, `prlimit` also limits the memory to 2 GiB and forbids writing files, and the programs have the lowest priority for processor and disk.
- **A program gets the opened file, never a name that it could interpret.** `vipsthumbnail` reads standard input and `ffmpeg` a file descriptor, with a list of allowed formats, so that a playlist cannot name another file. Only `exiftool` gets a path, always an absolute one.
- **`exiftool` stays open.** In a container with one processor, a file takes 3 ms that way, and 73 ms with a process of its own; `vipsthumbnail` takes 67 ms and `ffmpeg` 88 ms. After any trouble, and after 1,000 files, there is a new process. A file that ends the process is tried once more in a fresh one, so it costs only itself.
- **`preview.Slots` limits all programs that make pictures together**, those of photos and of entries. `cmd/tapeshelf` makes one for the whole process, with `preview.AtOnce`. `ExifTool` takes none, because it stays open and needs little.
- **Use only options that Debian 13 has.** Homebrew has newer versions. `--output-profile` of vips is an example that fails there.
- **The disk belongs to others.** The service asks `App.OtherJobWithFiles`, `Scanner.Quiet` and `Folders.Measuring` every two seconds, like the scanner.
- **A write job waits for the previews of its collection** before it mounts the tape: `waitForPreviews` in `internal/collection/archiving` calls `Service.Hurry` and looks at `Service.Left`. Meanwhile that job does not count as one that needs the disk. It must never wait for what cannot come, nor longer than `previewsTake`. The photos of its volume come first: `Catalog.OfVolume` finds them by the tape and by the list of the job, which `planForPreviews` brings up to date before that. Each wait is a `hurry` of its own, so the work is planned anew for each volume.
- **The newest photos come first** in each collection: `planCollection` sorts what is missing by the day in the table `photos`, which is also that of the page. The queries still go folder by folder and get the days by the ids of the files, so this needs no index of its own. With 500,000 files to make on a busy Apple M-series computer, a plan takes 3.4 s, of which the days and the order are 1.1 s, and keeps 41 MB. It takes 0.6 s more while a job waits for that collection.
- **The disk belongs to the catalog** here too: `work.room` in `service.go` looks at the free room before the work and after each batch, with `store.Spare`, which is also the limit of the pictures of entries. `Status.NoRoom` is for the page Photos.
- **A failure that can pass** (`canPass` in `run.go`: a signal, or a program that was too slow) is noted only at the third try, `maxTries`. The tries before are in the memory of the `Service`, one for each call of `catchUp`.
- **If previews or details are made in another way, raise `preview.Version`.** Then everything is made again.
- **What may go is decided in `keep.go` and nowhere else.** A preview goes only if `on_tapes` has it as good, on a tape that counts and that nobody doubts. The archiving job writes that after it has read its zip files back (`Folder.CheckNew`), the job in `internal/preview/loading` for each zip file that it has read as a whole, and the check of a tape for all of them (`Folder.CheckAll`). Whoever reads or writes previews on a tape in another way calls `Service.OnTape` and `Service.Damaged` too.
- **What only a tape has is not missing.** `Service.missing` leaves it out, so the service does not make it again and no job waits for it. Pages and API get `on_tape` from `Service.Known`.
- **Nothing is deleted while somebody else needs the disk.** `tidy` asks `mayGoOn` before every page, and goes on later.
- `GET /api/v1/catalog` has the progress, and `events.PreviewsProgress` says when it changes. Demo mode runs without this service, and `test/e2e` too, unless the scenario has a `maker`: `Options.Previews` is nil.
- `Service.Known` and `Service.Picture` are what the pages and the API ask. The tag of a picture is another one for another picture, so a browser can keep it for ever.
- Tests call `previewtest.Need(t)` before they use the real programs, so a missing one fails with a sentence that says how to install it. `previewtest.Script` writes a program that crashes, hangs or prints garbage.

### Lists and search

`collection/files.go` has what the API and the pages call; `catalog/list.go` and `catalog/search.go` do the work.

- **A request reads only a part.** A list with a filter reads at most 5,000 files, and a search compares at most 3,840. Then the page ends, full or not, and its cursor says how far it got. `paging.Filler` makes such pages. So never take a short page for the last one.
- **What is selected for a restore** is added up by `Collections.Selected`: which tape each part comes from, and what overlaps. The pages only show it. The job asks `FileVersion.Reads`, which `Selected` uses too; see "Restore files".
- **Which folders match.** The totals say whether something in a folder waits or is kept for later (`Filter.count`). Nothing stored says whether something is only on tape or deleted, so the list looks into the folders with `gone_files` until it finds a file.
- **The index does not know files, only blocks of 64 files** with numbers that follow each other: `files.id` 1 to 64 is block 1. The FTS5 table `search` has one row for a block, with each piece of three letters of the paths in it once. A search asks for the blocks with all pieces of all words, and then compares the paths in these blocks. So the index can name a block for nothing, but it must never miss one.
- **What is not in the index yet is compared without it.** `search_progress` has the first block that is missing. `RecordScan` adds the blocks that are complete, and `Catalog.IndexFiles` the rest when the server starts, after an update from a version without the index. So a search is always right, only slower.
- **`fold`** decides what is the same letter. If you change it or the pieces, add a migration that empties the index with `INSERT INTO search (search) VALUES ('delete-all')` and sets `next_block` to 1. Without the first step, making it again holds up other writers for seconds. The same migration has to empty the index of the summaries, with the two statements of `storetest.WithoutSummaryIndex` in their order. The server makes both again after it has started. Change the table in `summaryview.js` too.
- **Why blocks.** The catalog is in every backup and on every tape, so bytes matter more than the last millisecond. Measured with a million files each:

  | Index | Bytes for each file | Finds |
  | --- | --- | --- |
  | the names of the files, one row for each | 17 to 19 | no folders, so no "photos 2019 dsc" |
  | the same with positions, the default of FTS5 | 60 | the same |
  | only different names | at least 25 for the index from a name to its files | no folders either |
  | only names of folders | under 1 | no files |
  | blocks of 64 files, the whole path | 6 to 9.6 | everything |

  Blocks of 256 would take 2.3 to 5.6 bytes, but a search would compare four times as many files for the same result.
- Measured on an Apple M-series computer with five million files (`make test-scale`, `docs/performance.md`): a search takes 15 ms at most for a page, and the usual ones less than 5 ms; a page of a folder or of a tape 5 ms. The index has 5.9 of the 322 bytes for each file. It adds 5 seconds to the 19 that recording a million new files takes, and an older catalog gets it in 16 seconds, while other writers wait for 0.1 s at most.

### Photos by month

`catalog/photolist.go` lists and counts the photos of a collection, `collection/photos.go` and `app/photos.go` add the tapes and the previews, and `docs/product.md`, "The page Photos", has the rules.

- **The table `photos` has what the page shows, and cannot drift.** Triggers note each file that may look different in `photo_changes`, and `store.WriteTx` runs `addPhotos` (`internal/store/photos.go`) for these files before it commits. The rules are only there, because they need the kind of a file and the local time, which SQL does not have. `TestPhotosNeverDrift` compares the result with one that is made from all files.
- **Never write to these tables yourself.** If something else begins to matter for the page, add a trigger that notes the files. `TestWhichPhotosAreShown` has a line for each rule.
- **A new migration can note files too.** `store.Open` runs an empty `WriteTx` after the migrations, so that an older catalog gets its photos at the first start.
- **The month is never computed again.** It comes from `taken`, which is what a clock showed there. Only the time of a file is converted, once, to the time zone of the container. After `TZ` has changed, a photo without a date keeps its month until something about it changes.
- **`photo_months.version` is another one after each change of a month and tape.** The cursor of a month has the versions, so the next page after a change is a conflict, and never a list with a photo twice. The grid asks again for the months whose version is another one.
- **A filter by text reads a part per request**, like the search: the blocks of the index with all words, at most 400, and then only these files. So the months come in several pages, and the client adds them up.
- **Many photos are never a list of photos.** `collection.SelectedPhotos` is a range of months on a tape with the few that stay out, and goes as it is from the grid through the address and `restoring.Request` to the job. The address also has many single photos in one field. `pages/files/photos.go` says how both are written; `photogrid.js` writes the same, and `TestPicked` and `TestPickedPhotos` have the same examples.
- **What is loaded from which tape** says `PhotoMonth.PreviewsTape`, and nobody else decides it. `previewSources` in `app/photos.go` has the order.
- **To test with a large library**, `storetest.FillPhotos` and `FillPreviews` make 50,000 photos with previews in one transaction. It still takes some seconds with the race detector, so `TestManyPhotos` in `test/browser` has one library for all of its parts.
- Measured with 500,000 photos on an Apple M-series computer (`make test-scale`), while the computer was busy with other things: all months take 36 ms, or 18 ms on a quieter one. A page of 1,000 photos takes 25 ms on average and 77 ms at most, and a part of the months with a text 53 ms at most. Writing files into collections of other kinds is not measurably slower for the triggers. After an update from a version without these tables, and when a collection becomes one of photos, 100,000 photos take about 2 seconds in one transaction.

### Summaries

`docs/exporters.md` is the contract with exporters, and `docs/product.md`, "Summaries", has the rules. `internal/summary` speaks with an exporter, `internal/collection/describing` decides when one is asked and what its answer changes, and `catalog/summaries.go` stores it.

```go
result, err := summaries.ForWrite(ctx, "retro-games", job, asking) // waits for the answer; result.Failure says why there is none
state, err := summaries.Update(ctx, "retro-games")                 // returns at once; events.SummaryUpdated at the end
summaries.Settle(ctx, "retro-games")                               // after the block exporter of a collection has changed, or the collection is gone
```

- **An exporter is never a reason for an error.** `ForWrite` returns an error only if the job has to stop anyway. Everything else is a sentence for the user in `Result`, and the step ends with a warning.
- **Read entries from `current_summaries`**, or with `Tx` in `catalog/summaries.go`. The table also has rows that do not count: those of a run that is being stored, or was interrupted.
- **A run is stored beside the old one and counts at once.** `SummaryRun.Add` and `Keep` work in transactions of 200 entries, `Finish` changes one number, and `DropSummaryRuns` deletes the old entries in small steps. So nobody waits, and a crash leaves either the old entries or the new ones. `Run` tidies up at the start.
- **The pictures and the view** are in `/data/summaries/<collection>/<run>/`, with the same number as in `summaries.run`. `pictures/` has files with the SHA-256 of their content as the name, as the exporter sent them, until the small ones are made. The folder is complete before `Finish`.
- **The small pictures** are made after a run by `describing/pictures.go`, with `preview.Tools.EntryPicture`, and are in `previews.db` under the collection and the SHA-256 of what the exporter sent. `preview.Entries` hands them out: `JPEG` for an entry by its `PictureHash`, `Have` for a page of entries, and `List` for all of a collection, in parts and always in the same order. Nothing else may show or write a picture of an exporter. The rules:
  - What is left to do is what lies in `pictures/`. A file goes when `previews.db` has an answer for it, which is a small picture or the reason why there is none, and `Sync` has made sure of that. So a crash at any moment loses nothing, and after a start the work goes on.
  - A picture that has an answer is not made again, although the next bundle has it again. A kept entry needs no file: its picture stays as long as any entry names it, and `takeOver` only matters for one that was not made yet.
  - What no entry names any more is deleted after the next run, also that of a deleted collection.
  - A failure has three chances for each `preview.Version`, each with another answer of the exporter. It costs only that picture.
  - After `preview.Version` was raised, the old pictures stay until the exporter sends them again. Kept entries keep the old ones.
  - If `previews.db` was lost, or a file was damaged by a power cut, the picture is `missing` until the next answer.
- **Nobody waits for the pictures.** `makeSome` makes a hundred at most, `Pictures.AtOnce` of them at the same time, and stores them together. Then it is the turn of the collection with the fewest left. It does not wait for a quiet disk, because it reads nothing from the NAS, but while `Pictures.Busy` says that a job does, it makes one at a time: a tape that is being written needs the processor more, and it should still get the pictures of the summary that its own job has asked for. It holds the lock of a collection only for moments, and gives up at once if a run has it.
- **What the page shows first is made first.** `look` puts what lies in the folder into the order of `View.place`, by `summary.TitleOrder`. It keeps the titles only of what lies there.
- **Each picture has a program of its own**, so a damaged one costs only itself, and none can get the name of another. Several for one start would be two to three times as fast again, but a program that crashes would take the others with it, and its output would have to be told apart in files or pipes with names. Nearly all the time of a small picture is the start of the program, so `withoutModules` in `preview/entries.go` matters: without it, that takes about a third longer.
- **The frame loads a file with pictures again** while one in sight is missing in it: after 5 seconds, and each time after twice as long, up to 5 minutes. A picture that cannot be made looks the same to it.
- **`usable` in `preview/entries.go` looks at a picture before any program gets it**: the type by its first bytes, the size, and the pixels that its header claims. It must refuse whatever it does not understand.
- **An entry refers to a row of `files` or `dirs`** and goes with it. `entryOnTape` decides what stays although the exporter does not name it any more.
- **The disk belongs to the catalog.** `disk` in `describing/run.go` looks at the free room after every 16 MB, and before the entries go into the catalog. `docs/install.md` has the number.
- **The view of a summary** is a page with the contract of `docs/exporters.md`, "A view". `static.SummaryView` has that of tapeshelf, and an exporter can bring another one. `pages/summaries` shows either in the same frame, and tapes get the same files.
  - `summary.WriteViewData` and `WriteViewPictures` write `data.js` and the files with pictures, for the frame and for a tape, one entry after the other. `describing.View` gives them the entries of one run, 500 in each transaction, with `catalog.ViewedEntries`.
  - **Every address of the frame has the key of the view**: the run and a code that nobody can guess. It changes when the data does, and for one tape also when the tape gets more entries, so an open page never mixes the files of two runs: the old address answers 404, and the fragment around the frame has the new one. Whoever changes what `data.js` says between two runs has to put that into the key in `View`, or open pages keep the old data.
  - **Any file of a view can be refused while the next one still loads**, because each request compares the key anew: the script of the view gets 404 and `data.js`, a moment before, all its entries. The browser runs `data.js` all the same. So `index.html` itself has a `tapeshelfSummary` and says what is missing; `summaryview.js` only takes its place.
  - **The key is all that protects these addresses.** A browser sends no cookie with the requests of a page in a sandbox, not even to the server that the page came from. So the route has `access.None`. Never put the key into a log, a message or the API.
  - **`script-src 'self'` works in a sandbox** although the page has no origin: the browser compares the address. `fetch` does not, and needs `connect-src`, which nothing gives it.
  - **A policy cannot keep a page from leaving.** The sandbox stops it from leading the page around it elsewhere, but the frame itself may go to any address, with what it knows in it. Only `frame-src 'self'` of the page around it stops that. So that page needs its policy as much as the frame.
  - **No policy stops WebRTC**, which can send a few bytes to any address without a click. Chrome has no `webrtc` directive, and a script that takes the functions away can be avoided with another frame. `docs/exporters.md` tells people.
  - `app.js` believes a message only if it comes from the window of the frame, and then only the path in it. The server looks for that path in the catalog. It asks at most once in 250 ms, whatever a view sends, and a message without a click or a key before it adds nothing to the history and opens nothing over the page.
  - **The panel of an entry** is `pages/summaries/panel.go`, and `App.SummaryEntry` has all of it, also for the API. It is beside the frame and not in the same fragment, because nothing may load the frame again. `app.js` opens and closes it: the element is a `<dialog>`, which is modal only where it covers the page, so `hx-morph-skip` keeps htmx away from it. `restoring.Kind.Reads` says which tape a restore asks for, with the code that plans one.
  - **What is selected there** is `files.Picks`: the fields and limits of Find and restore, for another page that collects a selection. The hidden fields of the box are the only copy. `app.js` sends them with each question, with what somebody has done since the last answer, and takes the answer into the address. So no tick is lost if a question takes the place of another one, or if the panel closes.
  - `data.js` has `"panel":true` only in tapeshelf. `OnTape` never sets it.
  - `test/browser/summaryframe_test.go` has a view that tries everything. Add what a browser learns. `chromedp` allows windows without a click, so `chromium.Start` takes that back.
- **`summaryview.js` goes on tapes for decades.** Nothing but plain JavaScript that a browser of 2020 knows, no other file, every text with `textContent`, and it must work from `file://`. It has a copy of the table in `catalog/fold.go`, and a test compares the two. Only the entries in sight are elements; every row has the same height for that, so a text that does not fit is cut off and is whole in the opened entry.
  - **Versions are stacked only there.** `Entry.Group` and `Entry.Edition` go through the catalog and onto the tapes as they are. `find` decides what a stack shows, so the rules are the same in the frame and on a tape. The server only counts: `Summary.Things`, and `Summary.Called` for the words of a count that cannot say how many things it is.
  - It has to stay fast with 26,000 entries, so `find` makes no new object for a stack that fits as a whole, and nothing is sorted by title after the start.
- **The search in all summaries** is `catalog/summarysearch.go`, with the words, `fold` and the pieces of the search for paths. `SearchSummaries` gives the entries to the API, and `FindThings` the first things of one collection to the strip on Find and restore. The rules:
  - **It finds what the view finds.** `searchedText` and `textOf` in `summaryview.js` take the same parts of an entry, and a link from the strip opens the view with the same words. `TestTheViewFindsWhatTheCatalogFinds` in `test/browser` asks both for awkward texts; give it an example of whatever you add.
  - **An entry has its own row in the index**, because only few of them are on a page, and they are compared one by one. It names its row in `search_id`. A run that says the same as the one before uses the old row, so the index is only written for what has changed. The last entry with a row takes it along; triggers see to it.
  - **Deleting is done in small steps, and so is tidying up.** The index has `deletemerge` 0, because otherwise one of many deletions writes the whole index again while everybody waits. `DropSummaryRuns` calls `mergeTexts` if much was deleted.
  - **Entries without a row are from before the index.** `IndexSummaries` gives them one after the start, in the background. Until then a search reads entries one by one, at most 1,500 for one answer, and `Partly` says so.
  - **What very many entries have is not looked up to the end.** If the index names more than 1,000, `FindThings` reads some thousand of them, by number and by title. So for a frequent word on a tape that has few entries, or in one folder, something can be missing in the strip. The view and `SearchSummaries` find all of it.
  - **Nothing of it is in a file search**, and a scan does not touch it.
- **The strip is a part of the form.** `pages/files/strip.go` gives its checkboxes the names and values of the list, and `restoreData.above` takes the box away from a row that has one in the strip. So nothing else on the page, in the plan or in the job knows about summaries.
- **What an exporter says is foreign text**, also in error messages and in the names of files. `internal/summary` limits its length and its characters; templ escapes it.
- **`catalog.SummaryEntriesOnTape` says which entries a tape has**, in parts and sorted by path. Nothing else may decide that: the rule is `Tx.tapesOf`, and the page for one tape in tapeshelf, its link and the tape itself all come from it. `catalog.TapeSummary` says what summary a tape got when it was written last, or that it has none; `ontape.Writer` stores it. Looking through 50,000 entries of which a tape has none takes 0.7 seconds, and a write does that three times.
- **Whether a tape has an entry is asked often, so it must not cost that.** Call `describing.HasEntry` for a link, and `describing.TapesWithEntries` for a menu. `catalog.HasSummaryEntry` looks at the entries near the first 1,000 files of a tape, and asks the rule about what it has found; its "no" only means that somebody has to count. `CountSummaryEntries` counts all tapes at once, and `describing` keeps the numbers as long as `catalog.SummaryState` is the same. If that changes all the time, as while a job writes, a link may use numbers that are a little older, so that no page counts again and again. Whatever else can change which entries a tape has must change `SummaryState` too.
- **The view of one tape** has the tape and the number of its entries in the key, under the same code, so a key never opens the data of another tape. `View.entries` and `View.names` are the same for the frame and in `OnTape`.
- With 50,000 entries, a million files and nine tapes, on a computer that was busy with other things: the link takes 1.1 ms, `SummaryState` 0.05 ms, the numbers of all tapes 1.8 seconds, and the entries of one tape 1.6 seconds.
- The copy of the catalog on a tape has all entries. `plan.Input.SummaryBytes` keeps room for them: `Tx.SummaryTexts` counts the bytes of the texts twice, for the entries and for their index, and 200 for each entry. `planInput` adds what the tapes of the collection itself get, once for each description, and the pictures once in `SummaryPictures`. Before the plan nobody knows which entries go on which tape, so it counts all.
- In tests, `summarytest.Start(t)` is an exporter whose connections are in memory, so it works in a `synctest` bubble: give its `Dial` to the service. `Hangs`, `Sends` and `Answer` make it fail. With `URL` it has a port.
- Measured with `make test-scale` on an Apple M-series computer that was busy with other things: replacing 50,000 entries with descriptions of 1,000 bytes, in a catalog of a million files, takes 11 seconds with the matching for the first answer and 30 for another one, in which every text is new and made of random digits, and another writer waits for 0.4 seconds at most. The compressed copy of the catalog on a tape grows by 49 MB for them, 22 of which are the index, and the planning counts 115 MB for each of the two descriptions that it keeps room for.
- The search, measured in the same way with 50,000 entries of about 600 letters in the same catalog: a page for the API takes 2 to 25 ms, and the first six things with their number 3 to 38 ms, once 90 ms for two letters that nearly every entry has, on a tape that has none. The index takes 430 of the 1,310 bytes for each entry, and `TestBytesPerSummary` fails above 500. An answer that says the same as the one before is stored in 1.9 seconds and one in which everything is new in 5.9, and deleting the old entries takes 5 more; another writer waits for 0.08 seconds at most. An older catalog opens as fast as before, in 2 ms, and gets its index in the background in 5 seconds, while other writers wait for 0.2 seconds at most.

### Size

Width matters: five million files make 1.5 GB at 300 bytes each. `TestBytesPerFile` prints what every table and index takes, and fails above 320 bytes. Before you add a column or an index to `files`, `contents` or `pack_members`, look for a place with fewer rows. An index needs a query that uses it.

After you add or change a query in `queries/catalog.sql`, `changes.sql`, `files.sql`, `photos.sql`, `search.sql`, `summaries.sql` or `summary_search.sql`, add the index that it must use to `TestCatalogQueryPlans` in `internal/store`. The test fails for a query without a line, for a scan of a large table, and for a sort. SQLite may start a join from the wrong table, because it has no statistics; `CROSS JOIN` fixes the order.

`EXPLAIN` shows a plan, not a speed. `catalogtest.Fill` and `FillHousehold` make a catalog of any size to measure. `TestCatalogOfFiveMillionFiles` in `test/scale` measures a household with five million files: the thresholds and the results are in `docs/performance.md`.

### Backups of the catalog

`internal/catalog/backup` makes one backup at a time, in the background and without a job, because jobs belong to drives.

| Call | Use |
| --- | --- |
| `backups.StartAfterTape()` | at the end of every job that has finished a tape, after its last commit. It returns at once and never fails |
| `backups.Export(ctx, w)` | writes the same compressed copy to `w`, for `/_tapeshelf/catalog.db.zst`, without what `notOnTapes` in `internal/store/copy.go` removes |
| `backups.Download(ctx, name)` | opens a backup that `Status` lists, and nothing else in the folder. `attachment.Serve` sends it, for the page and the API |
| `backup.Unpack(ctx, w, r)` | reads one back. Write it to `catalog.db` in an empty directory, and `store.Open` opens it and adds missing migrations |

- Other people keep tapes. So before you store an address, a command or anything else that is nobody's business, decide whether it belongs into `notOnTapes`. A secret never goes into the database at all.
- A copy has no API tokens and no answers to requests. It has the jobs as they were: the job that wrote the tape is still running in the copy on that tape.
- For some minutes, a copy needs as much room in the data directory as the catalog. Writers do not wait for it, but the log grows meanwhile.
- A rule that deletes a file in the backup folder needs a case in `TestDeletesOnlyItsOwn`.
- Measured on an Apple M-series computer with 300,000 files, 85 MB: the copy takes 0.7 s and compressing it to 43 MB 0.3 s. While the copy was made, a write transaction took 0.3 ms in the middle and 19 ms at most, against 7 ms without a copy. With five million files, 1.6 GB, the copy for a tape takes 7.8 s and has 773 MB, and another writer waited for 5 ms at most (`docs/performance.md`).

### Recover the catalog

`docs/product.md`, "Recovering the catalog", has the rules, and the package comment of `internal/recovery` the steps.

- **The database is replaced while nothing uses it.** `server.Run` runs everything in rounds. `recovery.Settle` is at the beginning of each, before the settings, the drives and the jobs, and calls `store.Replace`. `recovery.Config.Again` asks for the next round. The listener stays open meanwhile. So a part of the application may keep what it has read from the database in memory: it is made anew.
- **A new table** belongs into the recovered catalog unless `internal/store/copy.go` says otherwise. If rows of it belong to the instance and not to the library, such as the tokens, `settle.go` carries them over. `TestRecoverInAnyOrder` compares every table, and its `exceptions` need a reason.
- **The NAS may not be there after a recovery.** `settle.go` marks every folder of a collection as unseen (`catalog.Source.Unseen`), and the scanner takes that away when it has found at least half of its files or the user has said that they were deleted. Whoever concludes something from a file that is missing, or lets something begin by itself that reads the NAS, asks that first. `region.lacksMost`, `Collections.NotQueued` and `restoring.unusable` do.
- **In the copy on a tape, its own job is still at work**, because a tape is described in the step `finalize`, after everything was read back. `job.EndAll` ends the jobs of a recovered catalog, and asks the kind through `job.Finisher` whether that one had anything left to do. A new kind that describes tapes implements it, or its jobs look cancelled after a recovery. It says yes only if that is certain from the checkpoint. A move never does, because `replacing.go` relies on a move that is done.
- **`Recovery.Run` begins the scan**, once for each recovered catalog. `prepared.Scan` is the last scan of the copy, so a newer one is the comparison. The end is `App.CompleteSetup`, which asks `Recovery.MayEnd`. `TestRecoverAMillionFiles` (`make test-scale`) prints how long everything takes and how much room it needs.
- **What no tape has** (`notOnTapes` in `internal/store/copy.go`) is in `App.SetAgain`, so that the page Recovery can name it. A new entry there needs a line on the page too. `store.OpenCopy` carries out the same statements on what it reads, because a tape can have it all the same.
- **The sign-in is that of the instance.** `ownSignIn` in `settle.go` replaces the settings `access.*` of every catalog from a tape, before `settings.Open` looks at them. A new setting that decides who may enter begins with `access.` too.
- **The library takes the tapes in any order**, and the same tapes always give the same library. `internal/library/recovered.go` decides what each one is, from what the tapes and their files say, and never from what the catalog had first. A tape gives way only to one that has all of its files (`hasAll`), so a test needs tapes with real files. Whoever changes a rule there adds the set of tapes to `TestTheOrderOfRecoveredTapes`, which reads each set in every order. The replacement in a running library is something else, because there a user has decided: that is `settle` in `older.go`. A tape in `recovery_tapes` can have files that the catalog does not know, so it never gives way: whoever adds a tape writes that row before `CloseDescribed`, in the same transaction. One thing is refused with `ErrNotOurs`: a second tape of a move that was not done, for the same volume and copy.
- **What is wrong with one tape must not stop the recovery.** Whoever adds a step to `complete` in `settle.go` or to `add.go` lets it work for every condition of a tape, and returns only errors of the database, the disk and the context (`store.Failed`). Anything else goes to the log and to `recovery_tapes`. An error there comes back at every start, and somebody has no catalog until then.
- **Whether a tape is of the same library** is decided only in `internal/recovery/library.go`, which explains what counts as evidence. `catalog_backup.owner` is the name of the library, and `library_names` has the names that it had before. Never compare only the owner: a library that came back from lists of files has a new one.
- **What a tape says is foreign input.** `ontape.Folder.Keep` keeps the list of files and `tape.json`, with limits and only what it could parse. Only `store.OpenCopy` opens such a database: it checks it, refuses one of a newer version, and adds missing migrations. `catalog.RecordDescribed` and `library.Tx.Describe` refuse what contradicts the catalog.
- **Whoever adds a file to the description of a tape** decides whether the recovery needs it for a tape without a usable copy of the catalog, and adds it to `Keep` then. The list `snapshots` in `tape.json` and the column `snapshots` of the manifest are kept, but `add.go` does not read them, and the summaries are not kept: without a copy, neither snapshots nor the answers of the user's program come back. Of `chain` in `tape.json`, it reads the tapes before this one (`library.Described.Before`), so that the tape joins their chain.
- **A list that is whole can still be old.** `unlisted.go` compares it with the files on the tape (`ontape.Folder.Unlisted`), because a tape that ended early keeps the description from before the job. What neither the list nor the catalog has puts the tape into `recovery_tapes`. Never conclude from a list without an error that it has everything.

Something else that runs every day, such as the scan of the NAS, uses `schedule.Daily` and `schedule.Wait` in the same way. See the package comment.

## Errors

An error is one of two kinds:

- **The user or a script can act on it:** return a `*fault.Error`. Its message is a complete sentence that both the API and the user interface show. Domain packages make them, because they know the reason:

  ```go
  fault.New(fault.Conflict, "Job %d is running. Cancel it first.", id)
  fault.Invalid("copies", "must be 1, 2 or 3.") // names the field
  ```

- **Anything else:** return it as it is, with context (`fmt.Errorf("read settings: %w", err)`). The user sees only that something went wrong, and the log has the error with the request id.

Rules:

- A method of `app` that returns a fault has changed nothing. Clients rely on that when they repeat a request.
- Message and details go to the client. Never put a secret, a path outside `/storage` or the text of another error into them. Put the error behind a fault into its field `Cause`, which only the log gets.
- `sql.ErrNoRows` is not translated anywhere else. The domain turns it into `fault.NotFound`.
- The errors of `config` and `tape` are translated in `internal/app/errors.go`. Add a line there only for a package that has a reason not to use `fault`.
- A new code is a constant with a status in `internal/fault/fault.go`, a value in `openapi.yaml` and a row in the table of `docs/api.md`; tests find what is missing. Look for an existing code first.

### Detect a stale change

A resource that can be edited has a `version` column that starts at 1. The check and the change are in the same `WriteTx`, so nothing comes between them:

```go
err := s.store.WriteTx(ctx, func(q *gen.Queries) error {
	row, err := q.GetCollection(ctx, id) // sql.ErrNoRows becomes fault.NotFound
	// …
	if err := fault.CheckVersion(row.Version, change.Version); err != nil {
		return err
	}
	// … write the new values and row.Version + 1
})
```

## API

`docs/api.md` describes the API, and `internal/api/openapi.yaml` is the contract. Its tests are the guardrail: they compare the routes, the contract and real answers, the Go blocks of `docs/api.md` with the schemas, its table of error codes with `internal/fault`, and its list of the steps of each kind of job with the jobs that the scenarios in `test/e2e` run.

`docs/api.md` is for people who write scripts, so it says nothing about our code, our tests or the mockups. Write every path in its tables with its method, because a test compares them with the routes. A new name in its Go blocks becomes JSON by the rule at the start of "Resource model"; if it does not, say so in a comment. A part of `docs/product.md` that it names is a link to the heading.

### The frozen contract

A script that works with v1 must go on working; `docs/api.md`, "Versioning and v1 boundaries", is the promise. `internal/api/testdata/v1.txt` has everything that a script can rely on, one fact in each line: endpoints, scopes, statuses, parameters, fields, types, values, events and error codes. A line that ends with ` !` is something that a script has to put up with, such as a field that can be `null` or that a request needs. `TestNothingFrozenChanges` compares the file with `openapi.yaml`:

- **Something is new, and breaks nothing:** run `make contract-update` and commit the file. From then on it is frozen too, so look at each new name in the diff once more.
- **Something breaks scripts:** a line is gone, or something that was there has a new line with ` !`. The command refuses that. Find a way that only adds, such as a new field next to the old one.
- **It must break all the same.** That is the owner's decision. Then change the lines that the test shows in the file by hand, and say in the commit message what a script has to do. After the first release it needs `/api/v2`.

If two branches have changed the file, merge the two versions so that it has the lines of both, and run `make contract-update`. The file knows names and types only. That a field keeps its meaning and its unit is for the review.

### Add an endpoint

`internal/api/example_test.go` has one of every kind: a list in pages, create, change, delete, a long action with a dry run, and a secret. Copy from there.

1. **The method of `app`.** It takes plain arguments or a small struct, and returns a domain struct or an error. The button calls the same method.
2. **The contract:** an entry in `openapi.yaml`, with the schema of a new resource under `components`. List every field as `required`, unless `docs/api.md` says that it can be missing. Afterwards run `make contract-update`.
3. **The handler,** in `internal/api/<area>.go`, next to the struct with the JSON names and the function that fills it from the domain struct:

   ```go
   func (a *API) changeCollection(r *http.Request) (*response, error) {
   	var body struct {
   		Version int64   `json:"version"`
   		Name    *string `json:"name"` // nil: stays as it is
   	}
   	if err := readBody(r, &body); err != nil {
   		return nil, err
   	}
   	c, err := a.app.ChangeCollection(r.Context(), r.PathValue("id"), collection.Change(body))
   	if err != nil {
   		return nil, err
   	}
   	return ok(toCollection(c))
   }
   ```

   If the resource has events, add them to `resource` in `events.go`, which then sends them to scripts, and to the test next to it.

4. **The route,** a line in `internal/api/routes.go` with the scope from the tables in `docs/api.md`: `{on: "PATCH /api/v1/collections/{id}", scope: access.Manage, do: a.changeCollection}`. `openapi.yaml` has it as `security: [{ token: [manage] }]`. Tests compare all three.
5. **Tests** with `newClient(t, …)`: the successful answer, and the errors that this endpoint has of its own. Each call also compares the request and the answer with the contract.

A handler has no other logic than this. It calls exactly one method of `app`, and a test fails otherwise.

| To read | Use |
| --- | --- |
| a JSON body | `readBody(r, &body)`; it refuses unknown fields |
| a number in the path | `readID(r, "id")`; for text, `r.PathValue("id")` |
| `?limit=` and `?cursor=` | `readPage(r)`, then pass the result on to the domain, which uses `paging.Request.After` and `paging.Cut` or `paging.Fill` |

| To answer with | Use |
| --- | --- |
| a resource | `ok(toPlace(p))` |
| a short list | `ok(each(places, toPlace))`; a plain nil slice would become `null` |
| a page of a long list | `okPage(page, toFile)` |
| something new | `created(toPlace(p))`; `createdOnce` if it holds a secret |
| a job that does the work | `accepted(toJob(j))` |
| nothing | `done()` |
| a PDF or an image | `file("application/pdf", content)` |
| an error | `return nil, err`, whatever it is |

- Convert every time with `.UTC()`.
- The route of an action with a dry run has a second handler: `{on: …, scope: …, do: a.archive, dryRun: a.planArchive}`. Without one, `?dry_run=true` is refused.
- A route whose answer stays open has `stream` in place of `do`, an `http.HandlerFunc`. Only its scope is checked; everything else is up to it. Besides `/api/v1/events`, only the download of a backup has one, because the file does not fit into the memory.
- Nothing is needed for the check of the scope, `Idempotency-Key`, request ids, the log and the size limit. `api.go` does it for all.

### Buttons and endpoints

Every action of the user interface, which is a route with any method except GET, has a twin in the API with the same method, path and scope, and both call the same method of `app`. `cmd/tapeshelf/routes_test.go` checks it. The exceptions are in the variable `accepted` there, each with its reason:

- `onlyHTML`: a button that scripts do not need.
- `onlyAPI`: an endpoint without a button. The test asks you to remove the line when the button arrives.

A button sends a form and not JSON, and a few forms have other fields than the request of their twin. `PUT /plan` takes `version`, `item` for each collection in the order in which they are shown, `later` for each one that is ticked, and `move`, such as `up:ps5`, from an arrow. `POST /setup/complete` takes only `collection`: with it, tape 1 is started, and without it, the setup ends without one. The grid of photos gets JSON with only the fields that it needs, from the addresses `/collections/{id}/photos/months` and `/collections/{id}/photos/files`.

A handler of an action must be a method of a type, and call `app` through a field with that name, because the test reads the source.

### Access

`docs/api.md`, "Access", says who may do what, and why. A change of the rules needs a change of that table and of `cmd/tapeshelf/access_test.go`, which tries every combination. How it works:

- `access.Gate` looks at every request first. It puts the caller, or the reason why there is none, into the context, and removes the header `Authorization` and the one with the user. Nothing else may read these headers.
- Every route declares a scope next to its pattern, in `internal/api/routes.go` and `internal/web/screens_<area>.go`. It is checked before the handler runs. A route without a scope refuses everybody, and `TestRoutes` fails. `access.None` opens a route to everybody and needs a reason in `accepted` in `cmd/tapeshelf/routes_test.go`.
- A GET request must never change anything, because the check for requests from other websites lets it pass.
- `caller, err := access.From(ctx)` returns who sent the request. `caller.Name` is for people, such as in `added_by`; `caller.Key()` is unique. Work that nobody asked for has no caller.
- `access.Drive` stands beside the row `read` ⊂ `queue` ⊂ `manage` ⊂ `admin`: only `GET /api/v1/drive-agent` needs it, nobody else has it, and a token with it has no other scope. Check a scope with `Scope.Exists`, not with `access.Scopes`, which lists only the row.
- A response that stays open, such as an event stream, is checked only when it starts. It must call `app.StillAllowed(ctx)` with every heartbeat and end when that returns an error, because a token can be revoked and the settings for the sign-in can change. `internal/eventstream` does that. What a stream sends may need other scopes than the stream itself: `/events` checks the scope of each fragment.
- `newClient(t, …)` sends requests as the owner; set `c.caller` for another one. Other tests wrap a handler with `accesstest.As(accesstest.Owner, h)`.

### Before the setup has ended

A route leads to the setup, or answers `setup_incomplete` in the API, unless its pattern is in `duringSetup` in `internal/app/setup_gate.go`. `docs/product.md`, "Until the setup has ended", has the rule for the user. Add a route there only if somebody needs it before the first tape, to a group with the reason, or with a reason of its own:

- `web.Mux` and `api.API` ask `App.Ready` for every request after the scope. Every `GET` of the API is open.
- Tests walk all routes. They fail for an entry that is no route, and for a link or a button on a page of the setup that leads to a closed one.
- A job of another kind than in `startsDuringSetup` is refused by `QueueJob`. `CompleteSetup` is the only way around it.
- A test that opens ordinary pages needs a finished setup: `a.UseSetup(setuptest.Done(t, st, bus))`. In `test/e2e` every scenario has one, except with `setup{fresh: true}`.

## User interface

Pages are rendered on the server with [templ](https://templ.guide). `make gen` turns each `.templ` file into Go. How a request flows:

1. `internal/web/screens_<area>.go` maps the route to a handler in `internal/web/pages/<area>`.
2. The handler loads the page through a small interface that `app` implements, builds view models, and answers through `render.Renderer` or `sse.Live`.
3. The template lays the view model out inside a shell from `internal/web/layout`.

### Add a screen

`internal/web/pages/jobs` is the example. Copy its files, names and order, and leave out what your screen does not have. Work in the files of your area, because other people port other screens at the same time.

1. **Divide the mockup into sections.** A section that changes while somebody looks at it is a live fragment named `<area>-<section>`. Two sections that change at different times are two fragments: progress comes twice a second, so the card with the bar loads neither the queue nor the history. The rest of the page is static.
2. **`internal/web/copy/<area>.go`**: every word of the screen. A name begins with the area, as in `JobPause`.
3. **`vm.go`**: one struct for the page with `Shell layout.ShellVM` and a `templ.Component` for each fragment, and one struct for each fragment with only strings, ints, bools, `ui.Action` and other types of `ui`. A function `new<Fragment>(…, now)` builds each from domain types. It alone calls `format`, `copy` and `routes`, and decides which buttons there are. Cover every state that the domain type can have, also those that the mockup does not show, and an empty list.
4. **`page.templ` and `fragments.templ`**: the page inside `@layout.Shell(vm.Shell) { … }` (a wizard: `layout.LiveSetupShell(vm.Shell)`, where `Shell` comes from `live.Setup(title, step)`, or `layout.SetupShell(title, step)` for a step that no event changes, or `layout.LiveRecoveryShell(vm.Shell)` with `live.Recovery(title)`), and one component for each fragment. The outermost element has the name of the fragment as `id` and an `aria-label`; rows have an `id` that stays with them. Compose them from the primitives below.
5. **`handler.go`**: the interface `App` with only the methods that this page calls; `New(rd, live, a, now)`, which registers the fragments (leave out `now` if the page shows no time); `Page`; a function for each fragment that loads it; an action for each button. An action parses the request, calls **one** method of `h.app`, and ends with `h.live.Answer(w, r, fragmentID, err)`. Nothing else is decided here.
6. **Routes.** In `internal/web/screens_<area>.go`, register the handlers: pages with `access.Read`, actions with the scope of their API twin. Add a builder for each new URL to `internal/web/routes/<area>.go`, and for each a line to `internal/web/screens_<area>_test.go`. Remove the twins from `onlyAPI` in `cmd/tapeshelf/routes_test.go`. Add the interface `App` of the page to the one of `internal/web/routes.go`.
7. **Sample data.** Give `fixture.App` the methods of your `App`, in a file of their own in `internal/app/fixture`. `make run` with `TAPESHELF_DEMO=1` and `make screenshots` then show the page. A new mockup gets a row in `internal/web/demo/screens.go`, with its page and scenario, and another state that has a URL of its own a line in `others` of `test/browser/screenshots/screens.go`.
8. **Tests.** `vm_test.go`: a table test for each `new…` function, and a golden test for each fragment in each state. `handler_test.go`: the golden test of the page with the sample data, and for each action its answer and its error, with a fake that writes down the calls. `test/browser`: only what needs a browser.
9. **Run** `make gen`, `make golden-update`, `make lint`, `go test ./internal/web/... ./cmd/tapeshelf` and `make screenshots`, then compare the page with its mockup in `test/screenshots/index.html`, and list a difference on purpose in `docs/ui-differences.md`. Both have the same width: 1440 px, or 1280 px for setup and recovery. Also look at it in a window of 390 px, and use its buttons with the keyboard.

A page that loads something itself, such as a tape by the number in its URL, calls `live.Fail(w, layout.Tapes, err)` when that fails, as `History` of the example does. The user then gets the menu with the message, and the status 404 if the tape does not exist.

What is easy to forget:

- **Buttons say what they act on.** `Of: j.Title` makes a screen reader say "Remove, PS5 Vol. 3". A button that cannot be used now stays, with `Disabled` or `Busy`, so the focus stays too.
- **Who may only read gets no buttons.** `ActionBtn` leaves itself out by the scope of its route. Ask `ui.May(ctx, method, url)` for a form or for a text that only makes sense with the button.
- **Changes are announced once.** One `<p class="visually-hidden" role="status">` in the fragment says the state in a sentence. Do not put a number into it that changes all the time.
- **Numbers that change move nothing.** Use `font-variant-numeric: tabular-nums` and a `min-width`.
- **Text that does not fit wraps.** Try a title of 200 letters and a window of 400 px.

### Sample data and demo mode

Every page has one handler, and gets the application through its own interface `App`. `*app.App` has the real data, and `*fixture.App` the sample data. The pages do not know which one they have. `internal/web/screens_<area>.go` registers them in both cases:

```go
func tapeScreens(s *site) {
	h := tapes.New(s.render, s.live, s.app, s.now)
	s.mux.HandleFunc("GET /tapes", access.Read, h.Page)
	s.mux.HandleFunc("PATCH /tapes/{id}", access.Manage, h.Edit)
}
```

`web.App` in `internal/web/routes.go` has the interfaces of all pages, so the program does not compile while the application or the sample data lacks a method, or has it with another signature. Build the use case and its endpoint first, and then the page. A button whose route is not registered fails `TestButtonsThatAreAllowed`.

`internal/app/fixture` has seven scenarios: `Everyday`, `FreshInstall`, `UsedTape`, which is `FreshInstall` with a question about the tape in the drive, `Migration`, `AnotherComputer` and `ComputerOff`, which are Everyday with its drive on another computer, and `LongChain`, which is Everyday with a chain of snapshots on three tapes. `everyday.go` and its neighbours state each fact once: tapes, jobs, collections, what waits, drives, places, trips. `household.go` derives the rest, such as `App.Totals` with the numbers of Overview.

- Take tapes, jobs, sizes and totals from there and never write them down a second time. `fixture_test.go` fails when something refers to a tape, job or place that does not exist, and when a total is not the one of the mockup.
- What only your screen shows, such as the folders of a file browser, goes into your own file, next to the methods that return it. A method works in every scenario: it returns a `fault.NotFound` or an empty list where there is nothing. Use `a.scenario` if a scenario needs data of its own.
- An action returns `Refused()`. Its name must begin with a verb from the list in `fixture_test.go`, which calls every method in every scenario.
- The time is always `fixture.Now`. Use the argument `now` of the page, never `time.Now`.

`internal/web/demo` serves the scenarios at `/demo/everyday/`, `/demo/fresh-install/`, `/demo/used-tape/`, `/demo/migration/`, `/demo/another-computer/`, `/demo/computer-off/` and `/demo/long-chain/`. Each is a whole user interface with its own `web.Mux`, so the server does not remember who looks at what. `rewrite.go` puts the prefix in front of the URLs in the attributes of the HTML, and of the pictures in the JSON for the grid of photos. Pages build their URLs as always; only a URL in a new attribute needs a change there, and `TestEveryLinkStaysInItsScenario` says so. That test also presses every button, and starts at Overview and the setup of each scenario: every page of `screens.go` must be among those that their links lead to, or its row says why no link leads there. `TestNoPageHasAProblemOnLoad` in `test/browser` opens a page of every route of every scenario and fails on a console error. Without `TAPESHELF_DEV`, the pages have no event stream (`web.Demo.Still`), and `demo.Limited` in `limit.go` limits what a request may send and what all answers together may, `visitors.go` what one address may ask for, `compress.go` compresses the texts so that the count is what leaves, and `Month` in `month.go` what the public demo sends in a month, because strangers use the public demo: `docs/public-demo.md`, `fly.toml` and the stage `demo` of `Dockerfile`. `main.go` calls `server.RunDemo` before it opens the catalog, so the process has no store, no drive, no scanner and no notifier. The API is off, because made-up tapes could mislead a script.

### Primitives

Screens are composed from the functions in `internal/web/ui`. Run `make run` and open `/dev/ui` to see every variant. `internal/web/devcatalogue/page.templ` is the example to copy from: search it for `ui.Pill`.

| Primitive | What it is, and its variants |
| --- | --- |
| `Header` | the top of a page: a link back, the title with or without a `Pill`, a sentence that may end with a link. Children: the actions of the page |
| `Footer` | the end of a wizard or a box: back on the left, forward on the right |
| `Tabs` | links to the other pages of the same group |
| `StepTrail` | the pages of a wizard as pills; small in the sidebar shell |
| `Two` | two columns: `Ratio31`, `Ratio32`, `RatioSide` (the second stays at 280 px), `RatioEqual` |
| `Box` | `BoxPanel` in the main column, `BoxRaised` and `BoxStrong` in the side column, `BoxInset` inside a box, `BoxDashed` for advice, and `BoxOk`, `BoxWarn`, `BoxBad`, `BoxInfo`. `Flush` removes the padding for `Rows` and `Table`; `Stripe` colours the left edge |
| `SelectionBox` | what somebody has selected for a restore, on the pages Photos and Summary and on tapes with photos. In a narrow window it is at the lower edge, and only there with `Some`. With `Script`, a script fills it in |
| `BoxPart` | the padding in a `Flush` box for its heading and its last line |
| `H2`, `H2Large` | a heading with an explanation. Children: what is at the end of the line |
| `Tiles`, `Tile` | the numbers of a summary; `Warn` for one that needs attention. Children: a control in place of the value |
| `KV`, `KVRow` | a list of facts |
| `Code` | text to copy into a file or a terminal |
| `Rows` | `<li>` entries with lines between them |
| `StepList`, `Step` | what happens one after the other: plain, todo, current, done or done with a warning, with a marker or a number, with or without lines |
| `Table` | the frame of a table that is written out; `Compact`. Set `aria-current="true"` on the selected `<tr>`, and the class `num` on cells with numbers |
| `Pill`, `PillSmall` | a state; a kind or an origin next to a name. Tones: `Muted`, `Ok`, `Warn`, `Bad`, `Info`, `Violet` |
| `Bar` | a `<progress>` with a label. Fills: `FillAccent`, `FillGrey`, `FillGreen`, `FillBlue`, `FillViolet`, `FillRed` |
| `Meter` | a `Bar` with its name and its numbers above it, with several parts (`FillDim` for what has gone on) and with a mark at which something happens. `Unknown` is for work of which nobody knows the sum: something moves, and stands still for people who ask for less motion |
| `Dot`, `Stripe` | an entry of a legend; a coloured line at the start of a row. The same fills |
| `Chip` | a path or a pattern. With `IconFolder`, the path is a `Path`. Children: the button that removes it |
| `Path` | a path on one line. Where there is no room, first the folders above are shortened, then the name. Give it what `format.Path` makes of the path |
| `Volumes`, `VolumeChip` | the volumes of a collection: written, current or planned; `Large` |
| `Field`, `FieldInline` | a label above a control; a control in the middle of a sentence |
| `Choice` | a checkbox or a radio button with a text; `Card` puts a frame around it |
| `Btn` | a link that looks like a button, or a submit button, with `Name` and `Value` if a form has several. Kinds: `BtnOutline`, `BtnPrimary`, `BtnSolid`, `BtnDashed`, `BtnBare`. `Size32` to `Size48` are heights in pixels |
| `ActionBtn` | a button that does something on the server, with the variants of `Btn`. `Confirm` asks first; `Name` and `Value` are sent along, and `Key` names the button if `Value` is another one after each press; `Method` is `POST` if it is empty; `Of` is what it acts on, for screen readers. It is not there for somebody who may not use it |
| `ActionError` | the error of an action, next to its fragment. `live.Fragment` and `LazySection` put it on the page; never write it into a template |
| `LazySection` | stands in for a fragment that takes long to produce. It tries again every 5 seconds until the server answers |
| `SortableList`, `SortableItem` | `Rows` in an order that the user can change. Every item needs an id that moves with it, and buttons to move it without a mouse |
| `InstantForm` | A form that is sent after each change and has no button to save, such as the order of a plan with a checkbox per entry. An `ActionBtn` in it sends all its fields too. If the server refuses a change, the form shows its old values again, except after `FailField` |
| `TypedWord` | the form of an action that cannot be taken back, such as erasing a tape: somebody types the `Word`. The handler reads it from the field `ConfirmField`, and `app` checks it. Nothing else has such a field |
| `Dialog`, `DialogClose` | a window over the page, with a title and ×. An action in it that has worked closes it, and the focus goes back to what opened it |
| `DialogBtn`, `DialogPlace` | the link that loads a dialog, and where the dialog goes: outside of every fragment, so that no update takes what somebody is choosing |
| `Tree`, `TreeItem`, `TreeAll`, `TreeMore`, `TreeNote` | folders with boxes, of which somebody chooses any number, with the keys of a list of folders on a desktop. What is in a folder is loaded when somebody opens it. The hidden fields in the element with `data-chosen` are what is chosen; the boxes only show it. `TreeAll` ticks a whole list; `TreeMore` loads the rest of a long one; `TreeNote` says why nothing is there. Only `pages/collections/chooser.templ` uses it for `/storage`; see "htmx" |

`Btn`, `ActionBtn` and `Chip` can have an icon: `IconFolder` or `IconRefresh`.

- A new primitive or variant is a change of its own, never part of a screen. It comes with an entry in `/dev/ui`, golden tests, one block in `app.css` and a row in the table above. Tests fail when the catalogue or the table lacks one.
- If a mockup needs something that no primitive offers and only this screen has, write the markup in the template of the page, with a block in `app.css` named after it. If another screen has it too, stop and ask for a primitive.
- A primitive takes plain values. It does not know what a job or a tape is: the function that builds the view model chooses the tone.
- Only `internal/web/ui/hx.templ` has `hx-*` attributes; see "htmx" below.
- Colour is never the only sign. A pill says its state in words, and a number next to a bar says how full it is.

### htmx

We use htmx 4.0.2 with the extension `hx-sse`, in one file: `internal/web/static/htmax.min.js`. Everything here was checked with this version in a browser, by `htmx_test.go` and `stream_test.go` in `test/browser`. Believe it, and not what you remember of htmx 2. The demo at the end of `/dev/ui` has every pattern: `demo.go` and `demo.templ` in `internal/web/devcatalogue`. It is the example to copy from.

A button that does something. The answer is the fragment `Target`, or a message next to it.

```go
@ui.ActionBtn(ui.Action{Label: copy.JobPause, Of: title, URL: routes.JobPause(id), Target: "#jobs-running-card"})
@ui.ActionBtn(ui.Action{Label: copy.JobMoveUp, Of: title, Glyph: "↑", URL: routes.JobMove(id), Name: "to", Value: "up", Target: "#jobs-queue", Repeats: true})
@ui.ActionBtn(ui.Action{Label: copy.JobCancel, Of: title, URL: routes.JobCancel(id), Confirm: copy.JobCancelAsk(title), Target: "#jobs-running-card"})
@ui.ActionBtn(ui.Action{Label: copy.JobRemove, Of: title, URL: routes.Job(id), Method: "DELETE", Target: "#jobs-queue"})
```

A form is a fragment of its own **without events**, so nothing replaces what the user types. The forms of the settings have one, and hold still while somebody types; see "A form with settings". It has the attributes itself, and its submit button is a `ui.Btn`:

```html
<form id="tape-note" hx-post={ vm.SaveURL } hx-target="#tape-note" hx-swap="outerMorph" hx-sync="drop">
```

The answer knows only what was sent. htmx would put it over what somebody has typed since then into a field without the focus, so `app.js` gives that back.

Never name a field `form`. It would hide the property with which htmx finds the form of an element, and nothing would be sent; only a browser test sees that.

Forms that save every change at once are for a page where somebody works through a list, such as the next trip: each field or group of fields is a form of its own inside the fragment, which sends only what it has and the hidden field `version`. All of them wait in one queue, also a button outside of the form that needs it:

```html
<form id={ vm.ID } hx-patch={ vm.URL } hx-trigger="change, submit" hx-target="#trips-next" hx-swap="outerMorph" hx-sync="#trips-next:queue all">
```

```go
@ui.ActionBtn(ui.Action{Label: copy.TripPack, URL: routes.TripPack(id), Target: "#trips-next", Form: vm.List.ID})
```

- `app.js` reads the fields again when the turn of a request comes, because the answer before it has brought a new `version`. So two quick ticks are no conflict, but a change in another tab is.
- A tick and a choice follow the server when another tab changes them. Without `app.js`, the browser would ignore the attribute as soon as somebody has used the control, and the next change would put the old value back. The same goes for the value of a text field, unless somebody is typing another one.
- `data-keeps` on a `<select>` that gets new choices while somebody looks at it, such as the list of the snapshots, keeps what it shows as long as the server still has that choice.
- `data-adds` around a `<select>` in a form names a list of choices outside of the form that an event keeps current, such as `collections-places`. `app.js` adds the choices that the `<select>` does not have yet, and changes nothing that somebody has typed or chosen.
- `data-asks` on a part of a form that asks what the form would do and stores nothing, such as the tapes for a chain of snapshots: `app.js` does not take its answer for what is stored, and asks again if the form was saved meanwhile. A button has it through `Action.Asks`, such as the one that counts the files in Collection settings: `app.js` drops its answer if the button has been replaced meanwhile, because the page then has newer numbers.
- `data-enter` on a field names the button that the key Enter presses there, with `Action.ID()`, if that is not the one that sends the form. The name of a new collection has it.
- `data-reset` on a form that adds an entry empties it after a success. `hx-morph-skip` on a form whose `id` contains the version keeps what somebody types until the thing itself has changed; see `pages/trips`.
- `data-choose` is on the form of `pages/itemchoice`, the only one whose boxes can be in between, or ticked as a range with Shift. A wrapper with `hx-morph-skip` keeps it when `<main>` loads the page again, and the form sends itself on `stale` instead.

A dialog has an address. `ui.DialogBtn` loads it into the page, and the page at that address comes with the same dialog open, for a new tab, a reload and a link. The handler tells the two apart by the header `HX-Target`, which names the `ui.DialogPlace`. An action in a dialog has a fragment in the dialog as its `Target`, because nobody sees an error on the page below; the event stream brings the change to the page. The demo has one, and `pages/collections/chooser.go` is the real example. The requests of all buttons for a place share one queue, in which a new one takes the place of the last: otherwise the late answer for another button would replace the dialog in which somebody is choosing.

A form that loads another part of the page after each change, such as what is known about the chosen folders. Until the answer is there, the buttons in that part do nothing, because they still belong to the choice before:

```html
<form id="collections-chooser-form" novalidate data-refills hx-post={ routes.ChooserChosen() } hx-trigger="change" hx-target="#collections-chooser-chosen" hx-swap="outerMorph" hx-sync="replace">
```

Put `data-quiet` on a field in it on which nothing of that part depends, such as a name. Then a click on the button directly after typing counts. Without `novalidate`, a `required` field that is still empty stops the request and takes the focus.

**There is one way to choose folders of `/storage` for a collection**, `collections.Chooser`. A page that needs it has a `ui.DialogBtn` with `routes.ChooseFolders(page, to, folders...)` and `collections.ChooserPlace` outside of its fragments, and its handler gives that place what `Chooser.Over` returns. `to` is the collection, `routes.FoldersToNew`, or empty if the dialog shall ask. `TestOneWayToChooseFolders` (`internal/web`) finds a template that builds another one.

A fragment that takes long, and a list to drag. Both are in the place of the fragment until its first answer comes:

```go
@ui.LazySection(vm.Changes) { … } // a ui.LazyProps, from live.Lazy("changes-list")
@ui.SortableList(ui.SortableProps{Label: copy.Order, URL: routes.Plan(), Method: "PUT", Target: "#setup-plan"}) {
	@ui.SortableItem("setup-plan-"+item.ID, item.ID) { … the text, and two ActionBtn to move it … }
}
```

An update from the server, in the event stream. Only `internal/web/sse` writes this:

```html
<hx-partial hx-target="#jobs-running-card" hx-swap="outerMorph"><section id="jobs-running-card">…</section></hx-partial>
```

- **Every swap of a fragment is `outerMorph`.** It changes the existing elements, so the focus, the cursor, what the user has typed, the scroll position and an open `<details>` stay. `outerHTML` works too, also in `<hx-partial>`, but loses all that, and an answer whose target was replaced in the meantime is dropped without a word. Without `hx-swap`, the fragment lands inside itself.
- **Elements that may come, go or move need an `id`**: rows, list entries, inputs. Morphing otherwise pairs elements by tag and position, and a focused button could turn into another one. `ActionBtn` has an id made from its target, method, URL and value, so do not put the same action for the same target on a page twice.
- A message may have any number of `<hx-partial>`. One whose target is not on the page does nothing, and the others still work.
- Answers with 4xx and 5xx are swapped like any other; only 204 changes nothing. The error of an action changes only the place for messages next to the fragment; see "Answers".
- A double click sends one request: `hx-sync="drop"` ignores clicks while the request runs, and `app.js` the second click of a double click, also on a button that submits a plain form. Only a button with `Repeats` gets every click. Never use the attribute `disabled`, also not during a request: it takes the focus away. `Disabled` and `Busy` of `ActionBtn` write `aria-disabled`, and `app.js` ignores the click.
- **A button that stays after its action and does one more step with the next press** has `Repeats: true`, such as the arrow of an entry and the "+" of a number. The event stream often shows the step before the request has its answer, and the class `htmx-request` is gone with it. So the user presses again, and any other button ignores that without a word. With `Repeats`, every press counts, also the fast second click of a mouse: the requests of the fragment wait for each other, and `app.js` takes what the button says when its turn comes.
- **What waits goes on from what the last request has left.** The buttons with `Repeats`, the `SortableList` and the `InstantForm` of one fragment share one queue, so give them the same `Target`. If a request fails, the presses and drags that wait behind it are dropped, because they were made on top of it, and the message stays.
- **A drag is remembered as "this entry after that one"**, not as a whole list. `app.js` makes it in the newest order of the server, with the version of that order, when its turn comes. Until its answer is there, it shows the drag on top of every order that the server sends. A change by somebody else during a drag, or a neighbour that is gone, sends the old version, so the server refuses it. The hidden fields `item` and `version` have to be in the entries for that.
- **Nothing moves under the mouse.** While a mouse button or a finger is down on the page, no answer, no message of the stream and no notice about the connection changes it, or the browser would make no click where the page has moved. They wait in `app.js` until the click is over, then come one after the other in their order. That holds for every page by itself, so no form needs anything for it. A press without a click ends the wait too: a drag, a finger that scrolls, another window, and at the latest 2 seconds. A click on a button that is off counts if what has waited turns it on. A script that changes the page by itself, as `photogrid.js` does, is not part of this. The tests are in `press_test.go`.
- While a `Confirm` question is open, the page stands still. Updates come after the answer, and the action still works.
- An answer and the events may come in any order. Both name the newest event that they know: the answer in the header `X-Tapeshelf-State`, the message in its id. `app.js` drops the one that is older than what the fragment shows. The stream has every event, so nothing is lost.
- Without a server, an action does nothing and is not repeated later. `app.js` shows the notice of the shell until the server answers again. It does the same with an answer that does not come from tapeshelf, such as the login page of a proxy: every answer of `internal/web` has the header `X-Tapeshelf`, and one without it never replaces anything.
- A button of `type="button"` inside a form sends the fields of the form, but not its own `name` and `value`; that is why `ActionBtn` has `Name` and `Value`. `DELETE` and `GET` do not send the form.
- htmx compiles JavaScript from `hx-on…`, from conditions such as `click[ctrlKey]` in `hx-trigger`, and from values that begin with `js:`. A content security policy forbids that, so do not use them: put an event listener into `app.js`. Everything else works under `default-src 'self'`, which the browser tests set.
- A list that was dragged and an `InstantForm` show a change before the server has agreed. If it refuses, or does not answer, `app.js` takes the change back, except after `FailField`.
- **A page whose form is its address**, as Find and restore: `<form hx-get hx-trigger="submit, change, input changed delay:400ms from:#…" hx-sync="replace" hx-replace-url="true">`. A new request gives up the one before it, so answers never come in the wrong order, and typing leaves nothing in the history. For a step that the button Back should undo, the handler answers with `HX-Push-Url: true`. After Back, `app.js` loads the page again instead of the copy that htmx would put in.
- `app.js` has our own JavaScript, and `photogrid.js` the grid of photos. `app.js` is small on purpose; there is no build step.
- Never name a field `form`, `action`, `method` or like another property of a form. It hides the property, htmx then does not find the form, and the button does nothing.
- `settings.Copyable` shows an example for compose.yml with a button that copies it. All of these examples are in `internal/web/copy/compose.go`, and `docs/install.md` and `compose.yml` have the same lines; `TestComposeExamples` compares them. The part of `compose.yml` in an example is valid by itself, which `make test-image` checks with Docker. It works without HTTPS too, where browsers have no `navigator.clipboard`.

Habits of htmx 2 that are wrong now:

| htmx 2 | htmx 4 |
| --- | --- |
| attributes apply to everything inside | only to the element itself. `hx-target:inherited="…"` is the exception; we do not use it |
| `sse-connect`, `sse-swap`, an element per event | one `hx-sse:connect` in the shell, and `<hx-partial>` |
| `hx-swap-oob` for a second fragment | publish an event; the stream updates every place |
| `hx-disable` turns htmx off | `hx-ignore` does. `hx-disable` now disables elements during a request, the old `hx-disabled-elt` |
| errors are not swapped | they are |
| `htmx:afterSwap`, `htmx:beforeRequest` | `htmx:after:swap`, `htmx:before:request` |
| the extension for morphing, `hx-swap="morph"` | `outerMorph` and `innerMorph` are built in |

### Live fragments

A fragment is a part of a page that changes while somebody looks at it. Register it with one line, and the same function makes it for the page, for the answer of an action, for `GET /frag/<name>` and for the stream:

```go
const queueID = "jobs-queue" // also the id of the outermost element of Queue

func New(rd render.Renderer, live *sse.Live, a App, now func() time.Time) *Handler {
	h := &Handler{render: rd, live: live, app: a, now: now}
	live.Add(queueID, access.Read, h.queue, events.QueueChanged{}, events.JobUpdated{})
	return h
}

// queue loads the fragment as it is now.
func (h *Handler) queue(ctx context.Context) (templ.Component, error) {
	page, err := h.app.Jobs(ctx, ahead, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return nil, err
	}
	return Queue(newQueue(page.Items, h.now())), nil
}

func (h *Handler) Page(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r) // before anything is loaded
	h.render.OK(w, r, Page(PageVM{
		Queue: live.Fragment(queueID),             // a templ.Component; the template says @vm.Queue
		Shell: live.Shell(copy.Jobs, layout.Jobs), // last: its stream has the fragments above
	}))
}

// Remove is an action. It answers with the fragment that it has changed, or with err.
func (h *Handler) Remove(w http.ResponseWriter, r *http.Request) {
	err := h.app.RemoveJob(r.Context(), jobID(r))
	h.live.Answer(w, r, queueID, err)
}
```

- Name the types of all events after which the fragment looks different, and no others: each one loads it again while a page shows it.
- The name begins with the area, as in `jobs-queue`. Its URL is `/frag/jobs-queue`, which needs no route of its own.
- The scope is what somebody needs to see the fragment. It holds for every way to get it. The function has no caller in its context, because what it loads is the same for everybody. Only the buttons depend on the scope, and only the template knows it.
- A fragment that takes long to load is `ui.LazySection(live.Lazy("changes-list"))` in the page. The browser asks for it afterwards, and the stream then keeps it current.
- A fragment that cannot be loaded is a message in its place, and the rest of the page works. The next update replaces it. If an update itself fails with an error that is no fault, such as one of the database, the page keeps what it has, and the stream sends `stale` once, so that the page loads itself again.
- A fragment inside another one, such as the state of the backups in the form with their folder, is rendered by the outer template, with a `ui.ActionError` of its own. The handler calls `live.Inside(id)`, so that the stream keeps it current without touching the rest of the form.
- `live.Add` panics for a name that exists or has another form, `live.Fragment` for one that nobody has registered or that comes after `Shell`. A root element without the id is an error. So a test that opens the page finds these mistakes.
- **A fragment for one tape or one collection** is registered with `live.AddFor("tapes-panel", …)`. Its function gets the argument: `func(ctx, tape string)`. `sse.ID("tapes-panel", "T007")` is the name `tapes-panel-T007`, which is the `id` of the element and goes to `live.Fragment`, `live.Answer` and `Action.Target`. The argument is in the name, so the stream and `GET /frag/<name>` know it too. It comes from the browser: answer with a `fault.NotFound` or with an empty list for one that does not exist. The choices of a list, such as its filter, are an argument as well: `internal/web/pages/tapes` passes the query of the page. The stream makes such a fragment for each page, so its function should be quick. One that is not gets a minute, and belongs into a `ui.LazySection`, as the pages about lost tapes do it.
- An action answers with the fragment that the button names in `Target`, if there is one. So the page about a copy has the button "Remove" of the page Jobs, and gets its own fragment back.

`internal/web/devcatalogue/demo.go` has fragments that you can try at `/dev/ui`. The number next to Jobs in the sidebar, and the one next to Drives, which `app.NeedYou` counts, are in `internal/web/sse/sse.go`. Test what a fragment shows with a table test of the function that builds its view model; `sse_test.go` tests the rest for all fragments.

### A form with settings

`PATCH /settings` of the UI serves the forms of all settings pages. Each form is a fragment and implements `settings.Form` in `internal/web/pages/settings/save.go`; `screens_settings.go` gives all of them to `settings.NewSave`.

- `hiddenFields` writes the id of the fragment and the `version` into the form. `Save` uses the id to find the form, so an answer, also one with errors, replaces the form that was sent.
- `changes` reads the fields of its own form and no others. A locked setting has no field; one that comes anyway is refused with the name of its variable.
- `places` says next to which field the error of a setting appears. What fits no field appears above the form.
- All settings have one version, but `versionOf` adds a mark of those in `places` to it. A form is refused, and keeps what was typed, only if one of its own settings has changed in the meantime. So two forms on one page can be saved one after the other.
- The form is registered with `events.SettingsUpdated{}`, so another tab follows. `data-holds` on the `<form>` makes `app.js` leave it alone as long as something is typed in it or is wrong, also when the page is loaded again after `stale`. A form whose answer has what was typed as the values of its fields, as Collection settings after a conflict, says so with `data-unsaved`. `data-own` is for what only this tab knows, such as "Saved 21:02.": no update from the server changes it.
- `app.ChangeSettings` publishes the event. Code that changes a setting in another way would leave the other tabs as they are.

The settings of a collection are not among them. Three forms ask for them: the dialog for a new collection, the page Collection settings and the cards of the setup. `internal/web/pages/collections/fields.templ` has one template for each group of fields, and `newFields` gives them their words, so a new setting goes there and into all forms that need it. `TestSettingsOfACollectionHaveTheSameWords` compares the forms and lists the few fields that only one of them has, each with its reason.

### The event stream

A page has one stream. `<body>` opens it, with the fragments of the page in its address: `/events?show=jobs-queue,shell-job-badge`. Nothing else is loaded or sent, and an event that changes none of them costs nothing. Several events that wait need one rendering, and all open pages share it.

`internal/eventstream` serves it, and the stream for scripts, `/api/v1/events` in `internal/api/events.go`. They differ only in the messages of rule 4: scripts get named events with a resource in JSON, as in `docs/api.md`, "Event stream". The rules, for a third one or a change:

1. `live.Page` asks for the id of the last event **before** the page loads its state. The browser sends it as `Last-Event-ID`, so nothing is lost between loading the page and opening the stream.
2. The stream continues after the `Last-Event-ID` of the request. If the events after it are complete, it sends `event: heartbeat` with that id at once, then the events that were missed, then new ones.
3. If they are not complete, as after a restart, it first sends `event: stale` **without** an id. `<main>` then loads the page again and morphs into it: the page is current, and what the user has typed stays. `app.js` tries it every 10 seconds until it works, and once more if the stream has brought a part of the page meanwhile, which may be newer than the answer.
4. Every other message has the `id:` of the last event in it and no `event:`. Its data are `<hx-partial>`, rendered from the state **now**.
5. The stream ends when the subscriber falls behind, when the client takes nothing for 4 seconds while the connection is full, and when the server stops. The context of the server tells it the last, so the order in which things stop does not matter.
6. Every 25 seconds it sends `event: heartbeat` again and calls `app.StillAllowed`; see "Access". It does so while the messages of rule 4 are made too, which can take longer than a minute. It is an event and not a comment, because htmx and `EventSource` hide comments from the page. Both events have the data `{}`, because `EventSource` also hides an event without data.
7. The headers ask a proxy not to keep the answer (`no-store`), not to compress it (`no-transform`) and not to collect it (`X-Accel-Buffering: no`). `docs/install.md`, "Sign-in through a reverse proxy", says what the owner must do.

htmx connects again after about 0.5, 1, 2, 4 and 8 seconds and then every 10, each up to 30% more or less, and starts from the beginning after a success. A hidden tab closes its stream, and catches up when it is visible again. If the very first connection fails, htmx gives up; `hx-trigger="load, every 5s"` on `<body>` is for that. `app.js` adds what htmx does not know:

- Only a message proves that the stream works. After an answer without one, such as a login page with status 200, the next attempt comes after about 10 seconds and not after 0.5.
- A connection that says nothing for 60 seconds is dead, and is opened again.
- The notice of the shell is there as long as the page may be out of date: the stream is broken or silent, an answer did not come from tapeshelf, or the page could not be loaded after `stale`. The old content stays. The page continues by itself after the next sign-in.

### Answers

| Call | Use |
| --- | --- |
| `h.render.OK(w, r, Page(vm))` | a page |
| `h.live.Answer(w, r, queueID, err)` | every action on a live fragment, after a success and after an error |
| `h.render.FailField(w, r, id, err, message)` | a wrong field in an `InstantForm` or in a dialog, whose fragment is not the form itself: only the message, which goes to the element `id` next to the field, and what was typed stays. The place has the class `field-error`, and `app.js` empties it with the next answer. `collections.NameErrorPlace` is the example |
| `h.live.AnswerStale(w, r, planID, err)` | an action that is refused because the page was too old (`app.IsStale(err)`), if nothing that was typed is lost with the fragment: the message, and the fragment as it is now |
| `live.Fail(w, layout.Tapes, err)` | a page whose data cannot be loaded, or that does not exist: the message inside the shell, with the menu. `live` is `h.live.Page(r)` |
| `h.render.FailPage(w, r, err, page)` | a plain form without htmx, which loads a whole page: `page(message)` returns that page with the message. After a success, redirect with `http.StatusSeeOther` |

All of them give the same status and message as the API; see "Errors". Where a message appears:

- **The error of an action** appears above its fragment, in an element that `live.Fragment` puts there (`ui.ActionError`). The fragment itself stays, so an update cannot remove the message, and a form keeps what the user has typed. The message stays in sight while the page scrolls, and goes when the next action gets an answer. Never write a place for errors into a template.
- **A button that came too late**, because the job has changed meanwhile, is such an error: `app` returns a conflict, and the stream brings the true state.
- **An unknown URL** is answered by `internal/web/mux.go`, with the same page as `live.Fail`.

### URLs, words and formats

- A URL comes from a builder in `internal/web/routes`: `routes.Jobs()`, `routes.Static("app.css")`. Never write a path in a template or a handler. A builder escapes its arguments.
- A route for developers is under `/dev/` and is registered only if `web.Routes` gets a simulator, which `main.go` opens with `TAPESHELF_DEV=1`. Demo mode has only `/dev/ui`, with the same variable. It has a builder like any other; `TestDevRoutes` checks that it does not exist without `TAPESHELF_DEV=1`. Pages never link to it.
- All wording is in `internal/web/copy`, as constants and small functions. A value in a text is an argument that is already formatted.
- Numbers, sizes and times are formatted only in `internal/web/format`, and only while a view model is built. Do not call `Format` or `fmt` for them elsewhere.
- A drive is called by `format.DriveName`, or by `format.DriveModel` in a sentence, on pages and in notifications. The states of a job that has not ended are `job.NotEnded`.

| Function | Examples |
| --- | --- |
| `Count`, `CountOf` | `2,046`; `1 tape`, `214 items` |
| `Ordinal` | `2nd`, `11th` |
| `BytesOf` | `60 of 96 GB`, `900 MB of 1.20 TB` |
| `Percent` | `62`, rounded down, so 100 means done |
| `Generation` | `LTO-5` |
| `Bytes` | `1.46 TB`, `11.8 TB`, `74 GB`, `4.2 GB` (decimal units) |
| `Boxed`, for a quote of the box of a tape | `1.5 TB`, `3 TB`, `6.25 TB` |
| `BinaryBytes`, for a setting in units of 1024 | `64 KB`, `1 MB`, `4 GB` |
| `Ordinal` | `2nd`, `13th` |
| `Rate` | `108 MB/s` |
| `Duration`, for a measured time | `4 h 05 min`, `20 s` |
| `About`, for an estimate | `about 9 h`, `about 35 min` |
| `Date` | `Dec 12`, `Dec 9, 2025` |
| `DateTime` | `Dec 18, 21:05`, for a text that may stand on the page for hours |
| `Day` | `Today`, `Dec 12`, `Dec 2025`, for a column in which the month is enough after a year |
| `Period` | `2021–2025`, `2022–Sep 2026`, `Jul–Dec 2026`: when the files of a tape were made |
| `RelDate` | `3 min ago`, `today 21:05`, `41 days ago`, `in 12 days` |

`Date`, `DateTime` and `RelDate` take the current time as the argument `now` and show every time in the zone of `now`. A handler that needs it has a field `now func() time.Time`, which `web.Routes` sets to `time.Now`, so the zone is that of the server (`TZ` in a container). Tests use `golden.Now`.

### Styles

- `internal/web/static/tokens.css` has the colours and sizes of the mockups, and is the only file with colours. To port a colour from a mockup, search the file for its hex value: near-duplicates are listed next to the token that replaces them. Take the nearest token for a size that is not there. A new token is a decision about the design, not part of porting a screen.
- `internal/web/static/app.css` has the elements, a few classes for layout and text, and one block per primitive or component. A modifier has two hyphens: `.step--done`. All sizes include padding and border (`border-box`); the mockups mix both models, so their buttons with an outline are 2 px higher than ours.
- The classes for templates are `.row` (`--end`, `--tight`), `.stack` (`--tight`), `.grow`, the sizes `.figure`, `.small`, `.caption` and `.hint`, the colours `.soft`, `.muted`, `.text-ok`, `.text-warn`, `.text-bad` and `.text-info`, and `.list`, `.num`, `.nowrap`, `.visually-hidden`. Use `<code>` for paths. An `<input>` or `<select>` is 40 px high, or takes `.control-32`, `.control-36` or `.control-44`, and `.mono` for a path or a URL. `/dev/ui` shows them.
- In a window narrower than 780 px, the shells put a short menu above the page and make the margins small. A page does nothing for that. A wide table scrolls in its own box, and nothing else is wider than the window: `TestEveryPageFitsAPhone` opens every page in `test/browser/screenshots/screens.go` at 390 and 320 px, so a new page needs no such test of its own.
- On a touch screen, and in a window narrower than 780 px, everything to press is 44 px high: the sizes from 32 to 40 px become 44, and a checkbox or a link reaches as far into the empty space around it. The block "For a thumb" in `app.css` does that for elements and primitives, and the same test measures it, also on a tablet. Only a link inside a sentence may be smaller. A control that only your page has needs lines of its own with the same condition.
- `internal/web/static/summaryview/summaryview.css` is only for the page with a summary, which also goes on tapes. `static.SummaryView` puts `tokens.css` in front of it. Nothing in the application may use it.
- Fonts and everything else that a page loads are files in `internal/web/static`. The NAS may be offline, so nothing comes from another server.
- The URL of a static file contains a hash of all of them, so browsers keep them for ever.

### Golden tests

A golden test renders a template from a fixture and compares the HTML with a file in `test/golden`.

```go
func TestMain(m *testing.M) { golden.Main(m) } // once per package

func TestPages(t *testing.T) {
	golden.Check(t, "page", Page(fixture)) // test/golden/pages/<area>/page.html
}
```

- A test run never writes a golden file. It fails and shows a diff when the HTML differs, and it also fails when the file is missing or when no test uses it.
- `golden.CheckPage` does the same for a whole page, without the id of the last event, which is different every time. `golden.WantStyles` fails if `app.css` has no rule for a class.
- `make golden-update` generates the code, writes all golden files and removes unused ones. Review their diff like code.
- The files have one element per line. The line breaks and the indentation are not in the HTML; white space that is in the HTML shows as `&#32;`.
- If a merge conflicts in `test/golden` or in a `_templ.go` file, take either side and run `make golden-update`.

### Browser tests

A browser test is justified only for behaviour that does not exist without a browser: what htmx does with an answer, updates over SSE, focus and scroll position, drag and drop, our own JavaScript. Everything else has a cheaper test:

| To check | Use |
| --- | --- |
| which HTML a page or a fragment has | a golden test |
| a text, a number or a state in a view model | a table test of the function that builds it |
| the status and the fragment that an action answers with | a handler test |
| how a page looks | `make screenshots` and your eyes; no test compares pictures |

Put the test into the package `test/browser`, in one file per area. The package shares two browsers among all tests, because the main thread of one is not enough for them; each test has its own tab, with its own cookies and storage.

Never wait without a limit for something that the page has to do: a bare `<-channel` stands still until Go ends the whole run, and says nothing. `receive`, `receiveUntil`, `give` and `waitForEnd` in `browser_test.go` and `server_test.go` have a limit and say what did not come.

```go
func TestPauseChangesTheCard(t *testing.T) {
	t.Parallel()
	p := open(t, serve(t, application(t))+routes.Jobs())

	p.click("#jobs-running-card button")
	p.waitUntil("the card says paused",
		`document.querySelector("#jobs-running-card").textContent.includes("Paused")`)
}
```

- `open` waits until the page, its requests and its fonts are complete. `value[int](p, "scrollY")` returns the value of a JavaScript expression; `p.run` runs a script to prepare something, and `p.click` clicks. If the page moves between the look at the element and the press, `p.click` looks again, as a person does, and the page gets nothing of the press that missed.
- `application` has an empty catalog, no drive, and the gate of an instance without sign-in, so requests from other websites are refused as in the program. Its pages have the header `Content-Security-Policy: default-src 'self'`, so an inline script, an inline style or `eval` fails the test.
- `p.tab.OnDialog` answers the question of `hx-confirm`; a question that no test expects is a problem. `serveRestartable` starts a server that can stop, start again and cut its connections, `hold` keeps an answer back, and `record` writes the requests down. `openJobsSite` in `jobs_test.go` has a real queue whose jobs do what the test says.
- A console error, an uncaught exception, a request that failed and an answer with a status of 400 or more fail the test. If the test causes one on purpose, say so with a part of its text: `p.expect("/jobs/57/pause: status 409")`. It then fails if the problem does not occur. `p.allow` is for one that only some versions of the browser report.
- Never wait for a time. Wait for what the user would see, with `waitUntil`. If the page itself waits for seconds, shorten that: `p.hurry` does it for the pauses after a lost connection, and `TestLazySection` for the first requests. Every step has a limit of 20 seconds, and the message contains the text that you gave it. It also names the requests that are open, says whether the browser and the page still answer, and the log has what the servers of all tests are answering then. With that, look for the part that is slow before you make a test lighter.
- The browser reaches only `127.0.0.1`, so a page that needs the internet fails.
- Start every test with `t.Parallel()`. All of them together should stay below 90 seconds on a computer that is not busy; the limit for one package is 3 min 30 s.
- To repeat a test that failed once: `go test -race -count=50 -run TestPause ./test/browser`. Find the cause of a test that fails now and then; do not run it again until it passes.

## Docs for users

`docs/user/` has the pages for the people who use tapeshelf: somebody at home with a NAS that runs Docker, who has an LTO drive or is about to buy a used one, and has never seen this project. They know what a NAS is, but maybe not LTFS, SAS or what a tape costs. `docs/user/README.md` lists the pages in their order and says for whom each is. `docs/install.md` is the first of them and stays where it is. The website of the project (tapeshelf-org/tapeshelf-org.github.io) shows a copy of the docs of one release, and nobody edits that copy. Everything else in `docs/` is for people who work on tapeshelf.

Rules for a page:

- Plain English, as in `docs/install.md`, and "you". A page goes through what you do in the order in which you do it, and each step says what you should see afterwards.
- **Bold is only for names on the screen**: a page, a tab, a heading, a button or a field, exactly as the application shows it, such as **Run test** or **Next: storage**. A page inside another one is a path with ` › `: **Settings › Notifications**. A text that the application makes with a value in it, such as "It becomes T001", goes into quotes. A warning is `> [!WARNING]` and a note `> [!NOTE]`, as on GitHub; the site shows both.
- **A picture** is `![what it shows](screenshots/<name>.png)` with the name of a picture of `make screenshots`, such as `08-Home.png` (`Screen.Image` in `test/browser/screenshots`): real pages in demo mode, never the mockups. GitHub shows only the text, because the pictures are not in git, so the text says what the picture shows. The site shows the picture, from `make screenshots-site`, without the box "Demo data".
- **Links** to other docs are relative links to their `.md` file, with `#` and the anchor of a heading: `[Install](../install.md#all-variables)`. Addresses of other servers are written in full, with `https://`.
- **No raw HTML**, except one comment: `<!-- hardware: what has to be measured -->` behind a sentence that is true only for the simulated drive, or that comes from a data sheet and not from a measurement. A number that nobody has measured has one too. tapeshelf-gho.19 replaces each with what the real drive showed, and then makes the check fail on any that is left. The site never shows the comments.
- **Follow the page against the program** before it is committed: `make run` with the simulated drive and empty folders, for what a new user sees and does, and `TAPESHELF_DEMO=1 make run` for the pages that the pictures show. Every name of a page and a button in it must have been on the screen. What could not be followed goes into `docs/hardware-runs.md`, "What else nobody has tried", and not into the page.
- **A page is for somebody who uses the released version 1.0.** It says nothing about how it was checked, about simulated drives, or that something was or was not tried with a real one, and it names no tested drive. What it says about drives is what tapeshelf is made for. The same holds for `docs/install.md`, the texts of the application, the product site and the README of the exporters. Advice that is right for every backup stays: test the drive first, read a tape back before you delete the originals, keep two copies.
- A change of the application that a page describes changes the page in the same commit.
- **A test runs the commands of a page.** A block with commands is marked `sh`, and `userdocs.Commands` returns those of a page, so the test needs no copy. `TestTheExampleOfARestore` (`test/e2e`) sends the requests of `restore.md`, `TestTheExamplesForScripts` (`cmd/tapeshelf`) those of `scripts.md`, and `TestReadingATapeWithoutTapeshelf` (`internal/ontape`) follows `without-tapeshelf.md` on a tape. Mark a block that is no command `text`.

`test/userdocs` checks every Markdown file of `docs/user` in `make ci`. Each check has a folder in its `testdata/bad` with one mistake, and `testdata/good` uses everything that is allowed.

| Check | Fails on |
| --- | --- |
| variables | a `TAPESHELF_` variable, also in code, that `internal/config` does not know |
| names | a part of a bold text that is no constant or string of `internal/web/copy` |
| links | a relative link to no file, or with `#` to no heading; a path that begins with `/` |
| pictures | a path other than `screenshots/<name>.png`, a name that `make screenshots` does not make, or no text |
| HTML | anything but the hardware comment outside of code, and a hardware comment without text |
| chains | a text that says of every chain that it is on one tape, such as "never on two tapes"; the settings of a collection decide that |
| for a release | a text about a simulated drive, a drive that was never used, or "What was tried", outside of code and comments |
| list | a page that `docs/user/README.md` does not link to |

The number of hardware comments is no failure yet. `make ci` prints it as its first line, `go test -v ./test/userdocs` logs it, and `make hardware-comments` lists them with their lines.

## Conventions

"Lint rules" below says what `make lint` checks. Follow the rest by hand. Format templates with `go -C tools/templ tool templ fmt ../../internal/web`.

- Templates get view models only (strings, ints, bools, URLs). No SQL, no `app` calls, no formatting in templates; formatting lives in `web/format`, wording in `web/copy`.
- One fragment name in four places: element id, `<hx-partial>` target, templ component, `GET /frag/<name>`. `live.Add` has it once; `jobs-queue` is `jobs.Queue` and `GET /frag/jobs-queue`.
- A screen has the files of `internal/web/pages/jobs`. See "Add a screen".
- Actions are `POST /<area>/<id>/<verb>` with an API twin under `/api/v1`; both call one `app` method. See "Buttons and endpoints".
- Every web route is registered in `internal/web/screens_<area>.go` and has a builder in `internal/web/routes`.
- htmx 4, not 2: one SSE connection in the shell via `hx-sse:connect`, updates arrive as `<hx-partial>` and are swapped with `outerMorph`; 4xx/5xx responses are swapped, so the error of an action is a `<hx-partial>` for the message next to the fragment. See "htmx", "Live fragments", "Answers" and "The event stream".
- CSS: `tokens.css` + one hand-written `app.css`.

### Dependencies

`docs/dependencies.md` lists everything that comes from others, with its version, its licence and the day on which the licence was read. When you add or upgrade something:

1. Read the licence text of exactly that version, not a badge or a web page about it. `go list -m -f '{{.Dir}}' <module>` prints the folder of a Go module. A licence other than MIT, BSD, ISC, 0BSD or Apache-2.0 in the binary is the owner's decision.
2. Add or change the row. The heading of the table names its file, such as `tools/sqlc/go.mod`. Indirect modules need a row too, because they are in the binary as well. `make lint` names every row that is missing or wrong, with the version.
3. Pin it: a version in `go.mod` or `package.json`, a digest for a base image, a commit for source code. Only Debian packages follow their release, for security fixes.
4. A font or a minified script keeps its name ending (`.min.js`), comes with a `<name>-LICENSE.txt`, and goes into the table "Files from others".

### Lint rules

`make lint` reports everything in one run. It runs gofmt, `templ fmt`, `go vet` (also on the files of the extended tiers, with the tags of `test/budget.yml`), [staticcheck](https://staticcheck.dev/docs/checks), the upgrade check of htmx, a comparison of the vendored scripts with their npm packages, and these rules of `tools/lint`:

| Rule | Fails on |
| --- | --- |
| `imports` | an import against "Import directions", in Go files and templates; a function of a domain in `web` or `api`; a package without a place |
| `sql` | a database driver, `database/sql` or a `.sql` file outside `internal/store`. `sql.ErrNoRows` and the `sql.Null…` types are allowed |
| `package-names` | a package named `utils` or `helpers` |
| `template-imports` | a `.templ` file that imports `web/format` or a package outside `web` |
| `styles` | `style=`, a `<style>` element or a `css` block in a template; a style sheet besides `tokens.css`, `app.css` and the one of `summaryview` |
| `colours` | a colour under `internal/web` outside `tokens.css`: in CSS, in an attribute such as `fill`, or as a string in Go and JavaScript |
| `hx-attributes` | `hx-*` outside `ui/hx.templ`, `internal/web/layout`, `<hx-partial>` and fragment roots; `hx-sse:connect` outside `internal/web/layout`; attributes that htmx runs as JavaScript: `hx-on…`, a condition in `hx-trigger`, a value with `js:` |
| `one-component` | the address `routes.BlankTapes()` under `internal/web` outside `jobs/blank.go` and `jobs/blank.templ`, `routes` and tests; a field `confirm` or `ui.ConfirmField` as a name in a template outside `ui.TypedWord` |
| `htmx2` | `sse-swap`, `sse-connect`, `hx-disable` and camelCase event names such as `htmx:afterSwap` |
| `fragment-names` | two components whose fragment roots have the same id |
| `dependencies` | a module in a `go.mod`, a package in a `package.json` or a file of another project that is missing in `docs/dependencies.md`, has another version or content there, or is listed but gone |
| `parallel-tests` | a test that is not parallel although a case of it is, unless the comment above it has a line `Not parallel:` with a reason; such a line above a parallel test |

- A fragment root is the outermost element of a component, if it has an `id`. An `if` or a `switch` may be around it.
- The rules do not look at `testdata`, at files that end in `.min.js`, or at colours in SVG files and tests.
- The upgrade check finds more syntax of htmx 2 but misses attributes inside an `if` in a tag. `make lint` skips it when `npm`, Node.js or Python 3 is missing or the package cannot be installed, and the comparison of the scripts when it cannot install the packages; `make ci` fails then.
- `parallel-tests` follows each test through helpers, rigs and tables, also into other packages. It does not know which conditions are true, and it accepts a group of cases that waits for its own cases inside a parallel test.
- No comment turns a rule off, except that `parallel-tests` accepts a reason, because only the author knows what a test changes. If a rule is wrong, change the rule and its fixtures, in a change of its own.

To add a rule:

1. Write the convention into this file. A rule never checks something that is not written here.
2. Add a function and an entry in `rules` in `tools/lint/rules.go`, with the heading in this file that explains it. The message says what is wrong and what to do instead. Use the parsed code in `tree`; matching text also finds comments.
3. Add `tools/lint/testdata/<rule>/bad` with violations and `want.txt`, and `clean` with code that is similar but allowed.
4. Add a row to the table above. Tests fail when the fixtures or the row are missing.

## Forbidden

- A package named `utils` or `helpers`.
- A new dependency or UI primitive as a side effect of another change.
- SQL outside `internal/store`.
- `style=` in templates, a hex colour outside `tokens.css`, Tailwind.
- htmx 2 syntax: `sse-swap`, `sse-connect`, camelCase event names, and `hx-disable`, which has another meaning now; see "htmx".
- `hx-*` attributes outside the `web/ui` helpers, fragment roots and the shell, and everywhere those that need `eval`: `hx-on…`, conditions in `hx-trigger`, `js:`.
- Importing `store/gen` under `web`, or `web/format` from a `.templ` file.
- Two fragments with the same name.
- npm in the build (it may be used only in CI checks and for the text of a release).
- Editing generated code by hand, or committing it stale.

## Anti-patterns

- sqlc rows or domain structs passed straight into templates.
- Formatting in templates, or a second formatter in JS. The only exception is `photogrid.js`, which also works on a tape without a server; a browser test compares its sizes with `format.Bytes`.
- A generic "render any table" component driven by reflection or config; write the three or four real tables.
- Fragments that swap large page regions "to be safe"; swap the smallest named unit.
- Out-of-band swaps scattered through handlers; if several places must change, emit an event and let SSE do it.
- A second SSE connection per widget; keep the one in the shell.
- Business rules in handlers (thresholds, "can this tape be closed"); they belong in `plan`, `collection` or `job`.
- API handlers that compute things themselves instead of calling `app`.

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


> **Architecture in one line:** Issues live in a local Dolt database
> (`.beads/dolt/`); cross-machine sync uses `bd dolt push/pull` (a
> git-compatible protocol), stored under `refs/dolt/data` on your git
> remote — separate from `refs/heads/*` where your code lives.
> `.beads/issues.jsonl` is a passive export, not the wire protocol.
>
> See [sync-concepts](https://github.com/gastownhall/beads/blob/main/docs/core-concepts/sync-concepts.md)
> for the one-screen overview and anti-patterns (don't treat JSONL as the
> source of truth; don't `bd import` during normal operation; don't
> reach for third-party Dolt hosting before trying the default).

## Quick Reference

```bash
bd ready              # Find available work
bd show <id>          # View issue details
bd update <id> --claim  # Claim work atomically
bd close <id>         # Complete work
bd dolt push          # Push beads data to remote
```

## Non-Interactive Shell Commands

**ALWAYS use non-interactive flags** with file operations to avoid hanging on confirmation prompts.

Shell commands like `cp`, `mv`, and `rm` may be aliased to include `-i` (interactive) mode on some systems, causing the agent to hang indefinitely waiting for y/n input.

**Use these forms instead:**
```bash
# Force overwrite without prompting
cp -f source dest           # NOT: cp source dest
mv -f source dest           # NOT: mv source dest
rm -f file                  # NOT: rm file

# For recursive operations
rm -rf directory            # NOT: rm -r directory
cp -rf source dest          # NOT: cp -r source dest
```

**Other commands that may prompt:**
- `scp` - use `-o BatchMode=yes` for non-interactive
- `ssh` - use `-o BatchMode=yes` to fail instead of prompting
- `apt-get` - use `-y` flag
- `brew` - use `HOMEBREW_NO_AUTO_UPDATE=1` env var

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

<!-- BEGIN BEADS CODEX SETUP: generated by bd setup codex -->
## Beads Issue Tracker

Use Beads (`bd`) for durable task tracking in repositories that include it. Use the `beads` skill at `.agents/skills/beads/SKILL.md` (project install) or `~/.agents/skills/beads/SKILL.md` (global install) for Beads workflow guidance, then use the `bd` CLI for issue operations.

### Quick Reference

```bash
bd ready                # Find available work
bd show <id>            # View issue details
bd update <id> --claim  # Claim work
bd close <id>           # Complete work
bd prime                # Refresh Beads context
```

### Rules

- Use `bd` for all task tracking; do not create markdown TODO lists.
- Run `bd prime` when Beads context is missing or stale. Codex 0.129.0+ can load Beads context automatically through native hooks; use `/hooks` to inspect or toggle them.
- Keep persistent project memory in Beads via `bd remember`; do not create ad hoc memory files.

**Architecture in one line:** issues live in a local Dolt DB; sync uses `refs/dolt/data` on your git remote; `.beads/issues.jsonl` is a passive export. See https://github.com/gastownhall/beads/blob/main/docs/core-concepts/sync-concepts.md for details and anti-patterns.
<!-- END BEADS CODEX SETUP -->
