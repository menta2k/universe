#!/usr/bin/env bash
# Install Universe (netbootd) and Nebraska on a minimal Ubuntu 24.04 VM.
#
# universe-vm.sh runs this inside the VM it creates. It also runs on its own,
# as root, on a fresh Ubuntu 24.04 VM with /root/universe.env in place:
#
#   MGMT_IP=10.0.10.10            # web UI and SSH
#   PROV_IP=10.0.14.3             # DHCP, TFTP, boot files, NFS, updates
#   PROV_NET=10.0.14.0/24
#   PROV_GW=10.0.14.254           # router to PROD_NETS; may be empty
#   PROD_NETS=10.0.11.0/24        # comma-separated; may be empty
#   HOST_NETS=                    # installed servers that reach MGMT_IP instead
#                                 # (e.g. the management network); not with PROD_NETS
#   ADMIN_NETS=10.0.10.0/24       # comma-separated
#
# Optional: UBUNTU_RELEASES ("noble", "noble,jammy"), COMPOSE_VERSION,
# CLOUD_IMAGE ("1" also mirrors the Ubuntu minimal cloud image for the fast,
# VM-only install type; default "0"),
# SCRIPT_REPO ("1" enables the versioned bash-script repository and its
# host-facing delivery channel; default "0"),
# DATA_DISK (a device, or "none" to keep /data on the system disk),
# NETBOOTD_VERSION with NETBOOTD_SHA256, NEBRASKA_VERSION with NEBRASKA_DIGEST.
#
# Usage: install-guest.sh [step...]     (default: all steps, in order)
#
# Safe to run again: passwords, databases and the data disk are kept.
# What each step does is explained in docs/install-proxmox.md.
set -Eeuo pipefail

ENV_FILE=/root/universe.env
STATE_DIR=/var/lib/universe-install
ALL_STEPS=(base disk dirs route firewall postgres nfs nebraska nginx netbootd iso)
CURRENT=setup

log() { printf '==> %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }

status() { # status <word> [step]: read by universe-vm.sh through the guest agent
	install -d -m 0755 "$STATE_DIR"
	printf '%s %s %s\n' "$1" "${2:--}" "$(date -u +%FT%TZ)" >"$STATE_DIR/status"
}

# put <mode> <owner:group> <path>: write stdin to a file that never exists with
# looser permissions than asked for.
put() {
	local tmp
	tmp=$(mktemp "$(dirname "$3")/.put.XXXXXX")
	cat >"$tmp"
	chown "$2" "$tmp"
	chmod "$1" "$tmp"
	mv -f "$tmp" "$3"
}

retry() { # retry <tries> <command...>: another apt or a slow mirror may be busy
	local tries=$1 i
	shift
	for ((i = 1; i <= tries; i++)); do
		"$@" && return 0
		((i == tries)) || { log "attempt $i of $tries failed; trying again"; sleep 10; }
	done
	return 1
}

apt_update() { retry 12 apt-get -q update; }
apt_install() {
	retry 3 apt-get -q -o DPkg::Lock::Timeout=600 install -y --no-install-recommends "$@"
}

installed() { [[ $(dpkg-query -W -f '${db:Status-Status}' "$1" 2>/dev/null) == installed ]]; }

# --- settings ---------------------------------------------------------------

IP_RE='([0-9]{1,3}\.){3}[0-9]{1,3}'
need() { # need <name> <regex> [empty-ok]
	local v=${!1:-}
	[[ -z $v && ${3:-} == empty-ok ]] && return 0
	[[ $v =~ ^($2)$ ]] || die "$ENV_FILE: $1 is missing or invalid: '$v'"
}

load_settings() {
	[[ -r $ENV_FILE ]] || die "$ENV_FILE not found; see the top of this script"
	chmod 0600 "$ENV_FILE"
	local k
	for k in NETBOOT_DB_PW NEBRASKA_DB_PW NETBOOTD_ADMIN_PW NEBRASKA_ADMIN_PW; do
		grep -q "^$k=" "$ENV_FILE" || printf '%s=%s\n' "$k" "$(openssl rand -hex 16)" >>"$ENV_FILE"
	done
	# shellcheck disable=SC1090
	. "$ENV_FILE"

	: "${PROV_GW:=}" "${PROD_NETS:=}" "${HOST_NETS:=}"
	: "${UBUNTU_RELEASES:=noble}" "${COMPOSE_VERSION:=5.8.1}" "${CLOUD_IMAGE:=0}" "${SCRIPT_REPO:=0}"
	: "${DATA_DISK:=/dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_drive-scsi1}"
	[[ $CLOUD_IMAGE == 1 ]] && CLOUD_IMAGE_ENABLED=true || CLOUD_IMAGE_ENABLED=false
	[[ $SCRIPT_REPO == 1 ]] && SCRIPT_REPO_ENABLED=true || SCRIPT_REPO_ENABLED=false
	if [[ -z ${NETBOOTD_VERSION:-} ]]; then
		NETBOOTD_VERSION=0.1.15
		NETBOOTD_SHA256=a146fdeae223b1ca141b93082c8b424fa34fc27a015665a9dbd8d23905acbf9d
	fi
	if [[ -z ${NEBRASKA_VERSION:-} ]]; then
		NEBRASKA_VERSION=4.0.3
		NEBRASKA_DIGEST=sha256:8a8f1035e2e84bb6e7e7c42cef5775b732057290db07db2262d3604db5c447d1
	fi

	need MGMT_IP "$IP_RE"
	need PROV_IP "$IP_RE"
	need PROV_NET "$IP_RE/[0-9]{1,2}"
	need PROV_GW "$IP_RE" empty-ok
	need PROD_NETS "$IP_RE/[0-9]{1,2}(,$IP_RE/[0-9]{1,2})*" empty-ok
	need HOST_NETS "$IP_RE/[0-9]{1,2}(,$IP_RE/[0-9]{1,2})*" empty-ok
	need ADMIN_NETS "$IP_RE/[0-9]{1,2}(,$IP_RE/[0-9]{1,2})*"
	need UBUNTU_RELEASES '(noble|jammy)(,(noble|jammy))*'
	need COMPOSE_VERSION '[0-9]+\.[0-9]+\.[0-9]+'
	need CLOUD_IMAGE '0|1'
	need SCRIPT_REPO '0|1'
	need NETBOOTD_VERSION '[0-9]+\.[0-9]+\.[0-9]+'
	need NETBOOTD_SHA256 '[0-9a-f]{64}' empty-ok
	need NEBRASKA_VERSION '[0-9]+\.[0-9]+\.[0-9]+'
	need NEBRASKA_DIGEST 'sha256:[0-9a-f]{64}'
	for k in NETBOOT_DB_PW NEBRASKA_DB_PW NETBOOTD_ADMIN_PW NEBRASKA_ADMIN_PW; do
		need "$k" '[A-Za-z0-9]{12,}'
	done
	[[ -z $PROD_NETS || -n $PROV_GW ]] || die "PROD_NETS needs PROV_GW, the router to them"
	# Installed servers report to one address: PROV_IP (PROD_NETS) or MGMT_IP (HOST_NETS).
	[[ -z $PROD_NETS || -z $HOST_NETS ]] || die "set PROD_NETS or HOST_NETS, not both"

	local addrs
	addrs=$(ip -o -4 addr show)
	# shellcheck disable=SC2153 # MGMT_IP comes from the env file, MGMT_IF is derived
	[[ $addrs == *" $MGMT_IP/"* ]] || die "this machine does not have MGMT_IP $MGMT_IP"
	# shellcheck disable=SC2153
	PROV_IF=$(awk -v ip="$PROV_IP/" 'index($4, ip) == 1 && !found {print $2; found = 1}' <<<"$addrs")
	[[ -n $PROV_IF ]] || die "this machine does not have PROV_IP $PROV_IP"
	MGMT_IF=$(awk -v ip="$MGMT_IP/" 'index($4, ip) == 1 && !found {print $2; found = 1}' <<<"$addrs")
	if [[ -n $HOST_NETS ]]; then
		BOOT_ADDR=":8082" REPORT_URL="http://$MGMT_IP:8082"
	else
		BOOT_ADDR="$PROV_IP:8082" REPORT_URL=
	fi
}

# --- steps ------------------------------------------------------------------

step_base() {
	put 0644 root:root /etc/apt/apt.conf.d/90no-recommends <<-'EOF'
		APT::Install-Recommends "false";
		APT::Install-Suggests "false";
	EOF
	apt_update
	local p keep=() drop=()
	for p in openssh-server sudo cloud-init netplan.io systemd-resolved unattended-upgrades; do
		! installed "$p" || keep+=("$p")
	done
	((${#keep[@]} == 0)) || apt-mark manual "${keep[@]}" >/dev/null
	for p in snapd lxd-installer apport pollinate; do
		! installed "$p" || drop+=("$p")
	done
	((${#drop[@]} == 0)) || apt-get -q -o DPkg::Lock::Timeout=600 purge -y "${drop[@]}"
	# The agent comes first: the Proxmox host follows the progress through it.
	apt_install qemu-guest-agent
	systemctl start qemu-guest-agent 2>/dev/null || true # needs the virtio port
	retry 3 apt-get -q -o DPkg::Lock::Timeout=600 -y upgrade
	apt_install ca-certificates curl nftables logrotate openssl python3
}

step_disk() {
	if [[ $DATA_DISK == none ]]; then
		log "no data disk: /data stays on the system disk"
		return
	fi
	if mountpoint -q /data; then
		log "/data is already mounted"
		return
	fi
	[[ -b $DATA_DISK ]] || die "data disk $DATA_DISK not found"
	local label sigs parts
	label=$(blkid -p -s LABEL -o value "$DATA_DISK" || true)
	# Format only a disk that is provably empty. Anything else is an error.
	sigs=$(wipefs -n --noheadings "$DATA_DISK") || die "cannot inspect $DATA_DISK"
	parts=$(lsblk -nro NAME "$DATA_DISK" | tail -n +2)
	if [[ $label == universe-data ]]; then
		log "keeping the existing data disk"
	elif [[ -z $sigs && -z $parts ]]; then
		mkfs.ext4 -q -L universe-data "$DATA_DISK"
	else
		die "$DATA_DISK is not empty and not ours; refusing to format it"
	fi
	install -d -m 0755 /data
	grep -q '^LABEL=universe-data ' /etc/fstab ||
		echo 'LABEL=universe-data /data ext4 defaults,nosuid,nodev 0 2' >>/etc/fstab
	systemctl daemon-reload
	udevadm settle
	mount /data
}

step_dirs() {
	id nebraska >/dev/null 2>&1 ||
		useradd --system --user-group --no-create-home --shell /usr/sbin/nologin nebraska
	install -d -m 0755 /data
	install -d -m 0751 /data/artifacts
	install -d -m 0755 /data/artifacts/nfs
	# netbootd writes as root without CAP_DAC_OVERRIDE, Nebraska as the group.
	install -d -o root -g nebraska -m 2775 /data/artifacts/nebraska
}

has_route() { [[ -n $(ip route show "$1" via "$2") ]]; }

# Answers to production hosts must leave through the provisioning router, the
# way their requests came in.
step_route() {
	if [[ -z $PROD_NETS ]]; then
		log "no production networks: no routes needed"
		return
	fi
	local net
	{
		printf 'network:\n  version: 2\n  ethernets:\n    %s:\n      routes:\n' "$PROV_IF"
		for net in ${PROD_NETS//,/ }; do
			printf '        - to: %s\n          via: %s\n' "$net" "$PROV_GW"
		done
	} | put 0600 root:root /etc/netplan/60-production-routes.yaml
	netplan generate
	netplan apply
	for net in ${PROD_NETS//,/ }; do
		retry 3 has_route "$net" "$PROV_GW" || die "route to $net is missing"
	done
}

# shellcheck disable=SC2153 # PROV_NET and PROD_NETS are different settings
step_firewall() {
	local prod='' hosts=''
	[[ -z $PROD_NETS ]] ||
		prod="iifname \"$PROV_IF\" ip saddr { $PROD_NETS } tcp dport { 8000, 8082 } accept"
	# Installed servers that reach the management address: reports and scripts.
	[[ -z $HOST_NETS ]] ||
		hosts="iifname \"$MGMT_IF\" ip saddr { $HOST_NETS } tcp dport 8082 accept"
	put 0644 root:root /etc/nftables.conf.new <<-EOF
		#!/usr/sbin/nft -f
		flush ruleset

		table inet filter {
			chain input {
				type filter hook input priority filter; policy drop;
				iifname "lo" accept
				ct state established,related accept
				ct state invalid drop
				meta l4proto { icmp, ipv6-icmp } accept

				# Admins: SSH and the Universe web UI
				ip saddr { $ADMIN_NETS } tcp dport { 22, 8080 } accept

				# Booting machines: DHCP (no address yet), TFTP, NFS
				iifname "$PROV_IF" udp dport 67 accept
				iifname "$PROV_IF" ip saddr $PROV_NET udp dport { 69, 111, 2049, 20048 } accept
				iifname "$PROV_IF" ip saddr $PROV_NET tcp dport { 111, 2049, 20048 } accept

				# Booting and installed machines: boot files, reports, OS updates
				iifname "$PROV_IF" ip saddr $PROV_NET tcp dport { 8000, 8082 } accept
				$prod
				$hosts
			}
			chain forward {
				type filter hook forward priority filter; policy drop;
			}
		}
	EOF
	nft -c -f /etc/nftables.conf.new || die "the firewall rules are invalid; nothing was changed"
	mv -f /etc/nftables.conf.new /etc/nftables.conf
	systemctl enable nftables
	systemctl restart nftables
}

psql_root() { (cd / && runuser -u postgres -- psql -X -q -v ON_ERROR_STOP=1 "$@"); }

ensure_db() { # ensure_db <name> <password>: the password goes in on stdin
	psql_root <<-EOF
		SELECT 'CREATE ROLE $1 LOGIN' WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = '$1') \gexec
		ALTER ROLE $1 LOGIN PASSWORD '$2';
		SELECT 'CREATE DATABASE $1 OWNER $1' WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = '$1') \gexec
	EOF
}

# TimescaleDB must be Timescale's own build: distribution builds leave out the
# retention policies that netbootd's migrations use.
step_postgres() {
	apt_install postgresql-common
	retry 12 /usr/share/postgresql-common/pgdg/apt.postgresql.org.sh -y
	retry 5 curl -fsSL https://packagecloud.io/timescale/timescaledb/gpgkey -o /usr/share/keyrings/timescaledb.asc
	chmod 0644 /usr/share/keyrings/timescaledb.asc
	put 0644 root:root /etc/apt/sources.list.d/timescaledb.list <<-'EOF'
		deb [signed-by=/usr/share/keyrings/timescaledb.asc] https://packagecloud.io/timescale/timescaledb/ubuntu/ noble main
	EOF
	apt_update
	apt_install postgresql-16 timescaledb-2-postgresql-16 valkey-server
	put 0644 root:root /etc/postgresql/16/main/conf.d/timescaledb.conf <<-'EOF'
		shared_preload_libraries = 'timescaledb'
	EOF
	systemctl restart postgresql@16-main
	systemctl enable valkey-server
	systemctl restart valkey-server
	retry 3 valkey-cli ping || die "Valkey does not answer; see: journalctl -u valkey-server"
	ensure_db netboot "$NETBOOT_DB_PW"
	ensure_db nebraska "$NEBRASKA_DB_PW"
	psql_root -d netboot -c 'CREATE EXTENSION IF NOT EXISTS timescaledb' 2>/dev/null
}

# Ubuntu's installer mounts NFS version 3 over UDP. mountd gets a fixed port
# so that the firewall can allow it.
step_nfs() {
	install -d /etc/nfs.conf.d /etc/exports.d
	put 0644 root:root /etc/nfs.conf.d/netbootd.conf <<-'EOF'
		[nfsd]
		vers3=y
		udp=y
		[mountd]
		port=20048
	EOF
	put 0644 root:root /etc/exports.d/netbootd.exports <<-EOF
		/data/artifacts/nfs $PROV_NET(ro,sync,no_subtree_check,insecure,crossmnt,fsid=10)
	EOF
	apt_install nfs-kernel-server
	systemctl enable nfs-server
	systemctl restart nfs-server
}

# Nebraska ships only as a container image. Read the image straight from the
# registry, so that no container software is needed. Everything is checked
# against the pinned digest before it is unpacked.
fetch_nebraska() { # fetch_nebraska <digest> <directory>
	python3 -I - "$1" "$2" <<-'PY'
		import hashlib, io, json, os, sys, tarfile, urllib.request

		digest, dest = sys.argv[1], sys.argv[2]
		repo = "flatcar/nebraska"
		index = "application/vnd.oci.image.index.v1+json"
		manifest = "application/vnd.oci.image.manifest.v1+json"


		class NoAuthOnRedirect(urllib.request.HTTPRedirectHandler):
		    """Blobs redirect to another host, which must not get our token."""

		    def redirect_request(self, *args):
		        new = super().redirect_request(*args)
		        if new is not None:
		            new.headers.pop("Authorization", None)
		        return new


		opener = urllib.request.build_opener(NoAuthOnRedirect)
		with opener.open(f"https://ghcr.io/token?scope=repository:{repo}:pull", timeout=60) as r:
		    token = json.load(r)["token"]


		def get(kind, want):
		    req = urllib.request.Request(f"https://ghcr.io/v2/{repo}/{kind}/{want}", headers={
		        "Authorization": f"Bearer {token}", "Accept": f"{index}, {manifest}"})
		    with opener.open(req, timeout=120) as r:
		        data = r.read()
		    got = "sha256:" + hashlib.sha256(data).hexdigest()
		    if got != want:
		        sys.exit(f"checksum mismatch: want {want}, got {got}")
		    return data


		doc = json.loads(get("manifests", digest))
		if "manifests" in doc:
		    amd64 = [m["digest"] for m in doc["manifests"]
		             if m.get("platform") == {"architecture": "amd64", "os": "linux"}]
		    doc = json.loads(get("manifests", amd64[0]))

		for layer in doc["layers"]:
		    with tarfile.open(fileobj=io.BytesIO(get("blobs", layer["digest"])), mode="r:*") as tar:
		        for m in tar:
		            name = os.path.normpath(m.name)
		            if not name.startswith("nebraska/") or ".." in name.split("/"):
		                continue
		            path = os.path.join(dest, name[len("nebraska/"):])
		            if m.isdir():
		                os.makedirs(path, exist_ok=True)
		            elif m.isfile():
		                os.makedirs(os.path.dirname(path), exist_ok=True)
		                with open(path, "wb") as out:
		                    out.write(tar.extractfile(m).read())

		if not os.path.isfile(os.path.join(dest, "nebraska")):
		    sys.exit("the image does not contain /nebraska/nebraska")
	PY
}

step_nebraska() {
	local new=/opt/nebraska.new
	rm -rf "$new"
	install -d -m 0755 "$new"
	retry 5 fetch_nebraska "$NEBRASKA_DIGEST" "$new"
	chmod -R u=rwX,go=rX "$new"
	chmod 0755 "$new/nebraska"
	rm -rf /opt/nebraska
	mv "$new" /opt/nebraska

	install -d -o root -g nebraska -m 0750 /etc/nebraska
	put 0640 root:nebraska /etc/nebraska/nebraska.env <<-EOF
		NEBRASKA_DB_URL=postgres://nebraska:$NEBRASKA_DB_PW@127.0.0.1:5432/nebraska?sslmode=disable
	EOF
	put 0644 root:root /etc/systemd/system/nebraska.service <<-EOF
		[Unit]
		Description=Nebraska update server for Flatcar (fed by netbootd)
		Documentation=https://github.com/flatcar/nebraska
		After=network-online.target postgresql@16-main.service nftables.service
		Wants=network-online.target
		# Nebraska runs without a login and listens on every address. The firewall
		# limits port 8001 to this VM, so never run Nebraska without it.
		Requires=nftables.service
		RequiresMountsFor=/data/artifacts

		[Service]
		Type=simple
		User=nebraska
		Group=nebraska
		EnvironmentFile=/etc/nebraska/nebraska.env
		ExecStart=/opt/nebraska/nebraska -port=8001 -nebraska-url=http://$PROV_IP:8000 -http-static-dir=/opt/nebraska/static -host-flatcar-packages -flatcar-packages-path=/data/artifacts/nebraska -auth-mode=noop
		Restart=on-failure
		RestartSec=5
		UMask=0022
		NoNewPrivileges=yes
		CapabilityBoundingSet=
		ProtectSystem=strict
		ReadWritePaths=/data/artifacts/nebraska
		ProtectHome=yes
		PrivateTmp=yes
		PrivateDevices=yes
		ProtectKernelTunables=yes
		ProtectKernelModules=yes
		ProtectKernelLogs=yes
		ProtectControlGroups=yes
		ProtectClock=yes
		ProtectHostname=yes
		RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
		RestrictNamespaces=yes
		RestrictRealtime=yes
		RestrictSUIDSGID=yes
		LockPersonality=yes
		SystemCallArchitectures=native
		SystemCallFilter=@system-service

		[Install]
		WantedBy=multi-user.target
	EOF
	systemctl daemon-reload
	systemctl enable nebraska
	systemctl restart nebraska
}

step_nginx() {
	apt_install nginx
	printf 'admin:%s\n' "$(printf '%s' "$NEBRASKA_ADMIN_PW" | openssl passwd -6 -stdin)" |
		put 0640 root:www-data /etc/nginx/nebraska.htpasswd
	sed "s/@PROV_IP@/$PROV_IP/" <<-'EOF' | put 0644 root:root /etc/nginx/sites-available/nebraska
		# Browsers send the password automatically, so refuse changes that other web
		# sites try to make (CSRF). The UI is opened through SSH, as localhost.
		map "$request_method|$http_origin" $nebraska_foreign_write {
			default 1;
			"~^(GET|HEAD|OPTIONS)\|" 0;
			"~^[A-Z]+\|$" 0;
			"~^[A-Z]+\|http://(localhost|127\.0\.0\.1)(:[0-9]+)?$" 0;
		}

		server {
			listen @PROV_IP@:8000;
			server_name _;
			server_tokens off;
			access_log /var/log/nginx/nebraska.access.log;
			error_log /var/log/nginx/nebraska.error.log;
			client_max_body_size 1m;

			proxy_http_version 1.1;
			proxy_set_header Host $http_host;
			proxy_set_header X-Real-IP $remote_addr;
			proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
			proxy_set_header X-Forwarded-Proto $scheme;

			location ~ ^/v1/update/?$ {
				limit_except POST { deny all; }
				proxy_pass http://127.0.0.1:8001;
			}
			location /flatcar/ {
				limit_except GET { deny all; }
				proxy_buffering off;
				proxy_read_timeout 600s;
				proxy_pass http://127.0.0.1:8001;
			}
			location / {
				# The UI and API: only from this VM, which includes SSH tunnels.
				allow @PROV_IP@;
				allow 127.0.0.1;
				deny all;
				auth_basic "Nebraska";
				auth_basic_user_file /etc/nginx/nebraska.htpasswd;
				if ($nebraska_foreign_write) { return 403; }
				proxy_pass http://127.0.0.1:8001;
			}
		}
	EOF
	ln -sf /etc/nginx/sites-available/nebraska /etc/nginx/sites-enabled/nebraska
	rm -f /etc/nginx/sites-enabled/default
	nginx -t
	systemctl enable nginx
	systemctl restart nginx
}

step_netbootd() {
	local deb=netbootd_${NETBOOTD_VERSION}_amd64.deb dir
	dir=$(mktemp -d)
	chmod 0755 "$dir" # apt reads the package as its own user
	retry 5 curl -fsSL -o "$dir/$deb" \
		"https://github.com/menta2k/universe/releases/download/v$NETBOOTD_VERSION/$deb"
	if [[ -n ${NETBOOTD_SHA256:-} ]]; then
		echo "$NETBOOTD_SHA256  $dir/$deb" | sha256sum --check --quiet || die "$deb: wrong checksum"
	else
		log "warning: no NETBOOTD_SHA256 set, $deb was not checked"
	fi
	systemctl stop netbootd 2>/dev/null || true # migrate before the new version runs
	apt_install "$dir/$deb"
	rm -rf "$dir"

	if grep -qF "$PROV_IP:8082" /etc/netbootd/netbootd.yaml; then
		log "keeping the existing /etc/netbootd/netbootd.yaml"
		if [[ -n $REPORT_URL ]] && ! grep -qF "$REPORT_URL" /etc/netbootd/netbootd.yaml; then
			log "warning: for HOST_NETS set boot_http_addr: \":8082\" and, under boot:, verify_url: \"$REPORT_URL\""
		fi
	else
		put 0600 root:root /etc/netbootd/netbootd.yaml <<-EOF
			server:
			  http_addr: "$MGMT_IP:8080"            # web UI
			  grpc_addr: "127.0.0.1:9090"
			  boot_http_addr: "$BOOT_ADDR"
			  external_boot_url: "http://$PROV_IP:8082"

			database:
			  dsn: "postgres://netboot:$NETBOOT_DB_PW@127.0.0.1:5432/netboot?sslmode=disable"

			valkey:
			  addr: "127.0.0.1:6379"

			artifacts:
			  root: "/data/artifacts"
			  max_upload_bytes: 4294967296

			netboot:
			  dhcp_interface: "$PROV_IF"
			  dhcp_addr: "0.0.0.0:67"
			  tftp_addr: "$PROV_IP:69"
			  stale_session_timeout: "60m"
			  seed_token_ttl: "30m"
			  lease_ttl: "1h"

			events:
			  retention_days: 90

			boot_files:
			  auto_fetch: true
			  releases: [${UBUNTU_RELEASES//,/, }]
			  serve_iso: false
			  nfs_root: true
			  nfs_addr: "127.0.0.1:12049"           # parks the built-in server; the kernel serves NFS
			  flatcar:
			    auto_fetch: true
			    channels: [stable]
			    update_server_url: "http://$PROV_IP:8000/v1/update/"
			    package_dir: "/data/artifacts/nebraska"
			    fetch_update_payloads: true
			  compose:
			    auto_fetch: true
			    versions: ["$COMPOSE_VERSION"]
			  cloud_image:
			    enabled: $CLOUD_IMAGE_ENABLED     # Ubuntu minimal cloud image (fast, VM-only install type)
			  script_repo:
			    enabled: $SCRIPT_REPO_ENABLED     # versioned bash-script repository + host delivery channel
			    max_script_bytes: 1048576
			    execution_timeout: "30m"

			# Where installed servers report back and fetch their scripts; empty
			# means external_boot_url (the provisioning address).
			boot:
			  verify_url: "$REPORT_URL"

			# Creates the first login; only used while no operator exists.
			bootstrap_operator:
			  username: "admin"
			  password: "$NETBOOTD_ADMIN_PW"
		EOF
	fi

	# The system mounts the Ubuntu ISOs (step iso), so netbootd can give up the
	# very broad CAP_SYS_ADMIN that the packaged service has.
	install -d /etc/systemd/system/netbootd.service.d
	put 0644 root:root /etc/systemd/system/netbootd.service.d/10-hardening.conf <<-'EOF'
		[Unit]
		After=postgresql@16-main.service valkey-server.service
		Wants=postgresql@16-main.service valkey-server.service
		RequiresMountsFor=/data/artifacts

		[Service]
		AmbientCapabilities=
		AmbientCapabilities=CAP_NET_BIND_SERVICE CAP_NET_RAW CAP_NET_ADMIN
		CapabilityBoundingSet=
		CapabilityBoundingSet=CAP_NET_BIND_SERVICE CAP_NET_RAW CAP_NET_ADMIN
		NoNewPrivileges=yes
		ProtectSystem=strict
		ReadWritePaths=/data/artifacts
		PrivateTmp=yes
		PrivateDevices=yes
		ProtectKernelTunables=yes
		ProtectKernelModules=yes
		ProtectKernelLogs=yes
		ProtectControlGroups=yes
		ProtectClock=yes
		ProtectHostname=yes
		RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_PACKET AF_NETLINK
		RestrictNamespaces=yes
		RestrictRealtime=yes
		RestrictSUIDSGID=yes
		LockPersonality=yes
		SystemCallArchitectures=native
	EOF
	netbootd migrate -conf /etc/netbootd/netbootd.yaml
	systemctl daemon-reload
	systemctl enable netbootd
	systemctl restart netbootd
	retry 6 curl -fsS -o /dev/null "http://$MGMT_IP:8080/"
}

# netbootd renames an ISO into place when its download is complete. A path unit
# waits for that and mounts it where the NFS server exports it.
step_iso() {
	local rel unit
	for rel in ${UBUNTU_RELEASES//,/ }; do
		unit=$(systemd-escape --path "/data/artifacts/nfs/$rel")
		put 0644 root:root "/etc/systemd/system/$unit.mount" <<-EOF
			[Unit]
			Description=Ubuntu $rel installer, exported over NFS
			ConditionPathExists=/data/artifacts/$rel.iso

			[Mount]
			What=/data/artifacts/$rel.iso
			Where=/data/artifacts/nfs/$rel
			Type=iso9660
			Options=loop,ro,nosuid,nodev
		EOF
		put 0644 root:root "/etc/systemd/system/$unit.path" <<-EOF
			[Unit]
			Description=Wait for the Ubuntu $rel installer
			RequiresMountsFor=/data/artifacts

			[Path]
			PathExists=/data/artifacts/$rel.iso
			Unit=$unit.mount

			[Install]
			WantedBy=multi-user.target
		EOF
		systemctl daemon-reload
		systemctl enable --now "$unit.path"
	done
}

# --- main -------------------------------------------------------------------

main() {
	[[ $EUID -eq 0 ]] || die "run this as root"
	local os step known
	# shellcheck disable=SC1091
	os=$(. /etc/os-release && echo "$ID $VERSION_ID")
	[[ $os == "ubuntu 24.04" ]] || die "this needs Ubuntu 24.04, not $os"
	[[ $(dpkg --print-architecture) == amd64 ]] || die "this needs an amd64 machine"
	for step in "$@"; do
		known=" ${ALL_STEPS[*]} "
		[[ $known == *" $step "* ]] || die "unknown step '$step' (steps: ${ALL_STEPS[*]})"
	done

	export DEBIAN_FRONTEND=noninteractive NEEDRESTART_MODE=a
	trap 'status failed "$CURRENT"' EXIT
	status running setup
	load_settings
	local steps=("$@")
	((${#steps[@]})) || steps=("${ALL_STEPS[@]}")
	for CURRENT in "${steps[@]}"; do
		log "step: $CURRENT"
		status running "$CURRENT"
		"step_$CURRENT"
	done
	trap - EXIT
	if (($# == 0)); then
		touch "$STATE_DIR/done"
		status "done"
	else
		status partial "${steps[-1]}"
	fi
	log "finished"
}

main "$@"
