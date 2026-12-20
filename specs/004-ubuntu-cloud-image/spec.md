# Feature Specification: Ubuntu Minimal Cloud Image Installation

**Feature Branch**: `004-ubuntu-cloud-image`

**Created**: 2026-12-20

**Status**: Draft, waiting for operator review

**Input**: User description: "Install the Ubuntu minimal cloud image through Universe as a third install type, next to the Ubuntu installer and Flatcar, for amd64 virtual machines under Proxmox. Universe mirrors and verifies the image, writes it to the VM's disk from a temporary network-booted system, and puts the first-boot settings on the disk so they load without a network. A VM can have a second disk for data that survives a reinstall. The installed system reports back for verification. Existing Ubuntu and Flatcar profiles keep working unchanged."

## Overview

Ubuntu publishes a minimal "cloud image": a finished, small system on a ready-made disk. It has 284 packages, so there is less to patch and attack than on a normal server install. Universe can't install it today because the image has no installer, and it configures nothing unless it finds its settings on first boot.

With this feature, Universe writes the image to the VM's disk and places the machine's settings next to it. The VM then configures itself on first boot, without needing a network to find those settings.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Install a minimal Ubuntu VM unattended (Priority: P1)

An operator creates an empty VM in Proxmox and registers it in Universe with its production address. They assign a cloud image profile and start provisioning. The VM network-boots, the image is written to its disk, and it reboots into Ubuntu. It comes up on its production address with the right hostname, reachable over SSH with the profile's key.

**Why this priority**: This is the feature. Nothing else has value without it.

**Independent Test**: Create a cloud image profile, assign it to a blank VM, provision it, then log in over SSH on the production address and confirm that the session shows as completed.

**Acceptance Scenarios**:

1. **Given** a blank VM with a cloud image profile and an active session, **When** it network-boots, **Then** it installs, reboots and reaches "installed" with no console interaction.
2. **Given** a machine with a static production network, **When** the installed system first boots, **Then** that address, gateway and DNS are set on the correct network card, even if the network could not be used to fetch settings.
3. **Given** a machine without a production network, **When** it is installed, **Then** it uses DHCP on the card it booted from, and the preview says so.
4. **Given** an install disk larger than the image, **When** the system first boots, **Then** the main partition fills the disk.
5. **Given** a VM with no internet access, **When** it is provisioned with a profile that lists no extra packages, **Then** the install and all first-boot checks succeed.
6. **Given** a machine that is already installed, **When** it is provisioned again, **Then** it ends up as a fresh system matching its current definition, with nothing left from the old one on the install disk.

---

### User Story 2 - Only mark a VM ready when it is proven to work (Priority: P1)

The operator trusts the "installed" state. Writing the disk isn't enough: the new system must start, configure itself and report that it matches its definition. If something goes wrong, the session shows which step or check failed.

**Why this priority**: An image can be written correctly and still start without a network, a user or a firewall. The project's rules require this check for every new install type.

**Independent Test**: Provision one VM normally and one with a deliberately wrong gateway. The first is marked installed. The second is marked failed, with a reason.

**Acceptance Scenarios**:

1. **Given** the image was written, **When** the installer reports success, **Then** the session moves to "verifying", not "completed".
2. **Given** a correctly started system, **When** every check passes and Universe can reach its SSH port, **Then** the session is completed and the machine is marked installed.
3. **Given** one check fails, **When** the system reports, **Then** the session fails and shows the result of every check.
4. **Given** no report arrives within the verification time limit, **Then** the session fails with a timeout reason.
5. **Given** writing the image fails, **Then** the session fails with the end of the install log, and the VM stays up in the temporary system for inspection.

---

### User Story 3 - Define and preview a cloud image profile (Priority: P1)

An operator chooses "Ubuntu cloud image" when creating a profile. They see only the settings that apply, and can preview exactly what a machine would receive.

**Why this priority**: Story 1 needs a profile. Existing profiles must not be affected.

**Independent Test**: In the web UI, create a cloud image profile, trigger validation errors with wrong input, and preview it for a machine. Confirm that existing Ubuntu and Flatcar previews are unchanged.

**Acceptance Scenarios**:

1. **Given** a new profile, **When** the operator selects the cloud image type, **Then** disk layout, keyboard, Flatcar and other settings that don't apply are not offered.
2. **Given** a request containing a setting that doesn't apply, **When** it is submitted, **Then** it is rejected with an error naming that setting.
3. **Given** a profile without an SSH key, **When** it is saved, **Then** it is rejected.
4. **Given** a valid profile, **When** it is previewed for a machine, **Then** the complete first-boot settings are shown, with password hashes and tokens hidden.
5. **Given** an existing profile of another type, **When** the operator tries to change its type, **Then** it is refused, as it is today between Ubuntu and Flatcar.

---

### User Story 4 - Keep a verified local copy of the image (Priority: P2)

Universe downloads the image, proves it is genuine and prepares it for installation. The operator sees each stored version on the Boot Files page and can fetch a newer one.

**Why this priority**: Installs need the image, but one verified copy is enough for Story 1.

**Independent Test**: Trigger a fetch and confirm that the image appears as ready with its version. Repeat with a modified file and confirm that it is rejected.

**Acceptance Scenarios**:

1. **Given** the cloud image is enabled and not stored, **When** Universe starts or the operator triggers a fetch, **Then** the image is downloaded, verified, prepared and listed with its version.
2. **Given** a file that fails verification, **Then** it is discarded and never offered for installs, and the operator sees why.
3. **Given** Ubuntu publishes a newer image, **When** it has been fetched, **Then** new installs use it, unless the profile is pinned to a version. Installs in progress finish with the version they started with.
4. **Given** a stored version that a profile is pinned to, or that an active session uses, **When** the operator tries to delete it, **Then** it is refused.
5. **Given** no image is ready, **When** a VM boots for a cloud image profile, **Then** it stops with a clear "missing boot files" message and event.

---

### User Story 5 - Keep data on a second disk (Priority: P2)

An operator gives a VM a second virtual disk for its data. It is mounted at the folder chosen in the profile, `/data` by default. When the VM is reinstalled, the system disk is replaced and the data disk is kept. It is erased only if the operator explicitly asks for that.

**Why this priority**: Losing data on a reinstall is the most damaging mistake possible here. The rules are the ones operators already know from Flatcar. It comes after Stories 1 to 3 because it needs a working install.

**Independent Test**: Install a VM with a blank second disk and write a file to it. Reinstall: the file is still there. Request a wipe and reinstall: the file is gone. Reinstall once more without a new request: the disk is kept.

**Acceptance Scenarios**:

1. **Given** a profile with the data disk enabled and a blank second disk, **When** the VM is provisioned, **Then** the disk is formatted and mounted at the profile's folder, also after later restarts.
2. **Given** a data disk that Universe prepared earlier, **When** the VM is provisioned again, **Then** its files are unchanged and available again.
3. **Given** the "wipe data disk on next install" flag is set, **When** the VM is provisioned, **Then** the data disk is erased and formatted, and the flag is cleared so that it applies only once.
4. **Given** a disk with any other content, **When** the VM is provisioned without the wipe flag, **Then** the install fails before any disk is changed, and says what was found.
5. **Given** the data disk is missing or is the same disk as the install disk, **Then** the install fails before any disk is changed, with a clear reason.
6. **Given** a profile without the data disk option, **When** a VM with a second disk is provisioned, **Then** that disk is not touched.

---

### User Story 6 - Add packages and first-boot commands (Priority: P3)

An operator lists extra packages and commands in the profile so that a VM is ready for its job without another tool.

**Why this priority**: Useful, but a plain VM that can be managed over SSH already has value.

**Independent Test**: Provision a VM with one extra package and one command that creates a file, and confirm both on the installed system.

**Acceptance Scenarios**:

1. **Given** a profile with extra packages and commands, **When** the VM first boots with access to a package source, **Then** the packages are installed, then the commands run in order, before verification is reported.
2. **Given** a package can't be installed or a command fails, **Then** the session fails and names it.

---

### Edge Cases

- **Install disk missing or smaller than the image**: the install fails before anything is written, with a clear reason.
- **Several disks in the VM**: the profile must name the install disk by a stable path, or the install is refused before anything is written. Only the install disk and, if enabled, the data disk are ever written. Any other disk is not touched. Verification confirms that the system runs from it.
- **Two network cards**: the production address goes on the first card that isn't the boot card, as for the other install types. The boot card is left unconfigured.
- **Power loss while writing**: the disk is incomplete and the session times out as failed. Provisioning again starts from scratch.
- **Too little memory for the temporary system**: the documented minimum applies. The session ends through the normal timeout.
- **Universe can't be reached from the production network**: verification times out and the session fails, as for Flatcar. A separate verification address can be configured.
- **Power loss while a new data disk is being formatted**: the next install may find a half-prepared disk. It is treated as other content and refused until the operator requests a wipe.
- **A wipe was requested but the install fails**: the flag is already cleared, so the operator must request it again. Erasing always needs a fresh request.
- **The data disk is missing at a later restart**: the VM still starts and can be reached over SSH. The data folder can't be written to, so programs don't silently fill the system disk.
- **The machine ran Flatcar before and has a Flatcar data disk**: it is kept if its filesystem type is supported (FR-029). Otherwise the install is refused, as for other content.
- **Template or clone made from an installed VM**: not supported as a way to create more machines. Each VM is provisioned through Universe.
- **The installed VM reboots later**: first-boot settings are not applied again, and the operator's later changes are kept.
- **No Flatcar profiles are in use**: cloud image installs still work. Universe obtains the temporary system's files itself.

## Requirements *(mandatory)*

### Functional Requirements

**Profiles**

- **FR-001**: Profiles MUST offer a third install type, the Ubuntu minimal cloud image, next to the Ubuntu installer and Flatcar. The type can't be changed after creation.
- **FR-002**: Existing Ubuntu and Flatcar profiles, previews and installs MUST behave exactly as before.
- **FR-003**: A cloud image profile MUST support: Ubuntu release (24.04 only), optional pinned image version, install disk, login user, SSH keys (at least one), optional console password, default DNS, time zone, extra packages, first-boot commands, extra allowed inbound ports, and the data disk option with its folder.
- **FR-004**: Settings that don't apply to the type MUST be rejected with an error naming each one, and MUST NOT be shown in the profile editor.
- **FR-005**: Preview MUST show the complete first-boot settings for a chosen machine, with password hashes and tokens hidden, and MUST warn about missing DNS, a fallback to DHCP, or a data disk that is enabled in the profile but not set on the machine, or the reverse.

**Image**

- **FR-006**: Universe MUST download the image from Ubuntu and verify both its publisher signature and its checksum before use. Unverified files MUST NOT be stored as ready or served. Manually uploaded images MUST pass the same checks.
- **FR-007**: Universe MUST prepare a verified image for installation itself, without the operator installing or running extra tools.
- **FR-008**: The prepared copy MUST have its own recorded checksum, and the installer MUST check what it receives against it. A mismatch MUST fail the install.
- **FR-009**: Each stored image MUST be listed with release, version, size, state (downloading, verifying, preparing, ready, failed) and failure reason. An operator MUST be able to trigger a fetch.
- **FR-010**: A session MUST use one image version from start to end. Without a pin, that is the newest one that is ready when the machine boots.
- **FR-011**: Images and temporary-system files that are in use MUST be protected from deletion.

**Installation**

- **FR-012**: The install MUST run without interaction from a temporary network-booted system, and all files it needs MUST come from Universe.
- **FR-013**: Before writing, the installer MUST confirm that the install disk exists and is large enough. If the VM has more than one disk, the install disk MUST be given by a stable path, because names like `/dev/sda` can point to a different disk after a restart; otherwise the install MUST be refused. It MUST write only to that disk and, under FR-027 to FR-033, the data disk.
- **FR-014**: First-boot settings MUST be stored on the installed disk, readable only by the administrator, so that they apply without any network. They MUST be validated before being served; an incomplete document is never served.
- **FR-015**: The installed system MUST have the machine's hostname, login user, SSH keys and network settings, and its own unique SSH host keys and system identity.
- **FR-016**: The main partition MUST grow to fill the install disk on first boot, and again at a later boot if the virtual disk is enlarged.
- **FR-017**: The installer MUST report success or failure, with the end of its log on failure. It restarts the VM only on success.

**Data disk**

- **FR-027**: Cloud image profiles MUST offer a data disk option, off by default, with a folder to mount it at (default `/data`). Folders that the system itself uses MUST be rejected.
- **FR-028**: The machine's existing data disk setting and "wipe on next install" flag MUST apply, with the same rules as for Flatcar: a stable device path, different from the install disk. Provisioning MUST be refused if the profile enables the data disk and the machine has none set.
- **FR-029**: The data disk MUST use the ext4 filesystem.
- **FR-030**: Before changing any disk, the installer MUST confirm that the data disk exists, is a different disk from the install disk, and is either blank or was prepared by Universe. If this can't be determined, or the disk holds anything else, the install MUST fail and report what was found, unless a wipe was requested.
- **FR-031**: A data disk prepared by Universe MUST be kept with its files unchanged. A blank one MUST be formatted. The wipe flag MUST be cleared when provisioning starts, and setting and using it MUST be recorded with the operator's name.
- **FR-032**: The data disk MUST be mounted before extra packages are installed and first-boot commands run, and again at every start. If it is missing later, the VM MUST still start, and the data folder MUST NOT be writable.
- **FR-033**: If the virtual data disk is enlarged, its filesystem MUST grow at the next start without losing data.

**Security**

- **FR-018**: SSH MUST accept keys only, and root login MUST be refused. An optional password works only on the console.
- **FR-019**: A firewall MUST be active before the system accepts network connections on first boot. It allows only established connections, ICMP, SSH and the profile's extra ports. The image doesn't include a firewall, so Universe MUST supply it from verified files, without the VM needing internet access.
- **FR-020**: The per-session install token and the single-use verification token MUST expire or be invalidated after use, as for Flatcar. The verification token MUST be removed from the installed system after reporting.
- **FR-021**: Ubuntu's automatic security updates MUST stay on. The system MUST NOT restart by itself to finish an update.

**Verification**

- **FR-022**: On first boot, the system MUST check and report that:
  - first-boot configuration finished without errors;
  - SSH is listening and refuses passwords;
  - the firewall is active;
  - the system runs from the install disk, and the main partition fills it;
  - the hostname, production address and default route match;
  - the data disk is mounted at its folder and isn't the install disk, if enabled;
  - requested packages and commands succeeded.
- **FR-023**: The machine is marked installed only when all checks pass and Universe reaches its SSH port. A failed check or a missing report MUST fail the session.
- **FR-024**: Every step (boot, files served, settings served, install report, verification) MUST be recorded with machine, session, time and result.

**Proxmox**

- **FR-025**: The profile MUST have a "Proxmox guest agent" option, on by default, so that Proxmox can show the VM's addresses and shut it down cleanly. The agent is supplied the same way as the firewall.
- **FR-026**: The documentation MUST give the VM settings to use in Proxmox (memory, disk and network card type, boot order, and how to find the data disk's stable path) and compare the three install types.

### Key Entities

- **Profile** (extended): a third install type with the settings in FR-003, FR-025 and FR-027.
- **Cloud image** (new kind of boot file): Ubuntu release, version, verification result, state, and the prepared copy with its checksum.
- **Support packages** (new kind of boot file): the verified firewall and guest agent files added during installation.
- **Machine** (unchanged): supplies the hostname, network card addresses, production network, data disk path and the one-time wipe flag. The last two exist today for Flatcar.
- **Provisioning session** (reused): same states as Flatcar, including "verifying", plus the image version used and whether a wipe was requested.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: An operator gets from "assign profile" to a working SSH login in under 10 minutes on a local network, without using the console.
- **SC-002**: Ten installs in a row of the same machine definition all succeed and give the same result.
- **SC-003**: Installs without extra packages succeed with no internet access.
- **SC-004**: 100% of modified or unsigned images are rejected and never reach a VM.
- **SC-005**: All existing Ubuntu and Flatcar profiles produce identical install documents before and after the upgrade.
- **SC-006**: A new VM, with the firewall and guest agent included and no extra packages, has fewer than 300 packages.
- **SC-007**: For each failure listed under Edge Cases where the install can report, the operator can name the cause from the web UI alone.
- **SC-008**: A port scan of a new VM finds only SSH and the profile's extra ports open.
- **SC-009**: In ten reinstalls in a row without a wipe request, every file on the data disk stays identical.
- **SC-010**: No disk is ever erased unless it is the install disk, or a data disk that was blank or had a wipe requested.

## Assumptions

- VMs are amd64, run under Proxmox and network-boot as the existing install types do. BIOS and UEFI are supported; Secure Boot isn't.
- A VM needs about 3 GB of memory during installation, as for Flatcar. It can be reduced afterwards.
- The temporary system is the Flatcar live system that Universe already mirrors. It only runs during installation; nothing of it stays on the VM.
- Extra packages and later security updates need a package source reachable from the VM's production network. The base install doesn't.
- The project's rules ask for the distribution's own unattended method instead of "post-hoc imaging hacks". This image is published by Ubuntu to be deployed this way and configured by its built-in first-boot system, so it is treated as distro-native. The plan must justify this explicitly.
- Findings so far: the real image was tested in a container, where it found its settings on disk without a network and applied the hostname, user, SSH key and network settings. It has not been booted as a VM yet, so the plan starts with that test.

### Out of scope

- Physical servers: the image lacks drivers for some hardware.
- LVM, custom partitions, more than one data disk, and filesystems other than ext4 on the data disk.
- Backups of the data disk. Keeping it during a reinstall doesn't replace a backup.
- Ubuntu releases other than 24.04, the standard (non-minimal) cloud image, and arm64.
- Creating the VM in Proxmox. The operator does that.
- Changes to how existing Ubuntu installer profiles work, including their lack of first-boot verification.
