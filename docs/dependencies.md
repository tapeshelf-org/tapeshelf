# Dependencies

What tapeshelf uses from others. Only the scripts of the user interface and shoutrrr are listed so far; task `tapeshelf-qft.9` adds the rest.

| Name | Version | Licence | How it is used | In the image | Checked |
| --- | --- | --- | --- | --- | --- |
| [htmx](https://github.com/bigskysoftware/htmx) | 4.0.2, npm package `htmx.org` | 0BSD (Zero-Clause BSD), text in `internal/web/static/htmax-LICENSE.txt` | `htmax.min.js` on every page: htmx and eleven extensions, of which only `hx-sse` is turned on. `make lint` also runs the upgrade check of the package | `internal/web/static/htmax.min.js`, embedded in the binary | 2026-12-19 |
| [SortableJS](https://github.com/SortableJS/Sortable) | 1.15.7, npm package `sortablejs` | MIT, text in `internal/web/static/sortable-LICENSE.txt` | dragging in `ui.SortableList` | `internal/web/static/sortable.min.js`, embedded in the binary | 2026-12-19 |
| [shoutrrr](https://github.com/nicholas-fedor/shoutrrr) | 0.18.0, the fork of nicholas-fedor | MIT | `internal/notify` sends to ntfy and to the services in `TAPESHELF_NOTIFY_URLS` | compiled into the binary, with `paho.golang`, `gorilla/websocket`, `go-colorable`, `go-isatty` and `golang.org/x/net`, `sys` and `term` | 2026-12-19 |

## shoutrrr

- The original, `containrrr/shoutrrr`, has had no release since 2023, so we use the fork.
- 0.18.0 is the last version for Go 1.26. Later ones need Go 1.27.
- This version cannot be cancelled, puts URLs with tokens into its errors, and follows redirects. `internal/notify` gives it an HTTP transport that takes care of that, and shows none of its errors. Versions from 0.22 on can be cancelled; look at what is still needed when you upgrade.
- Two services do not use that transport: `smtp://` and `mqtt://` among the extra URLs. A message to them is given up after 15 seconds, but its connection can stay until the server closes it. There is never more than one for each URL.
- Email in `TAPESHELF_SMTP_URL` does not use shoutrrr. Its `smtp` service has no time limit after it is connected, sends without encryption when the server offers none, and sends no `Message-ID`.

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
