# Ubuntu Cloud Image installs

Universe can install the **Ubuntu 24.04 minimal cloud image** onto a virtual
machine by writing the pre-built disk image to the target disk, instead of
running the Ubuntu installer. This is the fastest of the three install types
and is for **virtual machines only** — the cloud image has no drivers for
physical servers. For day-2 operation of netbootd itself see
[`operations.md`](operations.md).

## Which install type to use

| | Ubuntu autoinstall | Ubuntu cloud image | Flatcar |
|---|---|---|---|
| **How** | Subiquity runs the installer from kernel+initrd | the pre-built raw image is written to disk, then cloud-init configures it on first boot | `flatcar-install` writes the channel image, Ignition configures it |
| **Targets** | physical and virtual | **virtual only** (no hardware drivers) | physical and virtual (amd64) |
| **Speed** | slowest (full installer) | fastest (image copy) | fast |
| **Partitioning** | flexible (LVM, custom layouts) | one partition that grows to fill the disk | fixed by Flatcar |
| **Config source** | autoinstall user-data | cloud-init **NoCloud seed** (not Ignition) | Ignition |
| **Packages** | from the archive at install time | on first boot (needs a reachable mirror) | containers / sysext |
| **Best for** | bare-metal, bespoke disk layouts | disposable VMs that need to be up quickly | container hosts |

The cloud-image flow boots the same Flatcar live system over iPXE, but Ignition
only provisions the **live installer** (the script that writes the image). The
*installed* system is configured entirely by the cloud-init seed that the
installer stages onto the new root — so changing an installed VM means changing
its profile and reinstalling, not editing Ignition.

## Proxmox VM settings

Create the VM with firmware and disk settings that match a cloud VM:

- **BIOS**: SeaBIOS (legacy) or OVMF (UEFI) both work; Universe builds the iPXE
  chain for either. For UEFI add an **EFI disk**.
- **Machine**: `q35` is recommended; `i440fx` also works.
- **System disk**: SCSI or VirtIO, at least a few GiB larger than the image so
  the partition has room to grow. The whole disk is erased on install.
- **Network**: VirtIO (`virtio-net`); note the MAC — Universe matches the
  machine by it.
- **QEMU Guest Agent**: enable it in the VM's *Options*, and turn on **Proxmox
  guest agent** in the profile, so Proxmox can show the VM's addresses and shut
  it down cleanly.
- **Second (data) disk** — optional, see below: add another SCSI/VirtIO disk.

To install netbootd itself on Proxmox, or to script a test VM, see
[`install-proxmox.md`](install-proxmox.md); its VM helper takes a
`CLOUD_IMAGE=1` option to build a cloud-image guest.

## The data disk

A profile can keep a **second disk for data** that survives reinstalls of the
system disk. On each machine you choose which disk is the data disk.

### Finding a stable path

Give the data disk (and, on multi-disk VMs, the system disk) a **stable
`/dev/disk/by-id/…` path**, never `/dev/sdb` — kernel names can reorder between
boots. On a Proxmox VM the id looks like:

```
/dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_drive-scsi1
```

List them on a booted machine with:

```
ls -l /dev/disk/by-id/
lsblk -o NAME,SIZE,SERIAL,WWN
```

Pick the entry that points at the data disk and use that whole path in the
machine's **data disk** field.

### Keep and wipe rules

The installer labels the data partition **`nb-data`** and mounts it by UUID
with `nofail,x-systemd.growfs`, so it grows to fill its disk and a missing disk
never blocks boot. On install it decides what to do with the data disk:

| Disk state | Default action |
|---|---|
| Blank / unpartitioned | partition, format ext4, mount |
| Already labelled `nb-data` | **kept** — mounted as-is, never reformatted |
| Formatted with something else (foreign) | **refused** — install stops with a reason, so data is never destroyed by accident |
| The same disk as the system disk | refused |
| Named but absent | refused |

To reuse a disk that holds foreign data, set the **one-time wipe** flag when you
provision the machine. The flag:

- is consumed **exactly once** — the next install does not wipe again;
- is recorded in the session with the operator who set it.

When the profile enables a data disk but the machine boots **without** one, the
mount point (e.g. `/data`) is created empty and made immutable (`chattr +i`) so
nothing writes to the root filesystem by mistake.

## First-boot packages and commands

A profile can list **extra packages** and **first-boot commands**:

- **Packages** install on first boot from the machine's package source, so the
  VM needs a **reachable mirror** (`archive.ubuntu.com` or a local one). A
  package that cannot be installed fails verification and is named in the
  session.
- **Commands** run once, **in order**, after the packages. The run **stops at
  the first command that fails**, and the session names its number.

## Failure reasons

The install ends in `verifying` and then `completed`, or in `failed` with a
reason. Common reasons shown on the session:

| Reason | Meaning |
|---|---|
| `data_disk_format_failed` | the data disk could not be partitioned/formatted |
| a refused data disk (foreign / same / absent) | see the keep/wipe table above |
| `ssh_listening`, `firewall_active`, `networkd_active` failed | the installed system did not come up as expected |
| `root_disk` mismatch | the system booted from a disk other than the install target |
| `packages` failed | one or more requested packages are not installed (`missing=…`) |
| `commands` failed | a first-boot command failed (`failed at N`) |

Verification runs once on the installed system and posts its checks back to
netbootd; a failed required check moves the session to `failed` with the detail
above (SC-007).
