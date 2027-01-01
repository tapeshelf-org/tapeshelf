# Makes tape.tar.gz and files.json with the programs of LTFS and their directory backend,
# in place of a drive. In an image of tapeshelf, which has LTFS and Python:
#
#	docker run --rm --cap-add SYS_ADMIN --device /dev/fuse --security-opt apparmor=unconfined \
#	  --entrypoint python3 -v "$PWD":/out IMAGE /out/tape.py
#
# The tape has blocks of 4 KiB, so that everything on it fits into a small file. What a
# file has must follow from its path and its size alone; content() of tape_test.go does the same.
import io, json, os, subprocess, tarfile, time

TAPE, MNT = "/tmp/tape", "/tmp/mnt"


def run(*args):
    subprocess.run(args, check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


def content(path, size):
    return b"".join(b"%s %08d\n" % (path.encode(), i) for i in range(size // 10 + 1))[:size]


def write(path, size):
    full = os.path.join(MNT, path)
    os.makedirs(os.path.dirname(full), exist_ok=True)
    with open(full, "wb") as f:
        f.write(content(path, size))


def sync():
    os.setxattr(MNT, "user.ltfs.sync", b"1")


class session:
    def __enter__(self):
        self.ltfs = subprocess.Popen(["ltfs", "-f", "-o", "tape_backend=file", "-o", "devname=" + TAPE,
                                      "-o", "sync_type=unmount", MNT], stderr=subprocess.DEVNULL)
        while not os.path.ismount(MNT):
            if self.ltfs.poll() is not None:
                raise SystemExit("ltfs did not mount the tape")
            time.sleep(0.1)

    def __exit__(self, *_):
        # Times of the files are set last, because writing changes them.
        for folder, _, names in os.walk(MNT):
            for i, name in enumerate(sorted(names)):
                full = os.path.join(folder, name)
                if not os.path.islink(full):
                    os.utime(full, ns=(0, 1700000000_123456789 + i * 10**9))
        run("umount", MNT)
        self.ltfs.wait()


os.makedirs(TAPE)
os.makedirs(MNT)
run("mkltfs", "--backend=file", "--device=" + TAPE, "--tape-serial=TEST01", "--volume-name=Próba: 100%",
    "--blocksize=4096", "--rules=size=1M/name=*.small")

with session():
    write("games/one.bin", 10000)
    write("games/exact.bin", 8192)
    write("games/empty.txt", 0)
    write("games/deep/er/zażółć & <gęślą>.txt", 5000)
    write("_tapeshelf/README.txt", 300)
    write("games/other partition.small", 6000)
    os.mkdir(MNT + "/no files")

with session():
    # A sync in the middle of a file begins another extent.
    with open(MNT + "/games/split.bin", "wb", buffering=0) as f:
        data = content("games/split.bin", 30000)
        f.write(data[:10000])
        sync()
        f.write(data[10000:])
    write("names/a:b 100%.txt", 20)
    write("names/line\nbreak.txt", 4097)
    write("names/%41.txt", 12)
    write("games/empty too.txt", 0)
    os.symlink("one.bin", MNT + "/games/link")
    os.setxattr(MNT + "/games/one.bin", "user.note", b"something\0binary")

with session():
    # New bytes in the middle of an old file leave the old blocks where they are.
    with open(MNT + "/games/changed.bin", "wb", buffering=0) as f:
        data = content("games/changed.bin", 20000)
        f.write(data[:5000] + b"#" * 3000 + data[8000:])
        sync()
        f.seek(5000)
        f.write(data[5000:8000])
    with open(MNT + "/games/sparse.bin", "wb", buffering=0) as f:
        data = content("games/sparse.bin", 20000)
        f.seek(6000)
        f.write(data[6000:9000])
        sync()
        f.seek(15000)
        f.write(data[15000:16000])
        f.truncate(20000)
    pack = io.BytesIO()
    with tarfile.open(fileobj=pack, mode="w", format=tarfile.PAX_FORMAT) as t:
        for i in range(5):
            path = "small/%d.txt" % i
            info = tarfile.TarInfo(path)
            info.size = 700 * i
            t.addfile(info, io.BytesIO(content(path, info.size)))
    with open(MNT + "/pack-0001.tar", "wb") as f:
        f.write(pack.getvalue())
    os.remove(MNT + "/_tapeshelf/README.txt")
    write("_tapeshelf/README.txt", 400)

# What LTFS says about the files.
files = []
with session():
    for folder, _, names in os.walk(MNT):
        for name in names:
            full = os.path.join(folder, name)
            if os.path.islink(full):
                continue
            info, place = os.stat(full), {}
            try:
                place = {"partition": os.getxattr(full, "user.ltfs.partition").decode(),
                         "block": int(os.getxattr(full, "user.ltfs.startblock"))}
            except OSError:
                pass
            files.append({"path": os.path.relpath(full, MNT), "size": info.st_size, "mtime": info.st_mtime_ns,
                          "number": info.st_ino, **place})
with open("/out/files.json", "w") as f:
    json.dump(sorted(files, key=lambda f: f["path"]), f, indent=1, ensure_ascii=False)
    f.write("\n")


def plain(info):
    info.uid = info.gid = info.mtime = 0
    info.uname = info.gname = ""
    info.mode = 0o644
    return info


with tarfile.open("/out/tape.tar.gz", "w:gz") as t:
    for name in sorted(os.listdir(TAPE)):  # PARTITION_BLOCK_R is a block, and _F a file mark
        if name[-2:] not in ("_R", "_F"):
            continue
        t.add(os.path.join(TAPE, name), name, filter=plain)
