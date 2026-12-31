# Exporters

tapeshelf archives files to tape, and knows their names, sizes and places, but not what they are. An exporter is a small web server of yours that knows it: asked about a collection of files, it answers with titles, descriptions and pictures, and tapeshelf shows them as the summary of the collection and writes them onto every tape beside the files.

This is contract 1 between tapeshelf and an exporter, and between tapeshelf and a view, which is a page of your own for the summary. It is a promise: what it says never changes, because nobody can change the exporters of other people, and a view stays on a tape for decades. The promise begins with version 1.0 of tapeshelf.

tapeshelf asks an exporter before it writes to a tape, keeps the entries in its catalog and shows them on the page Summary of the collection. Each tape gets the entries of the files that are on it, with their pictures and the page that shows them. [tape-format.md](tape-format.md#tapes-with-a-summary), "Tapes with a summary", says how they are there. The kit, the sample exporter and `tapeshelf exporter check` are for whoever writes an exporter.

The exporters that are ready to use, the kit and its image are in their own repository, [tapeshelf-org/exporters](https://github.com/tapeshelf-org/exporters). This document is the contract that they follow. The tests of tapeshelf run copies of some of them, in `test/exporters`; those are not meant for use.

| You want to | Read |
| --- | --- |
| describe files from a table, without programming | [the sample exporter](https://github.com/tapeshelf-org/exporters/blob/main/sample/README.md) |
| describe the games of a RomM server | [the exporter for RomM](https://github.com/tapeshelf-org/exporters/blob/main/romm/README.md) |
| write an exporter in Python | "The kit", then "An entry" |
| write one in another language | everything up to "Limits" |
| make a page of your own | "A view" |

## The smallest example

This is a whole exporter. It needs nothing but Python, and describes one film:

```python
import io, json, tarfile
from http.server import BaseHTTPRequestHandler, HTTPServer

HEADER = {"format": "tapeshelf-summary", "version": 1, "exporter": {"name": "smallest"}}
ENTRY = {"path": "films/Metropolis (1927)", "title": "Metropolis", "year": 1927}

class Exporter(BaseHTTPRequestHandler):
    def do_GET(self):
        self.answer(json.dumps({"exporter": "smallest", "version": "1", "contracts": [1]}).encode())

    def do_POST(self):
        self.rfile.read(int(self.headers["Content-Length"]))  # which files there are
        summary = "".join(json.dumps(line) + "\n" for line in (HEADER, ENTRY)).encode()
        bundle = io.BytesIO()
        with tarfile.open(fileobj=bundle, mode="w") as tar:
            file = tarfile.TarInfo("summary.jsonl")
            file.size = len(summary)
            tar.addfile(file, io.BytesIO(summary))
        self.answer(bundle.getvalue())

    def answer(self, body):
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

server = HTTPServer(("", 8080), Exporter)
print("listens on port", server.server_port)
server.serve_forever()
```

tapeshelf asks it like this, and so can you:

```sh
curl http://localhost:8080/

curl --data-binary @- http://localhost:8080/export <<'END' | tar -xOf - summary.jsonl
{"contract":1,"collection":{"id":"films","name":"Films","kind":"archive"},"folders":["films"],"reason":"check"}
{"path":"films/Metropolis (1927)","size":8589934592,"modified":"2026-12-18T19:00:00Z"}
END
```

The answer is a tar stream. Its first file, `summary.jsonl`, has a header and then one line for each described file or folder. Pictures and a page of your own can follow it.

To see what tapeshelf thinks of an exporter, without a server or a catalog:

```sh
tapeshelf exporter check --folder films http://localhost:8080
```

It prints what the bundle has and everything that is wrong with it, with lines and reasons. It also says how many stacks of versions there are, and which is the largest: a group with hundreds of entries is probably a mistake. It ends with the status 1 if tapeshelf would refuse the bundle.

## Who asks, and when

An exporter has one address, such as `http://films:8080`, perhaps with a path. It belongs to a collection in tapeshelf. tapeshelf asks when a job begins to write to a tape, and when somebody presses "Update now". One answer describes the whole collection; tapeshelf itself finds out which entries belong on which tape.

An exporter cannot do any harm to a tape: if it does not answer, is too slow or sends nonsense, tapeshelf keeps the last good summary, says why, and goes on with its work.

### `GET /`

The answer is a JSON object. tapeshelf asks for it when somebody presses "Test".

| Key | Meaning |
| --- | --- |
| `exporter` | The name of the exporter. Required |
| `version` | Its version, as text |
| `contracts` | The contracts that it knows, such as `[1]`. Required |

```json
{"exporter":"romm","version":"0.1","contracts":[1]}
```

### `POST /export`

The body is JSON Lines: one JSON object in UTF-8 on each line. The first line is the request. Each other line is an item of the collection, which is a file or a folder that is never divided between tapes. The items are for an exporter that looks for something beside each of them, such as a `movie.nfo`; one that knows its library by itself may ignore them.

The request has a `Content-Length` and is never sent in chunks. There can be many thousands of items. tapeshelf sends no password and no token, and an exporter must not look at `Content-Type` or at any header that is not named here.

The request:

| Key | Meaning |
| --- | --- |
| `contract` | 1. Answer any number that you do not know with the status 400 |
| `collection` | The collection in tapeshelf |
| `collection.id` | Its id, such as `retro-games`. It never changes |
| `collection.name` | Its name, such as `Retro Games`. The user can change it |
| `collection.kind` | `archive` or `photos` |
| `folders` | A list with the folders of the collection |
| `reason` | Why tapeshelf asks, for your log: `write` for a job, `update` for "Update now", `check` for the command. There can be others later |
| `job` | The number of the job. It is missing if no job asks |

An item:

| Key | Meaning |
| --- | --- |
| `path` | The file or folder |
| `size` | Its bytes, with everything in the folder |
| `modified` | When it was changed last, in UTC, as in RFC 3339. It can be missing |

```json
{"contract":1,"collection":{"id":"retro-games","name":"Retro Games","kind":"archive"},"folders":["games/retro"],"reason":"write","job":57}
{"path":"games/retro/gba/Golden Sun (Europe).gba","size":16777216,"modified":"2019-03-02T10:11:12Z"}
{"path":"games/retro/psx/Final Fantasy VII","size":2100000000,"modified":"2020-01-05T08:00:00Z"}
```

All paths are below the storage folder of tapeshelf, which the exporter may see at another place or not at all. They have `/` between their parts, and none at the beginning or the end. A file whose name is not UTF-8 cannot be described, and is not in the list.

## The answer

A good answer has the status 200 and a tar stream as its body, called the bundle:

| File | Content |
| --- | --- |
| `summary.jsonl` | The header and the entries. It has to be the first file |
| `pictures/NAME` | The pictures that the entries name, directly in this folder |
| `view/index.html` | A page of your own and its other files, see "A view". Only if you want one |

Send `Content-Type: application/x-tar`; tapeshelf does not look at it.

- The stream is not compressed, neither the tar nor with `Content-Encoding`.
- Every tar format is fine: ustar, pax and that of GNU. Only ordinary files count. Folders are skipped. A link, a device or a sparse file makes tapeshelf refuse the bundle. GNU tar stores the second name of a file as a link, unless it gets `--hard-dereference`.
- The name of a file in the bundle is relative, in UTF-8, and has no part that is empty, `.` or `..`, no backslash and no control character. So it is `summary.jsonl`, and not `./summary.jsonl`.
- No file is there twice. After `summary.jsonl`, the order does not matter.
- tapeshelf skips every other file, so that later contracts can add some. On a Mac, set `COPYFILE_DISABLE=1` for `tar`, or it puts a file `._summary.jsonl` first.

### Errors, and an answer that breaks off

If something goes wrong before the answer has begun, send any other status and the reason as `{"error":"…"}`. tapeshelf shows the first 500 bytes of it as text.

```json
{"error":"RomM refuses the token in /run/secrets/romm_token"}
```

If something goes wrong later, the status 200 is out already. **A bundle is complete only with the end of a tar stream: two blocks of 512 zero bytes.** Every tar library writes them when the archive is closed. tapeshelf refuses a stream that stops before them, even if it stops right between two files, and everything in it. So:

- After an error, close the connection, and do not close the archive.
- Send a `Content-Length`, or the answer in chunks, so that a connection that was cut is recognised by HTTP as well.
- Best of all, make the whole bundle first, in a temporary file, and answer then. The kit does that.

tapeshelf reads nothing after the end. It closes the connection when the time is over, and an exporter should stop its work then.

tapeshelf follows no redirect, and says where the redirect goes, without its query. Of an answer that is no bundle it shows nothing else but the status, the first 500 bytes of `error`, and the first 12 bytes of something that is not a tar stream. Of a bundle that breaks a rule, it shows the name or the beginning of the text that breaks it.

An address with a user and a password is not possible, because every tape has a copy of the catalog with the address.

## `summary.jsonl`

JSON Lines in UTF-8. The first line is the header, each other line an entry. Empty lines are skipped. Keys have small letters, exactly as written here. If a key is there twice, the last one counts. A key with the value `null` is the same as a missing one. tapeshelf ignores keys that it does not know, and so does an exporter in a request.

### The header

| Key | Meaning |
| --- | --- |
| `format` | Always `tapeshelf-summary`. Required |
| `version` | 1. tapeshelf refuses any other number. Required |
| `exporter` | The exporter. Required |
| `exporter.name` | Its name. The summary and the tape show it. Required |
| `exporter.version` | Its version, as text |
| `generated_at` | When the data was put together, as in RFC 3339. If it is missing, it is the time of the answer |
| `entry` | What the entries are called |
| `entry.one` | One of them, such as `game`. Otherwise `entry` |
| `entry.many` | Several of them, such as `games`. Otherwise `entries` |
| `fields` | A list that says how a view shows the fields of the entries, in this order |
| `fields[].name` | The name of the field. Required, and only once in the list |
| `fields[].label` | What people read, such as `Platform`. Otherwise the name |
| `fields[].filter` | `true` if a view should have a menu to choose one of its values |
| `fields[].detail` | `true` if a view should show it only with an opened entry, and not as a column of a list |

### An entry

| Key | Meaning |
| --- | --- |
| `path` | The file or folder that it describes, see below. Required |
| `title` | Its title. Otherwise the last part of the path |
| `subtitle` | A second line, such as the platform of a game |
| `year` | A whole number from 1 to 9999 |
| `description` | A text that can have line breaks. It is no HTML and no Markdown |
| `picture` | The name of a picture in the bundle, such as `pictures/1234.png`. Several entries can have the same one |
| `tags` | A list of texts |
| `fields` | An object with anything else. The value is a text, a number or a list of texts |
| `links` | An object with an address for each label. An address begins with `http://` or `https://`. The order is not kept |
| `group` | A text that is the same in all versions of one thing, such as the files of one game, see below |
| `edition` | Which version it is, such as `Europe, Rev 1` |

```json
{"format":"tapeshelf-summary","version":1,"exporter":{"name":"romm","version":"0.1"},"generated_at":"2026-12-18T19:00:00Z","entry":{"one":"game","many":"games"},"fields":[{"name":"platform","label":"Platform","filter":true},{"name":"genre","label":"Genre","filter":true},{"name":"publisher","label":"Publisher","detail":true}]}
{"path":"games/retro/gba/Golden Sun (Europe).gba","title":"Golden Sun","subtitle":"Game Boy Advance","year":2001,"description":"Four young adepts…","picture":"pictures/1234.png","tags":["favourite"],"fields":{"platform":"Game Boy Advance","genre":["Role-playing"],"publisher":"Nintendo","rating":88},"links":{"RomM":"https://romm.example/rom/1234"},"group":"gba igdb 1177","edition":"Europe"}
{"path":"games/retro/gba/Golden Sun (USA).gba","title":"Golden Sun","group":"gba igdb 1177","edition":"USA"}
{"path":"games/retro/psx/Final Fantasy VII"}
```

**Which file it is.** `path` is below the storage folder of tapeshelf, as in an item. It can name an item, a file or folder in one, or a folder with several. Copy it from the request if you can, because it is compared byte by byte. Only if nothing is found, tapeshelf ignores whether an accented letter is one character or two: a Mac writes "é" into a name in another way than most programs do (Unicode NFD and NFC). It does not ignore capital letters. An entry for a path that the collection does not have is counted and left out. Files without an entry are just not in the summary. A path with a backslash cannot be described.

**The same file twice.** The later entry replaces the earlier one.

**Versions of one thing.** Often several files are one game, one film or one document: for another region, in a newer revision, in another language. Give such entries the same `group`, and the view of tapeshelf shows them as a stack, which opens into the list of its versions. Each version stays a whole entry with its own title, picture, tapes and links. `group` is only compared, byte by byte and within the collection, and never shown, so take whatever names the thing: an id of your database, with the platform if the same id occurs on two. Give it in every answer in the same way, because tapeshelf keeps the last entry of a file that only a tape still has. Do not use it for a genre, a series or a folder, which are fields. `edition` says what is special about the version, and without it a view shows the name of the file. Both are optional, and an entry without `group` stands for itself.

**Files that are gone.** Describe what there is now. If a file was deleted on the NAS and a tape still has it, tapeshelf keeps the last entry that it got for it.

**Fields.** A name begins with a small letter from a to z and has at most 32 characters: small letters, digits and `_`. A value is compared with others as it is, so always write the same genre in the same way. A list with one text means the same as the text. A number is one that fits into 64 bits; there is no `NaN`. A field that the header does not name can be there too: a view shows it only with an opened entry, after the others, with its name as the label.

**Texts.** They are shown as text, whatever is in them. Every kind of line break becomes a line feed in `description` and a space everywhere else, also a tab. Other control characters are removed, and so are those that turn the direction of a text (U+202A to U+202E and U+2066 to U+2069); the marks U+200E and U+200F stay. Spaces at the beginning and the end are removed, and an empty text is the same as none. `path` is never changed.

**Pictures.** JPEG, PNG or WebP, which tapeshelf recognises by the first bytes and not by the name. It makes a JPEG with at most 400 pixels on the longer side of each, and only that is shown and written to tape, so larger ones are a waste. Of an animated picture, the first one counts. SVG is not possible. A picture that no entry names is skipped.

### What a mistake costs

| What is wrong | What tapeshelf does |
| --- | --- |
| The tar stream, a name in it, a link, the header, the view, or a limit for the whole bundle | It refuses the bundle and keeps the last good summary |
| An entry: it is no JSON object, a value has the wrong type, or a text is longer than its limit | It leaves out this entry, and says which line and why |
| Every single entry | It refuses the bundle |
| A picture is missing, too large or of another type | The entry has no picture |

### Limits

Bytes are those of UTF-8, before anything is removed from a text. The user can change the first two.

| What | Limit |
| --- | --- |
| Time for the whole answer | 10 minutes |
| The whole bundle | 8 GiB |
| Entries | 200,000 |
| A line of `summary.jsonl` | 64 KiB |
| A picture | 8 MiB, and 50 million pixels |
| Files in `view/` | 200 |
| All files in `view/` together | 20 MiB |
| The name of a file in the bundle | 255 bytes |
| `path` | 4,096 bytes, 255 for each part |
| `title`, `subtitle`, `group` and `edition` | 300 bytes |
| `description` | 8,000 bytes |
| `tags` | 32, 100 bytes for each |
| `fields` | 32, 500 bytes for a text, 32 texts in a list |
| `links` | 8, 100 bytes for a label, 2,000 for an address |
| Names and labels in the header | 100 bytes |

## A view

A view is the page that shows a summary. tapeshelf has one, so most exporters need none. An exporter can send its own in `view/`: a folder with `index.html` and the files that it uses. tapeshelf shows it in a frame, and writes it onto each tape of the collection as `_tapeshelf/summary/`, where somebody opens `index.html` from the tape in a browser, in years, without tapeshelf.

This part is fixed more firmly than any other, because nobody can repair a page on a tape. **Later versions of tapeshelf may only add keys. A view ignores keys that it does not know.**

### Its data

Beside `index.html`, tapeshelf puts files with the data. They are scripts, because a page that was opened from a file can load scripts and nothing else. Each of them calls one function, which the view has to define before it loads the file with `<script src>`.

**Define `tapeshelfSummary` in `index.html` itself**, as the smallest view below does, and not only in a script beside it. Any file beside `index.html` can fail to load: on an old tape it can be damaged, and in tapeshelf a new answer can take the place of the old one while the view still loads. The browser then goes on with the next script. If that is `data.js` and nobody has defined `tapeshelfSummary`, the page stops with an error and shows nothing. If a view needs another script, let `index.html` keep the data, and say on the page when that script or `data.js` is missing. In tapeshelf, the next view follows by itself. A view that defines it only in another file works as before, except in that case.

| File | What it does |
| --- | --- |
| `data.js` | Calls `tapeshelfSummary({…})` once |
| `pictures-001.js` | Calls `tapeshelfPictures("pictures-001.js", {…})`, with its own name and an object that has an address `data:image/jpeg;base64,…` for each id |

There is any number of files with pictures, also none. Each has about 20 MB, so load one only when a picture from it is needed. Take the names from the entries and do not count them up. An id can be missing in its file, and a file can be missing or damaged on an old tape; show the entry without its picture then. The file arrives after the entry is shown, sometimes seconds later. Fill in only the picture then, and let nothing move: keep its place free, or put it last. Otherwise a click on a link, which was meant for the place where the link was, does nothing. In tapeshelf, an id can also be missing because the small picture is still being made. The page is loaded again when all are there, so a view need not care; one that wants to show them sooner can load the same file again after some seconds.

```js
tapeshelfSummary({"version":1,"collection":{"id":"retro-games","name":"Retro Games"},"tape":{"id":"T007","name":"Retro Games Vol. 1"},"exporter":{"name":"romm","version":"0.1"},"generated_at":"2026-12-18T19:00:00Z","entry":{"one":"game","many":"games"},"fields":[{"name":"platform","label":"Platform","filter":true}],"panel":false,"entries":[
{"path":"games/retro/gba/Golden Sun (Europe).gba","title":"Golden Sun","subtitle":"Game Boy Advance","year":2001,"description":"Four young adepts…","picture":{"file":"pictures-001.js","id":"1"},"tags":["favourite"],"fields":{"platform":"Game Boy Advance","rating":88},"links":{"RomM":"https://romm.example/rom/1234"},"group":"gba igdb 1177","edition":"Europe","tapes":[{"id":"T007","name":"Retro Games Vol. 1"}],"on_nas":true,"kept":false},
{"path":"games/retro/psx/Tomba!","title":"Tomba!","tapes":[{"id":"T007","name":"Retro Games Vol. 1"}],"on_nas":false,"kept":true}
]})
```

```js
tapeshelfPictures("pictures-001.js", {"1":"data:image/jpeg;base64,/9j/2wBDABALDA4MChAODQ4SERATGCgaGBYWGDEjJR0oOjM9PDkzODdASFxOQERXRTc4UG1RV19iZ2hnPk1xeXBkeFxlZ2P/2wBDARESEhgVGC8aGi9jQjhCY2NjY2NjY2NjY2NjY2NjY2NjY2NjY2NjY2NjY2NjY2NjY2NjY2NjY2NjY2NjY2NjY2P/wAARCAAMAAgDASIAAhEBAxEB/8QAFQABAQAAAAAAAAAAAAAAAAAAAAT/xAAUEAEAAAAAAAAAAAAAAAAAAAAA/8QAFQEBAQAAAAAAAAAAAAAAAAAABAX/xAAUEQEAAAAAAAAAAAAAAAAAAAAA/9oADAMBAAIRAxEAPwC4BGPf/9k="})
```

The object of `data.js`:

| Key | Meaning |
| --- | --- |
| `version` | 1 |
| `collection` | The collection, with `id` and `name` |
| `tape` | The tape, with its number as `id` and the name of its volume as `name`, if the data is that of one tape: always on a tape, and in tapeshelf if somebody has chosen a tape there. Otherwise `null` |
| `exporter` | As in the header: `name`, and perhaps `version` |
| `generated_at` | When the data was put together |
| `entry` | What the entries are called, with `one` and `many` |
| `fields` | The list of the header. It can be empty |
| `panel` | Who shows an entry that was chosen, see below. If it is missing, it is `false` |
| `entries` | The entries, in no certain order. It can be empty, and it can have 200,000 |

An entry is as in `summary.jsonl`, with the texts as they are after everything was removed that has to be. It always has `path`, `title` and the last three of these keys:

| Key | Meaning |
| --- | --- |
| `picture` | An object with the `file` that has the picture, and the `id` in it. Missing if there is none |
| `tapes` | The tapes that have the file, or something from the folder: a list with `id` and `name` as above. Empty if it is not on tape yet. A tape does not know about tapes that were written after it |
| `on_nas` | `false` if the file or folder was deleted from the NAS |
| `kept` | `true` if the last answer of the exporter did not have the entry any more, and it is from an earlier one |

Entries with the same `group` are versions of one thing. A view need not do anything with it. If it shows them together, every version has to be reachable, because each is another file. On a tape there are only the versions that the tape has.

### What a view has to do

1. **Say what was chosen.** Whenever somebody chooses an entry, call `parent.postMessage({type: "tapeshelf-summary-open", path: "…"}, "*")` with the `path` of the entry, exactly as it is in the data. Of a stack, that is the version that is shown, and choosing another one is another message. Do it whatever `panel` is, and also if nobody listens. In a page that was opened from a file, `parent` is the page itself, and the message does nothing.
2. **Look at `panel`.** If it is `false` or missing, show the chosen entry yourself, with its path and its tapes. If it is `true`, the page around the frame shows it, and the view only marks it. It is `true` in tapeshelf, and always `false` on a tape. A view that shows the entry all the same still works, and then the entry is there twice.
3. **Begin with a search if it gets one.** If the address of `index.html` ends in `#q=` and a text, encoded as `encodeURIComponent` does, begin with the search for that text. Other keys can follow after `&`; ignore them.
4. **Show every text as text**, with `textContent` and never with `innerHTML`. The titles come from anywhere.
5. **Say how the page is encoded**: begin `index.html` with `<!DOCTYPE html><meta charset="utf-8">`. The data is in UTF-8.

### What a view can use

In tapeshelf it runs in `<iframe sandbox="allow-scripts allow-popups allow-popups-to-escape-sandbox">` with a strict Content-Security-Policy, and on a tape as an ordinary file. Use only what works in both:

| It can use | It cannot use |
| --- | --- |
| Scripts and styles, in files beside it or in the page | `type="module"`, `eval`, workers, WebAssembly |
| Pictures in files beside it or as `data:` | Anything from another server |
| Fonts as `data:` in a style sheet | Fonts in files |
| `<script src>` to load data | `fetch`, `XMLHttpRequest`, WebSocket, any API of tapeshelf |
| Variables | Cookies, `localStorage` and other storage. Even looking at them is an error that stops the script |
| `<a href="https://…" target="_blank" rel="noopener noreferrer">` | Opening a window without a click, leading the frame or the page around it elsewhere, sending a form, `alert`, `confirm`, `prompt`, downloads |

In tapeshelf, its files come without a sign-in from an address with a secret part, which is another one after each answer of the exporter. So use only the names of the files, and never the address of the page itself. If a new answer arrives while a view is open, tapeshelf loads the view again from the beginning.

**Links.** Show each link of an entry as such an `<a>`, with the address as readable text, because the server may be gone when somebody reads the tape. A click opens it in a new tab, in tapeshelf and from a tape. Use only addresses that begin with `http://` or `https://`.

The names of its files have only the letters a to z and A to Z, digits, `.`, `_` and `-`, with no `.` at the beginning or the end of a part, because every system has to be able to read them from a tape. Two names that differ only in capital letters are not possible, and neither are `data.js` and names that begin with `pictures-`, directly in `view/`. In tapeshelf, files work whose names end in `.html`, `.css`, `.js`, `.png`, `.jpg`, `.jpeg`, `.webp`, `.gif`, `.svg` or `.txt`; others are handed out without a type. The view uses no file outside its folder.

### The smallest view

It searches, shows an entry with its picture, path, tapes and links, and does everything from the list above:

```html
<!DOCTYPE html>
<meta charset="utf-8">
<title>Summary</title>
<input id="search" type="search" aria-label="Search">
<ul id="found"></ul>
<div id="opened"></div>
<script>
  let data, chosen;
  const pictures = {}, at = (id) => document.getElementById(id);
  function tapeshelfSummary(summary) { data = summary; }
  function tapeshelfPictures(file, all) { pictures[file] = all; if (chosen) picture(); }
  function add(to, name, text, more) { const e = document.createElement(name); e.textContent = text; to.append(Object.assign(e, more)); }
  function list() {
    const words = at("search").value.toLowerCase().split(/\s+/);
    const has = (e) => { const text = JSON.stringify([e.title, e.subtitle, e.description, e.tags, e.fields]).toLowerCase(); return words.every((w) => text.includes(w)); };
    at("found").replaceChildren();
    for (const e of data.entries.filter(has).slice(0, 1000)) add(at("found"), "button", e.title, { onclick: () => choose(e) });
  }
  function choose(e) {
    parent.postMessage({ type: "tapeshelf-summary-open", path: e.path }, "*");
    if (!data.panel) show(e);
  }
  function show(e) {
    const to = at("opened");
    chosen = e;
    to.replaceChildren();
    for (const text of [e.title, e.description || "", e.path, e.tapes.map((t) => t.id + " " + t.name).join(", ") || "not on tape yet"]) add(to, "p", text);
    for (const [label, url] of Object.entries(e.links || {})) if (/^https?:\/\//.test(url)) add(to, "a", label + ": " + url, { href: url, target: "_blank", rel: "noopener noreferrer" });
    add(to, "div", "", { id: "picture" });
    picture();
  }
  // The picture comes later than the rest. It is the last thing, so nothing moves away from the mouse.
  function picture() {
    const to = at("picture"), p = chosen.picture;
    to.replaceChildren();
    if (p && !pictures[p.file]) add(to, "script", "", { src: p.file });
    else if (p && pictures[p.file][p.id]) add(to, "img", "", { src: pictures[p.file][p.id], alt: "" });
  }
</script>
<script src="data.js"></script>
<script>
  at("search").value = new URLSearchParams(location.hash.slice(1)).get("q") || "";
  if (data) { at("search").oninput = list; list(); }
  else add(at("opened"), "p", "The file data.js beside this page is missing or damaged. In tapeshelf, load the page again.");
</script>
```

To try a view, put a `data.js` and a `pictures-001.js` as above beside it and open `index.html`.

## The kit

`kit/tapeshelf_exporter.py` of [tapeshelf-org/exporters](https://github.com/tapeshelf-org/exporters) does everything above except for the part that only you know. It is one file for Python 3.9 or newer, without any other package. Copy it beside your program, or use its image.

```python
from tapeshelf_exporter import Error, serve

def export(request, items, out):
    if not request["folders"]:
        raise Error("The collection has no folders.")  # tapeshelf shows this
    out.header(entry=("file", "files"), fields=[{"name": "size", "label": "Megabytes"}])
    for item in items:
        out.entry(item["path"], fields={"size": round(item["size"] / 1e6, 1)})

serve(export, name="sizes", version="1")
```

| Call | What it does |
| --- | --- |
| `out.header(entry, fields)` | What the entries are called, and the list `fields` of the header. Once, at any time |
| `out.entry(path, title, subtitle, year, description, picture, tags, fields, links, group, edition)` | Adds an entry. Only `path` is required. Leaves out what is empty, and cuts a title, a subtitle, a description or an edition that is too long. A `group` can also be a number. Of one that is too long, it takes the SHA-256, so that two of them never become the same |
| `out.picture(name, data)` | Adds a picture, from bytes or from the path of a file, and returns what `out.entry` needs as `picture`. Returns `None` and writes to the log if it cannot be used |
| `out.view(folder)` | Adds a view: everything in the folder that is not hidden |
| `raise Error("…")` | Ends the export, and tapeshelf shows the text |

- The bundle is collected in temporary files and sent when `export` has returned. So entries and pictures can come in any order, nothing large is in memory, and after an exception tapeshelf gets a status 500 and never a part of a bundle. The folder for temporary files, `TMPDIR`, needs room for the whole bundle.
- The text of an exception that is not an `Error` is only in the log of the exporter, because it could contain a password.
- The program makes one bundle at a time. Other requests for one wait, and `GET /` is always answered. When tapeshelf does not wait any longer, the next `out.entry` or `out.picture` ends the export.
- It listens on the port `PORT`, or on 8080, at the address `HOST`, or at all of them. The log goes to the standard error.

## Running an exporter

An exporter runs in its own container beside tapeshelf. tapeshelf itself never runs code of an exporter: its own container can use the tape drive and read all files.

`kit/Dockerfile` of tapeshelf-org/exporters makes an image that runs `/exporter/exporter.py`. So an exporter on the kit needs no image of its own, only a folder. Here, the repository is in the folder `exporters` beside `docker-compose.yml`, as `git clone https://github.com/tapeshelf-org/exporters` puts it:

```yaml
services:
  # tapeshelf:  as in compose.yml
  films:
    build: ./exporters/kit
    image: tapeshelf/exporter
    pull_policy: build
    restart: unless-stopped
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    volumes:
      - ./exporters/sample:/exporter:ro   # exporter.py, and what it reads
      - /tmp                              # room for the bundle
    environment:
      LIBRARY_TOKEN_FILE: /run/secrets/library_token
    secrets: [library_token]

secrets:
  library_token:
    file: ./secrets/library_token
```

- In the same Docker network, its address is `http://films:8080`. It has no `ports`, so nothing else can reach it.
- If tapeshelf runs with `network_mode: host`, it does not know that name. Give the exporter a fixed address, and tapeshelf the name for it with `extra_hosts`; "Set it up" in [the README of the exporter for RomM](https://github.com/tapeshelf-org/exporters/blob/main/romm/README.md) has an example.
- Give it only what it needs: a folder read-only, or none; and a secret as a file and not as a variable, because `docker inspect` shows variables. It runs as the user 65534, who must be able to read the file. The sample exporter needs no secret; a program reads it with `open(os.environ["LIBRARY_TOKEN_FILE"]).read().strip()`.
- An exporter is a program of somebody. It can be wrong about a title, and a view can show wrong things. Neither can touch a tape, the catalog or the files if you do not give them to it. But a view can open a page of another server when somebody clicks in it, with what it shows in the address. It also could send them away without a click, with WebRTC, which is made for video calls: no browser lets a page forbid that to a frame. So use only a view that you trust with the titles and paths of the collection. Everything else in "What a view can use" is refused by the browser, and tapeshelf tests that.

## RomM

`romm` of [tapeshelf-org/exporters](https://github.com/tapeshelf-org/exporters) describes the games of a [RomM](https://github.com/rommapp/romm) server, with their covers. It is an ordinary exporter on the kit: tapeshelf knows nothing about RomM and never gets its token. [Its README](https://github.com/tapeshelf-org/exporters/blob/main/romm/README.md) says which token it needs and how to run it beside tapeshelf. It was tried with a real server of 26,000 games.
