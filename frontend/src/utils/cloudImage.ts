/**
 * Ubuntu cloud image profile form (004-ubuntu-cloud-image): the form shape
 * edited by CloudImageFields, its conversion from and to a profile, and
 * client-side checks that mirror the server's rules (data-model.md). The
 * server stays authoritative; these give instant feedback.
 */
import type { CloudImageSettings } from '../api/profiles'
import type { Profile } from '../api/types'
import { DEFAULT_INSTALL_DISK, validateFirewallEntry, validateInstallDisk } from './flatcar'

export interface CloudImageFormState {
  /** Pinned "YYYYMMDD[.N]"; empty = newest ready image. */
  version: string
  installDisk: string
  firewallAllow: string[]
  guestAgent: boolean
  dataDiskEnabled: boolean
  /** Empty = /data. */
  dataMount: string
  timezone: string
  packages: string[]
  commands: string[]
}

export const DEFAULT_DATA_MOUNT = '/data'

const VERSION_RE = /^\d{8}(\.\d+)?$/
const MOUNT_RE = /^(\/[A-Za-z0-9_][A-Za-z0-9._-]*)+$/
const BY_ID_RE = /^\/dev\/disk\/by-id\/[A-Za-z0-9._:+@-]+$/
const MAX_MOUNT = 200
const SYSTEM_FOLDERS = new Set(
  (
    'bin boot cdrom dev etc home lib lib32 lib64 libx32 media proc root run sbin snap sys tmp ' +
    'usr var'
  ).split(' '),
)
const SHARED_FOLDERS = new Set(['mnt', 'opt', 'srv'])

export function emptyCloudImageForm(): CloudImageFormState {
  return {
    version: '',
    installDisk: DEFAULT_INSTALL_DISK,
    firewallAllow: [],
    guestAgent: true,
    dataDiskEnabled: false,
    dataMount: '',
    timezone: '',
    packages: [],
    commands: [],
  }
}

export function cloudImageFromProfile(profile: Profile): CloudImageFormState {
  return {
    version: profile.cloud_image_version,
    installDisk: profile.install_disk || DEFAULT_INSTALL_DISK,
    firewallAllow: [...profile.firewall_allow],
    guestAgent: profile.guest_agent,
    dataDiskEnabled: profile.data_disk_enabled,
    dataMount: profile.data_mount,
    timezone: profile.timezone,
    packages: [...profile.packages],
    commands: [...profile.late_commands],
  }
}

/** Returns an error message, or null for an allowed data disk folder. */
export function validateDataMount(path: string): string | null {
  if (path.length > MAX_MOUNT || !MOUNT_RE.test(path)) return 'Use an absolute path, e.g. /data'
  const [top = '', second] = path.slice(1).split('/')
  const reserved =
    SYSTEM_FOLDERS.has(top) ||
    (SHARED_FOLDERS.has(top) && second === undefined) ||
    (top === 'opt' && second === 'netbootd')
  return reserved ? 'This is a system folder. Use e.g. /data or /srv/db' : null
}

function validateDisks(state: CloudImageFormState, errors: Record<string, string>): void {
  const disk = state.installDisk.trim()
  const message = validateInstallDisk(disk)
  if (message) errors.install_disk = message
  else if (state.dataDiskEnabled && !BY_ID_RE.test(disk))
    errors.install_disk = 'With a data disk, use a /dev/disk/by-id/… path: /dev/sda can change'
  const mount = state.dataMount.trim()
  const mountError = state.dataDiskEnabled && mount ? validateDataMount(mount) : null
  if (mountError) errors.data_mount = mountError
}

/** Local errors, keyed like the server's field map. */
export function validateCloudImageForm(state: CloudImageFormState): Record<string, string> {
  const errors: Record<string, string> = {}
  const version = state.version.trim()
  if (version && !VERSION_RE.test(version))
    errors.cloud_image_version = 'Use the image date, e.g. 20261211'
  validateDisks(state, errors)
  cleaned(state.firewallAllow).forEach((entry, index) => {
    const message = validateFirewallEntry(entry)
    if (message) errors[`firewall_allow[${index}]`] = message
  })
  return errors
}

function cleaned(values: readonly string[]): string[] {
  return values.map((v) => v.trim()).filter(Boolean)
}

/** The cloud image part of a profile payload. */
export function buildCloudImagePayload(state: CloudImageFormState): CloudImageSettings {
  return {
    cloud_image_version: state.version.trim(),
    install_disk: state.installDisk.trim(),
    firewall_allow: cleaned(state.firewallAllow),
    guest_agent: state.guestAgent,
    data_disk_enabled: state.dataDiskEnabled,
    data_mount: state.dataDiskEnabled ? state.dataMount.trim() : '',
    timezone: state.timezone.trim(),
    packages: cleaned(state.packages),
    late_commands: cleaned(state.commands),
  }
}
