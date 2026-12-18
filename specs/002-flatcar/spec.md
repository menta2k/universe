# Feature Specification: Flatcar Container Linux Installation

**Feature Branch**: `002-flatcar`

**Created**: 2026-12-18

**Status**: Draft

**Input**: User description: "Add Flatcar Container Linux (amd64 only) as a second installable OS in the netboot manager, alongside Ubuntu, modeled on poseidon/matchbox's flatcar-install flow. Profiles gain an OS family and per-family release, Flatcar-only fields (install disk, optional extra Butane snippet); the daemon fetches, verifies and locally mirrors Flatcar boot and install images; machines boot the Flatcar live image, install to disk with a per-machine target configuration (static production IP), report the result and reboot. Preview, web UI and tests (unit, integration, VM e2e) are extended accordingly."

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Install Flatcar on a machine unattended (Priority: P1)

An operator has a machine registered in the netboot manager with a static production
IP. They assign it a Flatcar profile and start a provisioning session. The machine
network-boots, installs Flatcar to its disk with no console interaction, reports
success, reboots into the installed system, and comes up on its static production IP,
reachable over SSH with the profile's key as the profile's login user.

**Why this priority**: This is the feature. Without an end-to-end install nothing else
delivers value.

**Independent Test**: Create a Flatcar profile, assign it to a VM, start a session,
power the VM on, then SSH to the machine's production IP with the profile's key and
confirm that the session shows as completed.

**Acceptance Scenarios**:

1. **Given** a machine with a Flatcar profile and an active session, and Flatcar boot files present for the profile's channel, **When** the machine network-boots, **Then** it receives a boot script that starts the Flatcar live environment with a per-session configuration reference.
2. **Given** the live environment has started, **When** it fetches its per-session configuration, **Then** it installs Flatcar to the profile's install disk using only files served by the netboot manager (no internet access needed).
3. **Given** the install finished, **When** the installer reports success, **Then** the session moves to a "verifying" state, the install token is invalidated, and the machine reboots into the installed system. Network-booting it while verifying gives local boot.
4. **Given** a completed install, **When** the machine boots from disk, **Then** it has the profile's login user, SSH keys, optional password, the machine's hostname, and its static production IP, gateway and DNS on its production NIC (the first other physical NIC on 2-NIC machines, with the provisioning NIC left unconfigured; the boot NIC on single-NIC machines).
5. **Given** the installed system boots for the first time, **When** its post-install checks pass and the netboot manager can reach it on SSH, **Then** the session moves to completed and the machine to installed. If any check fails, or no verification arrives within the verify timeout (default 30 minutes), the session is marked failed with the failing checks recorded.
6. **Given** the installed system, **When** anyone attempts SSH password login or connects to a port not allowed by the profile, **Then** password login is refused and the connection is dropped by the host firewall.
7. **Given** a completed session, **When** the machine network-boots again, **Then** it is told to boot from its local disk (no reinstall).
8. **Given** the install fails (for example, the install disk does not exist), **When** the installer reports failure, **Then** the session is marked failed and the reported log tail is visible to the operator.

---

### User Story 2 - Manage Flatcar profiles (Priority: P1)

An operator creates, edits, clones and previews profiles for either Ubuntu or Flatcar.
For Flatcar they pick a channel (stable, beta, alpha), optionally pin a version, set the
install disk and optionally add extra Flatcar configuration (Butane). Before using the
profile they preview exactly what a machine would receive, with credentials redacted.

**Why this priority**: Profiles are required input for User Story 1, and existing Ubuntu
profiles must keep working unchanged.

**Independent Test**: Through the API and the UI, create a Flatcar profile, see
validation errors for invalid input, preview it, and confirm that existing Ubuntu profiles
still render the same as before.

**Acceptance Scenarios**:

1. **Given** existing Ubuntu profiles from before this feature, **When** the system is upgraded, **Then** they are Ubuntu profiles with their original release and render identically.
2. **Given** a new profile, **When** the operator selects Flatcar, **Then** only Flatcar-applicable fields are offered, and the release choice is a channel plus an optional pinned version.
3. **Given** a Flatcar profile, **When** the operator submits Ubuntu-only fields (packages, late commands, keyboard, locale, custom user-data template), **Then** the request is rejected with a field-level error naming each field.
4. **Given** a Flatcar profile with an extra configuration snippet that is invalid or produces warnings, **When** the operator saves or previews it, **Then** the problem is reported with an actionable message and the profile is not saved.
5. **Given** an existing profile, **When** the operator tries to change its OS family, **Then** the change is refused. To switch, they clone the profile and choose the other family; fields that don't apply to the new family are reset.
6. **Given** a valid Flatcar profile, **When** the operator previews it (optionally for a specific machine), **Then** they see the rendered install configuration and kernel command line, with password hashes and tokens redacted.

---

### User Story 3 - Flatcar boot files available locally (Priority: P2)

The netboot manager obtains the Flatcar live boot files and disk install image for each
configured channel and version, checks them against Flatcar's published signatures, and
serves them from its own mirror. The operator sees them on the Boot Files page, grouped
by OS and release, and can trigger a fetch for a channel.

**Why this priority**: Installs depend on these files, but an operator can also upload
them manually, so automation is second priority.

**Independent Test**: Configure the stable channel, start the daemon against a reachable
release server, and confirm that the files appear verified and are served from the
mirror. Repeat with a tampered file and confirm that it is rejected.

**Acceptance Scenarios**:

1. **Given** a configured Flatcar channel with no local files, **When** the daemon starts or the operator triggers a fetch, **Then** the live kernel, live initramfs, install image and its signature are downloaded, verified and recorded under a concrete version.
2. **Given** a downloaded file that fails signature verification, **When** verification runs, **Then** the file is discarded, it is never served, and the failure is logged and shown to the operator.
3. **Given** verified files, **When** the installer asks for the install image, **Then** it is served from the local mirror in the layout the Flatcar installer expects.
4. **Given** a Flatcar profile whose channel/version has no local files, **When** a machine boots for it, **Then** the boot fails with a recorded, actionable error (missing boot files) rather than a hang.
5. **Given** a boot file used by a Flatcar profile, **When** the operator tries to delete it, **Then** deletion is blocked, as it is for Ubuntu files today.

---

### Edge Cases

- A pinned Flatcar version that no longer exists on the release server: the fetch fails with a clear error, and installs for that profile fail fast with a "missing boot files" event.
- "Current" in a channel moves to a new version: already-fetched versions stay usable, and machines booting mid-change get a single consistent version for the whole install.
- A machine with no production network set: the installed OS falls back to DHCP on the boot NIC, and this is shown in the preview.
- The production network has no DNS: the profile's default DNS is used. If both are empty, the preview warns.
- A machine with less memory than the Flatcar live environment needs: documented minimum. A failure is reported through the normal failure or timeout path.
- The install report never arrives (power loss mid-install): the existing session timeout sweeper marks the session failed. Re-triggering reinstalls cleanly.
- The installed system cannot reach the netboot manager on its production network: verification times out and the session fails with reason `verify_timeout`. The operator can set a separate verification address the production network can reach.
- The installed system fails its first boot (for example, bad extra configuration): no verification arrives, so the session fails at the verify timeout instead of showing as completed.
- An install on a slow link takes longer than the token lifetime: fetching the install configuration extends the install token to the Flatcar install timeout, so the report is still accepted. Once the machine has started installing, it is timed by the Flatcar install timeout rather than the general stale-session timeout, so a slow but progressing install is not marked stale.
- A host with several disks, where kernel disk names change between boots: verification compares the disk's hardware identity recorded at install time, not its name, so a correct install still passes.
- A token is reused or expired: configuration requests are denied and recorded.
- NFS-root or ISO-serving mode is enabled globally: Flatcar boots ignore it and use the standard live-image path.
- The extra configuration snippet tries to override the generated user, network or install unit: the conflict is rejected at validation time.

## Requirements *(mandatory)*

### Functional Requirements

- **FR-001**: Each profile MUST have an OS family, either Ubuntu or Flatcar. Profiles that existed before this feature MUST become Ubuntu profiles with unchanged behaviour.
- **FR-002**: A profile's release MUST be validated per OS family: Ubuntu takes jammy or noble; Flatcar takes the stable, beta or alpha channel with an optional pinned version (format `NNNN.N.N`).
- **FR-003**: Flatcar profiles MUST support an install disk (default `/dev/sda`, an absolute device path) and an optional extra configuration snippet in Butane format.
- **FR-004**: The system MUST reject Ubuntu-only fields on Flatcar profiles with field-level errors, and MUST reject Flatcar-only fields on Ubuntu profiles.
- **FR-005**: Flatcar profiles MUST support the install login user, SSH keys, optional password and default DNS. A Flatcar profile MUST have at least one SSH key. The optional password applies to local console login only and never to SSH (FR-022).
- **FR-006**: The system MUST download the Flatcar amd64 live kernel, live initramfs, disk install image and image signature for each configured channel/version, resolving "current" to a concrete version.
- **FR-007**: The system MUST verify downloaded Flatcar files against Flatcar's published signing key before recording them. Files that fail verification MUST NOT be stored or served. This applies equally to files uploaded manually: an uploaded Flatcar kernel, initramfs or install image MUST come with its signature and pass the same check.
- **FR-008**: The system MUST serve the Flatcar install image and signature from its own HTTP mirror in the directory layout the Flatcar installer expects, so a target never needs internet access to install.
- **FR-009**: When a machine with an active Flatcar session network-boots, the system MUST return a boot script that loads the Flatcar live kernel and initramfs with a reference to a per-session, token-protected install configuration.
- **FR-010**: The per-session install configuration MUST, without any operator interaction, install Flatcar to the profile's install disk from the local mirror, apply the per-machine target configuration, report the outcome (success or failure, with a log tail) to the existing report endpoint, and reboot on success.
- **FR-011**: The target configuration MUST set the login user, SSH keys, optional password hash and hostname, and MUST configure the machine's production network statically (address/prefix, gateway, DNS) on the production NIC. On 2-NIC machines that is the first physical NIC other than the provisioning (boot) NIC, which is left unconfigured, the same as Ubuntu installs today. On single-NIC machines it is the boot NIC. DNS falls back to the profile's default DNS.
- **FR-012**: The target configuration MUST be embedded in the per-session install configuration, so the installed system never contacts the netboot manager to get its configuration.
- **FR-013**: Configuration MUST be generated from the profile and machine definitions, and MUST be fully validated before it is served. Any validation error or warning MUST fail the request. No partial document is ever served (as in FR-008 of 001).
- **FR-014**: Profile preview MUST show the rendered Flatcar install configuration (including the embedded target configuration) and the kernel command line, with password hashes and tokens redacted.
- **FR-015**: The per-session install token MUST be invalidated when the install reports its outcome, and the single-use verification token MUST be invalidated when verification reports. Requests with an invalid or expired token MUST be denied and recorded.
- **FR-016**: Every Flatcar provisioning event (boot script served, configuration served, file served, report received, verification failure) MUST be recorded with machine identity, session, timestamp and outcome, the same as for Ubuntu.
- **FR-017**: The web UI profile editor MUST offer an OS family selector and show only the fields that apply to the selected family, including a channel/version picker and install disk for Flatcar.
- **FR-018**: The Boot Files page MUST group files by OS family and release, and MUST let an operator trigger a fetch for a Flatcar channel.
- **FR-019**: Boot files that a Flatcar profile needs MUST NOT be deletable while they are referenced.
- **FR-020**: NFS-root and ISO-serving boot modes MUST NOT apply to Flatcar sessions.
- **FR-021**: Only the amd64 architecture is supported for Flatcar in this feature.
- **FR-022**: The installed Flatcar system MUST come up hardened. SSH MUST accept public-key authentication only: password and keyboard-interactive authentication are disabled, and root login is refused. A host firewall MUST be active from first boot. It drops inbound traffic by default and allows only loopback, established connections, ICMP, SSH, and the extra ports the profile lists (for example `tcp/6443`). Container traffic forwarding is not affected.
- **FR-023**: On its first boot, the installed system MUST run post-install checks and report them to the netboot manager with a single-use verification token:
  - SSH is listening;
  - the firewall and network services are active;
  - the root filesystem is on the profile's install disk;
  - the hostname matches;
  - the production address and default route are present when a production network is set.

  The netboot manager MUST also confirm it can reach SSH on the machine's address. The session becomes completed and the machine installed only when every check passes. Failed checks, or no report within the verify timeout, MUST fail the session with the check results recorded.

### Key Entities

- **Profile** (extended): adds an OS family and a generic release (Ubuntu codename or Flatcar channel with optional version). Flatcar adds an install disk, an optional extra configuration snippet, and a list of extra inbound ports the firewall allows. All other fields keep their current meaning, scoped to the families they apply to.
- **Boot artifact** (extended): keyed by OS family and release/version. New kinds: Flatcar install image and its signature, alongside the live kernel and initramfs.
- **Machine** (unchanged): MAC, hostname and production network (address, gateway, DNS) are the per-machine inputs to the target configuration.
- **Provisioning session** (extended): Flatcar sessions pass through a new "verifying" state between the install report and completion. A second, single-use verification token is used for the first-boot report.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: An operator can take a registered machine from "assign Flatcar profile" to "reachable over SSH on its production IP" with no console interaction, in under 10 minutes on a local network.
- **SC-002**: 100% of existing Ubuntu profiles render byte-identical install documents before and after the upgrade.
- **SC-003**: Flatcar installs complete with the target machine having no internet access.
- **SC-004**: 100% of tampered or unsigned Flatcar files are rejected and never reach a target.
- **SC-005**: Every failed Flatcar install leaves enough recorded evidence (events plus log tail) for an operator to name the cause without console access.
- **SC-006**: An operator can create a valid Flatcar profile and preview it in under 3 minutes using only the web UI.

## Assumptions

- Flatcar is installed using its own native mechanism (Flatcar's installer plus Ignition), which satisfies the constitution's "distro-native installer" constraint. The flow follows poseidon/matchbox's flatcar-install example.
- The Flatcar live environment gets its address from the netboot manager's DHCP, the same as Ubuntu installs. Only the installed OS uses the static production IP.
- Target machines boot with iPXE and have at least 3 GB of RAM (Flatcar live environment). The VM e2e test uses 3 GB.
- Machines without a production network fall back to DHCP in the installed OS.
- The Flatcar image signing key is bundled with the application and can be overridden in configuration.
- BIOS and UEFI are both supported to the same extent as for Ubuntu today. Secure Boot is out of scope.
- arm64, other container OSes (Fedora CoreOS and others) and in-place re-provisioning of an installed Flatcar machine without reinstalling are out of scope.
- The existing session timeout sweeper, report endpoint, event log and token mechanism are reused. The sweeper is extended for the verifying state.
- The installed system's production network can reach the netboot manager (directly or through a configured verification address) so it can report verification. Where it can't, verification fails by timeout. That is deliberate: an unverified server is never marked ready.
- Ubuntu installs are out of scope for the new verification and hardening in this feature. The same constitution gap exists for Ubuntu and is tracked separately.
