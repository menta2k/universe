/**
 * API entity types for Netboot Manager, mirroring
 * specs/001-netboot-manager/data-model.md. Field names follow the JSON
 * wire format (snake_case). `password_hash` is never returned by the API
 * and is intentionally absent from Operator.
 */

export interface Operator {
  readonly id: string
  readonly username: string
  readonly display_name: string
  readonly active: boolean
  readonly last_login_at: string | null
  readonly created_at?: string
  readonly updated_at?: string
}

export type Firmware = 'bios' | 'uefi_x64' | 'unknown'

export type ProvisionState = 'new' | 'ready' | 'installing' | 'installed' | 'failed'

export interface Machine {
  readonly id: string
  readonly mac: string
  readonly name: string
  readonly firmware: Firmware
  readonly profile_id: string | null
  readonly reservation_ip: string | null
  readonly provision_state: ProvisionState
  readonly notes: string
  /** Per-machine netplan override as a JSON string; empty means "use the profile's". */
  readonly network_config: string
  /** Friendly production network; null/absent when not configured. */
  readonly install_network: InstallNetwork | null
  readonly created_at: string
  readonly updated_at: string
  readonly active_session_id: string | null
  /** Flatcar lifecycle (003): stable /dev/disk/by-id/… path of the data disk; '' = none. */
  readonly data_disk: string
  /** Maintenance-window start override ("Thu 04:00" | "04:00"); '' = the profile's. */
  readonly window_start_override: string
  /** One-shot: wipe the data disk on the next install. Cleared when a session consumes it. */
  readonly wipe_data_next_install: boolean
  /** SSH public keys for this machine only, added at install time to the profile's keys. */
  readonly ssh_authorized_keys?: readonly string[]
}

/** Friendly "production network" for the 2-NIC netboot pattern. */
export interface InstallNetwork {
  /** Production IP in CIDR form, e.g. 10.0.0.10/24. */
  readonly address: string
  /** Default route next hop. */
  readonly gateway: string
  /** Nameservers; empty inherits the profile's default DNS. */
  readonly dns: readonly string[]
}

export type UbuntuRelease = 'jammy' | 'noble'

/** Operating system a profile installs (002-flatcar). Immutable after create. */
export type OSFamily = 'ubuntu' | 'flatcar' | 'ubuntu_cloud'

/** Flatcar release channel. */
export type FlatcarChannel = 'stable' | 'beta' | 'alpha'

/** Ubuntu codename or Flatcar channel, depending on the OS family. */
export type ProfileRelease = UbuntuRelease | FlatcarChannel

/**
 * Where installed Flatcar hosts get OS updates (003). '' is the default: the
 * internal update server when netbootd has one configured, else disabled.
 */
export type UpdateSource = '' | 'internal' | 'public' | 'disabled'

/** locksmithd reboot strategy after an update is staged. */
export type RebootStrategy = 'reboot' | 'off'

/** Data-disk filesystem type. */
export type DataFS = 'ext4' | 'xfs'

export type StorageMode = 'lvm' | 'direct' | 'custom'

export interface StorageLayout {
  readonly mode: StorageMode
  readonly custom?: string
}

export interface Profile {
  readonly id: string
  readonly name: string
  readonly version: number
  readonly os_family: OSFamily
  /** Ubuntu codename (jammy|noble) or Flatcar channel (stable|beta|alpha). */
  readonly release: ProfileRelease
  /** Legacy mirror of `release` for Ubuntu profiles; empty for Flatcar. */
  readonly ubuntu_release: UbuntuRelease | ''
  /** Flatcar: pinned version ("NNNN.N.N"); empty means newest stored for the channel. */
  readonly flatcar_version: string
  /** Flatcar: target install disk (default /dev/sda). */
  readonly install_disk: string
  /** Flatcar: extra inbound ports, e.g. "tcp/6443", "udp/30000-32767". */
  readonly firewall_allow: readonly string[]
  /** Flatcar: Butane snippet merged into the target config. */
  readonly butane_extra: string
  /** Flatcar lifecycle (003); defaults on Ubuntu profiles. */
  readonly update_source: UpdateSource
  /** Nebraska group; '' = the profile's channel. */
  readonly update_group: string
  readonly reboot_strategy: RebootStrategy
  /** Maintenance-window start ("Thu 04:00" | "04:00"); '' = no window. */
  readonly window_start: string
  /** Go duration (30m–168h); set iff window_start is. */
  readonly window_length: string
  readonly data_disk_enabled: boolean
  readonly data_fs: DataFS
  /** Pinned Compose version (x.y.z); '' = no Compose. */
  readonly compose_version: string
  readonly compose_stacks: readonly string[]
  /** Ubuntu cloud image (004): pinned image; '' = newest ready. */
  readonly cloud_image_version: string
  /** Ubuntu cloud image: folder of the data disk; '' = /data. */
  readonly data_mount: string
  readonly guest_agent: boolean
  readonly keyboard_layout: string
  readonly keyboard_variant: string
  readonly locale: string
  readonly timezone: string
  readonly storage_layout: StorageLayout
  readonly network_config: Record<string, unknown>
  readonly packages: readonly string[]
  readonly ssh_authorized_keys: readonly string[]
  readonly user_data_template: string | null
  readonly late_commands: readonly string[]
  readonly kernel_cmdline_extra: string
  /** Login account created on the installed OS; empty means the default ("ubuntu"). */
  readonly install_username: string
  /** Whether a login password is configured. The hash itself is never returned. */
  readonly has_password: boolean
  readonly created_at: string
  readonly updated_at: string
  /** Fallback DNS servers a machine's production network inherits. */
  readonly default_dns: readonly string[]
  /** Number of machines currently referencing this profile (blocks delete when > 0). */
  readonly assigned_machines: number
}

export interface DhcpSubnet {
  readonly id: string
  readonly network: string
  readonly range_start: string
  readonly range_end: string
  readonly gateway: string
  readonly dns: readonly string[]
  readonly next_server: string
}

export interface DhcpReservation {
  readonly id: string
  readonly machine_id: string
  readonly ip: string
}

export interface DhcpConfig {
  readonly enabled: boolean
  readonly version: number
  readonly interface: string
  readonly lease_ttl_seconds: number
  readonly subnets: readonly DhcpSubnet[]
  readonly updated_by: string | null
  readonly updated_at: string
}

export interface DhcpLease {
  readonly ip: string
  readonly mac: string
  readonly machine_id: string | null
  readonly expires_at: string
}

export type ArtifactKind =
  | 'kernel'
  | 'initrd'
  | 'ipxe_bin'
  | 'other'
  | 'flatcar_image'
  | 'signature'
  /** Flatcar update payload (flatcar_production_update.gz), hash-pinned (003). */
  | 'flatcar_update'
  /** docker-compose sysext image, hash-pinned (003). */
  | 'compose_sysext'
  /** Disk of an Ubuntu cloud image (004). */
  | 'cloud_image'
  /** Packages added to a cloud image: firewall and guest agent (004). */
  | 'support_packages'

export interface BootArtifact {
  readonly id: string
  readonly kind: ArtifactKind
  readonly ubuntu_release: UbuntuRelease | null
  /** OS family the file belongs to; empty for unscoped files (iPXE binaries, other). */
  readonly os_family: OSFamily | ''
  /** Ubuntu codename or Flatcar channel; empty when unscoped. */
  readonly release: string
  /** Flatcar version; empty for Ubuntu. */
  readonly version: string
  readonly filename: string
  readonly size_bytes: number
  readonly sha256: string
  readonly uploaded_by: string
  readonly created_at: string
  readonly updated_at: string
}

/** `verifying`: a Flatcar host installed and is running first-boot checks. */
export type SessionState = 'active' | 'verifying' | 'completed' | 'failed' | 'stale'

export interface ProvisioningSession {
  readonly id: string
  readonly machine_id: string
  readonly machine_name: string
  readonly machine_mac: string
  readonly profile_id: string
  readonly profile_version: number
  readonly state: SessionState
  readonly started_at: string
  readonly ended_at: string | null
  readonly failure_phase: string | null
  /** 003: this session wiped the machine's data disk (the one-shot wipe flag). */
  readonly data_wipe_requested: boolean
}

export type EventPhase =
  | 'dhcp_discover'
  | 'dhcp_offer'
  | 'dhcp_ack'
  | 'tftp_transfer'
  | 'ipxe_script'
  | 'file_served'
  | 'seed_served'
  | 'install_report'
  | 'media_verify'
  | 'media_prepare'
  | 'verify_report'
  | 'session_completed'
  | 'session_failed'
  | 'unknown_machine'
  | 'foreign_dhcp_detected'
  | 'config_change'

export type EventOutcome = 'ok' | 'error' | 'denied'

export interface ProvisioningEvent {
  readonly time: string
  readonly session_id: string | null
  readonly machine_mac: string
  readonly phase: EventPhase
  readonly outcome: EventOutcome
  readonly detail: Record<string, unknown>
}

// ---------------------------------------------------------------------------
// Script repository (005)
// ---------------------------------------------------------------------------

export type ScriptVersionState = 'draft' | 'published' | 'withdrawn'

export type AssignmentTargetKind = 'host' | 'group'

export type AssignmentVersionMode = 'pinned' | 'current'

export type AssignmentRerunRule = 'once_per_version' | 'once'

export type ExecutionOutcome =
  'running' | 'succeeded' | 'failed' | 'timed_out' | 'integrity_failed' | 'denied'

export interface ScriptVersion {
  readonly version: number
  readonly state: ScriptVersionState
  readonly content_hash: string
  readonly size_bytes: number
  readonly created_by: string
  readonly created_at: string
  readonly published_at: string | null
  readonly withdrawn_at: string | null
}

export interface Script {
  readonly id: string
  readonly name: string
  readonly description: string
  readonly owner: string
  readonly current_version: number
  readonly versions: readonly ScriptVersion[]
  readonly created_at: string
  readonly updated_at: string
}

export interface Assignment {
  readonly id: string
  readonly script_id: string
  readonly target_kind: AssignmentTargetKind
  readonly target_id: string
  readonly version_mode: AssignmentVersionMode
  readonly pinned_version: number | null
  readonly rerun_rule: AssignmentRerunRule
  readonly created_at: string
  readonly revoked_at: string | null
}

export interface Execution {
  readonly id: string
  readonly assignment_id: string
  readonly machine_id: string
  readonly script_id: string
  readonly script_name: string
  readonly version: number
  readonly content_hash: string
  readonly outcome: ExecutionOutcome
  readonly exit_status: number | null
  readonly output_excerpt: string
  readonly started_at: string | null
  readonly finished_at: string | null
  readonly reported_at: string | null
  readonly created_at: string
}

export interface HostGroup {
  readonly id: string
  readonly name: string
  readonly members: readonly string[]
  readonly created_at: string
  readonly updated_at: string
}
