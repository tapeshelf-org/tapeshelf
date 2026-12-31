# Dependencies

What tapeshelf uses from others: the version, the licence, what it is for, and whether we pass it on. "Checked" is the day on which somebody read the licence text of exactly that version: the files in the module cache for Go modules, `/usr/share/doc/<package>/copyright` for Debian packages, and the repository at the pinned version for the rest.

`make lint` compares the tables whose heading names a file, and the table of files at the end, with what is really used. It finds an entry that is missing, one that is not needed any more, and a wrong version. The other tables are kept by hand.

## Go modules in the binary (`go.mod`)

They are compiled into `/usr/local/bin/tapeshelf`, the only thing in the image that is built from Go code.

Indirect modules have a row like the direct ones, because they are in the binary as well and their licences ask for the same. `go.mod` names every module that a package of ours is compiled from, so this stays complete. Modules that only appear in `go list -m all` or in `go.sum` are never compiled and are not listed.

| Module | Version | Licence | How it is used | Checked |
| --- | --- | --- | --- | --- |
| github.com/a-h/templ | v0.3.1118 | MIT | the HTML templates of the user interface | 2026-12-19 |
| github.com/boombuler/barcode | v1.1.1 | MIT | `internal/label` gets the modules of QR codes from its package `qr` | 2026-12-19 |
| github.com/dustin/go-humanize | v1.1.0 | MIT | through `modernc.org/libc` | 2026-12-19 |
| github.com/eclipse/paho.golang | v0.23.0 | EDL-1.0, which is BSD-3-Clause, or EPL-2.0. We use it under the EDL | through shoutrrr, for `mqtt://` | 2026-12-19 |
| github.com/google/uuid | v1.6.0 | BSD-3-Clause | through `modernc.org/libc` | 2026-12-19 |
| github.com/gorilla/websocket | v1.5.3 | BSD-2-Clause | through paho.golang | 2026-12-19 |
| github.com/klauspost/compress | v1.20.5 | BSD-3-Clause; the checksum in `zstd/internal/xxhash` is MIT. The Apache-2.0 parts are not compiled | only the package `zstd`: `internal/catalog/backup` compresses the copies of the catalog for the NAS and the tapes, and `internal/ontape` the manifest of a tape | 2026-12-19 |
| github.com/mattn/go-colorable | v0.1.16 | MIT | through shoutrrr | 2026-12-19 |
| github.com/mattn/go-isatty | v0.0.24 | MIT | through shoutrrr | 2026-12-19 |
| github.com/nicholas-fedor/shoutrrr | v0.18.0 | MIT; `pkg/color` also has the copyright of Fatih Arslan (MIT) | `internal/notify` sends to ntfy and to the services in `TAPESHELF_NOTIFY_URLS` | 2026-12-19 |
| github.com/phpdave11/gofpdi | v1.0.14-0.20211212211723-1f10f9844311 | MIT | through gopdf | 2026-12-19 |
| github.com/pkg/errors | v0.8.1 | BSD-2-Clause | through gopdf | 2026-12-19 |
| github.com/remyoudompheng/bigfft | v0.0.0-20230129092748-24d4a6f8daec | BSD-3-Clause | through `modernc.org/mathutil` | 2026-12-19 |
| github.com/signintech/gopdf | v0.39.1 | MIT | `internal/label` writes the PDF and reads the widths of the fonts | 2026-12-19 |
| golang.org/x/net | v0.62.0 | BSD-3-Clause | through paho.golang; also in the golden tests | 2026-12-19 |
| golang.org/x/sys | v0.50.0 | BSD-3-Clause | system calls: tape drives, mounts, free space | 2026-12-19 |
| golang.org/x/term | v0.47.0 | BSD-3-Clause | through shoutrrr | 2026-12-19 |
| golang.org/x/text | v0.43.0 | BSD-3-Clause | `internal/label` joins letters and accents with `unicode/norm`, and its package `printing` sorts the list on an insert with `collate` | 2026-12-19 |
| modernc.org/libc | v1.80.1 | BSD-3-Clause; contains musl (MIT) and others, listed in its `LICENSE-3RD-PARTY.md` | through `modernc.org/sqlite`, which needs exactly this version. Tests also use it to give SQLite its memory | 2026-12-19 |
| modernc.org/mathutil | v1.7.1 | BSD-3-Clause | through `modernc.org/libc` | 2026-12-19 |
| modernc.org/memory | v1.12.1 | BSD-3-Clause, also the parts from Go and mmap-go | through `modernc.org/libc`, and in tests for the memory of SQLite | 2026-12-19 |
| modernc.org/sqlite | v1.64.0 | BSD-3-Clause; SQLite itself is in the public domain. `vec`, which is MIT, is not compiled | the database. `LICENSE-3RD-PARTY.md` has the texts of everything that it brings into the binary | 2026-12-19 |

The binary also contains the runtime and the standard library of Go, which are BSD-3-Clause. Their version is the one of the `golang` image in `Dockerfile`, 1.27.5.

`go version -m` prints the modules in a binary. `barcode`, `gopdf` and what they bring are missing there until the program uses `internal/label`.

## Go modules only for tests and tools (`go.mod`)

They are not in the binary of the image and not passed on.

| Module | Version | Licence | How it is used | Checked |
| --- | --- | --- | --- | --- |
| github.com/a-h/parse | v0.0.42 | MIT | `tools/lint` reads templates, through the parser of templ | 2026-12-19 |
| github.com/chromedp/cdproto | v0.161.4 | MIT | through chromedp | 2026-12-19 |
| github.com/chromedp/chromedp | v0.24.8 | MIT | the browser tests and `make screenshots` | 2026-12-19 |
| github.com/go-json-experiment/json | v0.0.0-20260213210345-44df1a37e875 | BSD-3-Clause | through chromedp | 2026-12-19 |
| github.com/ncruces/go-strftime | v1.1.0 | MIT | through `modernc.org/libc`, only on macOS, so not in the image | 2026-12-19 |
| github.com/santhosh-tekuri/jsonschema/v6 | v6.0.3 | Apache-2.0 | the contract tests of the API | 2026-12-19 |
| go.yaml.in/yaml/v4 | v4.0.0 | Apache-2.0; the files ported from libyaml are MIT | the contract tests of the API and `tools/testbudget` | 2026-12-19 |

## What the user interface contains (`tools/htmx/package.json`)

Embedded in the binary. The files are in the table "Files from others" below. `tools/htmx` also installs the packages for checks in `make lint`; the build never uses npm.

| Package | Version | Licence | How it is used | Checked |
| --- | --- | --- | --- | --- |
| [htmx.org](https://github.com/bigskysoftware/htmx) | 4.0.2 | 0BSD (Zero-Clause BSD), which asks for nothing | htmx and eleven extensions in one file on every page, of which only `hx-sse` is turned on. `make lint` runs the upgrade check of the package | 2026-12-19 |
| [sortablejs](https://github.com/SortableJS/Sortable) | 1.15.7 | MIT | dragging in `ui.SortableList` | 2026-12-19 |

## Fonts

Embedded in the binary, in `internal/web/static/fonts` for the user interface and in `internal/label/fonts` for labels. The OFL asks that its text goes with the fonts: it is next to them, also in the binary, and a running server delivers it at `/static/<version>/fonts/Inter-LICENSE.txt`.

| Font | Version | Licence | How it is used | Checked |
| --- | --- | --- | --- | --- |
| [Inter](https://github.com/rsms/inter) | 4.1 | OFL-1.1 | all words; a label PDF has only the letters that it uses | 2026-12-19 |
| [JetBrains Mono](https://github.com/JetBrains/JetBrainsMono) | 2.304 | OFL-1.1 | numbers and names of tapes | 2026-12-19 |

## Photos of demo mode

Embedded in the binary, in `internal/app/fixture/previews`: 20 photos from Wikimedia Commons as previews of 160 px, 96 KB in all, for the page Photos of demo mode and the screenshots of the site. Each one is CC0 1.0, which asks for nothing; Commons was the place where the licence of each was read, on 2026-12-21. `CREDITS.md` next to them names the page, the author and the change of each, and `TestEveryPreviewHasCredits` fails for a picture without a line there or with another licence. Only CC0 and the public domain are allowed, so that neither the repository nor the site owes a credit next to each picture. The covers of the summaries in demo mode stay drawn, because real cover art is not free.

## Programs in the image

`Dockerfile` pins the base images by digest and LTFS by commit. It takes Debian packages in the version that Debian has on the day of the build, on purpose, so that a rebuild gets security fixes. The versions below are those of the day of the check, for `linux/amd64`. `dpkg-query --show` in the image prints those of a build.

| Program | Version | Licence | How it is used | Checked |
| --- | --- | --- | --- | --- |
| [LTFS](https://github.com/LinearTapeFileSystem/ltfs) | 2.4.9.0, commit `efc9e3a5c498` | BSD-3-Clause; its `NOTICES` adds the queue macros of BSD | built from source without changes: `ltfs`, `mkltfs`, `ltfsck`. The texts are in `/usr/local/share/doc/ltfs` | 2026-12-19 |
| [uthash](https://github.com/troydhanson/uthash) | commit `2031adfd8cd6`, the submodule of LTFS | BSD-1-Clause | compiled into LTFS; text next to that of LTFS | 2026-12-19 |
| [Debian](https://www.debian.org) `stable-slim` | 13.8 (trixie), digest `cca278b81870` | many, mostly GPL, LGPL, BSD and MIT | the base of the image: 78 packages | 2026-12-19 |
| `ffmpeg` | 7:7.1.6-0+deb13u1 | GPL-2+: built with `--enable-gpl`. It loads `libcdio19t64`, which is GPL-3+ | frames of videos for previews, as a program of its own | 2026-12-19 |
| `libvips-tools`, `libvips42t64` | 8.16.1-1+deb13u2 | LGPL-2.1+. The library loads `libimagequant0` (GPL-3+) and `libfftw3-double3` (GPL-2+), and for PDF files `libpoppler147` (GPL-2 or GPL-3) | `vipsthumbnail` makes previews, as a program of its own | 2026-12-19 |
| `libimage-exiftool-perl` | 13.25+dfsg-1 | Artistic or GPL-1+; `BZZ.pm` is GPL-1+ only, the place names are CC-BY-4.0 from GeoNames | `exiftool` reads data and previews in photos, as a program of its own | 2026-12-19 |
| `libfuse2t64` | 2.9.9-9 | LGPL-2 | LTFS loads it | 2026-12-19 |
| `libicu76` | 76.1-4 | MIT | LTFS loads it | 2026-12-19 |
| `libxml2` | 2.12.7+dfsg+really2.9.14-2.1+deb13u3 | MIT, parts ISC | LTFS loads it | 2026-12-19 |
| `libuuid1` | 2.41.5-0+deb13u1 | BSD-3-Clause | LTFS loads it | 2026-12-19 |
| `tini` | 0.19.0-3+b8 | MIT | the first process of the container | 2026-12-19 |
| `ca-certificates` | 20250419+deb13u1 | GPL-2+; the list of Mozilla is MPL-2.0 | to check the certificates of servers | 2026-12-19 |
| `tzdata` | 2026f-0+deb13u1 | public domain | time zones | 2026-12-19 |

The image has 364 packages from 255 source packages. All come from the section `main` of Debian, whose rules allow only software that may be passed on, also for money. The check covered the licence fields in the copyright files of the packages in the table, and a search through those of all others. 70 packages have a file without such fields; those were not read.

## The image of the public demo

The stage `demo` of `Dockerfile` has the program and nothing else, not even Debian, so it brings nothing that is not listed above. It goes only to the registry of the host that runs the demo, and nobody else gets it; see [public-demo.md](public-demo.md). If it is ever published, "Texts for the binary" below applies to it, and the source of tapeshelf. The texts are not in it: it has no files but the program.

## The image for exporters

`kit/Dockerfile` of [tapeshelf-org/exporters](https://github.com/tapeshelf-org/exporters) is for people who run an exporter beside tapeshelf; see [exporters.md](exporters.md). They build it themselves, and nothing of it is in the image of tapeshelf. Its copy in `test/exporters/kit` is what `make test-vtl` builds; keep the two the same.

| Program | Version | Licence | How it is used | Checked |
| --- | --- | --- | --- | --- |
| [Python](https://hub.docker.com/_/python) `3.14-slim` | 3.14.11 on Debian 13.8, digest `f184ac0582d6` | PSF-2.0 with the licences of its older versions, in `/usr/local/lib/python3.14/LICENSE.txt`; Debian as above | runs an exporter. The kit uses only its standard library | 2026-12-20 |

## Tools for the build and the checks

Nothing here is in the image. The modules of `sqlc`, `templ` and `staticcheck` are pinned by their own `go.mod` and checked against `go.sum`; `make gen` and `make lint` use no installed copy.

| Tool | Version | Licence | How it is used | Checked |
| --- | --- | --- | --- | --- |
| [Go](https://go.dev) | 1.27.5 in the containers, by digest; any version from 1.26.0 on elsewhere | BSD-3-Clause | compiles everything. `gofmt` and `go vet` come with it | 2026-12-19 |
| [actions/checkout](https://github.com/actions/checkout) | v7.0.1, commit `3d3c42e5aac5ba805825da76410c181273ba90b1` | MIT | gets the source in `.github/workflows/ci.yml` | 2026-12-22 |
| [actions/cache](https://github.com/actions/cache) | v6.1.0, commit `55cc8345863c7cc4c66a329aec7e433d2d1c52a9` | MIT | keeps the caches of Go and npm between the runs of that workflow | 2026-12-22 |
| [actions/upload-artifact](https://github.com/actions/upload-artifact) | v7.0.2, commit `cf430e030ddbb5b0abf93d22962f4752f3646cd9` | MIT | keeps the budget report of each run of that workflow | 2026-12-22 |
| [OpenAPI schema](https://spec.openapis.org/oas/3.1/schema/2025-11-23) | 3.1, 2025-11-23 | Apache-2.0 | `internal/api/testdata/openapi-3.1-schema.json`, an exact copy, only in a test | 2026-12-19 |
| [mhvtl](https://github.com/markh794/mhvtl) | commit `6b22cc8b796e1c9cad9793ce8b85e12d8d634428` of 2026-12-19, after 1.8-0, which crashes with an HP LTO-5 drive | GPL-2 for the kernel module, GPL-2+ for the programs | the virtual tape drives for `make test-vtl`. `test/vm/guest.sh` compiles it inside the VM; nothing of it is in our code or in the image | 2026-12-19 |
| [Debian](https://cloud.debian.org/images/cloud/) `generic` cloud image | 13 (trixie), build 20261217-2695, by SHA-512 | many, mostly GPL, LGPL, BSD and MIT | the system of the VM for `make test-vtl`, with Docker and a compiler from its packages. It stays on the computer that runs the test | 2026-12-19 |

Not pinned, because the machine provides them: `npm`, Node.js and Python 3 for one check of `make lint`, for the tests of the exporters and to install git-cliff, `zstd` and `sqlite3` for the test that follows the README of a tape, `curl` for the tests of the examples for API tokens and exporters, `exiftool`, `vipsthumbnail` and `ffmpeg` for the tests of the previews, Chrome or Chromium from version 132 on, QEMU for `make test-vtl`, Docker and git. `test/linux/Dockerfile` takes them from Debian. The job that publishes a version uses `skopeo`, `jq` and the GitHub CLI of GitHub's runner. The packages that compile LTFS come from Debian, as those in the image do.

### git-cliff (`tools/releasenotes/package.json`)

It lists the changes in the text of a GitHub release ("The text of a release" in `AGENTS.md`). Each package has only the program for one system, and npm installs the one that fits and compares it with the SHA-512 in the lock file. On 2026-12-31, the four programs were the same, byte for byte, as those in the release archives of the project on GitHub, which also have the licence texts. We pass on none of them.

| Package | Version | Licence | Checked |
| --- | --- | --- | --- |
| [git-cliff-darwin-arm64](https://github.com/orhun/git-cliff) | 2.14.2 | MIT or Apache-2.0. We use it under the MIT | 2026-12-31 |
| [git-cliff-darwin-x64](https://github.com/orhun/git-cliff) | 2.14.2 | MIT or Apache-2.0. We use it under the MIT | 2026-12-31 |
| [git-cliff-linux-arm64](https://github.com/orhun/git-cliff) | 2.14.2 | MIT or Apache-2.0. We use it under the MIT | 2026-12-31 |
| [git-cliff-linux-x64](https://github.com/orhun/git-cliff) | 2.14.2 | MIT or Apache-2.0. We use it under the MIT | 2026-12-31 |

To upgrade it, set the new version in all four lines of `package.json`, run `npm install --prefix tools/releasenotes --package-lock-only --ignore-scripts`, and change the rows.

### sqlc (`tools/sqlc/go.mod`)

The MPL-2.0 of `mysql` asks nothing of us, because we neither change nor pass on that module.

| Module | Version | Licence | Checked |
| --- | --- | --- | --- |
| cel.dev/expr | v0.25.2 | Apache-2.0 | 2026-12-31 |
| filippo.io/edwards25519 | v1.1.1 | BSD-3-Clause | 2026-12-19 |
| github.com/antlr4-go/antlr/v4 | v4.13.1 | BSD-3-Clause | 2026-12-19 |
| github.com/coreos/go-semver | v0.3.1 | Apache-2.0, with a NOTICE | 2026-12-19 |
| github.com/cubicdaiya/gonp | v1.0.4 | MIT | 2026-12-19 |
| github.com/davecgh/go-spew | v1.1.1 | ISC | 2026-12-19 |
| github.com/fatih/structtag | v1.2.0 | BSD-3-Clause | 2026-12-19 |
| github.com/go-sql-driver/mysql | v1.9.3 | MPL-2.0 | 2026-12-19 |
| github.com/google/cel-go | v0.29.0 | Apache-2.0 and BSD-3-Clause | 2026-12-31 |
| github.com/inconshreveable/mousetrap | v1.1.0 | Apache-2.0 | 2026-12-19 |
| github.com/jackc/pgpassfile | v1.0.0 | MIT | 2026-12-19 |
| github.com/jackc/pgservicefile | v0.0.0-20240606120523-5a60cdf6a761 | MIT | 2026-12-19 |
| github.com/jackc/pgx/v5 | v5.9.2 | MIT | 2026-12-19 |
| github.com/jackc/puddle/v2 | v2.2.2 | MIT | 2026-12-19 |
| github.com/jinzhu/inflection | v1.0.0 | MIT | 2026-12-19 |
| github.com/ncruces/go-sqlite3 | v0.32.0 | MIT | 2026-12-19 |
| github.com/ncruces/julianday | v1.0.0 | MIT | 2026-12-19 |
| github.com/pganalyze/pg_query_go/v6 | v6.2.2 | BSD-3-Clause; parts of PostgreSQL under its licence | 2026-12-19 |
| github.com/pingcap/errors | v0.11.5-0.20250523034308-74f78ae071ee | BSD-2-Clause | 2026-12-19 |
| github.com/pingcap/failpoint | v0.0.0-20240528011301-b51a646c7c86 | Apache-2.0 | 2026-12-19 |
| github.com/pingcap/log | v1.1.0 | Apache-2.0 | 2026-12-19 |
| github.com/pingcap/tidb/pkg/parser | v0.0.0-20260418072757-ce92298d1124 | Apache-2.0 | 2026-12-19 |
| github.com/riza-io/grpc-go | v0.2.0 | MIT | 2026-12-19 |
| github.com/spf13/cobra | v1.10.2 | Apache-2.0 | 2026-12-19 |
| github.com/spf13/pflag | v1.0.10 | BSD-3-Clause | 2026-12-19 |
| github.com/sqlc-dev/doubleclick | v1.0.0 | MIT | 2026-12-19 |
| github.com/sqlc-dev/sqlc | v1.31.1 | MIT | 2026-12-19 |
| github.com/tetratelabs/wazero | v1.11.0 | Apache-2.0, with a NOTICE | 2026-12-19 |
| github.com/wasilibs/go-pgquery | v0.0.0-20250409022910-10ac41983c07 | MIT; parts are BSD-3-Clause, see its `NOTICE.txt` | 2026-12-19 |
| github.com/wasilibs/wazero-helpers | v0.0.0-20240620070341-3dff1577cd52 | MIT | 2026-12-19 |
| go.uber.org/atomic | v1.11.0 | MIT | 2026-12-19 |
| go.uber.org/multierr | v1.11.0 | MIT | 2026-12-19 |
| go.uber.org/zap | v1.27.0 | MIT | 2026-12-19 |
| go.yaml.in/yaml/v3 | v3.0.4 | MIT and Apache-2.0, with a NOTICE | 2026-12-31 |
| golang.org/x/exp | v0.0.0-20250620022241-b7579e27df2b | BSD-3-Clause | 2026-12-19 |
| golang.org/x/net | v0.58.0 | BSD-3-Clause | 2026-12-31 |
| golang.org/x/sync | v0.22.0 | BSD-3-Clause | 2026-12-31 |
| golang.org/x/sys | v0.47.0 | BSD-3-Clause | 2026-12-31 |
| golang.org/x/text | v0.41.0 | BSD-3-Clause | 2026-12-31 |
| google.golang.org/genproto/googleapis/api | v0.0.0-20260526163538-3dc84a4a5aaa | Apache-2.0 | 2026-12-31 |
| google.golang.org/genproto/googleapis/rpc | v0.0.0-20260526163538-3dc84a4a5aaa | Apache-2.0 | 2026-12-31 |
| google.golang.org/grpc | v1.83.2 | Apache-2.0, with a NOTICE | 2026-12-31 |
| google.golang.org/protobuf | v1.36.11 | BSD-3-Clause | 2026-12-19 |
| gopkg.in/natefinch/lumberjack.v2 | v2.2.1 | MIT | 2026-12-19 |
| gopkg.in/yaml.v3 | v3.0.1 | MIT and Apache-2.0 | 2026-12-19 |

### templ (`tools/templ/go.mod`)

The version must be the same as that of `github.com/a-h/templ` in the binary.

| Module | Version | Licence | Checked |
| --- | --- | --- | --- |
| github.com/a-h/parse | v0.0.42 | MIT | 2026-12-19 |
| github.com/a-h/templ | v0.3.1118 | MIT; `lsp` is BSD-3-Clause | 2026-12-19 |
| github.com/andybalholm/brotli | v1.3.0 | MIT; `flate` is BSD-3-Clause | 2026-12-19 |
| github.com/cenkalti/backoff/v4 | v4.3.0 | MIT | 2026-12-19 |
| github.com/cli/browser | v1.3.0 | BSD-2-Clause | 2026-12-19 |
| github.com/fatih/color | v1.19.0 | MIT | 2026-12-19 |
| github.com/fsnotify/fsnotify | v1.10.1 | BSD-3-Clause | 2026-12-19 |
| github.com/mattn/go-colorable | v0.1.16 | MIT | 2026-12-19 |
| github.com/mattn/go-isatty | v0.0.24 | MIT | 2026-12-19 |
| github.com/natefinch/atomic | v1.0.1 | MIT | 2026-12-19 |
| golang.org/x/mod | v0.43.0 | BSD-3-Clause | 2026-12-19 |
| golang.org/x/net | v0.62.0 | BSD-3-Clause | 2026-12-19 |
| golang.org/x/sync | v0.25.0 | BSD-3-Clause | 2026-12-19 |
| golang.org/x/sys | v0.50.0 | BSD-3-Clause | 2026-12-19 |
| golang.org/x/tools | v0.52.0 | BSD-3-Clause | 2026-12-19 |

### staticcheck (`tools/staticcheck/go.mod`)

| Module | Version | Licence | Checked |
| --- | --- | --- | --- |
| github.com/BurntSushi/toml | v1.4.1-0.20240526193622-a339e1f7089c | MIT | 2026-12-19 |
| golang.org/x/exp/typeparams | v0.0.0-20231108232855-2478ac86f678 | BSD-3-Clause | 2026-12-19 |
| golang.org/x/mod | v0.41.0 | BSD-3-Clause | 2026-12-19 |
| golang.org/x/sync | v0.23.0 | BSD-3-Clause | 2026-12-19 |
| golang.org/x/tools | v0.51.0 | BSD-3-Clause | 2026-12-19 |
| honnef.co/go/tools | v0.8.2 | MIT; others in `LICENSE-THIRD-PARTY` | 2026-12-19 |

## Passing on the image

Nobody gets an image from us today: whoever runs `make image` builds it for themselves. Then none of the duties below apply. The owner has decided that the image becomes public with v1.0.0-rc1, and that the source goes into an OCI artifact beside it for each release. GitHub Actions does that for the tag of a version ("The image" in `AGENTS.md`); there was none yet, so nothing is published. This is how we read the licences, not the advice of a lawyer.

- **Texts for the binary: done.** MIT and BSD ask for their copyright lines and texts with every copy. `/usr/local/share/doc/tapeshelf` in the image has three files: `LICENSE` is ours, `THIRD-PARTY.txt` has the texts of Go, of every Go module in the binary, of the original author of shoutrrr, and of the fonts and scripts, and `SOURCE.txt` says where the source of this version is. To read them without starting anything: `docker run --rm --pull never --entrypoint cat tapeshelf/tapeshelf /usr/local/share/doc/tapeshelf/THIRD-PARTY.txt`. `tools/licences` makes the last two in the image build, from the module cache and the packages that are really compiled. A module without a licence file stops the build, and `make test-image` compares the texts with the modules that the binary names.
- **Source code for GPL and LGPL: prepared, not published yet.** The image contains programs under them, in Debian's base already: `bash` and `coreutils`, not only `ffmpeg`. Whoever passes on the image must also offer the source of exactly these versions. GPL-3 lets us point to the server of somebody else as long as the source is there; GPL-2 wants it at the same place as the image, or a written offer that is valid for three years. The mirrors of Debian delete old versions; https://snapshot.debian.org keeps them. `make image-sources` collects the source of an image; see "The artifact with the sources" below.
- **What is fine already.** The slim image of Debian keeps every `copyright` file and the common licences; all 364 packages had theirs. The texts of LTFS are in the image.
- **tapeshelf itself.** It runs `ffmpeg`, `vipsthumbnail`, `exiftool` and LTFS as separate programs and links none of them, so the GPL-2 of some of them does not conflict with our licence. tapeshelf has the AGPL-3.0, and the licences of everything in the binary allow that. An image must come with our source as well, or with a link to exactly the version in it: the artifact has it, and `SOURCE.txt` the link. The source of the Go modules is not in the artifact. Their licences do not ask for it, and `go.mod` and `go.sum` name exactly what was compiled. Whether the AGPL asks it of somebody else who passes on the image, we did not look into.
- **Patents.** Debian's `ffmpeg` can decode and encode H.264 and H.265, which are covered by patents in some countries. A licence for the program says nothing about them. We did not look into this, and it stays open.
- **Copyright files that nobody read.** 70 packages have one without the fields that a program can read; see "Programs in the image". They come from `main` like the others, and their source is in the artifact too.

### The artifact with the sources

`make image-sources IMAGE=<image> SOURCES=<new folder>` writes it to a folder in the OCI layout and pushes nothing. On 2026-12-31, for `linux/amd64`, it took a minute and a quarter for 1.5 GB: 1,034 files of 322 source packages, 255 of them for what is installed and 67 only because parts of them were built in.

- **What is in it:** a tar file for each source package of Debian, with its `.dsc` and the files that this names; one for LTFS with its submodule, at the commit in `Dockerfile`, which we do not patch; one for tapeshelf at the commit of the image; and `SOURCES.tsv`, which lists package, version, file, size and SHA-256 for the Debian packages. It has all packages and not only those under GPL, because that is simpler and certainly enough. The licence of each is in its source and in the image.
- **Which packages:** those in `/var/lib/dpkg/status` of the image, by their source package and its version. Some contain parts of others, which Debian names in `Built-Using` and `Static-Built-Using`, such as the libraries in a program written in Rust. Their source is there too.
- **Where they come from:** the mirror of Debian, its server for security updates, and snapshot.debian.org for what is gone there. One file at a time, with a pause before another try. The files must have the checksums in the `.dsc`. The signature of the `.dsc` is not checked: for that one we trust HTTPS and the server.
- **It fails** if one source cannot be found, or if the version of the image is no commit here, which is so for `-dirty`.
- **Each source is a layer** that is the same byte for byte in every run, so a registry gets only what is new since the last release. It is no image for `docker pull`, because Docker allows 127 layers at most. `oras pull` saves the layers as files.
- **Another processor:** the tool never starts the image, so it may be for any. An image for ARM can have other packages and other versions in `Built-Using`, so each architecture that is published needs an artifact of its own, with a tag of its own.

### The steps to publish

[release.md](release.md) has all steps of a release; these are the ones for the image.

GitHub Actions does the work, in the order that the licences need; "The image" in `AGENTS.md` describes it. **Every public image needs its source**, so never push one by hand. This is left for a person.

**Before the first version**, the owner, once:

1. Look at https://github.com/orgs/tapeshelf-org/packages. If there is a package `tapeshelf` already, delete it: its images have no sources, and they would become public with the new ones.
2. In the settings of the organisation, under Packages, "Package creation" must allow Public.

**For each version:**

1. Wait until the commit is on main and its run is green. Then tag it and push only the tag: `git tag -a v1.0.0-rc1 -m "tapeshelf 1.0.0-rc1" && git push origin v1.0.0-rc1`.
2. Watch the run of the tag. If the job `published` is red after the first version, the package is private: do what its message says, and press "Re-run failed jobs". A public package cannot be made private again.

**After the first version**, when `published` is green, people can pull instead of build. Change this in one commit, with the version in place of `v1.0.0-rc1`. The program with that version still shows the old example in its setup; the next one shows the new one.

| File | Change |
| --- | --- |
| `compose.yml`, `compose.agent.yml` | `image: ghcr.io/tapeshelf-org/tapeshelf:v1.0.0-rc1`. Delete the line `pull_policy: never` and the comment above `image:`; both are there only because the name `tapeshelf/tapeshelf` does not belong to us |
| `internal/web/copy/compose.go` | the same two lines in `SetupCompose`; then `make golden-update` |
| `docs/install.md`, "What you need" and step 1 | delete Buildx, `docker buildx version` and the room for the build; "two version numbers" becomes "a version number" |
| `docs/install.md`, step 2 | a new title, "Get the image", with `docker pull` and `docker run --rm … tapeshelf version`. The build stays below it for those who want it, with the two lines for `compose.yml` that it needs. Correct the link `#2-build-the-image` in "Write compose.agent.yml" |
| `docs/install.md`, step 4 | the same two lines in the example, and delete the paragraph about `pull_policy: never` |
| `docs/install.md`, "Upgrade, and go back" | in place of `docker tag` and the build: change the version in `compose.yml`, and to go back, change it back. Also `docker image rm` there and in "Stop tapeshelf", and the row `No such image` in "If something does not work" |
| `docs/user/README.md`, `docs/user/another-computer.md` | "build the image" in the row "Install", in step 2 and in the row "install the same version on both" |
| `test/vm/vtl_test.go`, `test/vm/chain_test.go` | the name of the image that they build and start, which must be the one in `compose.yml` |
| this section, "The image" in `AGENTS.md`, and "Open points" in `AGENTS.md` and `CLAUDE.md` | they say that nothing is published yet |

**For each later version**, only the version changes, in `compose.yml`, `compose.agent.yml`, `internal/web/copy/compose.go`, `docs/install.md` and the two tests. Do it in the commit that gets the tag: the setup of that version and the site show the files of the tag, and would otherwise name the version before. Until `published` is green, main names an image that is not there yet.

## compress

- The standard library of Go 1.26 has no zstd. This package is written in Go, so the binary still needs no cgo. The alternatives are bindings to the C library, or the program `zstd`, which would be one more thing in the image.
- 1.21.0 was six days old and changes the encoder a lot, so we wait with it. 1.18.1 was withdrawn. Every backup is read back before an older one is deleted, so a broken encoder would be noticed.
- Never compare two compressed copies byte by byte: the output can change with every version.

## shoutrrr

- Its licence file names only the author of the fork. The licence of the original has the line "Copyright (c) 2019 Containrrr", which the MIT licence asks to keep. `tools/licences` adds it to the texts in the image.
- The original, `containrrr/shoutrrr`, has had no release since 2023, so we use the fork.
- 0.18.0 is the last version for Go 1.26. Later ones need Go 1.27.
- This version cannot be cancelled, puts URLs with tokens into its errors, and follows redirects. `internal/notify` gives it an HTTP transport that takes care of that, and shows none of its errors. Versions from 0.22 on can be cancelled; look at what is still needed when you upgrade.
- Two services do not use that transport: `smtp://` and `mqtt://` among the extra URLs. A message to them is given up after 15 seconds, but its connection can stay until the server closes it. There is never more than one for each URL.
- Email in `TAPESHELF_SMTP_URL` does not use shoutrrr. Its `smtp` service has no time limit after it is connected, sends without encryption when the server offers none, and sends no `Message-ID`.

## gopdf and the fonts of the labels

- gopdf 0.40.0 came out on the day of this check and changes nothing that labels use, so we stay on the version before it.
- gopdf cannot read the compressed WOFF2 files of the user interface, so the same fonts are there a second time as TTF, 1.1 MB in all. They are unchanged files from the release archives of the two projects. Upgrade them together with `internal/web/static/fonts`; a browser test fails when the widths differ.
- Its constant `PageSizeA4` is rounded to 595 × 842 points. `internal/label` sets the exact size.

## Files from others

Exact copies, except where the table says otherwise. `tools/htmx/package.json` pins the npm packages, and its lock file has their checksums, which npm verifies. `make lint` compares the two scripts with the packages byte by byte. The fonts were compared with the release archives of the two projects on 2026-12-19.

A copy of a script has a name that ends in `.min.js`, and the licence of its project is next to it in a file that ends in `-LICENSE.txt`, so `make lint` can tell them from our own files.

| File | Origin | SHA-256 |
| --- | --- | --- |
| `internal/web/static/htmax.min.js` | `htmx.org/dist/htmax.min.js` in the npm package | `178f42b3cca0296fa4918264940fa86c251b13a5e4bea33f65c96322adc61c29` |
| `internal/web/static/htmax-LICENSE.txt` | `LICENSE` of htmx | `d3d2456f76414f2456104660ebd65aff1c04cd7966b942bdabd63f3cdb316a38` |
| `internal/web/static/sortable.min.js` | `sortablejs/Sortable.min.js` in the npm package | `bf4241bc73fef7f11c59a283a69fe8051cdd31c6d8ff5a2b9ba219e7831fcf76` |
| `internal/web/static/sortable-LICENSE.txt` | `LICENSE` of SortableJS, with other line ends | `e94dfc31e800d169257569db270457c9f028440c9ccae41e7eb78b2db18f1298` |
| `internal/web/static/fonts/InterVariable.woff2` | `web/` in `Inter-4.1.zip` | `693b77d4f32ee9b8bfc995589b5fad5e99adf2832738661f5402f9978429a8e3` |
| `internal/web/static/fonts/Inter-LICENSE.txt` | `LICENSE.txt` in `Inter-4.1.zip` | `262481e844521b326f5ecd053e59b98c8b2da78c8ee1bdbb6e8174305e54935a` |
| `internal/web/static/fonts/JetBrainsMono-Medium.woff2` | `fonts/webfonts/` in `JetBrainsMono-2.304.zip` | `086c48dfbea9ddaff1320f7e09399b8e2924e88ce67453721255db3bdbb5a353` |
| `internal/web/static/fonts/JetBrainsMono-Regular.woff2` | `fonts/webfonts/` in `JetBrainsMono-2.304.zip` | `a9cb1cd82332b23a47e3a1239d25d13c86d16c4220695e34b243effa999f45f2` |
| `internal/web/static/fonts/JetBrainsMono-SemiBold.woff2` | `fonts/webfonts/` in `JetBrainsMono-2.304.zip` | `918edad542a1da608fd2ba8daebaff9ac802309103fe760eed465b8b4e47faf1` |
| `internal/web/static/fonts/JetBrainsMono-LICENSE.txt` | `OFL.txt` in `JetBrainsMono-2.304.zip` | `30f0c136e3c88e422d0791acd97238870f9054a9729bc34cf2ff0d4ed8cac4ad` |
| `internal/label/fonts/Inter-Bold.ttf` | `extras/ttf/` in `Inter-4.1.zip` | `288316099b1e0a47a4716d159098005eef7c0066921f34e3200393dbdb01947f` |
| `internal/label/fonts/Inter-Regular.ttf` | `extras/ttf/` in `Inter-4.1.zip` | `40d692fce188e4471e2b3cba937be967878f631ad3ebbbdcd587687c7ebe0c82` |
| `internal/label/fonts/Inter-LICENSE.txt` | as above | `262481e844521b326f5ecd053e59b98c8b2da78c8ee1bdbb6e8174305e54935a` |
| `internal/label/fonts/JetBrainsMono-SemiBold.ttf` | `fonts/ttf/` in `JetBrainsMono-2.304.zip` | `1b3bfa1ed5665a4ce3f9feb68d2d4e40e70bf8b4b7d9a3edd418f321b4e166a0` |
| `internal/label/fonts/JetBrainsMono-LICENSE.txt` | as above | `30f0c136e3c88e422d0791acd97238870f9054a9729bc34cf2ff0d4ed8cac4ad` |

### Upgrade a script

1. Set the new version: `npm install --prefix tools/htmx --package-lock-only --save-exact htmx.org@<version>`.
2. Install the packages with `npm ci --prefix tools/htmx`, and copy the file and the licence from `tools/htmx/node_modules` to `internal/web/static`.
3. Update the version and the date in the table of the user interface, and the checksums in the table above.
4. Run `make golden-update` and `make ci`. The browser tests check every behaviour that the section "htmx" in `AGENTS.md` describes; if one fails, change the convention with it.

npm has the tag `latest` on htmx 2 and `next` on htmx 4 for now, so always name the version.
