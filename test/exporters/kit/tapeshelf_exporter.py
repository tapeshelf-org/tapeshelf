"""The kit for exporters: everything that docs/exporters.md of tapeshelf asks for, in one
file. It needs Python 3.9 or newer and nothing else. Copy it beside your exporter, or use
the image from the Dockerfile here. An exporter is a function that describes files:

    from tapeshelf_exporter import serve

    def export(request, items, out):
        out.header(entry=("film", "films"))
        for item in items:
            out.entry(item["path"], title="...", picture=out.picture("1", "1.jpg"))

    serve(export, name="films", version="1")

request is the first line of the request, and items has the others. The bundle is collected
in a temporary file and sent when export() has returned. So entries and pictures can come in
any order, nothing large is in memory, and after an exception tapeshelf gets the error and
never a part of a bundle. The folder for temporary files (TMPDIR) needs room for it.

The program listens on the port PORT (8080, or 0 for any free one) of the address HOST (all
addresses). It makes one bundle at a time; other requests for one wait.
"""

import datetime
import hashlib
import http.server
import io
import json
import os
import re
import select
import shutil
import signal
import socket
import socketserver
import sys
import tarfile
import tempfile
import threading
import traceback

CONTRACT = 1
MAX_REQUEST = 256 << 20
MAX_BUNDLE = 8 << 30  # the limits of tapeshelf
MAX_PICTURE = 8 << 20


class Error(Exception):
    """An error with a text for the user of tapeshelf. The text of any other exception goes
    only into the log, because it could contain a password."""


class Gone(Exception):
    """tapeshelf does not wait any longer."""


def log(*words):
    print(*words, file=sys.stderr, flush=True)


class Bundle:
    """What export() gets as out."""

    def __init__(self, exporter, gone):
        self._gone = gone
        self._head = {"format": "tapeshelf-summary", "version": 1, "exporter": exporter}
        self._head["generated_at"] = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
        self._pictures = {}
        # summary.jsonl has to be the first file, but it is complete only at the end. So it
        # has a file of its own, and the other one has the rest of the tar stream. Neither has
        # a name, so nothing stays behind, whatever happens to this process.
        self._entries = tempfile.TemporaryFile()
        self._rest = tempfile.TemporaryFile()
        self._tar = tarfile.open(fileobj=self._rest, mode="w", format=tarfile.PAX_FORMAT)

    def header(self, entry=("entry", "entries"), fields=()):
        """entry is what one entry and several are called. fields is a list such as
        [{"name": "genre", "label": "Genre", "filter": True}]."""
        self._head["entry"] = {"one": entry[0], "many": entry[1]}
        self._head["fields"] = list(fields)

    def entry(self, path, title=None, subtitle=None, year=None, description=None,
              picture=None, tags=None, fields=None, links=None, group=None, edition=None):
        """Describes the file or folder at path, as the request names it. What is empty is
        left out, and a text that is too long is cut. Entries with the same group are versions
        of one thing, and edition says which one it is."""
        entry = {"path": path, "title": _cut(title, 300), "subtitle": _cut(subtitle, 300), "year": year,
                 "description": _cut(description, 8000), "picture": picture, "tags": tags,
                 "fields": fields, "links": links, "group": _short(group), "edition": _cut(edition, 300)}
        try:
            self._entries.write(_line({key: value for key, value in entry.items() if value}))
        except (TypeError, ValueError) as error:  # a name that is no text, a number that is none
            log(f"left out {path!r}: {error}")
        self._check()

    def picture(self, name, data):
        """Adds a JPEG, PNG or WebP, as bytes or as the path of a file. name is any text that
        is another one for another picture. Returns what entry() needs as picture, or None if
        the picture cannot be used, so that a bad one costs only itself."""
        if name in self._pictures:
            return self._pictures[name]
        try:
            if not isinstance(data, bytes):
                with open(data, "rb") as file:
                    data = file.read(MAX_PICTURE + 1)
        except OSError as error:
            return log(f"left out the picture {name!r}: {error}")
        if not (data.startswith((b"\xff\xd8\xff", b"\x89PNG\r\n\x1a\n")) or data[:4] + data[8:12] == b"RIFFWEBP"):
            return log(f"left out the picture {name!r}: it is not a JPEG, PNG or WebP")
        if len(data) > MAX_PICTURE:
            return log(f"left out the picture {name!r}: it has more than {MAX_PICTURE} bytes")
        # The number makes it unique, and the rest is for people.
        readable = re.sub(r"[^A-Za-z0-9.]+", "-", str(name))[-60:]
        self._pictures[name] = f"pictures/{len(self._pictures) + 1}-{readable}"
        self._add(self._pictures[name], data)
        return self._pictures[name]

    def view(self, folder):
        """Adds a page of your own, instead of the one of tapeshelf: a folder with index.html.
        Hidden files stay out."""
        for where, folders, names in os.walk(folder):
            folders[:] = sorted(name for name in folders if not name.startswith("."))
            for name in sorted(name for name in names if not name.startswith(".")):
                path = os.path.join(where, name)
                with open(path, "rb") as file:
                    self._add("view/" + os.path.relpath(path, folder).replace(os.sep, "/"), file.read())

    def _add(self, name, data):
        info = tarfile.TarInfo(name)
        info.size = len(data)
        self._tar.addfile(info, io.BytesIO(data))
        self._check()

    def _check(self):
        if self._gone():
            raise Gone()
        if self._rest.tell() + self._entries.tell() > MAX_BUNDLE:
            raise Error(f"the bundle has more than {MAX_BUNDLE} bytes")

    def finish(self):
        """Returns the parts of the stream, and how long they are together."""
        self._tar.close()  # this adds the end of the tar stream, so it is the last thing
        head = _line(self._head)
        info = tarfile.TarInfo("summary.jsonl")
        info.size = len(head) + self._entries.tell()
        parts = [io.BytesIO(info.tobuf(tarfile.PAX_FORMAT) + head), self._entries,
                 io.BytesIO(bytes(-info.size % tarfile.BLOCKSIZE)), self._rest]
        length = sum(part.seek(0, os.SEEK_END) for part in parts)
        for part in parts:
            part.seek(0)
        return parts, length

    def close(self):
        self._entries.close()
        self._rest.close()


def _line(value):
    return json.dumps(value, ensure_ascii=False, allow_nan=False).encode("utf-8") + b"\n"


def _cut(text, limit):
    if not isinstance(text, str) or len(text.encode("utf-8", "replace")) <= limit:
        return text
    return text.encode("utf-8", "replace")[:limit - 3].decode("utf-8", "ignore") + "…"


def _short(group):
    """A group is only compared and never shown. So a number can be one, and a long text is not
    cut, which could make it the same as another one."""
    if isinstance(group, int):
        return str(group)
    if not isinstance(group, str) or len(group.encode("utf-8", "replace")) <= 300:
        return group
    return hashlib.sha256(group.encode("utf-8", "replace")).hexdigest()


class Handler(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    timeout = 60  # seconds without a single byte from or to tapeshelf
    export, exporter = None, {}  # serve() sets them
    one_at_a_time = threading.Lock()

    def do_GET(self):
        if self.path != "/":
            return self._answer(404, {"error": "there is only GET / and POST /export"})
        self._answer(200, {"exporter": self.exporter["name"], "version": self.exporter["version"], "contracts": [CONTRACT]})

    def do_POST(self):
        if self.path != "/export":
            return self._answer(404, {"error": "there is only GET / and POST /export"})
        length = self.headers.get("Content-Length", "")
        if not length.isdigit() or int(length) > MAX_REQUEST:
            return self._answer(411, {"error": f"the request needs a Content-Length of at most {MAX_REQUEST}"})
        try:
            request, *items = [json.loads(line) for line in self.rfile.read(int(length)).splitlines() if line.strip()]
            contract = request["contract"]
        except (ValueError, TypeError, KeyError):
            return self._answer(400, {"error": "the request is not JSON Lines with a contract in the first line"})
        if contract != CONTRACT:
            return self._answer(400, {"error": f"this exporter knows contract {CONTRACT}, and not {contract!r}"})
        with self.one_at_a_time:
            bundle = Bundle(self.exporter, self._gone)
            try:
                self._export(request, items, bundle)
            finally:
                bundle.close()

    def _export(self, request, items, bundle):
        try:
            if self._gone():
                raise Gone()
            self.export(request, items, bundle)
            parts, length = bundle.finish()
        except Gone:
            self.close_connection = True
            return log("tapeshelf did not wait for the end")
        except Error as error:
            log("error:", error)
            return self._answer(500, {"error": str(error)})
        except (Exception, SystemExit) as error:
            traceback.print_exc()
            return self._answer(500, {"error": f"{type(error).__name__}; the log of the exporter says more"})
        # With the length and the end of the tar, tapeshelf sees it if the rest is missing.
        self.send_response(200)
        self.send_header("Content-Type", "application/x-tar")
        self.send_header("Content-Length", str(length))
        self.end_headers()
        for part in parts:
            shutil.copyfileobj(part, self.wfile, 1 << 20)

    def _gone(self):
        """Says whether the other side has closed the connection."""
        try:
            readable, _, _ = select.select([self.connection], [], [], 0)
            return bool(readable) and not self.connection.recv(1, socket.MSG_PEEK)
        except OSError:
            return True

    def _answer(self, status, value):
        text = _line(value)
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(text)))
        self.end_headers()
        self.wfile.write(text)
        # The rest of a request that was refused would look like the next one.
        self.close_connection = True

    def log_message(self, text, *args):
        log(text % args)


class Server(http.server.ThreadingHTTPServer):
    daemon_threads = True

    def server_bind(self):
        # That of HTTPServer asks the DNS for the name of this computer.
        socketserver.TCPServer.server_bind(self)
        self.server_name, self.server_port = self.server_address[:2]

    def handle_error(self, request, client_address):
        error = sys.exc_info()[1]
        if isinstance(error, (ConnectionError, socket.timeout)):
            log("the connection was cut:", error)
        else:
            super().handle_error(request, client_address)


def serve(export, name, version=""):
    """Answers requests until the process is stopped."""
    Handler.export, Handler.exporter = staticmethod(export), {"name": name, "version": version}
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(0))  # docker stop
    with Server((os.environ.get("HOST", ""), int(os.environ.get("PORT", "8080"))), Handler) as server:
        log(f"{name} listens on port {server.server_port}")
        try:
            server.serve_forever()
        except KeyboardInterrupt:
            pass
