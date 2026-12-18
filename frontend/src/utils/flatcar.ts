/**
 * Flatcar profile form helpers: the form shape edited by FlatcarFields and
 * the client-side checks that mirror the server rules (002-flatcar
 * data-model.md). The server stays authoritative; these give instant feedback.
 */
import type { FlatcarChannel } from '../api/types'

export interface FlatcarFormState {
  channel: FlatcarChannel
  /** Pinned "NNNN.N.N"; empty = newest stored for the channel. */
  version: string
  installDisk: string
  firewallAllow: string[]
  butaneExtra: string
}

export const DEFAULT_INSTALL_DISK = '/dev/sda'

export const FLATCAR_CHANNEL_OPTIONS: readonly { title: string; value: FlatcarChannel }[] = [
  { title: 'Stable', value: 'stable' },
  { title: 'Beta', value: 'beta' },
  { title: 'Alpha', value: 'alpha' },
]

const VERSION_RE = /^\d+\.\d+\.\d+$/
const INSTALL_DISK_RE = /^\/dev\/[A-Za-z0-9._:+@/-]+$/
const FIREWALL_RE = /^(tcp|udp)\/(\d+)(?:-(\d+))?$/
const MAX_PORT = 65535

export function emptyFlatcarForm(): FlatcarFormState {
  return {
    channel: 'stable',
    version: '',
    installDisk: DEFAULT_INSTALL_DISK,
    firewallAllow: [],
    butaneExtra: '',
  }
}

/** Returns an error message, or null when the (optional) version is valid. */
export function validateFlatcarVersion(version: string): string | null {
  const trimmed = version.trim()
  if (!trimmed || VERSION_RE.test(trimmed)) return null
  return 'Use the Flatcar version format NNNN.N.N, e.g. 4081.2.0'
}

/** Returns an error message, or null when the install disk is acceptable. */
export function validateInstallDisk(disk: string): string | null {
  const trimmed = disk.trim()
  if (!trimmed) return 'Install disk is required'
  if (!INSTALL_DISK_RE.test(trimmed) || trimmed.split('/').includes('..'))
    return 'Use an absolute /dev path, e.g. /dev/sda or /dev/disk/by-id/…'
  return null
}

function validPort(value: string | undefined): boolean {
  if (value === undefined) return true
  const port = Number(value)
  return port >= 1 && port <= MAX_PORT
}

/** Returns an error message, or null for a valid "tcp/6443" or "udp/30000-32767" entry. */
export function validateFirewallEntry(entry: string): string | null {
  const match = FIREWALL_RE.exec(entry.trim())
  if (!match) return 'Use tcp/PORT or udp/PORT[-PORT], e.g. tcp/6443'
  const [, , from, to] = match
  if (!validPort(from) || !validPort(to)) return 'Ports must be between 1 and 65535'
  if (to !== undefined && Number(to) < Number(from)) return 'Port range must be ascending'
  return null
}

/** Local errors for the Flatcar-only fields, keyed like the server's field map. */
export function validateFlatcarForm(state: FlatcarFormState): Record<string, string> {
  const errors: Record<string, string> = {}
  const version = validateFlatcarVersion(state.version)
  if (version) errors.flatcar_version = version
  const disk = validateInstallDisk(state.installDisk)
  if (disk) errors.install_disk = disk
  state.firewallAllow
    .map((entry) => entry.trim())
    .filter(Boolean)
    .forEach((entry, index) => {
      const message = validateFirewallEntry(entry)
      if (message) errors[`firewall_allow[${index}]`] = message
    })
  return errors
}
