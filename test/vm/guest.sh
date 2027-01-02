# Runs as root in the VM, at every start, and does what is missing. vm.sh sends it there.
# It ends with status 75 when the VM must start again first.
set -eu
export DEBIAN_FRONTEND=noninteractive

# Release 1.8-0 crashes while it sets the TapeAlert flags of an HP LTO-5 drive. This
# commit has the correction. The name of a commit is also its checksum.
mhvtl=6b22cc8b796e1c9cad9793ce8b85e12d8d634428

kernel=$(uname -r)
quietly() {
	"$@" > /var/log/guest.log 2>&1 < /dev/null || { tail -40 /var/log/guest.log >&2; exit 1; }
}

if ! [ -e /var/lib/guest-packages ]; then
	echo "Installing Docker and a compiler"
	cloud-init status --wait > /dev/null || true # it uses apt too
	quietly apt-get update
	quietly apt-get install -y --no-install-recommends docker.io docker-cli docker-compose docker-buildx \
		build-essential git ca-certificates curl pkgconf zlib1g-dev liblz4-dev libzstd-dev libssl-dev
	touch /var/lib/guest-packages
fi
if ! [ -e "/lib/modules/$kernel/build" ]; then
	if ! apt-get install -y --no-install-recommends "linux-headers-$kernel" > /var/log/guest.log 2>&1 < /dev/null; then
		# Debian keeps the headers of the newest kernels only.
		echo "Installing the newest kernel, because the headers of $kernel are gone"
		arch=$(dpkg --print-architecture)
		quietly apt-get install -y --no-install-recommends "linux-image-$arch" "linux-headers-$arch"
		exit 75
	fi
fi

if [ "$(cat /var/lib/guest-mhvtl 2> /dev/null)" != "$mhvtl $kernel" ]; then
	echo "Building mhvtl"
	rm -rf /usr/src/mhvtl
	quietly git init -q /usr/src/mhvtl
	cd /usr/src/mhvtl
	quietly git fetch -q --depth 1 https://github.com/markh794/mhvtl.git "$mhvtl"
	quietly git checkout -q FETCH_HEAD
	mkdir usr/bin
	quietly make -C usr -j4 libvtlscsi.so bin/vtltape bin/vtlcmd bin/mktape bin/edit_tape
	quietly make -C kernel -j4
	# `make install` is for other distributions.
	install usr/bin/vtltape usr/bin/vtlcmd usr/bin/mktape usr/bin/edit_tape /usr/local/bin
	install -m 644 usr/libvtlscsi.so /usr/local/lib
	ldconfig
	install -D -m 644 kernel/mhvtl.ko "/lib/modules/$kernel/updates/mhvtl.ko"
	depmod
	echo "$mhvtl $kernel" > /var/lib/guest-mhvtl
fi

# mhvtl writes much. What the tests need of the journal is from the last minutes.
if ! [ -e /etc/systemd/journald.conf.d/size.conf ]; then
	mkdir -p /etc/systemd/journald.conf.d
	printf '[Journal]\nSystemMaxUse=200M\n' > /etc/systemd/journald.conf.d/size.conf
	systemctl restart systemd-journald
fi

# The first looks like the drive of the first user. The others are of the newest generations,
# and of the maker of LTFS, which takes another way through it. They have the early warning
# before the end of a tape, which the first does not have in mhvtl.
mkdir -p /etc/mhvtl /var/lib/mhvtl/10
drive() { # number, target, vendor, model, firmware
	cat << END
Drive: $1 CHANNEL: 00 TARGET: 0$2 LUN: 00
 Library ID: 10 Slot: 0$2
 Vendor identification: $3
 Product identification: $4
 Product revision level: $5
 Unit serial number: VTLDRIVE0$2
 NAA: 10:22:33:44:ab:00:0$2:00
 Compression: factor 1 enabled 1
 Compression type: lzo
 Backoff: 400

END
}
{
	printf 'VERSION: 5\n\n'
	drive 11 1 HP 'Ultrium 5-SCSI' Z64D
	drive 12 2 IBM ULT3580-TD9 Q3F5
	drive 13 3 IBM ULT3580-TDA T3F0
} > /etc/mhvtl/device.conf
# One line for each SCSI command in the journal.
printf 'MHVTL_HOME_PATH=/var/lib/mhvtl\nCAPACITY=1500\nVERBOSE=1\n' > /etc/mhvtl/mhvtl.conf
cat > /etc/systemd/system/vtltape@.service << 'END'
[Service]
ExecStart=/usr/local/bin/vtltape -F -q%i -v1
# It does not end when it gets SIGTERM.
ExecStop=/usr/local/bin/vtlcmd %i exit
TimeoutStopSec=10
END
systemctl daemon-reload
# As in docs/install.md. A container that Docker starts again with the computer gets no access
# to a kind of device that the kernel does not know yet.
printf 'sg\nst\n' > /etc/modules-load.d/tapeshelf.conf
modprobe -a sg st fuse mhvtl
# One after the other, so that the first is always /dev/sg0.
for n in 0 1 2; do
	systemctl start "vtltape@1$((n + 1))"
	for _ in $(seq 50); do
		[ -e "/dev/nst$n" ] && [ -e "/dev/sg$n" ] && continue 2
		sleep 0.2
	done
	echo "the virtual drive $((n + 1)) does not appear" >&2
	journalctl --no-pager --lines 20 --unit 'vtltape@*' >&2
	exit 1
done
