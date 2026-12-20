#!/usr/bin/env bash
# Boot test for the Ubuntu cloud image install (tasks T001 and T002).
#
# Run on a Proxmox VE 8+ host, as root. It builds a disk the way the planned
# installer will (research R5 to R9), starts it in NEW test VMs, one with BIOS
# and one with UEFI, and checks the result. Existing VMs and disks are not
# touched. A test VM that passes is removed; one that fails is stopped and kept.
#
#   ./boot-test.sh --ip 10.0.0.50/24 --gw 10.0.0.1 --key ~/.ssh/id_ed25519.pub
#
#   --ip CIDR       free address for the test VM (required)
#   --gw IP         its gateway (required)
#   --dns IP        name server (default: the gateway)
#   --bridge NAME   network bridge (default: vmbr0)
#   --vlan ID       VLAN tag (default: none)
#   --storage NAME  storage for the test disks (default: local-lvm)
#   --key FILE      your public SSH key, so that you can log in too (optional)
#   --firmware X    bios, uefi or both (default: both)
#   --workdir DIR   needs about 4 GB free (default: /var/tmp)
#   --keep          keep the VMs (stopped) even if they pass
#   --build-only D  only build system.raw and data.raw in the empty folder D
set -Eeuo pipefail

# Pinned files. The hashes were taken through Ubuntu's signature chain on
# 2026-12-20; the snapshot service keeps these exact package versions.
IMG_VERSION=20261211
IMG=ubuntu-24.04-minimal-cloudimg-amd64.img
IMG_URL=https://cloud-images.ubuntu.com/minimal/releases/noble/release-$IMG_VERSION/$IMG
IMG_SHA=998917f30f02a11770923b651ee0b8526b54096b375981b4b3d1fbf232e59b60
DEB_URL=https://snapshot.ubuntu.com/ubuntu/20261220T000000Z/pool
DEBS="
0cf79113f5d193ce9af2be2ff4b2c3b30dd4e55a0b6c47f7d28f6c849ff3aa60 main/j/jansson/libjansson4_2.14-2build2_amd64.deb
75d80869997ee7dbaed34778de506eee3ae25875088f9ac67eaac113b01f9db2 universe/q/qemu/qemu-guest-agent_8.2.2+ds-0ubuntu1.20_amd64.deb
e5bde5c9cbb95082700011f0b7ef2c0a41900b0a9fd7434f6e90448e2a7b4e50 main/libn/libnftnl/libnftnl11_1.2.6-2build1_amd64.deb
c2aef62accee92a06263c3ad4ef46132c13e409b54296c44792a20491830a7b0 main/libu/liburing/liburing2_2.5-1build1_amd64.deb
f96a115276765bc0bce5348e5ed1727b250e1d3c9a6f1274bc9edb114969c6b7 main/n/nftables/nftables_1.0.9-1ubuntu0.2_amd64.deb
36a9a86d6d6960f83ac4044168ffc0680ac9a1d268b5824131727263a82fd1e4 main/n/nftables/libnftables1_1.0.9-1ubuntu0.2_amd64.deb
f333b8edf6f0b705c19f2a67008194df66f7aab0fa2350dc98510569a033ff29 main/n/numactl/libnuma1_2.0.18-1ubuntu0.24.04.1_amd64.deb
"
NAME=nb-boottest
SYSTEM_GB=10
DATA_GB=5

IP='' GW='' DNS='' BRIDGE=vmbr0 VLAN='' STORAGE=local-lvm KEY='' FIRMWARE=both
WORKDIR=/var/tmp KEEP=no BUILD_ONLY=''
WORK='' LOOPS=() VMID='' FAILS=0 REPORT=''

say() { printf '%s\n' "$*"; }
die() { printf 'ERROR: %s\n' "$*" >&2; exit 1; }
result() { # result PASS|FAIL|SKIP <check> [detail]
	printf '  %-4s %-28s %s\n' "$1" "$2" "${3:-}" | tee -a "$REPORT"
	[[ $1 != FAIL ]] || FAILS=$((FAILS + 1))
}

release_disks() {
	local l
	[[ -z $WORK ]] || ! mountpoint -q "$WORK/root" || umount -R "$WORK/root"
	for l in "${LOOPS[@]}"; do losetup -d "$l"; done
	LOOPS=()
}
cleanup() {
	local rc=$?
	trap - EXIT
	release_disks || say "WARNING: could not release all loop devices; see losetup -l"
	if [[ -n $VMID ]]; then
		qm stop "$VMID" >/dev/null 2>&1 || true
		say "Test VM $VMID was stopped and kept. Remove it with: qm destroy $VMID --purge"
	fi
	[[ -z $WORK ]] || rm -rf --one-file-system "$WORK"
	exit "$rc"
}

# --- input ------------------------------------------------------------------

IP_RE='((25[0-5]|2[0-4][0-9]|1?[0-9]?[0-9])\.){3}(25[0-5]|2[0-4][0-9]|1?[0-9]?[0-9])'

parse_args() {
	while (($#)); do
		case $1 in
		--keep) KEEP=yes; shift; continue ;;
		-h | --help) sed -n '2,/^set /{/^set /d;s/^# \{0,1\}//p}' "${BASH_SOURCE[0]}"; exit 0 ;;
		esac
		(($# >= 2)) || die "'$1' is unknown or needs a value (see --help)"
		case $1 in
		--ip) IP=$2 ;; --gw) GW=$2 ;; --dns) DNS=$2 ;; --bridge) BRIDGE=$2 ;;
		--vlan) VLAN=$2 ;; --storage) STORAGE=$2 ;; --key) KEY=$2 ;;
		--firmware) FIRMWARE=$2 ;; --workdir) WORKDIR=$2 ;; --build-only) BUILD_ONLY=$2 ;;
		*) die "unknown option '$1' (see --help)" ;;
		esac
		shift 2
	done
	DNS=${DNS:-$GW}
}

check_input() {
	[[ $EUID -eq 0 ]] || die "run this as root"
	[[ $IP =~ ^$IP_RE/([89]|[12][0-9]|3[0-2])$ ]] || die "--ip must look like 10.0.0.50/24"
	[[ $GW =~ ^$IP_RE$ ]] || die "--gw must be an IPv4 address"
	[[ $DNS =~ ^$IP_RE$ ]] || die "--dns must be an IPv4 address"
	[[ $BRIDGE =~ ^[A-Za-z0-9_.-]+$ ]] || die "--bridge is not a valid name"
	[[ $VLAN =~ ^([1-9][0-9]{0,3})?$ ]] || die "--vlan must be a number"
	[[ $FIRMWARE =~ ^(bios|uefi|both)$ ]] || die "--firmware must be bios, uefi or both"
	if [[ -n $KEY ]]; then
		ssh-keygen -lf "$KEY" >/dev/null 2>&1 || die "--key: $KEY is not a public key file"
		! grep -q 'PRIVATE KEY' "$KEY" || die "--key: give the .pub file, not the private key"
	fi
	local c missing=()
	for c in curl sha256sum qemu-img sfdisk losetup unshare chroot mkfs.ext4 mknod python3 ssh-keygen; do
		command -v "$c" >/dev/null || missing+=("$c")
	done
	if [[ -z $BUILD_ONLY ]]; then
		for c in qm pvesm pvesh ssh ping; do command -v "$c" >/dev/null || missing+=("$c"); done
	fi
	((${#missing[@]} == 0)) || die "missing commands: ${missing[*]}"
	[[ -d $WORKDIR ]] || die "--workdir $WORKDIR does not exist"
	local free
	free=$(df -Pm "$WORKDIR" | awk 'NR==2 {print $4}')
	((free >= 4096)) || die "$WORKDIR has only $free MB free, 4096 needed (choose another --workdir)"
	if [[ -n $BUILD_ONLY ]]; then
		[[ -d $BUILD_ONLY && -z $(ls -A "$BUILD_ONLY") ]] || die "--build-only needs an existing, empty folder"
		return
	fi
	ip link show "$BRIDGE" >/dev/null 2>&1 || die "bridge $BRIDGE does not exist"
	[[ $(pvesm status --storage "$STORAGE" --content images 2>/dev/null) == *" active "* ]] ||
		die "storage '$STORAGE' is not active or can't hold VM disks; see: pvesm status --content images"
	! ping -c 1 -W 1 "${IP%/*}" >/dev/null 2>&1 || die "${IP%/*} is already in use"
}

# --- build the disk (research R5 to R9) -------------------------------------

fetch() { # fetch <url> <sha256> <file>
	curl -fsSL --retry 3 "$1" -o "$3" || die "download failed: $1"
	printf '%s  %s\n' "$2" "$3" | sha256sum --quiet -c - || die "wrong checksum: $1"
}

attach() { # attach <file> <variable>: a loop device with partitions
	local dev
	dev=$(losetup --find --show --partscan "$1")
	LOOPS+=("$dev")
	for _ in $(seq 50); do [[ ! -b ${dev}p1 ]] || break; sleep 0.1; done
	[[ -b ${dev}p1 ]] || die "no partitions on $dev"
	printf -v "$2" '%s' "$dev"
}

install_packages() {
	mkdir "$ROOT/opt/boot-test"
	cp "$WORK"/debs/*.deb "$ROOT/opt/boot-test/"
	printf '#!/bin/sh\nexit 101\n' >"$ROOT/usr/sbin/policy-rc.d"
	chmod 0755 "$ROOT/usr/sbin/policy-rc.d"
	# No network, no host devices, no /sys: the packages see only the new disk.
	unshare --mount --pid --net --fork --propagation private bash -euc '
		root=$1
		mount -t tmpfs -o mode=755 dev "$root/dev"
		while read -r n major minor; do mknod -m 666 "$root/dev/$n" c "$major" "$minor"; done <<-LIST
			null 1 3
			zero 1 5
			full 1 7
			random 1 8
			urandom 1 9
			tty 5 0
		LIST
		ln -s /proc/self/fd "$root/dev/fd"
		mount -t proc proc "$root/proc"
		export DEBIAN_FRONTEND=noninteractive LC_ALL=C.UTF-8 PATH=/usr/sbin:/usr/bin:/sbin:/bin
		chroot "$root" sh -ec "dpkg -i /opt/boot-test/*.deb && systemctl enable nftables"
		[ -z "$(chroot "$root" dpkg --audit)" ]
	' _ "$ROOT" >"$WORK/dpkg.log" 2>&1 || { tail -n 20 "$WORK/dpkg.log" >&2; die "package installation failed"; }
	rm "$ROOT/usr/sbin/policy-rc.d" "$ROOT"/opt/boot-test/*.deb
}

put() { # put <mode> <path>: stdin to a root-owned file on the new disk
	mkdir -p "$(dirname "$ROOT$2")"
	cat >"$ROOT$2"
	chown 0:0 "$ROOT$2"
	chmod "$1" "$ROOT$2"
}

write_seed() {
	local seed=/var/lib/cloud/seed/nocloud
	mkdir -p "$ROOT$seed"
	chmod 0700 "$ROOT$seed"
	put 0600 $seed/meta-data <<-EOS
		instance-id: boottest-$(date +%s)
		local-hostname: $NAME
	EOS
	put 0600 $seed/network-config <<-EOS
		version: 2
		ethernets:
		  prod:
		    match: {macaddress: "${MAC,,}"}
		    addresses: ["$IP"]
		    routes: [{to: default, via: "$GW"}]
		    nameservers: {addresses: ["$DNS"]}
	EOS
	# JSON is valid YAML, and the encoder takes care of all quoting.
	python3 -I - "$WORK/id.pub" ${KEY:+"$KEY"} <<-'EOS' | put 0600 $seed/user-data
		import json, sys
		keys = [l.strip() for f in sys.argv[1:] for l in open(f) if l.strip() and not l.startswith("#")]
		print("#cloud-config")
		print(json.dumps({
		    "users": [{"name": "ops", "groups": ["sudo"], "shell": "/bin/bash", "lock_passwd": True,
		               "sudo": "ALL=(ALL) NOPASSWD:ALL", "ssh_authorized_keys": keys}],
		    "ssh_pwauth": False,
		    "runcmd": [["/opt/netbootd/commands.sh"]],
		}))
	EOS
	put 0644 /etc/cloud/cloud.cfg.d/95-netbootd.cfg <<<'datasource_list: [NoCloud, None]'
	put 0700 /opt/netbootd/commands.sh <<-'EOS'
		#!/bin/sh
		# Adds one line per run: proves that the data disk was mounted before the
		# first-boot commands, and that they run only once.
		echo "first boot" >>/data/marker
	EOS
}

write_hardening() {
	put 0644 /etc/nftables.conf <<-'EOS'
		#!/usr/sbin/nft -f
		flush ruleset
		table inet netbootd {
			chain input {
				type filter hook input priority filter; policy drop;
				iifname "lo" accept
				ct state established,related accept
				ct state invalid drop
				meta l4proto { icmp, ipv6-icmp } accept
				tcp dport 22 accept
			}
		}
	EOS
	put 0644 /etc/ssh/sshd_config.d/10-netbootd.conf <<-'EOS'
		PasswordAuthentication no
		KbdInteractiveAuthentication no
		PermitRootLogin no
	EOS
	put 0644 /etc/apt/apt.conf.d/52netbootd <<<'Unattended-Upgrade::Automatic-Reboot "false";'
}

write_data_mount() { # write_data_mount <filesystem uuid>
	local unit s
	unit="dev-disk-by\\x2duuid-${1//-/\\x2d}"
	printf 'UUID=%s /data ext4 defaults,nofail,x-systemd.device-timeout=15s,x-systemd.requires=netbootd-data-grow.service,x-systemd.growfs 0 2\n' \
		"$1" >>"$ROOT/etc/fstab"
	mkdir "$ROOT/data"
	chattr +i "$ROOT/data" # nothing can write here while the disk is missing
	put 0644 /etc/systemd/system/netbootd-data-grow.service <<-EOS
		[Unit]
		Description=Grow the data partition to its disk
		DefaultDependencies=no
		After=$unit.device
		Before=systemd-fsck@$unit.service data.mount

		[Service]
		Type=oneshot
		ExecStart=/opt/netbootd/data-grow.sh $1
	EOS
	put 0700 /opt/netbootd/data-grow.sh <<-'EOS'
		#!/bin/sh
		# growpart ends with 1 when there is nothing to grow. Never block the mount.
		part=$(readlink -e "/dev/disk/by-uuid/$1") || exit 0
		disk=$(lsblk -ndo PKNAME "$part")
		growpart "/dev/$disk" "$(cat "/sys/class/block/${part##*/}/partition")" || true
	EOS
	for s in cloud-config cloud-final; do
		put 0644 /etc/systemd/system/$s.service.d/10-netbootd-data.conf <<-'EOS'
			[Unit]
			Wants=data.mount
			After=data.mount
		EOS
	done
}

write_check_script() {
	put 0700 /opt/boot-test/check.sh <<-'EOS'
		#!/bin/bash
		# check.sh <phase> <bios|uefi> <address> <gateway> <min root GB> <min data GB>
		phase=$1 fw=$2 addr=$3 gw=$4 min_root=$5 min_data=$6
		r() { if [ "$1" = 0 ]; then s=PASS; else s=FAIL; fi; shift; printf '%s|%s|%s\n' "$s" "$1" "$(printf %s "$2" | tr '\n|' ' /' | cut -c1-300)"; }
		gb() { echo $(($1 / 1024 / 1024 / 1024)); }
		fssize() { findmnt -bno SIZE "$1" 2>/dev/null || echo 0; }
		mono() { systemctl show -P "$2" "$1"; }

		timeout 240 cloud-init status --wait >/dev/null 2>&1
		out=$(cloud-init status --format json 2>/dev/null | python3 -I -c '
		import json, sys
		d = json.load(sys.stdin)
		bad = list(d.get("errors", [])) + [m for k, v in d.get("recoverable_errors", {}).items() if k in ("ERROR", "CRITICAL") for m in v]
		print(d.get("status"), bad, "warnings:", [m for k, v in d.get("recoverable_errors", {}).items() if k not in ("ERROR", "CRITICAL") for m in v])
		sys.exit(0 if d.get("status") == "done" and not bad else 1)' 2>&1)
		r $? cloud-init "$out"
		[ "$(hostname)" = nb-boottest ]; r $? hostname "$(hostname)"
		ip -o addr show | grep -qF " $addr "; r $? "static address" ""
		ip route show default | grep -qF "via $gw "; r $? "default route" ""
		nft list table inet netbootd >/dev/null 2>&1; r $? "firewall active" ""
		f=$(mono nftables.service ActiveEnterTimestampMonotonic) n=$(mono systemd-networkd.service ActiveEnterTimestampMonotonic)
		[ "${f:-0}" -gt 0 ] && [ "${n:-0}" -gt "$f" ]; r $? "firewall before network" "firewall ${f}us, network ${n}us"
		ss -Hltn 'sport = :22' | grep -q .; r $? "ssh listening" ""
		size=$(gb "$(fssize /)"); [ "$size" -ge "$min_root" ]; r $? "system disk grown" "$size GB, at least $min_root expected"

		if [ "$phase" = nodata ]; then
			! mountpoint -q /data; r $? "data disk absent" ""
			! touch /data/x 2>/dev/null; r $? "empty /data is locked" ""
			exit 0
		fi

		failed=$(systemctl --failed --no-legend --plain | awk '{print $1}')
		[ -z "$failed" ]; r $? "no failed services" "$failed"
		root=$(lsblk -no PKNAME "$(findmnt -no SOURCE /)" | head -n 1)
		data=$(lsblk -no PKNAME "$(findmnt -no SOURCE /data)" 2>/dev/null | head -n 1)
		[ -n "$data" ] && [ "$data" != "$root" ]; r $? "data disk mounted" "system=$root data=$data"
		size=$(gb "$(fssize /data)"); [ "$size" -ge "$min_data" ]; r $? "data disk size" "$size GB, at least $min_data expected"
		lines=$(wc -l 2>/dev/null </data/marker); [ "$lines" = 1 ]; r $? "commands ran exactly once" "runs: ${lines:-0}"
		[ "$phase" = first ] || exit 0

		if [ -d /sys/firmware/efi ]; then got=uefi; else got=bios; fi
		[ "$got" = "$fw" ]; r $? firmware "$got"
		mkdir -p /run/sshd
		conf=$(sshd -T 2>/dev/null | grep -E '^(passwordauthentication|kbdinteractiveauthentication|permitrootlogin) ' | sort | tr '\n' ' ')
		[ "$conf" = "kbdinteractiveauthentication no passwordauthentication no permitrootlogin no " ]; r $? "ssh keys only, no root" "$conf"
		[ "$(wc -c </etc/machine-id)" = 33 ] && ls /etc/ssh/ssh_host_*_key >/dev/null 2>&1; r $? "own identity" ""
		count=$(dpkg-query -W -f '${db:Status-Abbrev}\n' | grep -c ^ii); [ "$count" -lt 300 ]; r $? "under 300 packages" "$count"
		apt-config dump | grep -q 'Automatic-Reboot "false"' && systemctl is-enabled -q unattended-upgrades; r $? "updates on, no restart" ""
	EOS
}

build_disks() {
	local sys data uuid sha path
	say "Downloading and checking the image and 7 packages"
	mkdir "$WORK/debs" "$WORK/root"
	fetch "$IMG_URL" "$IMG_SHA" "$WORK/$IMG"
	while read -r sha path; do
		[[ -z $sha ]] || fetch "$DEB_URL/$path" "$sha" "$WORK/debs/${path##*/}"
	done <<<"$DEBS"

	say "Building the system disk"
	qemu-img convert -f qcow2 -O raw "$WORK/$IMG" "$WORK/system.raw"
	truncate -s "${SYSTEM_GB}G" "$WORK/system.raw"
	sfdisk --quiet --relocate gpt-bak-std "$WORK/system.raw"
	truncate -s "${DATA_GB}G" "$WORK/data.raw"
	printf 'label: gpt\ntype=linux, name="nb-data"\n' | sfdisk --quiet "$WORK/data.raw"

	attach "$WORK/data.raw" data
	mkfs.ext4 -q -L nb-data -O '^orphan_file,^metadata_csum_seed' "${data}p1"
	uuid=$(blkid -p -s UUID -o value "${data}p1")

	attach "$WORK/system.raw" sys
	ROOT=$WORK/root
	mount "${sys}p1" "$ROOT"
	[[ $(stat -c %s "$ROOT/etc/machine-id") == 0 ]] || die "the image has a machine-id already"
	install_packages
	write_seed
	write_hardening
	write_data_mount "$uuid"
	write_check_script
	sync
	release_disks
}

# --- run it in a VM ---------------------------------------------------------

guest() { # guest <command...>: run in the VM, print its output, return its exit code
	local json
	json=$(qm guest exec "$VMID" --timeout 300 -- "$@" 2>/dev/null) || return 1
	python3 -I -c '
import json, sys
d = json.load(sys.stdin)
sys.stdout.write(d.get("out-data", ""))
sys.exit(d.get("exitcode", 1))' <<<"$json"
}

wait_boot() { # wait_boot <previous boot id>: sets BOOT_ID
	local deadline=$((SECONDS + 300)) id
	while ((SECONDS < deadline)); do
		if id=$(guest cat /proc/sys/kernel/random/boot_id) && [[ -n $id && $id != "$1" ]]; then
			BOOT_ID=$id
			return 0
		fi
		sleep 3
	done
	result FAIL "VM answers" "no answer from the guest agent in 5 minutes; look at the VM's console"
	return 1
}

check() { # check <phase> <firmware> <min root GB> <min data GB>
	local out state name detail n=0
	say " phase: $1" | tee -a "$REPORT"
	out=$(guest /opt/boot-test/check.sh "$1" "$2" "$IP" "$GW" "$3" "$4") || true
	while IFS='|' read -r state name detail; do
		[[ $state == PASS || $state == FAIL ]] || continue
		n=$((n + 1))
		result "$state" "$name" "$detail"
	done <<<"$out"
	((n >= 10)) || result FAIL "checks ran" "only $n results"
}

check_ssh() {
	local out rc=0
	out=$(ssh -i "$WORK/id" -o BatchMode=yes -o IdentitiesOnly=yes -o ConnectTimeout=10 -o LogLevel=ERROR \
		-o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null "ops@${IP%/*}" 'sudo -n id -u' 2>&1) || rc=$?
	if ((rc == 0)) && [[ $out == 0 ]]; then
		result PASS "ssh login with key"
	elif [[ $out == *"Permission denied"* ]]; then
		result FAIL "ssh login with key" "key refused"
	else
		result SKIP "ssh login with key" "this host can't reach the VM; try it from your computer"
	fi
}

create_vm() { # create_vm <bios|uefi>
	local id fw=(--bios seabios)
	id=$(pvesh get /cluster/nextid | tr -dc 0-9)
	[[ -n $id ]] || die "no free VM ID"
	[[ $1 == bios ]] || fw=(--bios ovmf --machine q35 --efidisk0 "$STORAGE:0,efitype=4m,pre-enrolled-keys=0")
	qm create "$id" --name "$NAME" --tags "$NAME" --description "Universe boot test, can be removed" \
		--ostype l26 --cpu host --cores 2 --memory 2048 --scsihw virtio-scsi-single --agent enabled=1 \
		--serial0 socket --net0 "virtio=$MAC,bridge=$BRIDGE${VLAN:+,tag=$VLAN}" >/dev/null
	VMID=$id # from here on, cleanup knows about the VM
	[[ $1 == bios ]] || qm set "$VMID" "${fw[@]}" >/dev/null
	qm set "$VMID" --scsi0 "$STORAGE:0,import-from=$WORK/system.raw,discard=on" >/dev/null
	qm set "$VMID" --scsi1 "$STORAGE:0,import-from=$WORK/data.raw,discard=on" >/dev/null
	qm set "$VMID" --boot order=scsi0 >/dev/null
}

test_vm() { # test_vm <bios|uefi>
	local before=$FAILS
	say "" | tee -a "$REPORT"
	say "$1" | tee -a "$REPORT"
	create_vm "$1"
	say " VM $VMID created, starting"
	qm start "$VMID" >/dev/null
	if wait_boot none; then
		# Root grows to fill its partition, but ~1 GB sits ahead of it (EFI + the
		# ~914 MiB /boot) plus GPT/ext4 overhead, so the grown root is about
		# SYSTEM_GB - 2. Thresholds below reflect that (T002: measured 8 GB on a
		# 10 GB disk, ~11 GB on a 12 GB disk).
		check first "$1" 8 4
		check_ssh
		test_growth "$1"
		test_missing_disk "$1"
	fi
	finish_vm "$before"
}

test_growth() {
	qm disk resize "$VMID" scsi0 +2G >/dev/null
	qm disk resize "$VMID" scsi1 +2G >/dev/null
	qm reboot "$VMID" --timeout 120 >/dev/null
	! wait_boot "$BOOT_ID" || check grown "$1" 10 6
}

test_missing_disk() {
	local vol
	vol=$(qm config "$VMID" | sed -n 's/^scsi1: \([^,]*\).*/\1/p')
	[[ -n $vol ]] || { result FAIL "data disk volume" "not found in the VM config"; return; }
	qm shutdown "$VMID" --timeout 120 >/dev/null
	qm set "$VMID" --delete scsi1 >/dev/null # detaches it; the volume stays
	qm start "$VMID" >/dev/null
	! wait_boot "$BOOT_ID" || check nodata "$1" 10 0
	qm shutdown "$VMID" --timeout 120 >/dev/null
	qm set "$VMID" --scsi1 "$vol,discard=on" >/dev/null
	qm start "$VMID" >/dev/null
	! wait_boot "$BOOT_ID" || check back "$1" 10 6
}

finish_vm() { # finish_vm <failures before this VM>
	local id=$VMID
	qm stop "$id" >/dev/null
	VMID=''
	if ((FAILS > $1)) || [[ $KEEP == yes ]]; then
		say " VM $id was stopped and kept. Remove it with: qm destroy $id --purge"
	elif [[ $(qm config "$id" | sed -n 's/^name: //p') == "$NAME" ]]; then
		qm destroy "$id" --purge >/dev/null
		say " VM $id removed"
	fi
}

main() {
	local fw
	parse_args "$@"
	check_input
	trap cleanup EXIT
	trap 'exit 130' INT TERM
	WORK=$(mktemp -d "$WORKDIR/nb-boottest.XXXXXX")
	ssh-keygen -q -t ed25519 -N '' -C boot-test -f "$WORK/id"
	MAC=$(printf 'BC:24:11:%02X:%02X:%02X' $((RANDOM % 256)) $((RANDOM % 256)) $((RANDOM % 256)))
	build_disks
	if [[ -n $BUILD_ONLY ]]; then
		mv "$WORK/system.raw" "$WORK/data.raw" "$BUILD_ONLY/"
		say "Built $BUILD_ONLY/system.raw and $BUILD_ONLY/data.raw"
		return
	fi
	REPORT=$PWD/boot-test-report-$(date +%Y%m%d-%H%M%S).txt
	say "Boot test, image $IMG_VERSION, $(pveversion 2>/dev/null | cut -d/ -f1-2)" | tee "$REPORT"
	for fw in bios uefi; do
		[[ $FIRMWARE != both && $FIRMWARE != "$fw" ]] || test_vm "$fw"
	done
	say "" | tee -a "$REPORT"
	if ((FAILS == 0)); then
		say "RESULT: all checks passed" | tee -a "$REPORT"
	else
		say "RESULT: $FAILS checks failed" | tee -a "$REPORT"
	fi
	say "Report: $REPORT"
	((FAILS == 0))
}

main "$@"
