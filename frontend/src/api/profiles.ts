/**
 * ProfileService client: CRUD plus clone and preview. Wire profiles carry
 * `storage_layout` and `network_config` as JSON strings; this module parses
 * them into objects on read and expects callers to serialise them back to
 * strings (via ProfileInput) on write. `listProfiles` keeps its list-only
 * signature so the machine dialog and machines page can populate selects.
 *
 * Profiles are either Ubuntu or Flatcar (`os_family`). The create/update
 * payload is a union so each family only sends the fields it supports: the
 * server rejects Ubuntu-only fields on a Flatcar profile and vice versa.
 */
import { request } from './http'
import type {
  DataFS,
  FlatcarChannel,
  OSFamily,
  Profile,
  ProfileRelease,
  RebootStrategy,
  StorageLayout,
  UbuntuRelease,
  UpdateSource,
} from './types'

const BASE = '/api/v1/profiles'

export interface PageMeta {
  readonly total: number
  readonly page: number
  readonly page_size: number
}

export interface ProfileListFilters {
  readonly page?: number
  readonly page_size?: number
}

export interface ProfileListPage {
  readonly profiles: readonly Profile[]
  readonly meta: PageMeta
}

/** Fields shared by both OS families. */
interface ProfileInputBase {
  readonly name: string
  readonly ssh_authorized_keys: readonly string[]
  readonly kernel_cmdline_extra: string
  /** Login account; empty keeps the default ("ubuntu", or "core" on Flatcar). */
  readonly install_username: string
  /** Plaintext password, hashed server-side. Empty on update keeps the current one. */
  readonly password?: string
  /** Remove any stored password on update. */
  readonly clear_password?: boolean
  /** Fallback DNS a machine's production network inherits. */
  readonly default_dns: readonly string[]
}

/** Ubuntu create/update payload. storage_layout and network_config are JSON strings. */
export interface UbuntuProfileInput extends ProfileInputBase {
  /** Omitted by legacy callers: the server defaults to ubuntu (create) or keeps it (update). */
  readonly os_family?: 'ubuntu'
  readonly release?: UbuntuRelease
  /** Legacy field, used by the server only when `release` is empty. */
  readonly ubuntu_release?: UbuntuRelease
  readonly keyboard_layout: string
  readonly keyboard_variant: string
  readonly locale: string
  readonly timezone: string
  readonly storage_layout: string
  readonly network_config: string
  readonly packages: readonly string[]
  readonly user_data_template: string | null
  readonly late_commands: readonly string[]
}

/**
 * Flatcar lifecycle fields (003): updates & maintenance, data disk and
 * Compose. Only Flatcar payloads carry them; the server rejects them on
 * Ubuntu profiles.
 */
export interface FlatcarLifecycleInput {
  /** '' = default (internal if configured, else disabled). */
  readonly update_source: UpdateSource
  /** '' = the profile's channel. */
  readonly update_group: string
  readonly reboot_strategy: RebootStrategy
  readonly window_start: string
  readonly window_length: string
  readonly data_disk_enabled: boolean
  readonly data_fs: DataFS
  /** '' = no Compose; must be a mirrored version. */
  readonly compose_version: string
  readonly compose_stacks: readonly string[]
}

/** Flatcar create/update payload: no Ubuntu-only fields. */
export interface FlatcarProfileInput extends ProfileInputBase, FlatcarLifecycleInput {
  readonly os_family: 'flatcar'
  readonly release: FlatcarChannel
  /** Pinned "NNNN.N.N"; empty means newest stored for the channel. */
  readonly flatcar_version: string
  readonly install_disk: string
  readonly firewall_allow: readonly string[]
  readonly butane_extra: string
}

/** Settings of an Ubuntu cloud image profile (004). */
export interface CloudImageSettings {
  /** Pinned "YYYYMMDD[.N]"; empty means the newest ready image. */
  readonly cloud_image_version: string
  readonly install_disk: string
  readonly firewall_allow: readonly string[]
  readonly guest_agent: boolean
  readonly data_disk_enabled: boolean
  /** Empty means /data. */
  readonly data_mount: string
  readonly timezone: string
  readonly packages: readonly string[]
  /** First-boot commands. */
  readonly late_commands: readonly string[]
}

/** Ubuntu cloud image create/update payload. */
export interface CloudImageProfileInput extends ProfileInputBase, CloudImageSettings {
  readonly os_family: 'ubuntu_cloud'
  readonly release: 'noble'
}

export type ProfileInput = UbuntuProfileInput | FlatcarProfileInput | CloudImageProfileInput

export interface ProfilePreview {
  /** Autoinstall YAML (Ubuntu) or pretty-printed Ignition JSON (Flatcar). */
  readonly user_data: string
  readonly cmdline: string
  readonly warnings: readonly string[]
  /** Ubuntu cloud image only; empty for the other types. */
  readonly network_config: string
  readonly meta_data: string
  readonly install_script: string
}

interface WireProfilePreview {
  readonly user_data?: string
  readonly cmdline?: string
  readonly warnings?: readonly string[]
  readonly network_config?: string
  readonly meta_data?: string
  readonly install_script?: string
}

/** Wire shape: JSON-string layout/config, protojson may stringify int64 fields. */
interface WireProfile {
  readonly id: string
  readonly name: string
  readonly version?: number | string
  readonly os_family?: string
  readonly release?: string
  readonly ubuntu_release?: string
  readonly flatcar_version?: string
  readonly install_disk?: string
  readonly firewall_allow?: readonly string[]
  readonly butane_extra?: string
  readonly update_source?: string
  readonly update_group?: string
  readonly reboot_strategy?: string
  readonly window_start?: string
  readonly window_length?: string
  readonly data_disk_enabled?: boolean
  readonly data_fs?: string
  readonly compose_version?: string
  readonly compose_stacks?: readonly string[]
  readonly cloud_image_version?: string
  readonly data_mount?: string
  readonly guest_agent?: boolean
  readonly keyboard_layout?: string
  readonly keyboard_variant?: string
  readonly locale?: string
  readonly timezone?: string
  readonly storage_layout?: string
  readonly network_config?: string
  readonly packages?: readonly string[]
  readonly ssh_authorized_keys?: readonly string[]
  readonly user_data_template?: string | null
  readonly late_commands?: readonly string[]
  readonly kernel_cmdline_extra?: string
  readonly install_username?: string
  readonly has_password?: boolean
  readonly default_dns?: readonly string[]
  readonly created_at?: string
  readonly updated_at?: string
  readonly assigned_machines?: number | string
}

interface WireMeta {
  readonly total?: number | string
  readonly page?: number
  readonly page_size?: number
}

interface WireProfileList {
  readonly profiles?: readonly WireProfile[]
  readonly meta?: WireMeta
}

function parseJsonObject(value: string | undefined): Record<string, unknown> {
  if (!value || !value.trim()) return {}
  try {
    const parsed: unknown = JSON.parse(value)
    return typeof parsed === 'object' && parsed !== null ? (parsed as Record<string, unknown>) : {}
  } catch {
    return {}
  }
}

function parseStorageLayout(value: string | undefined): StorageLayout {
  const obj = parseJsonObject(value)
  const mode = obj.mode
  const layout: StorageLayout = {
    mode: mode === 'direct' || mode === 'custom' ? mode : 'lvm',
    custom: typeof obj.custom === 'string' ? obj.custom : undefined,
  }
  return layout
}

function normalizeUbuntuRelease(value: string | undefined): UbuntuRelease | '' {
  return value === 'jammy' || value === 'noble' ? value : ''
}

/** Old profiles predate os_family: anything unknown is Ubuntu. */
function normalizeOSFamily(value: string | undefined): OSFamily {
  return value === 'flatcar' || value === 'ubuntu_cloud' ? value : 'ubuntu'
}

function normalizeRelease(wire: WireProfile, family: OSFamily): ProfileRelease {
  const release = wire.release || wire.ubuntu_release || ''
  if (family === 'flatcar') return release === 'beta' || release === 'alpha' ? release : 'stable'
  return normalizeUbuntuRelease(release) || 'noble'
}

function normalizeUpdateSource(value: string | undefined): UpdateSource {
  return value === 'internal' || value === 'public' || value === 'disabled' ? value : ''
}

/** Flatcar lifecycle (003) and cloud image (004) fields, with the server defaults filled in. */
function normalizeLifecycle(wire: WireProfile) {
  return {
    update_source: normalizeUpdateSource(wire.update_source),
    update_group: wire.update_group ?? '',
    reboot_strategy: (wire.reboot_strategy === 'off' ? 'off' : 'reboot') as RebootStrategy,
    window_start: wire.window_start ?? '',
    window_length: wire.window_length ?? '',
    data_disk_enabled: wire.data_disk_enabled ?? false,
    data_fs: (wire.data_fs === 'xfs' ? 'xfs' : 'ext4') as DataFS,
    compose_version: wire.compose_version ?? '',
    compose_stacks: wire.compose_stacks ?? [],
    cloud_image_version: wire.cloud_image_version ?? '',
    data_mount: wire.data_mount ?? '',
    guest_agent: wire.guest_agent ?? false,
  }
}

function normalizeProfile(wire: WireProfile): Profile {
  const family = normalizeOSFamily(wire.os_family)
  return {
    ...normalizeLifecycle(wire),
    id: wire.id,
    name: wire.name,
    version: Number(wire.version ?? 1),
    os_family: family,
    release: normalizeRelease(wire, family),
    ubuntu_release: normalizeUbuntuRelease(wire.ubuntu_release),
    flatcar_version: wire.flatcar_version ?? '',
    install_disk: wire.install_disk ?? '',
    firewall_allow: wire.firewall_allow ?? [],
    butane_extra: wire.butane_extra ?? '',
    keyboard_layout: wire.keyboard_layout ?? 'us',
    keyboard_variant: wire.keyboard_variant ?? '',
    locale: wire.locale ?? 'en_US.UTF-8',
    timezone: wire.timezone ?? '',
    storage_layout: parseStorageLayout(wire.storage_layout),
    network_config: parseJsonObject(wire.network_config),
    packages: wire.packages ?? [],
    ssh_authorized_keys: wire.ssh_authorized_keys ?? [],
    user_data_template: wire.user_data_template ?? null,
    late_commands: wire.late_commands ?? [],
    kernel_cmdline_extra: wire.kernel_cmdline_extra ?? '',
    default_dns: wire.default_dns ?? [],
    install_username: wire.install_username ?? '',
    has_password: wire.has_password ?? false,
    created_at: wire.created_at ?? '',
    updated_at: wire.updated_at ?? '',
    assigned_machines: Number(wire.assigned_machines ?? 0),
  }
}

function normalizeMeta(meta: WireMeta | undefined, fallbackCount: number): PageMeta {
  return {
    total: Number(meta?.total ?? fallbackCount),
    page: Number(meta?.page ?? 1),
    page_size: Number(meta?.page_size ?? fallbackCount),
  }
}

/** List-only helper retained for the machine dialog / machines page selects. */
export async function listProfiles(): Promise<readonly Profile[]> {
  const data = await request<WireProfileList>(BASE)
  return (data.profiles ?? []).map(normalizeProfile)
}

export async function listProfilesPage(filters: ProfileListFilters = {}): Promise<ProfileListPage> {
  const data = await request<WireProfileList>(BASE, { query: { ...filters } })
  const profiles = (data.profiles ?? []).map(normalizeProfile)
  return { profiles, meta: normalizeMeta(data.meta, profiles.length) }
}

export async function getProfile(id: string): Promise<Profile> {
  const data = await request<WireProfile>(`${BASE}/${encodeURIComponent(id)}`)
  return normalizeProfile(data)
}

export async function createProfile(input: ProfileInput): Promise<Profile> {
  const data = await request<WireProfile>(BASE, { method: 'POST', body: input })
  return normalizeProfile(data)
}

export async function updateProfile(id: string, input: ProfileInput): Promise<Profile> {
  const data = await request<WireProfile>(`${BASE}/${encodeURIComponent(id)}`, {
    method: 'PUT',
    body: { profile: input },
  })
  return normalizeProfile(data)
}

/** Clone a profile; `osFamily` converts it, resetting fields that don't apply. */
export async function cloneProfile(
  id: string,
  newName: string,
  osFamily?: OSFamily,
): Promise<Profile> {
  const data = await request<WireProfile>(`${BASE}/${encodeURIComponent(id)}/clone`, {
    method: 'POST',
    body: osFamily ? { new_name: newName, os_family: osFamily } : { new_name: newName },
  })
  return normalizeProfile(data)
}

export function removeProfile(id: string): Promise<void> {
  return request<void>(`${BASE}/${encodeURIComponent(id)}`, { method: 'DELETE' })
}

export async function previewProfile(id: string, machineId?: string): Promise<ProfilePreview> {
  const data = await request<WireProfilePreview>(`${BASE}/${encodeURIComponent(id)}/preview`, {
    method: 'POST',
    body: machineId ? { machine_id: machineId } : {},
  })
  return {
    user_data: data.user_data ?? '',
    cmdline: data.cmdline ?? '',
    warnings: data.warnings ?? [],
    network_config: data.network_config ?? '',
    meta_data: data.meta_data ?? '',
    install_script: data.install_script ?? '',
  }
}
