# Research: Ubuntu Minimal Cloud Image Installation

Tests were run on 2026-12-20 with the real files: image `20261211`, Flatcar stable `4757.2.6` and the current noble package indexes.

**Not tested yet: booting the installed disk as a VM.** The development machine has no KVM and too little free memory. This is the first gate of the plan (R12).

## R1. Where the first-boot settings live

- **Decision**: the installer writes a NoCloud seed to `/var/lib/cloud/seed/nocloud/` (`meta-data`, `user-data`, `network-config`) on the root partition. Directory 0700, files 0600. It also writes `/etc/cloud/cloud.cfg.d/95-netbootd.cfg` with `datasource_list: [NoCloud, None]`.
- **Evidence**: without a seed, `ds-identify` finds nothing and cloud-init disables itself. With one, it chose NoCloud with no network and applied hostname, user, SSH key and static netplan.
- **Rejected**:
  - seed over HTTP: needs a network before the network settings arrive;
  - seed CD or CIDATA partition: an extra disk or partition that stays behind;
  - SMBIOS data: has to be set on each VM in Proxmox.

## R2. Getting the image and proving it is genuine

- **Decision**: download from `https://cloud-images.ubuntu.com/minimal/releases/noble/release-<version>/`. Check `SHA256SUMS.gpg` against an embedded key, then check the image against `SHA256SUMS`.
- **Key**: `D2EB44626FDDC30B513D5BB71A5D6C4C7DB87C81` (UEC Image Automatic Signing Key). The current file verifies against it. The fingerprint is pinned and the keyring can be overridden, as for Flatcar.
- **Version**: the directory date, `^[0-9]{8}(\.[0-9]+)?$`, for example `20261211` or `20250220.1`. "Newest" is the highest dated directory. A dated directory doesn't change, so a pin stays meaningful. 62 are published, back to April 2024.
- **Known limit**: the signed file doesn't contain the version. HTTPS protects the link between directory and content, and the hash is recorded on first fetch.

## R3. Turning qcow2 into something that can be written to a disk

- **Decision**: convert in Go with `github.com/lima-vm/go-qcow2reader` v0.8.0 and compress with zstd (`klauspost/compress`, already in the module graph). The result goes straight into the artifact store as one `.raw.zst`, with its SHA-256.
- **Evidence**: output is identical to the original according to `qemu-img compare`. The disk is 3.5 GiB, and 213 MB compressed with zstd level 3 (259 MB with gzip level 1, which took about six times longer). Conversion took 34 s on a busy 4-core machine.
- **Guards**: reject a qcow2 with a backing file, external data file or encryption, or a virtual size above 16 GiB. An image can otherwise point at other files on the server.
- **Rejected**:
  - calling `qemu-img`: not in the distroless image, and an extra package on the server;
  - the published squashfs or root tarball: no partition table or boot loader, so we would be building our own image.

## R4. The temporary installer system

- **Decision**: boot the mirrored Flatcar live system with a per-session Ignition config that holds our install script. The route is the existing `/boot/ignition/{token}`.
- **Evidence**: it contains `zstd dd sgdisk partprobe blockdev e2fsck mkfs.ext4 mount chroot tar curl sha256sum wipefs lsblk udevadm`. It has no `dpkg` or `growpart`, so packages are installed with the image's own `dpkg` (R6).
- **Version**: the newest complete **stable** set. When cloud images are enabled, Universe fetches stable even if no Flatcar channel is configured.
- **Rejected**: Ubuntu's installer as the live system (needs the ISO, NFS or 12 GB of memory) and a custom live image (one more system to build and patch).

## R5. Writing the disk

Image layout: GPT with root (1, last on the disk, so it can grow), BIOS boot (14), EFI (15) and `/boot` (16). It supports BIOS and UEFI.

1. Check both disks. Nothing has been written yet.
2. Stream: download → hash → zstd → `dd` with direct I/O. **Every block is written, zeros included.** Skipping zeros would leave old data in the file system on a reused disk.
3. Compare the hash. On a mismatch, fail without restarting.
4. `sgdisk -e` moves the backup partition table to the real end of the disk.
5. Mount partition 1 **by device path**, never by label: another disk could carry the same label.
6. Add packages (R6), settings (R1, R7, R9) and only then prepare the data disk (R8).
7. Unmount, sync, report, restart.

The root partition grows through cloud-init's `growpart` and `resizefs`. Both run at every boot (`PER_ALWAYS`), which also covers later enlargement.

## R6. Firewall and guest agent without internet

- **Finding**: the image has neither `nftables`, `iptables`, `ufw` nor `qemu-guest-agent`.
- **Decision**: Universe mirrors a fixed set of packages and the installer adds them with `chroot … dpkg -i`. A `policy-rc.d` file stops services from starting meanwhile and is removed afterwards.

| Purpose | Packages |
|---|---|
| Firewall | `nftables`, `libnftables1`, `libnftnl11`, `libjansson4` |
| Guest agent | `qemu-guest-agent` (from universe), `liburing2`, `libnuma1` |

- **Evidence**: all seven installed offline in the real root filesystem; `dpkg --audit` was clean and `nft` accepted a rule set. The image has 284 packages, so the result is 291 (SC-006: under 300).
- **Trust**: `InRelease` signed by `F6ECB3762474EDA9D21B7022871920D1991BC93C` → hash of `Packages.gz` → hash of each `.deb`. Indexes: `noble`, `noble-updates`, `noble-security`; `main` and `universe`; highest version wins.
- **Dependencies can change**: the fetcher compares each package's dependencies with the image's published manifest plus the set. If something is missing, the set is marked failed and the previous one stays in use.
- **Stored as** one tar per set, named after the hash of its contents.
- **Detail**: don't mount `/sys` in the chroot. The guest agent's install script triggers udev, which would otherwise act on the live system.

## R7. Hardening

- **Firewall**: the same rules as Flatcar, in `/etc/nftables.conf`, enabled at install. The unit runs `Before=network-pre.target`, so it is active before any network comes up.
- **SSH**: `/etc/ssh/sshd_config.d/10-netbootd.conf` with `PasswordAuthentication no`, `KbdInteractiveAuthentication no`, `PermitRootLogin no`. The image alone still allows root with a key. The first value wins, so `10-` beats cloud-init's `50-` and the image's `60-` file.
- **Updates**: `unattended-upgrades` is installed and on. `/etc/apt/apt.conf.d/52netbootd` sets `Automatic-Reboot "false"` explicitly.
- **Identity**: the image ships an empty `machine-id` and no SSH host keys, so each VM creates its own.
- **Login user**: `ubuntu` unless set. With a console password, `sudo` asks for it; without one, `sudo` needs none.

## R8. Data disk

- **Decision**: reuse the 003 rules and labels (`nb-data`) and the same preflight script. Formatting is done by the installer, because Ignition doesn't run on the installed system.
- **Shared scripts**: `diskid` and `preflight` move to a shared package **without changing a byte**, because Flatcar documents must stay identical (SC-005). The keep/format choice is a new, separate function.
- **Order**: the data disk is formatted only after the system disk was written and its hash matched. A failed download can therefore never erase data.
- **File system**: ext4 without `orphan_file` and `metadata_csum_seed`, so the newer tools in the live system don't enable features the installed ones handle differently.
- **Mount**: an fstab line by filesystem UUID with `nofail,x-systemd.growfs`. A small service grows the partition first. `cloud-config` and `cloud-final` are ordered after the mount (`Wants=` and `After=`, not `Requires=`), so packages and commands see the disk, but a missing disk does not stop cloud-init.
- **Missing disk**: the empty mount folder is made immutable (`chattr +i`) before the first mount, so nothing, not even root, writes into it by accident.

## R9. Network

- **Decision**: a netplan v2 `network-config` that matches by MAC. The installer finds the production card with the Flatcar rule (first physical card other than the boot card, else the boot card) and fills in a placeholder.
- The boot card isn't mentioned in the file, so it stays unconfigured. Without a production network, the boot card uses DHCP.

## R10. First-boot verification

- **Decision**: a one-shot service `After=cloud-final.service`, wanted by `cloud-init.target`, that reports to the existing `/boot/verify/{token}`.
- **Commands**: cloud-init's `runcmd` doesn't stop or name a failing command. One generated script runs them in order, stops at the first failure and records its number and exit code.
- **cloud-init result**: `cloud-init status --format json`, read with the image's `python3` (no `jq`). Errors fail the check; warnings are only reported.
- **SSH**: `sshd -T` must show passwords and root login off.

## R11. Data model choice

- **Decision**: a new `os_family` value `ubuntu_cloud`, with release `noble`.
- **Rejected**: an "install method" field on Ubuntu profiles. Nearly every validation, screen and boot path already branches on the OS family, and existing Ubuntu code would have needed new exceptions.

## R12. Open risk: the real boot

A container can't prove the boot loader, kernel, growth, firewall timing or guest agent. Before the installer is written, one disk built by hand following R5 to R9 is booted in a Proxmox test VM, with BIOS and with UEFI. If it fails, the design is revised first. Steps: [quickstart.md](./quickstart.md), section 1.

**Result (T002, 2026-12-20, Proxmox VE 9.1, image 20261211).** Booted on both
BIOS and UEFI. The boot loader, kernel, guest agent, cloud-init seed, hardening
(firewall up before the network), SSH keys-only policy, own identity, data-disk
mount, the once-only first-boot command and the <300-package goal all held on
real VMs — R5 to R10 stand. Full results in
[validation-report.md](./validation-report.md). Two revisions the run calls for,
neither in the disk layout or growth mechanism (root grows and `resize2fs` fills
it correctly — verified ~11 GB ext4 on a 12 GB disk):

1. `boot-test.sh` growth thresholds are ~1 GB too strict. Root starts after
   ~1.05 GB of leading partitions (`/boot` alone is 914 MiB), so the grown root is
   `disk − ~1.05 GB`, one GB under `SYSTEM_GB − 1`. Fix the thresholds and
   relocate the GPT backup before the post-resize reboot (a live `qm disk resize`
   makes `growpart` report `NOCHANGE` for one boot).
2. `systemd-networkd-wait-online.service` can fail after a reboot on a single-NIC
   network. The **installer** (US1 harden/network, R9) must keep it from being a
   failing unit — mask it or set `RequiredForOnline=no` — and `verify.sh` must
   treat a not-yet-online link as non-fatal, before the US2 "no failed services"
   checks depend on it.
