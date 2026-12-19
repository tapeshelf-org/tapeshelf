# Dependencies

What tapeshelf uses from others. Only the scripts of the user interface, shoutrrr, compress and what the labels need are listed so far; task `tapeshelf-qft.9` adds the rest.

| Name | Version | Licence | How it is used | In the image | Checked |
| --- | --- | --- | --- | --- | --- |
| [htmx](https://github.com/bigskysoftware/htmx) | 4.0.2, npm package `htmx.org` | 0BSD (Zero-Clause BSD), text in `internal/web/static/htmax-LICENSE.txt` | `htmax.min.js` on every page: htmx and eleven extensions, of which only `hx-sse` is turned on. `make lint` also runs the upgrade check of the package | `internal/web/static/htmax.min.js`, embedded in the binary | 2026-12-19 |
| [SortableJS](https://github.com/SortableJS/Sortable) | 1.15.7, npm package `sortablejs` | MIT, text in `internal/web/static/sortable-LICENSE.txt` | dragging in `ui.SortableList` | `internal/web/static/sortable.min.js`, embedded in the binary | 2026-12-19 |
| [shoutrrr](https://github.com/nicholas-fedor/shoutrrr) | 0.18.0, the fork of nicholas-fedor | MIT | `internal/notify` sends to ntfy and to the services in `TAPESHELF_NOTIFY_URLS` | compiled into the binary, with `paho.golang`, `gorilla/websocket`, `go-colorable`, `go-isatty` and `golang.org/x/net`, `sys` and `term` | 2026-12-19 |
| [compress](https://github.com/klauspost/compress) | 1.20.5, only the package `zstd` | BSD-3-Clause; the checksum in `zstd/internal/xxhash` is MIT. The Apache-2.0 parts are not used | `internal/catalog/backup` compresses the copies of the catalog for the NAS and the tapes | compiled into the binary; it has no dependencies | 2026-12-19 |
| [gopdf](https://github.com/signintech/gopdf) | 0.39.1 | MIT | `internal/label` writes the PDF and reads the widths of the fonts | compiled into the binary, with `phpdave11/gofpdi` (MIT) and `pkg/errors` 0.8.1 (BSD-2-Clause) | 2026-12-19 |
| [barcode](https://github.com/boombuler/barcode) | 1.1.1 | MIT | `internal/label` gets the modules of QR codes from its package `qr` | compiled into the binary; it has no dependencies | 2026-12-19 |
| [golang.org/x/text](https://pkg.go.dev/golang.org/x/text) | 0.43.0 | BSD-3-Clause | `internal/label` joins letters and accents with `unicode/norm` | compiled into the binary | 2026-12-19 |
| [Inter](https://github.com/rsms/inter) | 4.1, `Inter-Regular.ttf` and `Inter-Bold.ttf` | OFL-1.1, text in `internal/label/fonts/Inter-LICENSE.txt` | the words on labels | `internal/label/fonts`, embedded in the binary; a PDF has only the letters that it uses | 2026-12-19 |
| [JetBrains Mono](https://github.com/JetBrains/JetBrainsMono) | 2.304, `JetBrainsMono-SemiBold.ttf` | OFL-1.1, text in `internal/label/fonts/JetBrainsMono-LICENSE.txt` | the numbers on labels | as Inter | 2026-12-19 |

## compress

- The standard library of Go 1.26 has no zstd. This package is written in Go, so the binary still needs no cgo. The alternatives are bindings to the C library, or the program `zstd`, which would be one more thing in the image.
- 1.21.0 was six days old and changes the encoder a lot, so we wait with it. 1.18.1 was withdrawn. Every backup is read back before an older one is deleted, so a broken encoder would be noticed.
- Never compare two compressed copies byte by byte: the output can change with every version.

## shoutrrr

- The original, `containrrr/shoutrrr`, has had no release since 2023, so we use the fork.
- 0.18.0 is the last version for Go 1.26. Later ones need Go 1.27.
- This version cannot be cancelled, puts URLs with tokens into its errors, and follows redirects. `internal/notify` gives it an HTTP transport that takes care of that, and shows none of its errors. Versions from 0.22 on can be cancelled; look at what is still needed when you upgrade.
- Two services do not use that transport: `smtp://` and `mqtt://` among the extra URLs. A message to them is given up after 15 seconds, but its connection can stay until the server closes it. There is never more than one for each URL.
- Email in `TAPESHELF_SMTP_URL` does not use shoutrrr. Its `smtp` service has no time limit after it is connected, sends without encryption when the server offers none, and sends no `Message-ID`.

## gopdf and the fonts of the labels

- gopdf 0.40.0 came out on the day of this check and changes nothing that labels use, so we stay on the version before it.
- gopdf cannot read the compressed WOFF2 files of the user interface, so the same fonts are there a second time as TTF, 1.1 MB in all. They are unchanged files from the release archives of the two projects. Upgrade them together with `internal/web/static/fonts`; a browser test fails when the widths differ.
- Its constant `PageSizeA4` is rounded to 595 × 842 points. `internal/label` sets the exact size.

## Vendored files

The files are exact copies from the npm packages. `tools/htmx/package.json` pins the versions, and its lock file has the checksums of the packages, which npm verifies. Nothing from npm is used in the build.

| File in `internal/web/static` | File in the package | SHA-256 |
| --- | --- | --- |
| `htmax.min.js` | `htmx.org/dist/htmax.min.js` | `178f42b3cca0296fa4918264940fa86c251b13a5e4bea33f65c96322adc61c29` |
| `sortable.min.js` | `sortablejs/Sortable.min.js` | `bf4241bc73fef7f11c59a283a69fe8051cdd31c6d8ff5a2b9ba219e7831fcf76` |

A test compares the files with these checksums and with the pinned versions. `make lint` compares them with the packages byte by byte.

### Upgrade a script

1. Set the new version: `npm install --prefix tools/htmx --package-lock-only --save-exact htmx.org@<version>`.
2. Install the packages with `npm ci --prefix tools/htmx`, and copy the file and the licence from `tools/htmx/node_modules` to `internal/web/static`.
3. Update the version, the checksum and the date in this file.
4. Run `make golden-update` and `make ci`. The browser tests check every behaviour that the section "htmx" in `AGENTS.md` describes; if one fails, change the convention with it.

npm has the tag `latest` on htmx 2 and `next` on htmx 4 for now, so always name the version.
