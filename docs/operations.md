# Operations Guide

Day-2 operation of the Netboot Manager. To install it on a new VM, see
[`install-proxmox.md`](install-proxmox.md).

## Enabling the DHCP service

The authoritative DHCP server is **disabled by default** and never starts on
its own (constitution: Secure by Default; FR-016). It is the highest-risk
component — an errant DHCP server disrupts every machine on the segment — so
enabling it is always an explicit operator action.

1. Confirm the daemon is on an **isolated provisioning network**. Universe's
   DHCP is authoritative and will answer every valid request on its segment.
2. In the UI: **DHCP → configure at least one subnet** (network CIDR, range,
   gateway, DNS) and save. Invalid configuration is rejected at save time and
   the running server keeps its last valid configuration.
3. Toggle **Enable DHCP** and confirm the dialog. The runtime controller starts
   the server immediately; disabling stops it. Configuration changes while
   enabled hot-reload the server.

Equivalent API calls: `PUT /api/v1/dhcp/config`, then `POST /api/v1/dhcp/enable`
(`/disable`).

## Handling foreign-DHCP conflicts

Universe passively watches for DHCP OFFER/ACK packets from other server IDs on
the segment and records them. If the **conflicts banner** appears in the DHCP
page (or `GET /api/v1/dhcp/conflicts` returns rows):

- Another DHCP server is active on the same L2 segment. Two authoritative DHCP
  servers will race and hand out conflicting addresses.
- Either move Universe to a dedicated provisioning VLAN, or decommission the
  other server. Universe does **not** run in proxy-DHCP mode in v1.

## Provisioning a machine

1. **Boot Files**: upload the Ubuntu kernel and initrd for the target release
   (jammy/noble; for Flatcar see the next section). SHA-256 is computed and shown.
2. **Profiles**: create a profile (release, storage layout, SSH keys, packages,
   late-commands). Save-time validation renders the profile and rejects it if it
   would not produce a valid autoinstall document.
3. **Machines**: register the machine by MAC, assign the profile, and click
   **Provision**. This opens a session and arms the next boot (requires DHCP
   enabled). Network-boot the machine; watch the live timeline under
   **Sessions**.
4. The installer phones home on completion; the session moves to `completed` and
   the machine to `installed`. Failures are captured with the last completed
   phase and evidence for diagnosis without console access.

Unknown (unregistered) MACs that attempt to boot are denied and recorded under
**Machines → Unknown boots**, where they can be registered in one click.

For the **Ubuntu cloud image** install type (fast, virtual machines only), see
[`cloud-image.md`](cloud-image.md): it writes the pre-built 24.04 minimal image
to disk and configures the installed system from a cloud-init seed, with an
optional data disk kept across reinstalls and first-boot packages and commands.

## Provisioning Flatcar Container Linux (amd64)

Flatcar machines install from a local mirror. netbootd never fetches the
install image at boot time, and it stores only files whose OpenPGP signature
verifies against the Flatcar image signing key
(`boot_files.flatcar.signing_key_file`; fingerprint
`F88CFEDEFF29A5B4D9523864E25D9AED0593B34A`).

1. **Get the boot files.** Use **Boot Files → Fetch Flatcar** (channel and
   optional version), or, on an air-gapped server, download the release from
   `https://<channel>.release.flatcar-linux.net/amd64-usr/<version>/` and
   upload it:

   ```sh
   # DIR holds flatcar_production_pxe.vmlinuz, flatcar_production_pxe_image.cpio.gz,
   # flatcar_production_image.bin.bz2 and a .sig next to each.
   deploy/scripts/upload-boot-files.sh --url http://HOST:8080 --user admin \
       --password PW --flatcar stable 4459.2.4 DIR
   ```

   The script fails before uploading anything if a `.sig` is missing. The
   server rejects a file whose signature does not verify (HTTP 400,
   `SIGNATURE_INVALID`) and records a `media_verify` event either way.
2. **Profile.** Create a profile with OS family **Flatcar**, a channel
   (`stable`/`beta`/`alpha`) and optionally a pinned version. An unpinned
   profile installs the newest *complete* set uploaded for its channel. Set
   the install disk (default `/dev/sda`), SSH keys and any extra firewall
   ports.
3. **Machine.** Give each machine its production network (address/prefix,
   gateway, DNS). The installer environment uses DHCP; the installed host
   comes up on the static address, matched by MAC.
4. **Provision and boot.** The session goes `active` → `verifying` (installed,
   first boot running its checks) → `completed`. On first boot the host posts
   its checks: SSH listening, firewall active, networkd active, root on the
   installed disk, hostname, and the production address. netbootd also probes
   TCP 22. A failed check, or no report within `boot.verify_timeout` (30m),
   fails the session with the evidence. An install that does not report within
   `boot.flatcar_install_timeout` (90m) of the Ignition fetch fails with
   `install_timeout`.

NFS-root and ISO-serving do not apply to Flatcar profiles.

### Flatcar prerequisites and configuration

- Machines need **amd64**, iPXE (served by netbootd as for Ubuntu) and at least
  **3 GB RAM**: the live PXE image runs from memory while it writes the disk.
- `boot_files.flatcar` in the config:

  ```yaml
  boot_files:
    flatcar:
      auto_fetch: true            # ensure the sets below at startup (best effort)
      channels: [stable]          # keep each channel's current version
      pinned:                     # extra versions; the channel picks the host
        - {channel: beta, version: "4500.0.0"}
      base_url: ""                # internal mirror, "{channel}" substituted;
                                  # must be https and end in /amd64-usr
      signing_key_file: ""        # default: embedded key F88CFEDE…0593B34A
  boot:
    debug: false                  # adds flatcar.autologin on the live console
    verify_url: ""                # base installed hosts post to (default: boot URL)
    verify_timeout: "30m"
    flatcar_install_timeout: "90m"
  ```

- **Offline mirrors:** point `base_url` at an HTTPS mirror laid out like
  `https://<channel>.release.flatcar-linux.net/amd64-usr/` (`current/version.txt`,
  `<version>/…` with the `.sig` files). Or upload signed files with
  `upload-boot-files.sh --flatcar`.
- **Key rotation:** the embedded Flatcar signing subkey expires **2027-03-08**.
  Before then, download the new public key from the Flatcar release server, check
  its fingerprint out of band, and set `signing_key_file` to it. A bad key file
  stops netbootd at startup: Flatcar files are never trusted unverified.

### Production network: one or two NICs

The installed host gets the machine's static address through systemd-networkd.
The configuration matches by MAC:

- **Two NICs:** the address goes on the NIC that is not the boot NIC. The
  installer finds it and writes its MAC into the config. The boot NIC is left
  unmanaged.
- **One NIC:** the address goes on the boot NIC.

The installer environment always uses DHCP on the boot NIC. A machine-level
netplan `network_config` override is ignored for Flatcar; the profile preview
warns about it.

### Hardening defaults

Every installed Flatcar host comes up with:

- SSH by public key only: password and keyboard-interactive auth off, no root
  login. A profile password works on the local console only.
- An nftables firewall (`table inet netbootd`) whose input policy is drop. It
  allows loopback, established traffic, ICMP and tcp/22, plus the profile's
  `firewall_allow` entries (`tcp/PORT` or `udp/LO-HI`, e.g. `tcp/6443`).
  Forwarding (container traffic) is not filtered.
- An extra `butane_extra` snippet cannot override any of this, nor the hostname,
  network files, or the netbootd units and users. Such a snippet is rejected
  when the profile is saved.

### First-boot verification and troubleshooting

After `flatcar-install` succeeds, the session is `verifying`. A netboot in this
state gets iPXE `exit`, so the machine boots from disk. On first boot,
`netbootd-verify.service` posts its checks to `verify_url`. netbootd also probes
TCP 22 on the production address. Read failures from the session timeline:

| Evidence | Meaning |
|---|---|
| `install_report` error + `log_tail` | `flatcar-install` failed: wrong `install_disk`, mirror unreachable, or a signature failure. The tail is from the installer journal. |
| `install_timeout` | no install report within `flatcar_install_timeout` of the Ignition fetch. Check the console. |
| `verify_report` with a failed check | the host booted, but a check failed. `detail` says which (e.g. `root_disk expected=serial:… got=…`). |
| `verify_malformed` | the report was missing required checks. |
| `verify_timeout` | no report within `verify_timeout`. Usually `verify_url` is not reachable from the production network, or the host did not boot from the installed disk. |

`verify_url` must be reachable from the **production** network, not only from
the provisioning one.

## Flatcar day-2 lifecycle: updates, data disk, Compose

These settings live in the Flatcar profile's **Updates & maintenance**, **Data
disk** and **Compose** sections, plus three machine fields. See
[`specs/003-flatcar-lifecycle/`](../specs/003-flatcar-lifecycle/).

### Updates from an internal server (Nebraska)

Every Flatcar host gets `/etc/flatcar/update.conf`:

| Profile field | Effect |
|---|---|
| `update_source` | blank (default): the internal server if `boot_files.flatcar.update_server_url` is set, otherwise updates are disabled. `internal` requires that URL. `public` uses Flatcar's public server (hosts need internet access; the preview warns). `disabled` writes `SERVER=disabled`. |
| `update_group` | the Nebraska channel/group; blank = the profile's channel. |
| `reboot_strategy` | `reboot` (default): locksmithd reboots after an update, inside the window if one is set. `off`: updates are staged and applied at the next manual reboot. |

netbootd mirrors each Flatcar version's update payload
(`flatcar_production_update.gz`) with the install set. It checks the payload
against the published `.sha256` and **pins** the hash on first fetch; a later
fetch or upload with a different hash is refused ("hash mismatch"). Turn this
off with `boot_files.flatcar.fetch_update_payloads: false`.

To serve the payloads, run Nebraska 4.x; the step-by-step guide is
[`docs/nebraska.md`](nebraska.md). With the Docker deployment, add
[`deploy/docker-compose.nebraska.yml`](../deploy/docker-compose.nebraska.yml)
to the prod compose file and set `package_dir:
/var/lib/netbootd/artifacts/nebraska`; otherwise use the standalone recipe in
[`deploy/nebraska/`](../deploy/nebraska/). Its README covers the OIDC client
(public, PKCE, with an API audience) and the setup steps. netbootd writes
`flatcar-amd64-<v>.gz` (a hard link to the verified copy) and
`flatcar-amd64-<v>.json` to `package_dir`. Register each version in Nebraska's UI with
the `.json` values; the Boot Files page ("Flatcar updates") shows the same
values with copy buttons. The recipe requires OIDC (or GitHub) login for the UI
and API. Only `/v1/update/` and `/flatcar/` are open to hosts.

### Maintenance windows and staggering

`window_start` is `HH:MM` (daily) or `Day HH:MM` (weekly, `Mon`…`Sun`), in the
host's time zone (UTC by default); `window_length` is a duration from `30m` to
`168h`. Set both or neither. They become `LOCKSMITHD_REBOOT_WINDOW_START` and
`LOCKSMITHD_REBOOT_WINDOW_LENGTH`.

To stagger a fleet, set a machine's `window_start_override` (same format).
It replaces the start but keeps the profile's length. An override is ignored
(and the preview warns) when the profile has no window. Changes apply at the
next install; existing hosts keep their rendered `update.conf`.

### Data disk: kept across reinstall

With `data_disk_enabled`, each machine needs `data_disk`: a stable
`/dev/disk/by-id/...` path that differs from the install disk (provisioning
is refused otherwise). netbootd creates one GPT partition labelled `nb-data`
and an `ext4` (or `xfs`) filesystem labelled `nb-data`, mounted at
`/var/mnt/data`. `/var/lib/docker`, `/var/lib/containerd` and `/var/lib/apps`
are bind-mounted from it, and docker and containerd require those mounts.

On every install, a preflight in `install.sh` inspects the data disk
**before anything is written**:

| Data disk holds | Result |
|---|---|
| nothing (blank) | partitioned and formatted |
| exactly the netbootd layout (`nb-data` partition and filesystem of the profile's type) | **kept** as is |
| anything else | install **fails** with `reason=data_disk_foreign` and a summary in `found` (e.g. `xfs label=backup`); no disk is touched |

Other preflight reasons:
- `data_disk_missing`: the path does not exist on the host;
- `data_disk_same_as_install`;
- `data_disk_not_a_disk`: the path is a partition, not a whole disk;
- `data_disk_probe_failed`: `wipefs` or `lsblk` failed. The preflight fails
  closed: a disk it cannot inspect is never treated as blank.

To start over, set the machine's **wipe on next install** flag (it needs a
`data_disk`; the UI asks for confirmation). The next provisioning session
consumes it in the same transaction that opens the session. The flag belongs
to the disk it was armed for: changing or clearing `data_disk` disarms it,
unless the same update arms it again. The session shows
"data disk wiped" (`data_wipe_requested`), and `data_wipe_armed` /
`data_wipe_consumed` events record who armed it. That install wipes and
reformats the data disk, including a foreign one; later installs keep it again.
The installed host's Ignition config keeps that wipe, so do not force
Ignition to run again on it (for example via `/boot/flatcar/first_boot`);
reinstall through netbootd instead.

First-boot verification adds `data_disk_mounted` (the data filesystem is on
the configured disk, not the root disk) and `docker_on_data_disk`.

### Docker Compose and stacks

Compose is installed as the sysext-bakery `docker-compose` system extension,
so it survives OS updates. Mirror a version first: Boot Files, **Fetch
Compose** (or `boot_files.compose.versions` with `auto_fetch: true`). netbootd
reads `SHA256SUMS` from `boot_files.compose.base_url` (HTTPS only), checks the
image and pins its hash on first fetch. Uploads must declare the `sha256`;
with no pin yet, an upload creates it (`source=uploaded`). To trust a
different image for a version, delete the pin (refused while a profile uses
the version), then fetch or upload again.

A profile's `compose_version` must be mirrored. Hosts download the image from
`/boot/sysext/compose/<version>` during the first boot's Ignition stage, and
Ignition checks it against the pin. netbootd itself refuses to serve a stored
image whose bytes no longer match the pin. Verification adds
`compose_available`. To upgrade Compose, change the profile's version and
reinstall; systemd-sysupdate is not configured.

`compose_stacks` lists stack names (lowercase letters, digits, `-`, `_`).
Each gets `netbootd-compose@<stack>.service`, which runs `docker compose up -d`
in `/var/lib/apps/<stack>` at boot and `docker compose stop` at shutdown.
netbootd does not deliver stack content. Place `compose.yaml` in
`/var/lib/apps/<stack>/` on the host (it lives on the data disk, so it
survives reinstall). A stack without that file is skipped, not failed.

**Published container ports bypass `firewall_allow`.** Docker forwards them
through its own DNAT/forward rules, which the netbootd input firewall does not
filter. Publish only what you intend to expose, or bind ports to
`127.0.0.1`.

### Reserved paths

`butane_extra` cannot write or override anything netbootd renders for these
features, so a snippet that does is rejected:
- `/etc/flatcar/`, the sysupdate configs, and every sysext directory
  (`/etc/extensions/`, `/opt/extensions/`, `/var/lib/extensions/`,
  `/run/extensions/`, `/usr/local/lib/extensions/`);
- `/etc/fstab`, and links that lead into or above any reserved path;
- `/etc/docker/` and `/etc/containerd/`;
- `/var/mnt/data` and `/var/lib/{docker,containerd,apps}`;
- the docker, containerd, locksmithd, update-engine and systemd-sysext units, and mount units (`var-*`).


## Tuning event retention

Provisioning events, TFTP transfers, and foreign-offer records are TimescaleDB
hypertables with a retention policy (default **90 days**). Adjust
`events.retention_days` in the config; the value seeds the migration's
`add_retention_policy`. To change retention on a running database:

```sql
SELECT remove_retention_policy('provisioning_events');
SELECT add_retention_policy('provisioning_events', INTERVAL '30 days');
```

Repeat for `tftp_transfers` and `dhcp_offers_seen`.

## Stale sessions

A background sweeper marks provisioning sessions that have been `active` longer
than `netboot.stale_session_timeout` (default 60m) as `stale` and fails their
machines, capturing the last completed phase. Tune the timeout to your slowest
expected install.

## Script repository

Universe can store, version and publish bash scripts and deliver them to
installed hosts, verifying each against its SHA-256 before it runs and recording
every run. It is off by default; enable `boot_files.script_repo` (or pass
`SCRIPT_REPO=1` to the Proxmox installer). See [`docs/scripts.md`](scripts.md)
for storing/publishing, assigning to a host or group, and reading the audit.

## End-to-end netboot test (QEMU)

`make test-e2e` drives a real unattended install in a VM on a host-only bridge
(BIOS and UEFI/OVMF). It requires KVM and `qemu-system-x86_64` + `ovmf`. The
harness scripts live under `backend/tests/e2e/scripts/`. This is the only test
that exercises firmware PXE ROMs end-to-end; run it before releasing changes to
the DHCP/TFTP/boot-HTTP path.
