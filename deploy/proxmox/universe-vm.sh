#!/usr/bin/env bash
# Universe VM - creates a minimal Ubuntu 24.04 VM on Proxmox VE that runs
# Universe (netbootd) and Nebraska. Run it on the Proxmox host, as root:
#
#   bash -c "$(curl -fsSL https://raw.githubusercontent.com/menta2k/universe/HEAD/deploy/proxmox/universe-vm.sh)"
#
# or from a checkout:  deploy/proxmox/universe-vm.sh [--dry-run]
#
# The flow follows the Proxmox VE Helper-Scripts
# (https://github.com/community-scripts/ProxmoxVE, MIT), but this script stands
# alone: it loads no remote library and sends no usage statistics.
#
# Every question can be answered in advance with a variable of the same name as
# in ask_settings, e.g. MGMT_CIDR=10.0.10.10/24. With UNATTENDED=1 nothing is
# asked, and a missing required value is an error.
# UNIVERSE_REF selects the branch or tag install-guest.sh is downloaded from.
set -Eeuo pipefail

BACKTITLE="Universe - Proxmox VE"
RAW_URL="https://raw.githubusercontent.com/menta2k/universe/${UNIVERSE_REF:-HEAD}/deploy/proxmox"
IMG="ubuntu-24.04-minimal-cloudimg-amd64.img"
IMG_URL="https://cloud-images.ubuntu.com/minimal/releases/noble/release"
CACHE_DIR="/var/lib/vz/template/cache"
DRY_RUN=no
CREATED=no
WORK=

# --- output -----------------------------------------------------------------

if [[ -t 1 ]]; then
	RD=$'\033[01;31m' GN=$'\033[1;92m' YW=$'\033[33m' BL=$'\033[36m' CL=$'\033[m'
else
	RD='' GN='' YW='' BL='' CL=''
fi
msg_info() { printf ' %s…%s %s\n' "$YW" "$CL" "$1"; }
msg_ok() { printf ' %s✔%s %s\n' "$GN" "$CL" "$1"; }
msg_warn() { printf ' %s!%s %s\n' "$YW" "$CL" "$1"; }
die() { printf ' %s✖%s %s\n' "$RD" "$CL" "$1" >&2; exit 1; }

cleanup() {
	local rc=$?
	[[ -z $WORK ]] || rm -rf "$WORK"
	# Only ever remove the VM this run created, and only before its first start.
	if ((rc != 0)) && [[ $CREATED == yes ]]; then
		msg_warn "removing the unfinished VM $VMID"
		qm destroy "$VMID" --purge >/dev/null || msg_warn "could not remove VM $VMID"
	fi
	exit "$rc"
}

run() { # run <command...>: or only print it, with --dry-run
	if [[ $DRY_RUN == yes ]]; then
		printf ' %s+%s' "$BL" "$CL"
		printf ' %q' "$@"
		printf '\n'
	else
		"$@" >/dev/null
	fi
}

# --- questions --------------------------------------------------------------

IP_RE='((25[0-5]|2[0-4][0-9]|1?[0-9]?[0-9])\.){3}(25[0-5]|2[0-4][0-9]|1?[0-9]?[0-9])'
CIDR_RE="$IP_RE/([1-9]|[12][0-9]|3[0-2])"
NETS_RE="$CIDR_RE(,$CIDR_RE)*"
VLAN_RE='([1-9][0-9]{0,2}|[1-3][0-9]{3}|40[0-8][0-9]|409[0-4])'

# ask <variable> <question> <default> <regex, or - for free text> [optional]
ask() {
	local var=$1 question=$2 default=$3 re=$4 optional=${5:-} value preset=no
	[[ -z ${!var+x} ]] || preset=yes
	value=${!var-$default}
	while :; do
		if [[ ${UNATTENDED:-0} != 1 && $preset == no ]]; then
			value=$(whiptail --backtitle "$BACKTITLE" --title "UNIVERSE VM" \
				--inputbox "\n$question" 12 70 "$value" 3>&1 1>&2 2>&3) || die "cancelled"
		fi
		value=${value//[[:space:]]/}
		if [[ -z $value && -n $optional ]] || [[ -n $value && $value =~ ^($re)$ ]]; then
			printf -v "$var" '%s' "$value"
			return
		fi
		[[ ${UNATTENDED:-0} != 1 && $preset == no ]] || die "$var: invalid or missing value '$value'"
		whiptail --backtitle "$BACKTITLE" --title "INVALID VALUE" \
			--msgbox "'$value' is not valid here." 8 58
	done
}

yesno() { # yesno <title> <text> [extra whiptail options]: yes when unattended
	[[ ${UNATTENDED:-0} != 1 ]] || return 0
	whiptail --backtitle "$BACKTITLE" --title "$1" "${@:3}" --yesno "$2" 20 74
}

ip2int() { local IFS=. a b c d; read -r a b c d <<<"$1"; echo $(((10#$a << 24) + (10#$b << 16) + (10#$c << 8) + 10#$d)); }
network_of() { # network_of 10.0.14.3/24 -> 10.0.14.0/24
	local bits=${1#*/} n
	n=$(($(ip2int "${1%/*}") & (0xffffffff << (32 - bits)) & 0xffffffff))
	printf '%d.%d.%d.%d/%d\n' $((n >> 24)) $(((n >> 16) & 255)) $(((n >> 8) & 255)) $((n & 255)) "$bits"
}
in_network() { [[ $(network_of "$1/${2#*/}") == $(network_of "$2") ]]; } # in_network <ip> <cidr>

pick_storage() {
	[[ -z ${STORAGE:-} ]] || return 0
	local menu=() name type free count=0
	while read -r name type free; do
		menu+=("$name" "$type, $((free / 1024 / 1024)) GB free")
		count=$((count + 1))
	done < <(pvesm status --content images --enabled 1 | awk 'NR > 1 && $3 == "active" {print $1, $2, $6}')
	((count > 0)) || die "no storage on this host can hold VM disks"
	if ((count == 1)) || [[ ${UNATTENDED:-0} == 1 ]]; then
		STORAGE=${menu[0]}
		return
	fi
	STORAGE=$(whiptail --backtitle "$BACKTITLE" --title "STORAGE" --menu \
		"\nWhere should the VM's disks go?" 18 70 8 "${menu[@]}" 3>&1 1>&2 2>&3) || die "cancelled"
}

ask_settings() {
	pick_storage
	ask MGMT_BRIDGE "Bridge for the management network (SSH, web UI, internet):" vmbr0 '[A-Za-z][A-Za-z0-9_.-]{0,14}'
	ask MGMT_VLAN "VLAN tag of the management network (empty = untagged):" "" "$VLAN_RE" optional
	ask MGMT_CIDR "The VM's management address, e.g. 10.0.10.10/24:" "" "$CIDR_RE"
	ask MGMT_GW "Gateway of the management network:" "" "$IP_RE"
	ask DNS "DNS server:" 1.1.1.1 "$IP_RE"
	ask PROV_BRIDGE "Bridge for the provisioning network, where new servers boot.\nNo other DHCP server may be active there." "$MGMT_BRIDGE" '[A-Za-z][A-Za-z0-9_.-]{0,14}'
	ask PROV_VLAN "VLAN tag of the provisioning network (empty = untagged):" "" "$VLAN_RE" optional
	ask PROV_CIDR "The VM's provisioning address, e.g. 10.0.14.3/24:" "" "$CIDR_RE"
	ask PROD_NETS "Networks your installed servers live in, e.g. 10.0.11.0/24.\nSeparate several with commas. Empty if they stay on the provisioning network." "" "$NETS_RE" optional
	if [[ -n $PROD_NETS ]]; then
		ask PROV_GW "Router on the provisioning network that leads to them:" "" "$IP_RE"
		HOST_NETS=
	else
		PROV_GW=
		ask HOST_NETS "Do installed servers reach this VM on its MANAGEMENT address instead,\ne.g. because they live on the management network? Their networks,\nseparated by commas. Empty if not." "" "$NETS_RE" optional
	fi
	ask ADMIN_NETS "Networks that may use SSH and the web UI. Make sure your own\ncomputer is included:" "$(network_of "$MGMT_CIDR")" "$NETS_RE"
	ask SSH_KEY_FILE "File on this host with your SSH PUBLIC key:" /root/.ssh/authorized_keys '/[A-Za-z0-9_./@-]+'

	if [[ ${ADVANCED:-no} == yes ]]; then
		ask VMID "VM ID:" "$(pvesh get /cluster/nextid)" '[1-9][0-9]{2,8}'
		ask VM_NAME "VM name:" universe '[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?'
		ask VM_USER "Login user:" ops '[a-z][a-z0-9_-]{0,30}'
		ask CORES "CPU cores:" 4 '[1-9][0-9]{0,2}'
		ask MEMORY "Memory in MB (at least 2048):" 4096 '20[4-9][0-9]|2[1-9][0-9]{2}|[3-9][0-9]{3}|[1-9][0-9]{4,6}'
		ask SYSTEM_GB "System disk in GB (at least 10):" 20 '[1-9][0-9]{1,4}'
		ask DATA_GB "Boot-file disk in GB (at least 20; about 3.5 per Ubuntu release,\n1.6 per Flatcar version):" 100 '[2-9][0-9]|[1-9][0-9]{2,4}'
		ask UBUNTU_RELEASES "Ubuntu releases to offer (noble, jammy or noble,jammy):" noble '(noble|jammy|noble,jammy|jammy,noble)'
		ask CLOUD_IMAGE "Also mirror the Ubuntu cloud image for the fast, VM-only\ninstall type? (1 = yes, 0 = no):" 0 '0|1'
	else
		: "${VMID:=$(pvesh get /cluster/nextid)}" "${VM_NAME:=universe}" "${VM_USER:=ops}" "${CORES:=4}"
		: "${MEMORY:=4096}" "${SYSTEM_GB:=20}" "${DATA_GB:=100}" "${UBUNTU_RELEASES:=noble}" "${CLOUD_IMAGE:=0}"
	fi
}

check_settings() {
	: "${HOST_NETS:=}"
	MGMT_IP=${MGMT_CIDR%/*} PROV_IP=${PROV_CIDR%/*}
	PROV_NET=$(network_of "$PROV_CIDR")
	in_network "$MGMT_GW" "$MGMT_CIDR" || die "gateway $MGMT_GW is not in $(network_of "$MGMT_CIDR")"
	[[ -z $PROV_GW ]] || in_network "$PROV_GW" "$PROV_CIDR" || die "router $PROV_GW is not in $PROV_NET"
	[[ $(network_of "$MGMT_CIDR") != "$PROV_NET" ]] || die "management and provisioning must be different networks"
	local net list=
	for net in ${PROD_NETS//,/ }; do
		net=$(network_of "$net")
		[[ $net != "$PROV_NET" ]] || continue # already allowed
		list+="${list:+,}$net"
	done
	PROD_NETS=$list
	list=
	for net in ${HOST_NETS//,/ }; do list+="${list:+,}$(network_of "$net")"; done
	HOST_NETS=$list
	list=
	for net in ${ADMIN_NETS//,/ }; do list+="${list:+,}$(network_of "$net")"; done
	ADMIN_NETS=$list
	[[ $VMID =~ ^[1-9][0-9]{2,8}$ ]] || die "invalid VM ID '$VMID'"
	! qm status "$VMID" >/dev/null 2>&1 || die "VM $VMID already exists"
	[[ -r $SSH_KEY_FILE ]] || die "cannot read $SSH_KEY_FILE"
	! grep -q 'PRIVATE KEY' "$SSH_KEY_FILE" || die "$SSH_KEY_FILE is a PRIVATE key; use the .pub file"
	ssh-keygen -l -f "$SSH_KEY_FILE" >/dev/null 2>&1 || die "$SSH_KEY_FILE holds no SSH public key"
	local b
	for b in "$MGMT_BRIDGE" "$PROV_BRIDGE"; do
		[[ -d /sys/class/net/$b ]] || die "bridge $b does not exist on this host"
	done
}

summary() {
	local prod="same as provisioning"
	if [[ -n $PROD_NETS ]]; then
		prod="$PROD_NETS (via router $PROV_GW)"
	elif [[ -n $HOST_NETS ]]; then
		prod="$HOST_NETS (report to the management address)"
	fi
	cat <<-EOF
		VM $VMID "$VM_NAME" on $STORAGE
		  $CORES cores, $MEMORY MB, disks $SYSTEM_GB + $DATA_GB GB
		Management:   $MGMT_CIDR  gw $MGMT_GW  ($MGMT_BRIDGE${MGMT_VLAN:+, VLAN $MGMT_VLAN})
		Provisioning: $PROV_CIDR${PROV_GW:+  router $PROV_GW}  ($PROV_BRIDGE${PROV_VLAN:+, VLAN $PROV_VLAN})
		Production:   $prod
		Admins:       $ADMIN_NETS
		Login:        $VM_USER, keys from $SSH_KEY_FILE
		Ubuntu:       $UBUNTU_RELEASES$([[ ${CLOUD_IMAGE:-0} == 1 ]] && echo " + cloud image")
	EOF
}

# --- snippets storage: cloud-init reads the installer from there -------------

pick_snippet_storage() {
	SNIPPETS=$(pvesm status --content snippets --enabled 1 2>/dev/null | awk 'NR > 1 && $3 == "active" {print $1; exit}')
	[[ -z $SNIPPETS ]] || return 0
	local content
	content=$(pvesh get /storage/local --output-format json | python3 -I -c 'import json, sys; print(json.load(sys.stdin)["content"])') ||
		die "no storage for snippets; add the content type 'Snippets' to one (Datacenter > Storage)"
	yesno "SNIPPETS" "\nThe installer reaches the VM through a cloud-init snippet, but no storage\non this host accepts snippets.\n\nAdd the content type 'Snippets' to the storage 'local'?\nIts other settings stay as they are." ||
		die "cancelled"
	run pvesm set local --content "$content,snippets"
	SNIPPETS=local
}

# --- the VM -----------------------------------------------------------------

fetch_image() {
	mkdir -p "$CACHE_DIR"
	local sum
	sum=$(curl -fsSL "$IMG_URL/SHA256SUMS" | awk -v f="*$IMG" '$2 == f {print $1}')
	[[ $sum =~ ^[0-9a-f]{64}$ ]] || die "no checksum found for $IMG"
	if ! echo "$sum  $CACHE_DIR/$IMG" | sha256sum --check --status 2>/dev/null; then
		msg_info "Downloading the Ubuntu 24.04 minimal image"
		curl -fL --progress-bar -o "$CACHE_DIR/$IMG.part" "$IMG_URL/$IMG"
		echo "$sum  $CACHE_DIR/$IMG.part" | sha256sum --check --status || die "$IMG: wrong checksum"
		mv -f "$CACHE_DIR/$IMG.part" "$CACHE_DIR/$IMG"
	fi
	msg_ok "Image ready, checksum verified"
}

guest_script() { # next to this script in a checkout, otherwise from GitHub
	local here=
	[[ ! -f ${BASH_SOURCE[0]:-} ]] || here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
	if [[ -n $here && -f $here/install-guest.sh ]]; then
		cp "$here/install-guest.sh" "$WORK/install-guest.sh"
	else
		curl -fsSL -o "$WORK/install-guest.sh" "$RAW_URL/install-guest.sh"
	fi
	bash -n "$WORK/install-guest.sh" || die "install-guest.sh is damaged"
}

# Vendor data is merged with the user, key and network data Proxmox generates.
# It holds no secrets: the VM makes its own passwords.
write_snippet() { # write_snippet <file>
	cat >"$WORK/universe.env" <<-EOF
		MGMT_IP=$MGMT_IP
		PROV_IP=$PROV_IP
		PROV_NET=$PROV_NET
		PROV_GW=$PROV_GW
		PROD_NETS=$PROD_NETS
		HOST_NETS=$HOST_NETS
		ADMIN_NETS=$ADMIN_NETS
		UBUNTU_RELEASES=$UBUNTU_RELEASES
		CLOUD_IMAGE=$CLOUD_IMAGE
	EOF
	cat >"$WORK/universe-install.service" <<-'EOF'
		[Unit]
		Description=Install Universe and Nebraska
		After=network-online.target cloud-config.service
		Wants=network-online.target
		ConditionPathExists=!/var/lib/universe-install/done

		[Service]
		Type=oneshot
		ExecStart=/usr/local/sbin/universe-install
		StandardOutput=append:/var/log/universe-install.log
		StandardError=inherit
		TimeoutStartSec=infinity

		[Install]
		WantedBy=multi-user.target
	EOF
	cat >"$1" <<-EOF
		#cloud-config
		write_files:
		  - path: /root/universe.env
		    permissions: "0600"
		    encoding: b64
		    content: $(base64 -w0 "$WORK/universe.env")
		  - path: /usr/local/sbin/universe-install
		    permissions: "0755"
		    encoding: gz+b64
		    content: $(gzip -9c "$WORK/install-guest.sh" | base64 -w0)
		  - path: /etc/systemd/system/universe-install.service
		    permissions: "0644"
		    encoding: b64
		    content: $(base64 -w0 "$WORK/universe-install.service")
		runcmd:
		  - [systemctl, daemon-reload]
		  - [systemctl, enable, universe-install.service]
		  - [systemctl, start, --no-block, universe-install.service]
	EOF
}

create_vm() {
	local vol="$SNIPPETS:snippets/universe-$VMID.yaml" path
	path=$(pvesm path "$vol")
	if [[ $DRY_RUN == yes ]]; then
		write_snippet "$WORK/snippet.yaml"
		msg_info "would write $path ($(wc -c <"$WORK/snippet.yaml") bytes)"
	else
		mkdir -p "$(dirname "$path")"
		write_snippet "$path"
	fi

	run qm create "$VMID" --name "$VM_NAME" --ostype l26 --cpu host --cores "$CORES" --memory "$MEMORY" \
		--scsihw virtio-scsi-single --agent enabled=1 --onboot 1 --tags universe \
		--serial0 socket --vga serial0 \
		--net0 "virtio,bridge=$MGMT_BRIDGE${MGMT_VLAN:+,tag=$MGMT_VLAN}" \
		--net1 "virtio,bridge=$PROV_BRIDGE${PROV_VLAN:+,tag=$PROV_VLAN},firewall=0"
	[[ $DRY_RUN == yes ]] || CREATED=yes
	run qm set "$VMID" --scsi0 "$STORAGE:0,import-from=$CACHE_DIR/$IMG,discard=on,iothread=1"
	run qm disk resize "$VMID" scsi0 "${SYSTEM_GB}G"
	run qm set "$VMID" --scsi1 "$STORAGE:$DATA_GB,discard=on,iothread=1"
	run qm set "$VMID" --ide2 "$STORAGE:cloudinit" --boot order=scsi0 \
		--ciuser "$VM_USER" --sshkeys "$SSH_KEY_FILE" --ciupgrade 0 --nameserver "$DNS" \
		--ipconfig0 "ip=$MGMT_CIDR,gw=$MGMT_GW" --ipconfig1 "ip=$PROV_CIDR" \
		--cicustom "vendor=$vol"
	msg_ok "Created VM $VMID"
	run qm start "$VMID"
	CREATED=no # from here on the VM is kept, so that a problem can be examined
	msg_ok "Started VM $VMID"
}

guest_status() { # the first two words of the guest's status file
	qm guest exec "$VMID" -- cat /var/lib/universe-install/status 2>/dev/null |
		python3 -I -c 'import json, sys; print(*json.load(sys.stdin).get("out-data", "").split()[:2])' 2>/dev/null || true
}

wait_for_install() {
	msg_info "Installing inside the VM; this takes about 5 to 15 minutes"
	local now last='' deadline=$((SECONDS + 3600))
	while ((SECONDS < deadline)); do
		now=$(guest_status)
		if [[ -n $now && $now != "$last" ]]; then
			case $now in
			done*) return 0 ;;
			failed*) return 1 ;;
			*) msg_info "step: ${now#* }" ;;
			esac
			last=$now
		fi
		sleep 5
	done
	return 1
}

finish() {
	# The installer has run. Drop the snippet, so that the VM no longer depends
	# on a file that exists only on this host.
	qm set "$VMID" --delete cicustom >/dev/null && rm -f "$(pvesm path "$SNIPPETS:snippets/universe-$VMID.yaml")"
	cat <<-EOF

		 ${GN}Universe is ready.${CL}

		 Passwords:  ${BL}ssh $VM_USER@$MGMT_IP sudo grep ADMIN_PW /root/universe.env${CL}
		 Universe:   ${BL}http://$MGMT_IP:8080${CL}  (user admin)
		 Nebraska:   ${BL}ssh -L 8000:$PROV_IP:8000 $VM_USER@$MGMT_IP${CL}
		             then ${BL}http://localhost:8000${CL}  (user admin)

		 The boot files are still downloading, about 5 GB. Then turn on DHCP in
		 Universe. Next steps: docs/install-proxmox.md, "First login".
	EOF
}

# --- main -------------------------------------------------------------------

preflight() {
	[[ $EUID -eq 0 ]] || die "run this as root on the Proxmox host"
	local c
	for c in qm pvesm pvesh pveversion curl python3 whiptail ssh-keygen; do
		command -v "$c" >/dev/null || die "'$c' not found: this must run on a Proxmox VE host"
	done
	local major
	major=$(pveversion | sed -nE 's#^pve-manager/([0-9]+)\..*#\1#p')
	((${major:-0} >= 8)) || die "this needs Proxmox VE 8 or newer"
	[[ $(dpkg --print-architecture) == amd64 ]] || die "this needs an amd64 host"
	[[ ${UNATTENDED:-0} == 1 || -t 0 ]] || die "no terminal; set UNATTENDED=1 and the variables"
}

main() {
	case ${1:-} in
	--dry-run) DRY_RUN=yes ;;
	-h | --help) sed -n '2,18s/^# \{0,1\}//p' "${BASH_SOURCE[0]}"; exit 0 ;;
	'') ;;
	*) die "unknown option '$1'" ;;
	esac
	trap cleanup EXIT
	preflight
	WORK=$(mktemp -d)

	yesno "UNIVERSE VM" "\nThis creates a new VM with Universe (network installs of Ubuntu and\nFlatcar) and Nebraska (Flatcar updates).\n\nYou need two networks: one for management, and a provisioning network\nwithout any other DHCP server.\n\nContinue?" || die "cancelled"
	if [[ -z ${ADVANCED:-} && ${UNATTENDED:-0} != 1 ]]; then
		yesno "SETTINGS" "\nUse default hardware settings?\n\n4 cores, 4 GB memory, 20 + 100 GB disks, Ubuntu 24.04 installs.\nYou choose the networks in either case." \
			--yes-button Default --no-button Advanced && ADVANCED=no || ADVANCED=yes
	fi
	ask_settings
	check_settings
	summary
	yesno "READY" "\n$(summary)\n\nCreate this VM?" || die "cancelled"

	pick_snippet_storage
	guest_script
	[[ $DRY_RUN == yes ]] || fetch_image
	create_vm
	[[ $DRY_RUN == no ]] || return 0
	if wait_for_install; then
		finish
	else
		msg_warn "The installation did not finish: $(guest_status)"
		msg_warn "Log:       ssh $VM_USER@$MGMT_IP sudo tail -n 50 /var/log/universe-install.log"
		msg_warn "Try again: ssh $VM_USER@$MGMT_IP sudo systemctl restart universe-install"
		exit 1
	fi
}

main "$@"
