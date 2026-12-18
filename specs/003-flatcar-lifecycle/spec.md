# Feature Specification: Flatcar Day-2 Lifecycle (Updates, Data Disk, Compose)

**Feature Branch**: `003-flatcar-lifecycle`

**Created**: 2026-12-18

**Status**: Draft

**Input**: User description: "Day-2 lifecycle for Flatcar Container Linux machines installed by the netboot manager (builds on 002-flatcar, amd64 only): OS self-updates from an internal update server fed by netbootd's verified mirror, reboots only inside maintenance windows (per profile, optionally staggered per machine), a second data disk holding container data and apps that survives OS updates and reinstalls (one-shot wipe flag, foreign filesystems fail rather than wipe), Docker Compose installed as a version-pinned system extension that survives OS updates, compose stacks started at boot, new first-boot checks, UI and tests. Kubernetes reboot coordination is out of scope."

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Container data on a second disk that survives reinstall (Priority: P1)

An operator runs container workloads on Flatcar machines. They want images, containers, volumes and application files on a dedicated data disk, not the OS disk. Then a reinstall of the OS (to recover a machine or change its profile) never loses application data. The operator enables a data disk on the profile and sets each machine's data disk. After installation, everything container-related lives on that disk. A later reinstall reattaches the existing data untouched. If the operator really wants a clean disk, they set a one-time "wipe on next install" flag on the machine.

**Why this priority**: Losing application data on a reinstall is the most damaging failure in this area. Everything else (updates, compose) assumes the data lives somewhere safe. It also delivers value alone: a machine with a protected data disk is useful even with no compose and default updates.

**Independent Test**: Install a two-disk machine with a data-disk profile and write a marker file and a container image to the data disk. Reinstall the machine. The marker and image are still there, and the OS disk is fresh. Then reinstall with the wipe flag set. The data disk is empty and the flag is cleared.

**Acceptance Scenarios**:

1. **Given** a profile with the data disk enabled and a machine with a data disk set to a blank disk, **When** the machine is provisioned, **Then** the data disk is formatted and labelled, container data and the apps directory live on it, and the session completes only after first-boot verification confirms the correct disk is mounted.
2. **Given** a machine whose data disk already holds a netbootd data filesystem, **When** it is reprovisioned without the wipe flag, **Then** the existing data is preserved byte for byte, and the OS disk is reinstalled.
3. **Given** the wipe flag is set on a machine, **When** it is provisioned, **Then** the data disk is reformatted. The flag is cleared as soon as the provisioning starts, so it applies once. The session records that a wipe was requested.
4. **Given** a data disk that holds any other filesystem or partition table (not a netbootd data filesystem), **When** the machine is provisioned without the wipe flag, **Then** the install fails before either disk is modified. The session shows a clear reason naming the disk and what was found on it.
5. **Given** a machine's data disk path is missing on the hardware, or resolves to the same device as the install disk, **When** it is provisioned, **Then** the install fails before any disk is modified, with a clear reason.
6. **Given** a profile without the data disk enabled, **When** a machine is provisioned, **Then** it installs exactly as in 002, and any data disk set on the machine is ignored with a warning in the preview.

---

### User Story 2 - OS updates from an internal server, rebooting only in a maintenance window (Priority: P2)

Installed machines must keep receiving Flatcar updates without internet access, and they must never reboot outside an agreed window. The operator sets on the profile:

- the update source: the internal update server (the default), the public server, or no updates;
- the reboot policy: reboot automatically, or never reboot on its own;
- the maintenance window: a weekday and time plus a length.

To avoid rebooting a whole fleet at once, the operator can give individual machines a different window start. netbootd also mirrors and verifies the OS update payloads for the releases it already mirrors, so the internal update server can serve them offline.

**Why this priority**: Unpatched hosts are a security risk, and uncontrolled reboots are an availability risk. The default 002 behaviour has neither control. But this story assumes data is safe across reboots, which Story 1 provides.

**Independent Test**: Install a machine with the internal update source and a window that opens in a few minutes. Make a newer release available on the internal server. The machine downloads it, waits, reboots only inside the window, and comes back on the new version. A machine with "no updates" never downloads one.

**Acceptance Scenarios**:

1. **Given** a profile with the internal update source and a window "Thu 04:00, 2h", **When** a machine is installed, **Then** the host's update configuration names the internal server and the profile's channel, and the window is applied. First-boot verification confirms the configuration matches what was rendered.
2. **Given** an update has been downloaded on a host, **When** the current time is outside its window, **Then** the host does not reboot until the window opens.
3. **Given** a machine with its own window start set, **When** it is installed, **Then** its window start overrides the profile's. The window length still comes from the profile.
4. **Given** the reboot policy "never reboot automatically", **When** an update is downloaded, **Then** the host stays up until an operator reboots it.
5. **Given** the update source "disabled", **When** the host runs, **Then** it never downloads updates. The currently running version is still marked healthy.
6. **Given** netbootd mirrors a Flatcar release, **When** the matching update payload is fetched or uploaded, **Then** it is stored only if it matches the checksum Flatcar publishes for it. That checksum is fetched over a verified secure connection and pinned on first fetch. A payload that doesn't match is rejected and never offered to the update server. Hosts also check the payload's own signature before applying it.
7. **Given** the operator picks the public update source, **When** they save the profile, **Then** it is accepted with a visible note that hosts will need internet access.

---

### User Story 3 - Docker Compose and app stacks that survive OS updates (Priority: P3)

The operator deploys applications as Docker Compose stacks. Compose must be present on every host, at a version the operator chooses, and must still work after every OS update. The operator picks a Compose version on the profile from the versions netbootd has mirrored, and lists the names of the stacks the host should run. After install, the operator copies each stack's files into the apps directory. From then on, each stack starts automatically at boot, including after a maintenance-window reboot.

**Why this priority**: It turns installed hosts into app hosts with no manual setup. It builds on Stories 1 and 2 (data placement, reboots), but works without them: without a data disk, the apps directory sits on the OS disk.

**Independent Test**: Install a machine with a Compose version and the stack "web". Copy a compose file into the "web" directory and reboot. The stack is running and `docker compose` reports the chosen version. Then let the host apply an OS update. Compose is still present at the same version and the stack is running again after the reboot.

**Acceptance Scenarios**:

1. **Given** a profile with a Compose version that netbootd has mirrored, **When** a machine is installed, **Then** Compose at that exact version is available on the host, and first-boot verification confirms it.
2. **Given** a host with Compose installed, **When** the OS is updated and rebooted, **Then** Compose is still available at the same version, with no operator action.
3. **Given** a profile listing the stacks "web" and "db", **When** the host boots and the stack files are present, **Then** each stack is started. **When** the host shuts down, **Then** the stacks are stopped but their containers are not removed.
4. **Given** a listed stack whose files have not been placed yet, **When** the host boots, **Then** that stack is skipped without failing the boot or the other stacks.
5. **Given** the operator changes the profile's Compose version, **When** the machine is next reinstalled, **Then** it gets the new version. Compose never updates itself on the host.
6. **Given** a Compose version that is not mirrored, **When** the operator saves the profile, **Then** the save is rejected with a field error listing the available versions.
7. **Given** a Compose image whose contents do not match the hash netbootd pinned when it was first mirrored, **When** it is fetched, uploaded or installed, **Then** it is rejected.

---

### Edge Cases

- **The data disk is replaced** with a blank disk at the same path. It is treated as blank and formatted. A new disk at a new path needs the machine's data disk path updated first; until then, the install fails with "data disk not found".
- **The wipe flag is set but the install fails before the first boot.** The flag was already cleared, so the operator has to set it again. Destructive actions always need a fresh, explicit request.
- **The window length crosses midnight or the end of the week**, e.g. "Sun 23:00" for 3h. It is valid and spans into the next day.
- **A window start is set with no length, or a length with no start.** This is a validation error. Leaving both empty means no window: reboots happen whenever an update is ready, unless the policy is "never".
- **A stack name contains a path or special characters.** It is rejected at save time; names are restricted to a safe character set.
- **A profile's channel and the internal server disagree** (e.g. the server has no payloads for that channel). The host keeps running its version. The boot-files page shows which channels have mirrored update payloads.
- **Docker-published container ports**: traffic to published ports is not filtered by the profile's `firewall_allow` list, because it takes Docker's forwarding path. The profile editor and documentation say so.
- **An operator-supplied `butane_extra` snippet** tries to change update settings, extension images, the Docker service, the data mounts or the compose units. It is rejected at save time, like the other reserved paths from 002.
- **An Ubuntu profile is given any of the new fields.** Rejected as "not supported for ubuntu".

## Requirements *(mandatory)*

### Functional Requirements

**Data disk**
- **FR-001**: Flatcar profiles MUST offer a "data disk" option, off by default, and a filesystem type: ext4 (default) or xfs.
- **FR-002**: Machines MUST have an optional data disk path. It MUST be a stable by-id device path and MUST differ from the profile's install disk. Provisioning a machine with a data-disk profile but no data disk path MUST be rejected with a clear message.
- **FR-003**: When the data disk is enabled, the installed host MUST keep all container images, containers, volumes and container-runtime state, and an apps directory, on the data disk. The container runtime MUST NOT start unless the data disk is mounted.
- **FR-004**: Before modifying any disk, the installer MUST check the data disk:
  - it exists;
  - it is a different physical device from the install disk;
  - it is either blank or holds a netbootd data filesystem.
  Any other content MUST fail the install with a reason naming the disk and what was found, unless a wipe was requested.
- **FR-005**: An existing netbootd data filesystem MUST be reused unchanged on reinstall. A blank disk MUST be formatted and labelled.
- **FR-006**: Machines MUST have a "wipe data disk on next install" flag. It is captured into the provisioning session and cleared from the machine when provisioning starts. Setting it and starting a provisioning with it MUST each be recorded as an event naming the operator.

**Updates and maintenance**
- **FR-007**: Flatcar profiles MUST offer an update source: internal (default; the configured internal update server URL), public, or disabled. They MUST also offer an update group, which defaults to the profile's channel.
- **FR-008**: Flatcar profiles MUST offer a reboot policy, "reboot automatically" (default) or "never reboot automatically", plus an optional maintenance window: weekday-or-daily start time and length, 30 minutes to 7 days.
- **FR-009**: Machines MUST have an optional maintenance window start that overrides the profile's for that machine only.
- **FR-010**: netbootd MUST fetch or accept uploads of the OS update payload for each mirrored Flatcar release. It MUST verify each payload against Flatcar's published SHA-256, fetched over verified HTTPS, and pin that hash for the version (upstream publishes no detached signature for update payloads; research R5). Uploads MUST state the expected hash. A later fetch or upload that differs from the pin MUST be rejected. Verified payloads MUST be made available to the internal update server, together with the size and hash values the server needs to register them.
- **FR-011**: The internal update server URL MUST be part of netbootd's configuration. A profile with the internal source while none is configured MUST be rejected.

**Compose and stacks**
- **FR-012**: netbootd MUST mirror Docker Compose system-extension images by version. The first time a version is fetched or uploaded, it MUST verify the image against the published checksum and pin the image's hash. Later fetches or uploads that don't match the pinned hash MUST be rejected.
- **FR-013**: Flatcar profiles MUST offer a Compose version (empty means none), restricted to mirrored versions. The host MUST receive that image only through hash-verified delivery. It MUST remain usable across OS updates, and MUST NOT update itself.
- **FR-014**: Flatcar profiles MUST offer a list of stack names: lowercase letters, digits, `-` and `_`, 1–63 characters, starting with a letter or digit, unique, at most 32. Each listed stack MUST start at boot from its directory under the apps directory when its compose file is present. It MUST be skipped without error when the file is absent, and stopped without removing containers at shutdown. A non-empty stack list requires a Compose version.

**Verification, safety, interfaces**
- **FR-015**: First-boot verification MUST add these checks:
  - **data disk mounted**: the expected device is mounted, and it is not the OS disk. Only when the data disk is enabled.
  - **container data on the data disk**: only when the data disk is enabled.
  - **Compose available at the expected version**: only when a version is set.
  - **update configuration matches what was rendered**: always.
  A failed check MUST fail the session with a detail naming it.
- **FR-016**: Operator `butane_extra` snippets MUST be rejected if they touch:
  - update configuration;
  - extension images;
  - the container-runtime service or its configuration;
  - the data-disk mounts;
  - the compose units.
- **FR-017**: The new profile fields MUST be rejected on Ubuntu profiles ("not supported for ubuntu"). Existing Flatcar profiles MUST keep their 002 behaviour, except for the update-configuration defaults in FR-007 and FR-008.
- **FR-018**: The profile preview MUST show the new settings in the rendered configuration, with credentials still redacted. It MUST also warn when:
  - a data disk is enabled but the sample machine has none;
  - the update source is public;
  - a listed stack has no Compose version.
- **FR-019**: The web UI MUST provide:
  - in the profile editor, "Updates & maintenance", "Data disk" and "Compose" sections;
  - in the machine dialog, data disk path, window start override and the wipe flag, with a confirmation for the wipe flag;
  - on the boot-files page, mirrored update payloads and Compose images, with verification status.
- **FR-020**: The documentation MUST cover:
  - running the internal update server;
  - the data-disk keep/wipe rules;
  - that published container ports bypass `firewall_allow`;
  - how to place stack files.

### Key Entities *(include if feature involves data)*

- **Profile (Flatcar, extended)**:
  - update source and group, reboot policy, maintenance window (start, length);
  - data disk enabled, data filesystem type;
  - Compose version, stack names.
- **Machine (extended)**: data disk path, maintenance window start override, wipe-on-next-install flag.
- **Provisioning session (extended)**: whether a data-disk wipe was requested for this session.
- **Update payload (new artifact kind)**: Flatcar release version and channel, signature verification status.
- **Compose image (new artifact kind)**: Compose version, pinned hash, where it came from (fetched or uploaded).
- **Events**: wipe flag set and consumed, update payload and Compose image verified or rejected, each with who triggered it.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: 100% of reinstalls without the wipe flag preserve all data-disk contents, checked by hashing the contents before and after.
- **SC-002**: 0 data-disk wipes happen without an explicit wipe flag for that specific provisioning.
- **SC-003**: Every update reboot of a host happens inside that host's maintenance window. This is verified for each host in automated tests, and on a 3-host fleet over 2 update cycles in manual validation.
- **SC-004**: With no internet access, an operator can roll a fleet to a new OS release from the internal server. When the hosts' windows don't overlap, no two hosts are down at the same time. This is validated on a 3-host fleet; the property holds per host, so it extends to larger fleets.
- **SC-005**: After an OS update, 100% of hosts still have Compose at the profile's version, and every listed stack with files present is running within 5 minutes of boot.
- **SC-006**: 100% of tampered update payloads and Compose images are rejected before they reach any host.
- **SC-007**: Every failed install caused by a data-disk problem names the disk and the reason in the session, without console access.
- **SC-008**: Existing Ubuntu profiles, and Flatcar profiles that leave the new fields unset, install with the same results as before this feature, apart from the documented update defaults.

## Assumptions

- **Standalone hosts only.** Kubernetes-aware reboot coordination and lock-based fleet coordination are out of scope. Staggered windows are the fleet-coordination tool.
- **The internal update server is separate.** It is operated as a service next to netbootd, and netbootd supplies its verified payloads. Rollout control (which group gets which version, and when) is done in the update server's own interface, not netbootd's. netbootd ships a deployment recipe and documentation for it.
- **Default update source.** Existing Flatcar profiles get the internal source once one is configured. If none is configured, they get "disabled", so no existing host starts calling out to the internet unexpectedly.
- **Update payloads are checked twice.** netbootd checks the published checksum and pins it, so bad payloads are never offered at all. Hosts check the payload's built-in signature when they apply the update.
- **Trust on first use for Compose.** Compose images are published with checksums but no signatures. netbootd trusts the published checksum the first time a version is fetched, then pins the hash. Operators can instead upload an image together with its expected hash.
- **Stack contents are not delivered by netbootd.** Operators place stack files after install. This keeps secrets and app configuration out of netbootd.
- **The data disk belongs to the host, not the profile.** Its path is set per machine because device IDs differ between machines.
- **Windows use the host's clock.** Hosts get time sync by default, as in 002.
- **Testing.** The end-to-end two-disk test runs on a KVM-capable host, the same constraint as 002.
