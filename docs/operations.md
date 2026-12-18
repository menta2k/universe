# Operations Guide

Day-2 operation of the Netboot Manager.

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

## End-to-end netboot test (QEMU)

`make test-e2e` drives a real unattended install in a VM on a host-only bridge
(BIOS and UEFI/OVMF). It requires KVM and `qemu-system-x86_64` + `ovmf`. The
harness scripts live under `backend/tests/e2e/scripts/`. This is the only test
that exercises firmware PXE ROMs end-to-end; run it before releasing changes to
the DHCP/TFTP/boot-HTTP path.
