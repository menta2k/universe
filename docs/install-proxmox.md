# Install Universe and Nebraska on a minimal Proxmox VM

This guide starts from an empty Proxmox host and ends with one small, locked
down VM that installs **Ubuntu** and **Flatcar** servers over the network and
serves Flatcar's OS updates. It uses the Ubuntu 24.04 **minimal** image (about
280 packages instead of 660) and runs everything natively under systemd,
without Docker.

| Service | What it does | Who can reach it |
|---|---|---|
| **netbootd** (Universe) | Web UI | admins: management IP `:8080` |
| | DHCP `:67`, TFTP `:69` | provisioning network |
| | Boot files and reports `:8082` | provisioning and production networks |
| **NFS server** | Root filesystem for Ubuntu installs | provisioning network |
| **Nebraska** behind **nginx** | Flatcar updates `:8000` | provisioning and production networks; its UI only through SSH |
| **PostgreSQL + TimescaleDB, Valkey** | Data | this VM only |

How the attack surface is kept small:

- a firewall that drops everything not in the table above;
- few packages: no Docker or Podman, no snap, no recommended extras;
- netbootd runs without `CAP_SYS_ADMIN`, and both services run sandboxed;
- automatic security updates, which the image turns on.

Use a **VM, not an LXC container**: the NFS server runs in the kernel.

## Quick way: the install script

[`deploy/proxmox/universe-vm.sh`](../deploy/proxmox/universe-vm.sh) does steps
2 to 10 for you. Plan the network first (step 1), then run this on the
**Proxmox host** (version 8 or newer) as root:

```sh
bash -c "$(curl -fsSL https://raw.githubusercontent.com/menta2k/universe/HEAD/deploy/proxmox/universe-vm.sh)"
```

It asks for your networks, shows a summary and creates nothing before you
confirm. Then it creates the VM and installs everything inside it, which takes
about 5 to 15 minutes. Continue with [step 11](#11-first-login).

- **See what it would do:** copy `deploy/proxmox/` to the Proxmox host and run
  `./universe-vm.sh --dry-run`.
- **Without questions:** set `UNATTENDED=1` and the settings as variables:

  ```sh
  UNATTENDED=1 MGMT_VLAN=10 MGMT_CIDR=10.0.10.10/24 MGMT_GW=10.0.10.254 \
    PROV_VLAN=14 PROV_CIDR=10.0.14.3/24 PROV_GW=10.0.14.254 \
    PROD_NETS=10.0.11.0/24 ADMIN_NETS=10.0.10.0/24 \
    SSH_KEY_FILE=/root/ops.pub ./universe-vm.sh
  ```

  Installed servers on the management network: drop `PROV_GW` and
  `PROD_NETS` and set `HOST_NETS=10.0.10.0/24` (step 1).

- **Ubuntu cloud image (fast, VM-only install type):** add `CLOUD_IMAGE=1` to
  mirror the Ubuntu minimal cloud image as well, so the cloud-image install type
  is ready out of the box. The advanced-settings run also asks for it. It sets
  `boot_files.cloud_image.enabled: true` in the VM's config, and netbootd
  fetches and verifies the image at startup. See [`cloud-image.md`](cloud-image.md)
  for what the type does.
- **If the installation stops:** the VM is kept. Read
  `/var/log/universe-install.log` in it, fix the cause and run
  `systemctl restart universe-install`. Passwords, databases and the data disk
  are kept.
- **Repeat one step** later, for example after changing `ADMIN_NETS` in
  `/root/universe.env`: `universe-install firewall`.
- The VM gets the installer through a cloud-init snippet. If no storage accepts
  snippets, the script asks before it adds that content type to `local`.

Differences from the steps below: the VM downloads Nebraska's files itself and
checks them against a pinned checksum, so you need no second computer. It also
mounts the Ubuntu ISO by itself when the download is complete.

## 1. Plan the network

The VM gets two network cards. Replace the example values with yours.

| | Example | Used for |
|---|---|---|
| Management (`eth0`) | VLAN 10, `10.0.10.10/24`, gateway `10.0.10.254` | SSH, web UI, internet access |
| Provisioning (`eth1`) | VLAN 14, `10.0.14.3/24`, router `10.0.14.254` | New servers boot from this network |
| Production | VLAN 11, `10.0.11.0/24` | Where the installed servers live |
| Admins | `10.0.10.0/24` | Computers that may use SSH and the web UI |

Check these before you start:

- **The VM has no public IP.** Use a private management network or a VPN.
- **No other DHCP server on the provisioning VLAN.** netbootd answers every
  machine there. Never connect `eth1` to an office or production network.
- **The provisioning VLAN has a router.** Ubuntu installs download packages
  through it. netbootd is not a router.
- **Routers let production servers reach the provisioning IP** on TCP 8082
  (first-boot report and scripts) and TCP 8000 (updates).
- **Or: installed servers live on the management network** (or a network
  routed to it) and cannot reach the provisioning IP. Then leave `PROD_NETS`
  empty and set `HOST_NETS` to their networks: they report to the
  **management IP** on TCP 8082 instead. Without one of the two, an installed
  server cannot report back, every install ends in `verify_timeout`, and
  assigned scripts never run. Flatcar updates (TCP 8000) still need the
  provisioning IP.
- **The VM can reach the internet** over HTTP and HTTPS.

## 2. Create the VM

Run this on the **Proxmox host** as root. Adjust the VM ID, storage, bridge,
VLAN tags and addresses. `KEY` is the file with your SSH **public** key.

```sh
VMID=200
STORAGE=local-lvm
BRIDGE=vmbr0
KEY=/root/ops.pub

IMG=ubuntu-24.04-minimal-cloudimg-amd64.img
URL=https://cloud-images.ubuntu.com/minimal/releases/noble/release
mkdir -p /root/universe-image && cd /root/universe-image
wget -N $URL/$IMG $URL/SHA256SUMS
sha256sum --check --ignore-missing SHA256SUMS      # must print: OK

qm create $VMID --name universe --ostype l26 --cpu host --cores 4 --memory 4096 \
  --scsihw virtio-scsi-single --agent enabled=1 --onboot 1 \
  --serial0 socket --vga serial0 \
  --net0 virtio,bridge=$BRIDGE,tag=10 \
  --net1 virtio,bridge=$BRIDGE,tag=14,firewall=0
qm set $VMID --scsi0 $STORAGE:0,import-from=$PWD/$IMG,discard=on,iothread=1
qm disk resize $VMID scsi0 20G
qm set $VMID --scsi1 $STORAGE:100,discard=on,iothread=1
qm set $VMID --ide2 $STORAGE:cloudinit --boot order=scsi0 \
  --ciuser ops --sshkeys $KEY \
  --ipconfig0 ip=10.0.10.10/24,gw=10.0.10.254 \
  --ipconfig1 ip=10.0.14.3/24 \
  --nameserver 1.1.1.1
qm start $VMID
```

- `scsi0` (20 GB) holds the system. `scsi1` (100 GB) holds the boot files: an
  Ubuntu ISO takes about 3.5 GB, and each Flatcar version about 1.6 GB.
- `firewall=0` on `net1`: the Proxmox firewall can block the DHCP answers this
  VM sends. The VM gets its own firewall in step 5.
- Give a gateway to `eth0` only. Two default gateways break routing.

## 3. Prepare the system

Log in and become root. **From here on, every command runs as root inside this
VM**, unless a step says otherwise.

```sh
ssh ops@10.0.10.10
sudo -i
```

Check the card names and the empty data disk:

```sh
ip -br address      # eth0 = management IP, eth1 = provisioning IP
lsblk               # the 100G disk, normally sdb, with nothing on it
```

Put your values into one settings file. Later steps read it, so you can paste
them unchanged. It also generates the passwords. Separate several networks
with commas. Paste this block **once**: running it again makes new passwords
that no longer match the databases.

```sh
umask 077
cat > /root/universe.env <<EOF
MGMT_IP=10.0.10.10
PROV_IP=10.0.14.3
PROV_IF=eth1
PROV_NET=10.0.14.0/24
PROD_NETS=10.0.11.0/24
# HOST_NETS=10.0.10.0/24     # instead of PROD_NETS, see step 1
ADMIN_NETS=10.0.10.0/24
NETBOOTD_VERSION=0.1.15
NETBOOT_DB_PW=$(openssl rand -hex 24)
NEBRASKA_DB_PW=$(openssl rand -hex 24)
NETBOOTD_ADMIN_PW=$(openssl rand -hex 12)
NEBRASKA_ADMIN_PW=$(openssl rand -hex 12)
EOF
umask 022
```

Remove what this server does not need, and tell apt not to install optional
extras:

```sh
export DEBIAN_FRONTEND=noninteractive
cat > /etc/apt/apt.conf.d/90no-recommends <<'EOF'
APT::Install-Recommends "false";
APT::Install-Suggests "false";
EOF
apt-get update
apt-mark manual openssh-server sudo cloud-init netplan.io systemd-resolved unattended-upgrades
apt-get purge -y snapd lxd-installer apport pollinate
apt-get -y upgrade
apt-get install -y ca-certificates curl nftables logrotate qemu-guest-agent
```

The purge also removes `ubuntu-cloud-minimal`, an empty package that only lists
the others. `apt-mark` keeps the important ones. Even so, read the list before
you ever run `apt-get autoremove`.

Format the data disk. **This erases it**, so compare the name with `lsblk`
first:

```sh
DISK=/dev/sdb
wipefs -n $DISK                  # must print nothing: the disk is empty
mkfs.ext4 -L universe-data $DISK
mkdir -p /data
echo 'LABEL=universe-data /data ext4 defaults,nosuid,nodev 0 2' >> /etc/fstab
systemctl daemon-reload
mount /data && df -h /data
```

Create the directories:

```sh
useradd --system --user-group --no-create-home --shell /usr/sbin/nologin nebraska
install -d -m 0755 /data
install -d -m 0751 /data/artifacts
install -d -m 0755 /data/artifacts/nfs
install -d -o root -g nebraska -m 2775 /data/artifacts/nebraska
```

Keep root as the owner of `/data/artifacts/nebraska`: netbootd writes there as
root, but without the privilege to bypass file permissions.

## 4. Add the route back to production

Installed servers contact this VM from the production network, through the
provisioning router. Without this route, the VM sends its answers out through
the management gateway, where they get lost. You would then see
`verify_timeout` after an install that worked, and servers that never update.

Add one `to`/`via` pair for **each** production network:

```sh
cat > /etc/netplan/60-production-routes.yaml <<'EOF'
network:
  version: 2
  ethernets:
    eth1:
      routes:
        - to: 10.0.11.0/24
          via: 10.0.14.254
EOF
chmod 600 /etc/netplan/60-production-routes.yaml
netplan generate && netplan apply
ip route get 10.0.11.1           # must say: via 10.0.14.254 dev eth1
```

Skip this step if production servers stay on the provisioning network.

## 5. Firewall

Do this before installing any service, so that nothing is ever exposed.

```sh
. /root/universe.env
cat > /etc/nftables.conf <<EOF
#!/usr/sbin/nft -f
flush ruleset

define prov_if = "$PROV_IF"
define prov_net = { $PROV_NET }
define prod_nets = { $PROD_NETS }
define admin_nets = { $ADMIN_NETS }

table inet filter {
	chain input {
		type filter hook input priority filter; policy drop;
		iifname "lo" accept
		ct state established,related accept
		ct state invalid drop
		meta l4proto { icmp, ipv6-icmp } accept

		# Admins: SSH and the Universe web UI
		ip saddr \$admin_nets tcp dport { 22, 8080 } accept

		# Booting machines: DHCP (no address yet), TFTP, NFS
		iifname \$prov_if udp dport 67 accept
		iifname \$prov_if ip saddr \$prov_net udp dport { 69, 111, 2049, 20048 } accept
		iifname \$prov_if ip saddr \$prov_net tcp dport { 111, 2049, 20048 } accept

		# Booting and installed machines: boot files, reports, OS updates
		iifname \$prov_if ip saddr \$prov_net tcp dport { 8000, 8082 } accept
		iifname \$prov_if ip saddr \$prod_nets tcp dport { 8000, 8082 } accept
	}
	chain forward {
		type filter hook forward priority filter; policy drop;
	}
}
EOF
nft -c -f /etc/nftables.conf && echo "rules are valid"
```

With `HOST_NETS` instead of `PROD_NETS`, delete the `prod_nets` lines (an
empty set is invalid):

```sh
sed -i '/prod_nets/d' /etc/nftables.conf
```

Then let those servers reach the boot port on the management card: add this
line below the `prov_net ... { 8000, 8082 }` rule, with your `HOST_NETS` (and
your management card's name, if it is not `eth0`), and check again:

```
		iifname "eth0" ip saddr { 10.0.10.0/24 } tcp dport 8082 accept
```

A mistake in `ADMIN_NETS` would lock you out, so load the rules with a safety
net that removes them after two minutes:

```sh
systemd-run --on-active=120 --unit=fw-undo /usr/sbin/nft flush ruleset
nft -f /etc/nftables.conf
```

Now open a **second** SSH session. If it works, keep the rules:

```sh
systemctl stop fw-undo.timer 2>/dev/null
systemctl enable nftables
systemctl restart nftables
nft list chain inet filter input | head -5      # policy drop
```

If it does not, wait two minutes, correct `/root/universe.env` and repeat the
step.

## 6. PostgreSQL, TimescaleDB and Valkey

TimescaleDB must come from Timescale's own repository. The builds in Linux
distributions leave out a feature that netbootd needs.

```sh
. /root/universe.env
export DEBIAN_FRONTEND=noninteractive
apt-get install -y postgresql-common
/usr/share/postgresql-common/pgdg/apt.postgresql.org.sh -y
curl -fsSL https://packagecloud.io/timescale/timescaledb/gpgkey -o /usr/share/keyrings/timescaledb.asc
chmod 0644 /usr/share/keyrings/timescaledb.asc
echo "deb [signed-by=/usr/share/keyrings/timescaledb.asc] https://packagecloud.io/timescale/timescaledb/ubuntu/ noble main" \
  > /etc/apt/sources.list.d/timescaledb.list
apt-get update
apt-get install -y postgresql-16 timescaledb-2-postgresql-16 valkey-server

echo "shared_preload_libraries = 'timescaledb'" > /etc/postgresql/16/main/conf.d/timescaledb.conf
systemctl restart postgresql@16-main
systemctl enable --now valkey-server

cd /
runuser -u postgres -- psql -v ON_ERROR_STOP=1 <<EOF
CREATE ROLE netboot LOGIN PASSWORD '$NETBOOT_DB_PW';
CREATE DATABASE netboot OWNER netboot;
CREATE ROLE nebraska LOGIN PASSWORD '$NEBRASKA_DB_PW';
CREATE DATABASE nebraska OWNER nebraska;
\connect netboot
CREATE EXTENSION IF NOT EXISTS timescaledb;
EOF
```

Check them:

```sh
runuser -u postgres -- psql -d netboot -Atc "SELECT extversion FROM pg_extension WHERE extname='timescaledb'"   # a version
valkey-cli ping                                  # PONG
ss -ltn | grep -E ':(5432|6379) '                # only 127.0.0.1 and [::1]
```

## 7. NFS server

The Ubuntu installer mounts its root filesystem over **NFS version 3, with
UDP**, so both must be on. Use this kernel NFS server: netbootd's built-in one
does not serve the per-release paths the installer asks for. `port=20048`
gives `mountd` a fixed port that the firewall can allow.

```sh
. /root/universe.env
export DEBIAN_FRONTEND=noninteractive
mkdir -p /etc/nfs.conf.d /etc/exports.d
cat > /etc/nfs.conf.d/netbootd.conf <<'EOF'
[nfsd]
vers3=y
udp=y
[mountd]
port=20048
EOF
echo "/data/artifacts/nfs $PROV_NET(ro,sync,no_subtree_check,insecure,crossmnt,fsid=10)" \
  > /etc/exports.d/netbootd.exports
apt-get install -y nfs-kernel-server
```

```sh
systemctl enable nfs-server
systemctl restart nfs-server
exportfs -v                           # lists /data/artifacts/nfs
rpcinfo -p | grep -wE 'nfs|mountd'    # nfs 3 on tcp and udp; mountd on 20048
```

## 8. Nebraska

Nebraska ships only as a container image. To keep container software off this
VM, unpack it on **another computer** that has Docker (or Podman: replace
`docker` with `podman`), then copy it over:

```sh
IMAGE=ghcr.io/flatcar/nebraska:4.0.3@sha256:8a8f1035e2e84bb6e7e7c42cef5775b732057290db07db2262d3604db5c447d1
docker pull $IMAGE
CID=$(docker create $IMAGE)
docker cp $CID:/nebraska - | gzip > nebraska-4.0.3.tgz
docker rm $CID
sha256sum nebraska-4.0.3.tgz
```

```sh
scp nebraska-4.0.3.tgz ops@10.0.10.10:
```

Back **on the VM**, as root. Compare the checksum with the one above:

```sh
sha256sum /home/ops/nebraska-4.0.3.tgz
mv /home/ops/nebraska-4.0.3.tgz /root/
```

```sh
. /root/universe.env
tar -xzf /root/nebraska-4.0.3.tgz -C /opt --no-same-owner
chmod -R u=rwX,go=rX /opt/nebraska

install -d -o root -g nebraska -m 0750 /etc/nebraska
echo "NEBRASKA_DB_URL=postgres://nebraska:$NEBRASKA_DB_PW@127.0.0.1:5432/nebraska?sslmode=disable" \
  > /etc/nebraska/nebraska.env
chown root:nebraska /etc/nebraska/nebraska.env && chmod 0640 /etc/nebraska/nebraska.env

cat > /etc/systemd/system/nebraska.service <<EOF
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
ExecStart=/opt/nebraska/nebraska \\
  -port=8001 \\
  -nebraska-url=http://$PROV_IP:8000 \\
  -http-static-dir=/opt/nebraska/static \\
  -host-flatcar-packages \\
  -flatcar-packages-path=/data/artifacts/nebraska \\
  -auth-mode=noop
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
systemctl enable --now nebraska
```

Nebraska's own login needs an OIDC provider. Without one, nginx asks for the
password instead. If you have a provider, [`nebraska.md`](nebraska.md) lists
the settings.

## 9. nginx in front of Nebraska

Servers need two paths without a password: update checks (`/v1/update/`) and
downloads (`/flatcar/`). Everything else asks for the login `admin`.

```sh
. /root/universe.env
export DEBIAN_FRONTEND=noninteractive
apt-get install -y nginx
printf 'admin:%s\n' "$(printf '%s' "$NEBRASKA_ADMIN_PW" | openssl passwd -6 -stdin)" > /etc/nginx/nebraska.htpasswd
chown root:www-data /etc/nginx/nebraska.htpasswd && chmod 0640 /etc/nginx/nebraska.htpasswd

cat > /etc/nginx/sites-available/nebraska <<'EOF'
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
sed -i "s/@PROV_IP@/$PROV_IP/" /etc/nginx/sites-available/nebraska
ln -sf /etc/nginx/sites-available/nebraska /etc/nginx/sites-enabled/nebraska
rm -f /etc/nginx/sites-enabled/default
nginx -t && systemctl enable nginx && systemctl restart nginx
```

Check it:

```sh
. /root/universe.env
U=http://$PROV_IP:8000
curl -s -o /dev/null -w '%{http_code}\n' $U/                                   # 401: login required
curl -s -o /dev/null -w '%{http_code}\n' -u "admin:$NEBRASKA_ADMIN_PW" $U/     # 200
curl -s -X POST $U/v1/update/ -H 'Content-Type: text/xml' --data \
 '<?xml version="1.0" encoding="UTF-8"?><request protocol="3.0" version="update_engine-0.4.10" updaterversion="update_engine-0.4.10" installsource="scheduler" ismachine="1"><os version="Chateau" platform="CoreOS" sp="4459.2.4_x86_64"></os><app appid="{e96281a6-d1af-4bde-9a0a-97b76e56dc57}" version="4459.2.4" track="stable" bootid="{test}" oem="qemu" machineid="install-test" alephversion="4459.2.4" lang="en-US" board="amd64-usr" hardware_class="" delta_okay="false"><updatecheck></updatecheck></app></request>'; echo
```

The last command must print `updatecheck status="noupdate"`.

## 10. netbootd (Universe)

Install the package and write the configuration:

```sh
. /root/universe.env
export DEBIAN_FRONTEND=noninteractive
cd /root
curl -fLO https://github.com/menta2k/universe/releases/download/v$NETBOOTD_VERSION/netbootd_${NETBOOTD_VERSION}_amd64.deb
apt-get install -y ./netbootd_${NETBOOTD_VERSION}_amd64.deb

cat > /etc/netbootd/netbootd.yaml <<EOF
server:
  http_addr: "$MGMT_IP:8080"            # web UI
  grpc_addr: "127.0.0.1:9090"
  boot_http_addr: "$PROV_IP:8082"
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
  releases: ["noble"]                   # add "jammy" for 22.04
  serve_iso: false
  nfs_root: true
  nfs_addr: "127.0.0.1:12049"           # parks the built-in server; step 7 serves NFS
  flatcar:
    auto_fetch: true
    channels: [stable]
    update_server_url: "http://$PROV_IP:8000/v1/update/"
    package_dir: "/data/artifacts/nebraska"
    fetch_update_payloads: true
  compose:
    auto_fetch: true
    versions: ["5.8.1"]                 # Docker Compose offered to Flatcar profiles

# Creates the first login; only used while no operator exists.
bootstrap_operator:
  username: "admin"
  password: "$NETBOOTD_ADMIN_PW"
EOF
chown root:root /etc/netbootd/netbootd.yaml && chmod 0600 /etc/netbootd/netbootd.yaml
```

With `HOST_NETS`, installed servers report to the management IP: listen on
every address (the firewall still decides who gets in) and tell them where:

```sh
sed -i "s|^  boot_http_addr: .*|  boot_http_addr: \":8082\"|" /etc/netbootd/netbootd.yaml
printf '\nboot:\n  verify_url: "http://%s:8082"\n' "$MGMT_IP" >> /etc/netbootd/netbootd.yaml
```

The package's service may mount ISO images itself, which needs the very broad
`CAP_SYS_ADMIN`. Here the system does the mounting (end of this step), so take
that privilege away and sandbox the service:

```sh
install -d /etc/systemd/system/netbootd.service.d
cat > /etc/systemd/system/netbootd.service.d/10-hardening.conf <<'EOF'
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
```

Create the database tables, then start it:

```sh
netbootd migrate -conf /etc/netbootd/netbootd.yaml     # ends with: migrations applied
systemctl daemon-reload
systemctl enable --now netbootd
systemctl is-active netbootd nebraska nginx            # active, three times
```

The first start downloads about 5 GB in the background. Follow it with
`journalctl -u netbootd -f`. An error `nfs: mount iso failed` is expected
here: you mount the ISO yourself.

When `/data/artifacts/noble.iso` exists, mount it. netbootd creates that file
only after the download is complete. Repeat this for each Ubuntu release you
offer:

```sh
. /root/universe.env
REL=noble
ls -lh /data/artifacts/$REL.iso                        # about 3.2G
mkdir -p /data/artifacts/nfs/$REL
echo "/data/artifacts/$REL.iso /data/artifacts/nfs/$REL iso9660 loop,ro,nosuid,nodev,nofail 0 0" >> /etc/fstab
systemctl daemon-reload
mount /data/artifacts/nfs/$REL

# Test it the way an installer uses it:
mount -t nfs -o vers=3,nolock,ro $PROV_IP:/data/artifacts/nfs/$REL /mnt && ls /mnt/casper | head
umount /mnt
ls -l /data/artifacts/nebraska                         # flatcar-amd64-<version>.gz and .json
```

## 11. First login

Show the generated passwords and store them in your password manager:

```sh
grep ADMIN_PW /root/universe.env
```

| | Open | User |
|---|---|---|
| Universe | `http://10.0.10.10:8080` | `admin` / `NETBOOTD_ADMIN_PW` |
| Nebraska | on your computer: `ssh -L 8000:10.0.14.3:8000 ops@10.0.10.10`, then `http://localhost:8000` | `admin` / `NEBRASKA_ADMIN_PW` |

Universe uses plain HTTP, so its password crosses the management network
unencrypted. To avoid that, open it through SSH as well:
`ssh -L 8080:10.0.10.10:8080 ops@10.0.10.10`, then `http://localhost:8080`.
You can then remove `8080` from the firewall rule for admins.

**Turn on DHCP** in Universe, page **DHCP**. It stays off until you do this:

1. Add a subnet. With the example network: **Network (CIDR)** `10.0.14.0/24`,
   **Range start** `10.0.14.100`, **Range end** `10.0.14.200`, **Gateway**
   `10.0.14.254`, and your **DNS servers**. Keep this VM's address outside the
   range.
2. Save, then switch on **Enable DHCP**.

If a conflict banner appears, another DHCP server is active on that VLAN.
Remove it before you continue.

## 12. Check the attack surface

```sh
dpkg -l | grep -c ^ii                             # about 330
ss -ltnup                                         # what listens
nft list chain inet filter input                  # what the firewall lets in
systemd-analyze security netbootd nebraska        # sandboxing scores
systemctl is-enabled unattended-upgrades          # enabled
```

`ss` shows some services on every address, such as `rpcbind` and Nebraska's
port 8001. The firewall decides who reaches them, so test it from a computer
**outside** the admin, provisioning and production networks, and once from a
production server:

```sh
for p in 22 111 2049 8000 8001 8080 8082 9090; do
  timeout 3 bash -c "</dev/tcp/10.0.14.3/$p" 2>/dev/null && echo "$p open" || echo "$p blocked"
done
```

Outside, everything must be blocked. From production, only 8000 and 8082 are
open. Repeat it with the management IP.

## 13. Install a test server

Create a second VM in Proxmox to prove the whole path. These settings avoid
the usual problems:

| Setting | Value |
|---|---|
| Memory | 4 GB or more |
| BIOS | SeaBIOS, or OVMF with Secure Boot off (no pre-enrolled keys) |
| SCSI controller | VirtIO SCSI single |
| Disks | `scsi0` 20 GB for the OS; `scsi1` 50 GB for data (Flatcar, optional) |
| Network | `net0` on the production VLAN, `net1` on the provisioning VLAN |
| Boot order | `scsi0`, then `net1` |

The empty disk cannot boot, so the first start uses the network. After the
install, the server boots from disk.

In Universe:

1. **Boot Files:** wait until the files for your release are listed.
2. **Profiles → New profile:**
   - Choose the operating system and release.
   - Add your SSH public keys, **one key per entry**. Several keys pasted into
     one entry make the install fail.
   - Flatcar: set **Install disk** to
     `/dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_drive-scsi0`. Do not use
     `/dev/sda`: with two disks, the names can swap between boots.
   - Flatcar, optional: turn on the data disk, choose Compose `5.8.1`, and set
     a maintenance window. Leave **Update source** on its default, which is
     your Nebraska.
3. **Machines → Register machine:**
   - **MAC address** of `net1`, the **provisioning** card.
   - The profile.
   - The production IP, gateway and DNS. They are configured on the other
     card, `net0`.
   - If the profile uses a data disk: **Data disk**
     `/dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_drive-scsi1`.
4. Press **Provision**, then start the VM.
5. Follow it under **Sessions** until it says `completed`. A Flatcar server
   first shows `verifying` while it runs its checks after the reboot.

## 14. Offer the first Flatcar update

netbootd downloads and checks new versions. You decide in Nebraska when the
servers get them:

1. In Universe, **Boot Files → Flatcar updates**: the version must say
   **published**. Expand the row to see the values for the next step.
2. In Nebraska, open **Flatcar Container Linux** and add a package:
   - **Type:** Flatcar, amd64
   - **URL:** `http://10.0.14.3:8000/flatcar/`
   - **Filename, version, size, hash, SHA-256:** copy them exactly.
3. Edit the channel `stable` (amd64) and select the new package.

To try it on an installed server:

```sh
cat /etc/flatcar/update.conf                  # SERVER=http://10.0.14.3:8000/v1/update/
sudo update_engine_client -check_for_update
sudo update_engine_client -status             # UPDATED_NEED_REBOOT when it is ready
```

An idle status is correct when the server already runs the version the channel
offers. To see a real update, first install an older version: fetch it under
**Boot Files → Fetch Flatcar** and set it as the profile's **Pinned version**.

For every new release, use **Fetch Flatcar** (or restart netbootd), then repeat
this step.

## Maintenance

**Security updates** for Ubuntu install themselves. PostgreSQL, TimescaleDB,
netbootd and Nebraska do not come from Ubuntu, so update those yourself, about
once a month:

```sh
systemctl stop netbootd
apt-get update && apt-get upgrade
runuser -u postgres -- psql -X -d netboot -c 'ALTER EXTENSION timescaledb UPDATE'
systemctl start netbootd
[ -e /run/reboot-required ] && echo "reboot needed"
```

Do not reboot while a server is being installed.

**Back up** the databases and settings. The boot files can be downloaded
again.

```sh
install -d -m 0700 /var/backups/universe
cd /var/backups/universe
umask 077
runuser -u postgres -- pg_dump -Fc netboot  > netboot-$(date +%F).dump
runuser -u postgres -- pg_dump -Fc nebraska > nebraska-$(date +%F).dump
tar czf config-$(date +%F).tgz -C / etc/netbootd etc/nebraska etc/nftables.conf etc/fstab \
  etc/nfs.conf.d etc/exports.d etc/netplan etc/nginx/sites-available etc/nginx/nebraska.htpasswd \
  etc/systemd/system/nebraska.service etc/systemd/system/netbootd.service.d root/universe.env
umask 022
```

`pg_dump` warns about circular foreign keys in `continuous_agg`. That is normal
for TimescaleDB. These files contain passwords: copy them to a safe place off
the VM, and include the VM in your Proxmox backups.

**Restore** on a new VM: follow steps 2 to 10, but stop before
`netbootd migrate`. Use the same TimescaleDB version as the backup, then load
the dump into the empty database:

```sh
runuser -u postgres -- psql -X -d netboot -c 'SELECT timescaledb_pre_restore()'
runuser -u postgres -- pg_restore -d netboot < netboot-DATE.dump
runuser -u postgres -- psql -X -d netboot -c 'SELECT timescaledb_post_restore()'
```

Then continue with step 10. The logins are the ones from the backup.

**Upgrade netbootd.** Back up first, then stop it, so that the tables are
updated before the new version runs:

```sh
V=0.1.16                       # the new version
cd /root && curl -fLO https://github.com/menta2k/universe/releases/download/v$V/netbootd_${V}_amd64.deb
systemctl stop netbootd
apt-get install -y ./netbootd_${V}_amd64.deb      # keeps your netbootd.yaml
netbootd migrate -conf /etc/netbootd/netbootd.yaml
systemctl start netbootd
```

**Upgrade Nebraska.** Read its release notes and back up. Make the new
`.tgz` as in step 8, then:

```sh
systemctl stop nebraska
mv /opt/nebraska /opt/nebraska.old
tar -xzf /root/nebraska-NEW.tgz -C /opt --no-same-owner
chmod -R u=rwX,go=rX /opt/nebraska
systemctl start nebraska       # it updates its tables itself
```

## Troubleshooting

Start with `systemctl --failed` and `journalctl -u netbootd -u nebraska -n 100`.

| Symptom | Cause and fix |
|---|---|
| netbootd does not start: `cannot assign requested address` | `MGMT_IP` or `PROV_IP` is not on this VM. Compare the config with `ip -br address`. |
| Nebraska stopped by itself | The firewall service was stopped, and Nebraska stops with it. `systemctl start nftables nebraska`. |
| A server gets no DHCP answer | DHCP is not enabled (step 11), the server's card is on the wrong VLAN, or the Proxmox firewall is on for `net1`. |
| **Provision** answers "validation failed" | Usually the profile needs a data disk and the machine has none. |
| Boot stops with "internal server error" | The install configuration cannot be rendered. Check for several SSH keys in one entry; `journalctl -u netbootd` has the reason. |
| Ubuntu stops at mounting NFS | `findmnt /data/artifacts/nfs/noble` must show the ISO (step 10), `rpcinfo -p` NFS version 3 on **udp** (step 7), and `exportfs -v` your provisioning network. |
| Ubuntu install fails while installing packages | The provisioning network has no internet access or DNS. Check the gateway and DNS of the DHCP subnet. |
| `data_disk_same_as_install` | Use the `/dev/disk/by-id/…` paths for both disks. |
| `data_disk_foreign` | The data disk holds something else. To erase it, arm **Wipe the data disk on the next install** on the machine. |
| `verify_timeout`, although the server is up; assigned scripts never run | The installed server cannot reach netbootd on TCP 8082. Routed production networks: the route from step 4 is missing, the network is not in `PROD_NETS` (step 5), or a router blocks TCP 8082. Servers on the management network: set `HOST_NETS` (step 1), `boot.verify_url` and `boot_http_addr` (step 10). |
| A row says **not published** | Check the owner and mode of `/data/artifacts/nebraska` (step 3), then restart netbootd. |
| Servers never update | Check the route (step 4), `PROD_NETS` (step 5), and that the channel points to a newer package. More in [`nebraska.md`](nebraska.md#troubleshooting). |
