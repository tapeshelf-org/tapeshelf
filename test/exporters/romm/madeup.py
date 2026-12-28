"""A made-up RomM for the tests of the exporter, and to try it without a real one:

    python3 exporters/romm/madeup.py

It answers as RomM 5.5.2 does, as far as the exporter asks, and knows a few invented games,
or as many as GAMES says. The first part of a path can make it behave badly: the dictionary
WAYS says how. It also has a second server that never should be asked anything."""

import http.server
import json
import os
import struct
import sys
import threading
import time
import urllib.parse
import zlib

TOKENS = {"Bearer rmm_madeup": 200, "Bearer rmm_lessrights": 403}
MAX_PAGE = int(os.environ.get("PAGE", "4"))  # so that a few games are three pages
COVERS = "/assets/romm/resources/roms/"
STAMP = "?ts=2026-12-18 19:00:00+00:00"  # RomM sends the space as it is
PLATFORMS = [{"id": 1, "name": "Game Boy Advance", "display_name": "Game Boy Advance", "slug": "gba", "fs_slug": "gba"},
             {"id": 2, "name": "PlayStation", "display_name": "PlayStation (Sony)", "slug": "psx", "fs_slug": "psx"},
             {"id": 3, "name": "PlayStation 4", "display_name": "PlayStation 4", "slug": "ps4", "fs_slug": "ps4"},
             {"id": 4, "name": "PlayStation 5", "display_name": "PlayStation 5", "slug": "ps5", "fs_slug": "ps5"},
             # The folder of a platform can have another name than its slug.
             {"id": 5, "name": "PlayStation Vita", "display_name": "PlayStation Vita", "slug": "psvita", "fs_slug": "Vita, handheld"}]


def png(number, side=8):
    """A picture with one colour for each number."""
    def chunk(kind, data):
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))
    row = b"\0" + bytes((number % 251, number % 241, number % 239)) * side
    return b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", side, side, 8, 2, 0, 0, 0)) + chunk(b"IDAT", zlib.compress(row * side)) + chunk(b"IEND", b"")


def game(number, platform, name, title, cover="", **more):
    known = {"rom_id": number, "genres": [], "companies": [], "publishers": [], "developers": [], "player_count": None,
             "first_release_date": None, "average_rating": None}
    known.update(more.pop("known", {}))
    value = {"id": number, "platform_id": platform, "platform_display_name": PLATFORMS[platform - 1]["display_name"],
             "platform_slug": PLATFORMS[platform - 1]["slug"],
             "fs_name": name, "full_path": f"roms/{PLATFORMS[platform - 1]['fs_slug']}/{name}", "name": title, "summary": None,
             "igdb_id": None, "ss_id": None, "moby_id": None, "launchbox_id": None, "flashpoint_id": None, "gamelist_id": f"random-{number}",
             "revision": None, "version": None, "regions": [], "languages": [], "tags": [], "path_cover_small": cover and COVERS + cover + STAMP, "metadatum": known,
             "is_physical": False, "missing_from_fs": False}
    value.update(more)
    return value


GAMES = [
    game(1, 1, "Lantern Road (Europe).gba", "Lantern Road", "1/1/cover/small.png", summary="A lamplighter walks through a valley.\n\nEvery lamp tells a story.",
         regions=["Europe"], languages=["English", "French"],
         known={"genres": ["Adventure", "Puzzle"], "developers": ["Small Hours"], "publishers": ["Paper Moon"], "companies": ["Paper Moon", "Small Hours"],
                "player_count": "1-2", "first_release_date": 1015891200000, "average_rating": 87.6}),
    game(2, 2, "Tin Orchestra", "Tin Orchestra", "2/2/cover/small.png",  # a folder with several files
         known={"genres": ["Music"], "companies": ["Brass & Sons"], "first_release_date": 915148800000}),
    game(3, 1, "Zażółć (Poland).gba", "Zażółć", ""),
    game(4, 2, "unknown disc.bin", None),  # no metadata at all
    game(5, 1, "Cover Gone.gba", "Cover Gone", "1/5/cover/gone.png"),
    game(6, 1, "Cover Text.gba", "Cover Text", "1/6/cover/text.png"),
    game(7, 1, "Cover Large.gba", "Cover Large", "1/7/cover/large.png"),
    game(8, 1, "On The Shelf.gba", "On The Shelf", is_physical=True),
    game(9, 1, "Deleted.gba", "Deleted", missing_from_fs=True),
    game(10, 1, "Second Lantern.gba", "Second Lantern", "1/10/cover/small.png"),
]
GAMES.append(dict(GAMES[0], name="Lantern Road, again"))

# Several files of a game. The last ones have an id in common that is not the first one of both.
VERSIONS = [
    game(201, 1, "Glass Harbour (Europe) (En,Fr).gba", "Glass Harbour", igdb_id=7, ss_id=70, regions=["Europe"], languages=["English", "French"]),
    game(202, 1, "Glass Harbour (USA) (Rev 1) (Beta).gba", "Glass Harbour", "1/202/cover/small.png", igdb_id=7, regions=["USA"], revision="1", tags=["Beta", "Beta"]),
    game(203, 1, "Garasu no Minato (Japan) (v1.2).gba", "Garasu no Minato", igdb_id=7, regions=["Japan"], version="1.2"),
    game(204, 2, "Glass Harbour (Europe).bin", "Glass Harbour", igdb_id=7, regions=["Europe"]),  # another platform
    game(205, 1, "seven.gba", "Seven Bells", ss_id=7),  # the same number at another service
    game(206, 1, "seven (Rev A).gba", "Seven  bells", ss_id=7, igdb_id=0, moby_id=5, revision="Rev A"),
    game(207, 1, "flash one.gba", "Flash", flashpoint_id="b3c1"),
    game(208, 1, "flash two.gba", "Flash II", flashpoint_id="b3c1"),
    game(209, 1, "Quiet Mill.gba", "Quiet Mill"),  # no id at all
    game(210, 1, "Quiet Mill (Proto).gba", "quiet  Mill", tags=["Proto"]),
    game(211, 1, "nameless.gba", None),
    game(212, 1, "Iron Kite.gba", "Iron Kite", igdb_id=8, ss_id=80),
    game(213, 1, "Iron Lily.gba", "Iron Lily", igdb_id=9, ss_id=80),
]

# Games of newer consoles: one file, or a folder. RomM may list fewer files than a folder has,
# so only the path of the game counts.
CONSOLES = [
    game(301, 1, "Lantern Road (Europe).gba", "Lantern Road"),
    game(302, 3, "Copper Tide.pkg", "Copper Tide", files=["Copper Tide.pkg"]),
    game(303, 3, "Hollow Signal", "Hollow Signal", files=["Hollow Signal.pkg"]),  # and "Hollow Signal update.pkg" and DLC/
    game(304, 4, "Night Ferry.ffpfsc", "Night Ferry", files=["Night Ferry.ffpfsc"]),
    game(305, 4, "Paper Comet", "Paper Comet", files=["Paper Comet.pkg", "Paper Comet update.pkg"]),  # and dlc/
    game(306, 4, "Salt and Cinder", "Salt and Cinder", files=[]),  # archive/Salt and Cinder.7z.001 and .002
    game(307, 5, "Small Orbit", "Small Orbit"),
    game(308, 2, "Old Drum.bin", "Old Drum", full_path="roms/ps/Old Drum.bin"),  # roms/ps is not roms/ps5
    game(309, 1, "Zażółć.gba", "Zażółć", full_path="roms/Pokój/Zażółć.gba"),
]

# Nothing here is as it should be. The last one is, to show that the others cost only themselves.
BAD = [
    "no game", None, {"name": "without an id"}, {"id": "1", "full_path": "roms/gba/text.gba"},
    {"id": 101}, game(102, 1, "x", "up", full_path="roms/../../secret"), game(103, 1, "x", "absolute", full_path="/etc/passwd"),
    game(104, 1, "x", "back", full_path="roms\\gba\\x"), game(105, 1, "x", "list", full_path=["roms"]),
    {"id": 106, "full_path": "roms/gba/all wrong.gba", "name": 7, "summary": ["x"], "platform_id": {}, "platform_display_name": 3, "regions": "Europe",
     "languages": [None, 5, "x" * 501, " Polish ", "Polish"], "path_cover_small": {"a": 1}, "metadatum": [1]},
    game(107, 1, "wrong numbers.gba", "t" * 400, known={"first_release_date": 10 ** 30, "average_rating": float("nan"), "player_count": 4, "genres": [str(n) for n in range(40)]}),
    game(108, 1, "two\nlines\u202e.gba", "two\nlines"),
    game(109, 1, "half \ud800.gba", "half"),
    # Covers that lead elsewhere.
    game(110, 1, "cover elsewhere.gba", "elsewhere", path_cover_small="OTHER/cover.png"),
    game(111, 1, "cover without http.gba", "elsewhere", path_cover_small="//HOST/cover.png"),
    game(112, 1, "cover redirected.gba", "redirected", "1/112/cover/away.png"),
    game(113, 1, "cover up.gba", "up", path_cover_small="/assets/romm/resources/../../../api/users"),
    game(114, 1, "cover up too.gba", "up", path_cover_small="../../../../../../../../etc/hosts"),
    game(115, 1, "cover zero.gba", "zero", path_cover_small="roms/\0/small.png"),
    game(116, 1, "good.gba", "good", path_cover_small="roms/1/1/cover/small.png"),  # an older RomM may say it like this
]

WAYS = {
    "versions": "several files of one game",
    "consoles": "games of newer consoles, as files and as folders",
    "bad": "games whose values are all wrong",
    "shrinks": "two games are deleted after the first page",
    "repeats": "the same page, whatever is asked for, and a total that grows",
    "half": "fewer games than the total says",
    "empty": "no games",
    "endless": "a page that never ends",
    "drips": "a page that comes one byte at a time",
    "cut": "a page that breaks off",
    "deep": "JSON that is too deep to read",
    "html": "a page for people",
    "other": "JSON, but not that of RomM",
    "broken": "the status 502",
    "away": "a redirect to the other server",
    "closes": "covers are never answered",
    "impatient": "a connection that closes after each answer, without a word",
}


class Handler(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    other, games, asked = "", GAMES, 0

    def do_GET(self):
        parts = urllib.parse.urlsplit(self.path)
        way, path = "", parts.path
        if path.split("/")[1] in WAYS:
            way, path = path.split("/")[1], path[path.index("/", 1):]
        sent = self.headers.get("Authorization")
        self.close_connection = self.close_connection or way == "impatient"
        self.say(("the made-up RomM got", self.path, "with a token" if sent else "without a token"))
        status = TOKENS.get(sent, 401)
        if path.startswith("/assets/"):
            return self.cover(way, urllib.parse.unquote(path))
        if status != 200:
            return self.send(status, {"detail": "Not authenticated" if status == 401 else "Forbidden"})
        if way == "html":
            return self.send(200, b"<!DOCTYPE html><title>RomM</title>", "text/html")
        if way == "other":
            return self.send(200, {"status": "ok"})
        if way == "broken":
            return self.send(502, b"Bad Gateway", "text/html")
        if way == "away":
            return self.send(302, b"", "text/html", Location=f"{self.other}/login?next=secret")
        if path == "/api/platforms":
            return self.send(200, PLATFORMS)
        if path != "/api/roms":
            return self.send(404, {"detail": "Not Found"})
        query = dict(urllib.parse.parse_qsl(parts.query))
        self.page(way, int(query["offset"]), min(int(query["limit"]), MAX_PAGE))

    def page(self, way, offset, limit):
        games = {"bad": BAD, "versions": VERSIONS, "consoles": CONSOLES}.get(way, self.games)
        if way == "shrinks" and offset > 0:
            games = games[2:]
        page = {"items": games[offset:offset + limit], "total": len(games), "limit": limit, "offset": offset}
        if way == "repeats":
            page.update(items=games[:limit], total=offset + 1000)
        if way == "half":
            page.update(total=len(games) + 5)
        if way == "empty":
            page.update(items=[], total=0)
        if way == "deep":
            return self.send(200, b"[" * 200_000, "application/json")
        if way == "cut":
            self.send(200, page, length=1000)
            self.close_connection = True
            return None
        if way not in ("endless", "drips"):
            return self.send(200, page)
        self.send_response(200)
        self.end_headers()
        self.close_connection = True
        try:
            while True:
                self.wfile.write(b" " * (1 << 20 if way == "endless" else 1))
                time.sleep(0 if way == "endless" else 0.02)
        except OSError:
            self.say(("the made-up RomM was cut off",))

    def cover(self, way, path):
        number = path[len(COVERS):].split("/")[1]
        if way == "closes":
            self.close_connection = True
        elif not number.isdigit():
            self.send(404, b"Not Found", "text/html")
        elif path.endswith("small.png"):
            self.send(200, png(int(number)) + bytes(0 if self.games is GAMES else 12_000), "image/png")
        elif path.endswith("text.png"):
            self.send(200, b"<!DOCTYPE html>", "text/html")
        elif path.endswith("large.png"):
            self.send(200, png(int(number)) + bytes(8 << 20), "image/png")
        elif path.endswith("away.png"):
            self.send(302, b"", "text/html", Location=f"{self.other}/cover.png")
        else:
            self.send(404, b"Not Found", "text/html")

    def send(self, status, body, kind="application/json", length=0, **headers):
        if not isinstance(body, bytes):
            body = json.dumps(body).replace("OTHER", self.other).replace("//HOST", self.other[5:]).encode()
        self.send_response(status)
        self.send_header("Content-Type", kind)
        self.send_header("Content-Length", str(len(body) + length))
        for name, value in headers.items():
            self.send_header(name, value)
        self.end_headers()
        self.wfile.write(body)

    def say(self, words):
        if self.games is GAMES:
            print(*words, file=sys.stderr, flush=True)

    def log_message(self, text, *args):
        pass


class Other(http.server.BaseHTTPRequestHandler):
    """What nobody should ask."""

    def do_GET(self):
        print("the other server got", self.path, dict(self.headers), file=sys.stderr, flush=True)
        self.send_error(404)


def main():
    many = int(os.environ.get("GAMES", "0"))
    if many:
        # Of every 16 games, 3 are one, and there is one with 31 versions.
        def igdb(n):
            return 2 if n <= 62 and n % 2 == 0 else n - n % 16 + 2 if n % 16 in (2, 4, 6) else n
        Handler.games = [game(n, n % 2 + 1, f"Game {n:06} (World).bin", f"Game {n}", f"{n % 2 + 1}/{n}/cover/small.png", summary="A long story. " * 60,
                              regions=["World"], igdb_id=igdb(n), revision=str(n % 16), known={"genres": ["Puzzle"], "developers": [f"Studio {n % 500}"], "first_release_date": n * 10 ** 7, "average_rating": 50.5})
                         for n in range(1, many + 1)]
    address = os.environ.get("HOST", "127.0.0.1")
    other = http.server.ThreadingHTTPServer((address, 0), Other)
    threading.Thread(target=other.serve_forever, daemon=True).start()
    Handler.other = f"http://{address}:{other.server_port}"
    server = http.server.ThreadingHTTPServer((address, int(os.environ.get("PORT", "8090"))), Handler)
    print("the made-up RomM listens on port", server.server_port, file=sys.stderr, flush=True)
    server.serve_forever()


main()
