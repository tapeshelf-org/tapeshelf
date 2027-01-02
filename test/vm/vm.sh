#!/bin/sh
# A throwaway Linux computer with virtual tape drives of LTO-5, LTO-9 and LTO-10, for `make test-vtl`.
#
#   vm.sh up             create it, or start it again, and wait until it is ready
#   vm.sh ssh [command]  run a command in it as root, or open a shell
#   vm.sh down           switch it off; the disk stays, so the next start is quick
#   vm.sh clean          switch it off and delete it with its downloads
#
# It needs QEMU and no root. It runs on an ARM Mac and on Linux x86-64 with KVM, because
# without the help of the processor the tests would take hours. Everything is in
# test/vm/.cache, or in the folder that TAPESHELF_VM_DIR names: 5 GB, and at most 17 GB.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
dir=${TAPESHELF_VM_DIR:-$here/.cache}

# Debian 13, the image "generic": the one for clouds has a kernel without tape drives.
# Debian deletes old builds after some time. Then take a newer one from
# https://cloud.debian.org/images/cloud/trixie/ with its line in SHA512SUMS.
build=20261217-2695

fail() { echo "vm.sh: $*" >&2; exit 1; }

case "$(uname -s)/$(uname -m)" in
Darwin/arm64)
	arch=arm64 qemu=qemu-system-aarch64
	machine='-M virt -accel hvf -bios edk2-aarch64-code.fd'
	sum=659b0c994ed75fc74aeeb1b199b25c584caac2128726546343165e9b5bf5598f838cd6ed72c0a8114498722b796bb5cb3b39fce2a7c435f7f431b3ba03b10a9d
	;;
Linux/x86_64)
	arch=amd64 qemu=qemu-system-x86_64
	machine='-M q35 -accel kvm'
	sum=9f1a8c1fbca490070086a4c815400a9e6da6815aabe14cc855f295177feb51b4d24eb88beeafcd8979231f7b0571b03cea264aa4a1c4eb8e18fcbcf8fb953c96
	;;
*) fail "the VM runs on an ARM Mac and on Linux x86-64, and this is $(uname -s) $(uname -m)" ;;
esac
image=debian-13-generic-$arch-$build.qcow2
# Another build begins with a new disk.
disk=disk-$build.qcow2

check() {
	command -v "$qemu" > /dev/null && command -v qemu-img > /dev/null ||
		fail "this needs QEMU ($qemu and qemu-img). Install it with: brew install qemu, or: apt install qemu-system-x86 qemu-utils"
	if [ "$arch" = amd64 ] && ! [ -w /dev/kvm ]; then
		fail "this needs KVM, and this user cannot write to /dev/kvm. Switch on virtualization in the firmware, and add the user to the group kvm"
	fi
}

running() { [ -s "$dir/pid" ] && kill -0 "$(cat "$dir/pid")" 2> /dev/null; }

# The keys and the list of known computers are in the folder too, so ~/.ssh stays alone.
guest() {
	ssh -F /dev/null -i "$dir/key" -p "$(cat "$dir/port")" -o IdentitiesOnly=yes \
		-o StrictHostKeyChecking=accept-new -o UserKnownHostsFile="\"$dir/known_hosts\"" \
		-o ConnectTimeout=5 -o ServerAliveInterval=15 -o LogLevel=ERROR root@127.0.0.1 "$@"
}

download() {
	[ -f "$dir/$image" ] && return
	echo "Downloading $image, 400 MB"
	url=https://cloud.debian.org/images/cloud/trixie/$build/$image
	curl --fail --location --silent --show-error --continue-at - --output "$dir/$image.part" "$url" ||
		fail "cannot download $url. If it is gone, take a newer build; see the top of $0"
	if command -v sha512sum > /dev/null; then got=$(sha512sum "$dir/$image.part"); else got=$(shasum -a 512 "$dir/$image.part"); fi
	if [ "${got%% *}" != "$sum" ]; then
		rm "$dir/$image.part"
		fail "$image does not have the expected checksum"
	fi
	mv "$dir/$image.part" "$dir/$image"
}

start() {
	# The key comes in through the firmware, as a credential of systemd, and so does the
	# order to cloud-init to make host keys. No disk with settings is needed.
	[ -f "$dir/key" ] || ssh-keygen -q -t ed25519 -N '' -C tapeshelf-vtl -f "$dir/key"
	credential=$(base64 < "$dir/key.pub" | tr -d '\n')
	for try in 1 2 3 4 5; do
		port=$((42000 + ($$ + try * 1009) % 8000))
		# The network is the one of QEMU. From outside only SSH is reachable, and only
		# from this computer. A port that is taken makes QEMU fail.
		# shellcheck disable=SC2086
		if "$qemu" $machine -cpu host -smp 4 -m 4G \
			-drive "if=virtio,file=$dir/$disk,format=qcow2,discard=unmap,detect-zeroes=unmap" \
			-smbios "type=11,value=io.systemd.credential.binary:ssh.authorized_keys.root=$credential" \
			-smbios "type=1,serial=ds=nocloud;i=tapeshelf-vtl;h=tapeshelf-vtl" \
			-nic "user,model=virtio-net-pci,hostfwd=tcp:127.0.0.1:$port-:22" \
			-display none -serial "file:$dir/console.log" -pidfile "$dir/pid" -daemonize 2> "$dir/qemu.log"; then
			echo "$port" > "$dir/port"
			rm -f "$dir/known_hosts"
			return
		fi
		grep -q 'host forwarding' "$dir/qemu.log" || break
	done
	fail "QEMU does not start: $(cat "$dir/qemu.log")"
}

wait_for_guest() {
	for _ in $(seq 60); do
		if guest true 2> /dev/null; then return; fi
		running || fail "the VM has stopped; $dir/console.log has its last words"
		sleep 2
	done
	fail "the VM does not answer within 2 minutes; $dir/console.log has what it says"
}

up() {
	check
	mkdir -p "$dir"
	if ! running; then
		if ! [ -f "$dir/$disk" ]; then
			free=$(df -Pk "$dir" | awk 'NR == 2 { print int($4 / 1000000) }')
			[ "$free" -ge 20 ] || fail "the disk with $dir has $free GB free, and the VM may need 17 GB"
			download
			rm -f "$dir"/disk-*.qcow2
			qemu-img create -q -f qcow2 -b "$image" -F qcow2 "$dir/$disk" 16G
		fi
		qemu-img resize -q "$dir/$disk" 16G # one from before can be smaller; the VM takes the new room when it starts
		start
		wait_for_guest
	fi
	# It does only what is missing.
	status=0
	guest sh -s < "$here/guest.sh" || status=$?
	if [ "$status" = 75 ]; then
		echo "Starting the VM again, with another kernel"
		guest systemctl reboot || true
		sleep 5
		wait_for_guest
		status=0
		guest sh -s < "$here/guest.sh" || status=$?
	fi
	[ "$status" = 0 ] || fail "the VM could not be set up"
}

down() {
	running || return 0
	pid=$(cat "$dir/pid")
	guest systemctl poweroff 2> /dev/null || true
	for _ in $(seq 30); do
		kill -0 "$pid" 2> /dev/null || return 0
		sleep 1
	done
	kill "$pid"
}

case "${1:-}" in
up) up ;;
ssh)
	shift
	running || fail "the VM is not running; start it with: $0 up"
	guest "$@"
	;;
down) down ;;
clean)
	down
	# Only what this script has made, because TAPESHELF_VM_DIR can be any folder.
	for f in "$dir"/debian-13-generic-* "$dir"/disk-*.qcow2 "$dir/key" "$dir/key.pub" "$dir/known_hosts" "$dir/port" "$dir/pid" "$dir/console.log" "$dir/qemu.log"; do rm -f "$f"; done
	rmdir "$dir" 2> /dev/null || true
	;;
*)
	sed -n '2,/^set -eu/s/^# \{0,1\}//p' "$0" >&2
	exit 2
	;;
esac
