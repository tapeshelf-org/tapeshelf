"""Describes the games that a RomM server knows. README.md says how to set it up.

What RomM answers is not trusted: it has its texts from many places, and something else could
answer at its address. So every answer has a limit, and every value is looked at before it is
used."""

import collections
import datetime
import http.client
import json
import os
import re
import socket
import ssl
import time
import unicodedata
import urllib.parse

from tapeshelf_exporter import MAX_BUNDLE, MAX_PICTURE, Error, log, serve

PAGE = 500  # games in one request; RomM allows 1,000
MAX_PAGE = 64 << 20
PAGE_SECONDS = 120  # for a whole page
COVER_SECONDS = 30
MAX_GAMES = 200_000  # the limit of tapeshelf
MAX_COVERS = MAX_BUNDLE // 8 * 7  # for all of them, so that the texts always fit into the bundle
MAX_FAILURES = 5  # covers without any answer, one after another
RESOURCES = "/assets/romm/resources/"
FIELDS = [
    {"name": "platform", "label": "Platform", "filter": True},
    {"name": "genre", "label": "Genre", "filter": True},
    {"name": "developer", "label": "Developer"},
    {"name": "publisher", "label": "Publisher", "detail": True},
    {"name": "company", "label": "Company", "detail": True},
    {"name": "players", "label": "Players", "detail": True},
    {"name": "regions", "label": "Regions", "detail": True},
    {"name": "languages", "label": "Languages", "detail": True},
    {"name": "rating", "label": "Rating"},
]


# The names that RomM has for the ids of a game at the services that know it. Not among them are
# those that stand for a file or a picture, such as gamelist_id and libretro_id.
IDS = ("igdb_id", "ss_id", "moby_id", "launchbox_id", "ra_id", "hasheous_id", "tgdb_id", "flashpoint_id", "steam_id", "gog_id")


class NoAnswer(Exception):
    """RomM cannot be reached, or stops in the middle. The text is for the user."""


class RomM:
    """Asks one server. It follows no redirect and knows no other host, so the token cannot go
    anywhere else, whatever an answer says."""

    def __init__(self, url, token, token_file):
        self.url, self._token_file = url, token_file
        parts = urllib.parse.urlsplit(url)
        kind = http.client.HTTPSConnection if parts.scheme == "https" else http.client.HTTPConnection
        self._connection = kind(parts.hostname, parts.port)
        self._folder = parts.path
        self._headers = {"Authorization": "Bearer " + token, "Accept-Encoding": "identity", "User-Agent": "tapeshelf-exporter-romm"}

    def get(self, path, limit, seconds):
        """Returns the status, the header Location, and the body or None if it is longer than
        limit. The connection stays open for the next request."""
        while True:
            used = self._connection.sock is not None
            try:
                return self._get(path, limit, seconds)
            except (OSError, http.client.HTTPException) as error:
                self._connection.close()
                # A server may close a connection that waits for the next request.
                if not (used and isinstance(error, (ConnectionError, ssl.SSLEOFError))):
                    raise NoAnswer(_why(error, seconds)) from None

    def _get(self, path, limit, seconds):
        end = time.monotonic() + seconds
        self._connection.timeout = seconds
        if self._connection.sock:
            self._connection.sock.settimeout(seconds)
        self._connection.request("GET", self._folder + path, headers=self._headers)
        with self._connection.getresponse() as response:
            body = bytearray()
            while part := response.read1(1 << 16):  # what there is, so that a slow one is noticed
                body += part
                if len(body) > limit:
                    self._connection.close()
                    return response.status, None, None
                if time.monotonic() > end:
                    raise socket.timeout()
            if response.length:
                raise ConnectionAbortedError()
            return response.status, response.getheader("Location"), bytes(body)

    def api(self, path, **query):
        """Returns what RomM answers as JSON."""
        target = path + ("?" + urllib.parse.urlencode(query) if query else "")
        try:
            status, to, body = self.get(target, MAX_PAGE, PAGE_SECONDS)
        except NoAnswer as error:
            raise Error(f"RomM does not answer at {self.url}: {error}")
        if status == 401:
            raise Error(f"RomM refuses the token in {self._token_file}. It is wrong or has expired, or its user is disabled")
        if status == 403:
            raise Error(f"The token in {self._token_file} may not do enough. In RomM it needs the permissions roms.read and platforms.read")
        if 300 <= status < 400:
            raise Error(f"{self.url} leads to {_host(to)}, and this exporter follows no redirect. Set ROMM_URL to the address of RomM itself")
        if status != 200:
            raise Error(f"RomM answers {path} with the status {status}; its log may say why")
        if body is None:
            raise Error(f"RomM answers {path} with more than {MAX_PAGE >> 20} MiB")
        try:
            return json.loads(body)
        except (ValueError, RecursionError):
            raise Error(f"Something answers at {self.url}, but it does not seem to be RomM: {path} is no JSON")

    def platforms(self):
        """Returns the name of each platform by its id."""
        platforms = self.api("/api/platforms")
        if not isinstance(platforms, list):
            raise self._unknown("/api/platforms")
        return {_number(p.get("id")): _text(p.get("display_name")) or _text(p.get("name")) for p in platforms if isinstance(p, dict)}

    def games(self):
        """Returns every game once, page by page."""
        seen, offset, total = set(), 0, 0
        # By id, so that a new game is the last one. Without the extras, each page would name
        # the ids of all games.
        query = {"limit": PAGE, "order_by": "id", "order_dir": "asc", "with_char_index": "false",
                 "with_rom_id_index": "false", "with_provider_metadata": "false"}
        for _ in range(2 * MAX_GAMES // PAGE):
            page = self.api("/api/roms", offset=offset, **query)
            if not isinstance(page, dict) or not isinstance(page.get("items"), list) or not isinstance(page.get("total"), int):
                raise self._unknown("/api/roms")
            items, before, total = page["items"], total, page["total"]
            if total < before:
                # Games were deleted since the last page, and the others have moved up.
                offset = max(0, offset - (before - total))
                continue
            for game in items:
                key = _id(game)
                if key is None or key not in seen:  # one without an id is left out later
                    seen.add(key)
                    yield game
            offset += len(items)
            if offset >= total:
                return
            if not items:
                raise Error(f"RomM says that it has {total} games, but sends only {offset}")
            if len(seen) > MAX_GAMES:
                break
        raise Error(f"RomM has more than {MAX_GAMES} games, or its list never ends")

    def _unknown(self, path):
        return Error(f"RomM answers {path} in a way that this exporter does not know. Its README says which version it was made for")


def _why(error, seconds):
    """Never has a text from the server, which can contain anything."""
    if isinstance(error, socket.timeout):
        return f"nothing complete came in {seconds} seconds"
    if isinstance(error, socket.gaierror):
        return "there is no server with this name"
    if isinstance(error, ConnectionRefusedError):
        return "nothing listens at this port"
    if isinstance(error, ssl.SSLCertVerificationError):
        return f"its certificate is not valid ({error.verify_message})"
    if isinstance(error, ssl.SSLError):
        return "it does not speak https at this port"
    if isinstance(error, ConnectionError):
        return "it has closed the connection"
    if isinstance(error, http.client.HTTPException):
        return "it does not speak HTTP"
    return error.strerror or type(error).__name__


def _host(address):
    """The address without its path and its query, which can be something secret."""
    try:
        parts = urllib.parse.urlsplit(address or "")
        return f"{parts.scheme}://{parts.hostname}" if parts.hostname else "another page"
    except ValueError:
        return "another address"


def _text(value):
    return value.strip() if isinstance(value, str) else ""


def _texts(value):
    """As many texts as a field can have, each once and not longer than allowed."""
    texts = [_text(one) for one in value] if isinstance(value, list) else []
    return list(dict.fromkeys(one for one in texts if one and len(one.encode("utf-8", "replace")) <= 500))[:32]


def _number(value):
    return value if isinstance(value, (int, float)) and not isinstance(value, bool) else None


def _id(game):
    value = game.get("id") if isinstance(game, dict) else None
    return value if isinstance(value, int) and not isinstance(value, bool) else None


def _year(milliseconds):
    try:
        return (datetime.datetime(1970, 1, 1) + datetime.timedelta(milliseconds=milliseconds)).year if milliseconds else None
    except (OverflowError, ValueError):
        return None


def _group(game):
    """Returns the same text for all versions of a game on one platform: its first id, or its
    title. A game that has only its second id in common with another one is not added to it:
    RomM has a wrong id here and there, which would then join two stacks of other games."""
    platform = _number(game.get("platform_id"))
    if platform is None:
        return None
    for name in IDS:
        value = game.get(name)
        if _number(value) or _text(value):
            return f"{platform} {name} {_text(value) or value}"
    title = " ".join(_text(game.get("name")).lower().split())
    return f"{platform} title {title}" if title else None


def _edition(game):
    """Returns what RomM has read from the name of the file, such as "Europe, Rev 1, French"."""
    revision = _text(game.get("revision"))
    if revision and not revision.lower().startswith("rev"):
        revision = "Rev " + revision
    version = _text(game.get("version"))
    if version[:1].isdigit():
        version = "v" + version
    parts = _texts(game.get("regions")) + [revision, version] + _texts(game.get("languages")) + _texts(game.get("tags"))
    return ", ".join(dict.fromkeys(part for part in parts if part))


def _good(path):
    """Says whether this is a path that stays below the folder where it begins."""
    return isinstance(path, str) and not re.search(r"[\\\0]", path) and not any(part in ("", ".", "..") for part in path.split("/"))


def _parts(path):
    """Returns the parts of a path to compare them: "é" can be one character or two."""
    return tuple(unicodedata.normalize("NFC", path).split("/"))


def _inside(path, folders):
    path = unicodedata.normalize("NFC", path)
    return any(not folder or (path + "/").startswith(folder + "/") for folder in folders)


class Places:
    """Knows where a path of RomM is below the storage folder of tapeshelf: in the folder of the
    longest line of ROMM_FOLDERS that fits, and otherwise below ROMM_LIBRARY_PREFIX."""

    def __init__(self, prefix, lines):
        self._prefix = prefix.strip("/")
        if self._prefix and not _good(self._prefix):
            raise Error("ROMM_LIBRARY_PREFIX has to be a path below the storage folder of tapeshelf, such as games/retro")
        self._folders = {}
        # One in each line, because a name can have spaces and commas. A second "=" is refused:
        # it is most likely a second folder in the same line.
        for line in filter(None, map(str.strip, lines.split("\n"))):
            there, *here = (path.strip() for path in line.split("="))
            there = there.strip("/")
            if len(here) != 1 or not here[0] or not _good(there) or here[0].strip("/") and not _good(here[0].strip("/")):
                raise Error(f"ROMM_FOLDERS has the line {line!r}. Each line has to name one folder of RomM's library and the same "
                            "folder below the storage folder of tapeshelf, such as roms=games")
            if _parts(there) in self._folders:
                raise Error(f"ROMM_FOLDERS names the folder {there!r} of RomM twice")
            self._folders[_parts(there)] = here[0].strip("/")

    def _named(self, parts):
        """Returns how many parts of a path the line has that counts for it, or 0."""
        return next((end for end in range(len(parts), 0, -1) if parts[:end] in self._folders), 0)

    def find(self, path):
        """Returns the path below the storage folder, or None if it is none of a file there."""
        if not _good(path):
            return None
        parts = _parts(path)
        end = self._named(parts)
        here = self._folders[parts[:end]] if end else self._prefix
        return "/".join(filter(None, [here, *path.split("/")[end:]])) or None

    def hint(self, path, known):
        """Returns what to set so that a game is in the collection, or None. known has paths of
        the collection by their last part: one with the name of the game or of a folder around
        it shows where that is."""
        parts, there = _parts(path), path.split("/")
        named = self._named(parts)
        for end in range(len(parts), named, -1):
            if parts[end - 1] not in known:
                continue
            here = known[parts[end - 1]].split("/")
            # The folder as far up as possible, but not one that has a line already.
            while here and end > (named + 1 if named else 0) and _parts(here[-1])[0] == parts[end - 1]:
                here.pop()
                end -= 1
            there, here = "/".join(there[:end]), "/".join(here)
            if not there:
                return f"Perhaps ROMM_LIBRARY_PREFIX has to be {here!r}" if here != self._prefix else None
            return f"Perhaps ROMM_FOLDERS needs the line {there + '=' + (here or '/')!r}" if "=" not in there + here else None
        return None


def _known(folders, items):
    """Returns paths of the collection by their last part, for Places.hint."""
    known = {}
    paths = [item["path"] for item in items]
    # The folder around an item is one of the collection, or in one.
    for path in folders + paths + [path.rpartition("/")[0] for path in paths]:
        if path:
            known.setdefault(_parts(path)[-1], path)
    return known


class LeftOut:
    """Says in the log what was left out and why, but not 50,000 times."""

    def __init__(self):
        self._times = collections.Counter()

    def __call__(self, what, why):
        self._times[why] += 1
        if self._times[why] <= 3:
            log(f"left out {what}: {why}")

    def sums(self):
        for why, times in self._times.items():
            if times > 3:
                log(f"left out {times} in all: {why}")


class Covers:
    """Finds the small cover of a game: in the folder with the resources of RomM if there is
    one, otherwise at its web server."""

    def __init__(self, romm, folder, left_out):
        self._romm, self._folder, self._left_out = romm, folder, left_out
        self._bytes = self._failures = self.count = 0

    def add(self, game, out):
        """Returns what out.entry() needs. A cover that cannot be used costs only itself."""
        where = _text(game.get("path_cover_small"))
        if not where or self._failures >= MAX_FAILURES:
            return None
        data, why = self._read(where) if self._folder else self._fetch(where)
        if data is not None and self._bytes + len(data) > MAX_COVERS:
            data, why = None, "all covers together are too large for one bundle"
        if data is None:
            return self._left_out(f"the cover of game {game['id']}", why)
        picture = out.picture(str(game["id"]), data)
        if picture:
            self._bytes += len(data)
            self.count += 1
        return picture

    def _read(self, where):
        # What RomM says is an address: the path on its web server and the time of the change.
        where = where.split("?")[0]
        where = where[len(RESOURCES):] if where.startswith(RESOURCES) else where.lstrip("/")
        try:
            folder = os.path.realpath(self._folder)
            file = os.path.realpath(os.path.join(folder, where))
            if os.path.commonpath([folder, file]) != folder:
                return None, "it is outside of ROMM_RESOURCES_DIR"
            if not os.path.isfile(file):
                return None, "it is not in ROMM_RESOURCES_DIR"
            with open(file, "rb") as cover:
                data = cover.read(MAX_PICTURE + 1)
        except OSError as error:
            return None, f"it cannot be read ({error.strerror})"
        except ValueError:
            return None, "its path is none"
        return (data, "") if len(data) <= MAX_PICTURE else (None, "it is too large")

    def _fetch(self, where):
        if where.startswith(self._romm.url + "/"):
            where = where[len(self._romm.url):]
        if "://" in where or where.startswith("//"):
            return None, "it is at another server"
        where, _, query = where.partition("?")
        where = where if where.startswith("/") else RESOURCES + where
        if ".." in where.split("/"):
            return None, "its path is none"
        # RomM does not encode the space in the time.
        target = urllib.parse.quote(where, errors="replace") + "?" + urllib.parse.quote(query, safe="=&", errors="replace")
        try:
            status, _, data = self._romm.get(target.rstrip("?"), MAX_PICTURE, COVER_SECONDS)
        except NoAnswer as error:
            self._failures += 1
            if self._failures == MAX_FAILURES:
                log(f"no covers from here on, because {MAX_FAILURES} in a row did not come")
            return None, f"RomM does not send it: {error}"
        self._failures = 0
        if status != 200:
            return None, f"RomM answers with the status {status}"
        return (data, "") if data is not None else (None, "it is too large")


def _address(name, value):
    """Returns an address without a "/" at its end. The error does not repeat it, because it
    could have a password."""
    try:
        parts = urllib.parse.urlsplit(value)
        good = re.fullmatch("https?://[!-~]+", value) and parts.hostname and parts.port != 0
    except ValueError:
        good = False
    if not good or parts.username is not None or parts.query or parts.fragment:
        raise Error(f"{name} has to look like http://romm:8080, without a user, a password or a query")
    return value.rstrip("/")


def _token(file):
    if not file:
        raise Error("ROMM_TOKEN_FILE is not set. It names the file with a client token of RomM")
    try:
        with open(file, encoding="utf-8") as opened:
            token = opened.read(10_000).strip()
    except OSError as error:
        raise Error(f"The token cannot be read from {file}: {error.strerror}")
    except ValueError:
        token = ""
    # Anything else would be in the text of an exception of http.client.
    if not re.fullmatch("[!-~]+", token):
        raise Error(f"{file} has to contain one token and nothing else")
    return token


def export(request, items, out):
    started = time.monotonic()
    setting = os.environ.get
    file = setting("ROMM_TOKEN_FILE", "")
    romm = RomM(_address("ROMM_URL", setting("ROMM_URL", "")), _token(file), file)
    public = _address("ROMM_PUBLIC_URL", setting("ROMM_PUBLIC_URL") or romm.url)
    places = Places(setting("ROMM_LIBRARY_PREFIX", ""), setting("ROMM_FOLDERS", ""))
    resources = setting("ROMM_RESOURCES_DIR", "")
    if resources and not os.path.isdir(resources):
        raise Error(f"ROMM_RESOURCES_DIR is not a folder: {resources}")
    folders = [unicodedata.normalize("NFC", folder.strip("/")) for folder in request.get("folders") or [""]]

    out.header(entry=("game", "games"), fields=FIELDS)
    left_out = LeftOut()
    covers = Covers(romm, resources, left_out)
    platforms = romm.platforms()
    read = described = 0
    elsewhere = hint = known_paths = None
    for game in romm.games():
        read += 1
        if _id(game) is None:
            left_out("something in the list of games", "it has no id")
            continue
        if game.get("is_physical") or game.get("missing_from_fs"):
            continue  # it has no file, or not any more
        # Only this path says where a game is: the slug of a platform can differ from its folder.
        path = places.find(game.get("full_path"))
        if path is None:
            left_out(f"game {game['id']}", "its path is none in the library")
            continue
        if not _inside(path, folders):
            if not described and not hint:
                known_paths = _known(folders, items) if known_paths is None else known_paths
                hint = places.hint(game["full_path"], known_paths)
                elsewhere = path if hint else elsewhere or path
            continue
        known = game.get("metadatum")
        known = known if isinstance(known, dict) else {}
        platform = platforms.get(_number(game.get("platform_id"))) or _text(game.get("platform_display_name"))
        rating = _number(known.get("average_rating")) or 0
        fields = {
            "platform": platform[:100],
            "genre": _texts(known.get("genres")),
            "developer": _texts(known.get("developers")),
            "publisher": _texts(known.get("publishers")),
            "players": _text(known.get("player_count"))[:100],
            "regions": _texts(game.get("regions")),
            "languages": _texts(game.get("languages")),
            "rating": round(rating) if 0 < rating <= 100 else 0,
        }
        if not fields["developer"] and not fields["publisher"]:
            # RomM did not always tell the two apart. It learns it with the next scan of a game.
            fields["company"] = _texts(known.get("companies"))
        out.entry(path, title=_text(game.get("name")), subtitle=platform, year=_year(_number(known.get("first_release_date"))),
                  description=_text(game.get("summary")), picture=covers.add(game, out),
                  group=_group(game), edition=_edition(game),
                  fields={name: value for name, value in fields.items() if value}, links={"RomM": f"{public}/rom/{game['id']}"})
        described += 1
    left_out.sums()
    if not read:
        raise Error("RomM has no games that the user of the token can see")
    if elsewhere and not described:
        raise Error(f"None of the {read} games in RomM is in {', '.join(folders)}. One of them would be {elsewhere!r}. "
                    f"Check ROMM_LIBRARY_PREFIX and ROMM_FOLDERS{'. ' + hint if hint else ''}")
    log(f"{described} of {read} games, {covers.count} covers, {time.monotonic() - started:.1f} seconds")


serve(export, name="romm", version="1")
