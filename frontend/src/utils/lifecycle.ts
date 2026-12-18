/**
 * Flatcar day-2 lifecycle helpers (003-flatcar-lifecycle): the profile form
 * state edited by FlatcarLifecycleFields (data disk, updates & maintenance,
 * Compose), the machine-side fields edited by MachineLifecycleFields, and
 * client-side checks mirroring the server rules (backend biz/lifecycle.go).
 * The server stays authoritative; these give instant feedback. Error maps
 * are keyed by the server's field names, e.g. `compose_stacks[1]`.
 */
import type { FlatcarLifecycleInput } from '../api/profiles'
import type { DataFS, Profile, RebootStrategy, UpdateSource } from '../api/types'

/** The select's value for the stored '' (server-resolved default) source. */
export type UpdateSourceChoice = 'default' | Exclude<UpdateSource, ''>

export interface LifecycleFormState {
  dataDiskEnabled: boolean
  dataFs: DataFS
  updateSource: UpdateSourceChoice
  /** Nebraska group; '' = the profile's channel. */
  updateGroup: string
  rebootStrategy: RebootStrategy
  windowStart: string
  windowLength: string
  /** '' = no Compose. */
  composeVersion: string
  composeStacks: string[]
}

export interface MachineLifecycleState {
  dataDisk: string
  windowStartOverride: string
  wipeDataNextInstall: boolean
}

export const MAX_COMPOSE_STACKS = 32
export const PUBLIC_SOURCE_NOTE = 'update source is public: hosts need internet access'
export const DATA_DISK_PLACEHOLDER = '/dev/disk/by-id/ata-ST4000NM0035_ZC1234AB'

export const UPDATE_SOURCE_OPTIONS: readonly { title: string; value: UpdateSourceChoice }[] = [
  { title: 'Default (internal if configured, else disabled)', value: 'default' },
  { title: 'Internal update server', value: 'internal' },
  { title: 'Public (Flatcar upstream)', value: 'public' },
  { title: 'Disabled', value: 'disabled' },
]

export const REBOOT_STRATEGY_OPTIONS: readonly { title: string; value: RebootStrategy }[] = [
  { title: 'Reboot to apply (inside the window, if set)', value: 'reboot' },
  { title: 'Off (stage updates, never reboot)', value: 'off' },
]

export const DATA_FS_OPTIONS: readonly { title: string; value: DataFS }[] = [
  { title: 'ext4', value: 'ext4' },
  { title: 'xfs', value: 'xfs' },
]

const WINDOW_START_RE = /^((mon|tue|wed|thu|fri|sat|sun) )?([01][0-9]|2[0-3]):[0-5][0-9]$/i
const UPDATE_GROUP_RE = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/
const COMPOSE_VERSION_RE = /^\d+\.\d+\.\d+$/
const STACK_NAME_RE = /^[a-z0-9][a-z0-9_-]{0,62}$/
const DATA_DISK_RE = /^\/dev\/disk\/by-id\/[A-Za-z0-9._:+@-]+$/
const DURATION_PART_RE = /^(\d+(?:\.\d*)?|\.\d+)(ns|us|µs|μs|ms|s|m|h)/

const MINUTE_MS = 60_000
const HOUR_MS = 60 * MINUTE_MS
const MIN_WINDOW_MS = 30 * MINUTE_MS
const MAX_WINDOW_MS = 168 * HOUR_MS

const UNIT_MS: Readonly<Record<string, number>> = {
  ns: 1e-6,
  us: 1e-3,
  µs: 1e-3,
  μs: 1e-3,
  ms: 1,
  s: 1000,
  m: MINUTE_MS,
  h: HOUR_MS,
}

export function emptyLifecycleForm(): LifecycleFormState {
  return {
    dataDiskEnabled: false,
    dataFs: 'ext4',
    updateSource: 'default',
    updateGroup: '',
    rebootStrategy: 'reboot',
    windowStart: '',
    windowLength: '',
    composeVersion: '',
    composeStacks: [],
  }
}

export function emptyMachineLifecycle(): MachineLifecycleState {
  return { dataDisk: '', windowStartOverride: '', wipeDataNextInstall: false }
}

function sourceChoice(source: string): UpdateSourceChoice {
  return source === 'internal' || source === 'public' || source === 'disabled' ? source : 'default'
}

export function lifecycleFromProfile(profile: Profile): LifecycleFormState {
  return {
    dataDiskEnabled: profile.data_disk_enabled,
    dataFs: profile.data_fs === 'xfs' ? 'xfs' : 'ext4',
    updateSource: sourceChoice(profile.update_source),
    updateGroup: profile.update_group,
    rebootStrategy: profile.reboot_strategy === 'off' ? 'off' : 'reboot',
    windowStart: profile.window_start,
    windowLength: profile.window_length,
    composeVersion: profile.compose_version,
    composeStacks: [...profile.compose_stacks],
  }
}

/** Parses a Go duration ("2h", "1h30m", "90m", "0") to milliseconds, or null. */
export function parseGoDuration(value: string): number | null {
  if (value === '0') return 0
  let rest = value
  let total = 0
  while (rest) {
    const match = DURATION_PART_RE.exec(rest)
    if (!match) return null
    total += Number(match[1]) * (UNIT_MS[match[2]] ?? 0)
    rest = rest.slice(match[0].length)
  }
  return value ? total : null
}

/** Returns an error for a non-empty window start that isn't "HH:MM" / "Thu 04:00". */
export function validateWindowStart(value: string): string | null {
  return WINDOW_START_RE.test(value.trim()) ? null : 'Use "HH:MM" or "Thu 04:00" (24-hour clock)'
}

function validateWindowLength(value: string): string | null {
  const ms = parseGoDuration(value.trim())
  if (ms === null) return 'Use a duration such as 2h or 1h30m'
  if (ms < MIN_WINDOW_MS || ms > MAX_WINDOW_MS) return 'Must be between 30m and 168h'
  return null
}

/** Window start and length are set together or not at all. */
export function validateWindow(start: string, length: string): Record<string, string> {
  const errors: Record<string, string> = {}
  const s = start.trim()
  const l = length.trim()
  if (!s && !l) return errors
  if (!s) errors.window_start = 'Required with a window length'
  else if (validateWindowStart(s)) errors.window_start = validateWindowStart(s) as string
  if (!l) errors.window_length = 'Required with a window start'
  else if (validateWindowLength(l)) errors.window_length = validateWindowLength(l) as string
  return errors
}

export function validateComposeVersion(value: string, required = false): string | null {
  const trimmed = value.trim()
  if (!trimmed) return required ? 'Compose version is required' : null
  return COMPOSE_VERSION_RE.test(trimmed)
    ? null
    : 'Use the Compose version format x.y.z, e.g. 5.8.1'
}

/** Safe stack name: usable as a systemd instance name and one path segment. */
export function isValidStackName(name: string): boolean {
  return STACK_NAME_RE.test(name)
}

function cleanList(values: readonly string[]): string[] {
  return values.map((v) => v.trim()).filter(Boolean)
}

function validateStacks(stacks: readonly string[], version: string): Record<string, string> {
  const errors: Record<string, string> = {}
  if (stacks.length > MAX_COMPOSE_STACKS)
    errors.compose_stacks = `At most ${MAX_COMPOSE_STACKS} stacks`
  else if (stacks.length > 0 && !version.trim())
    errors.compose_stacks = 'Pick a Compose version to run stacks'
  const seen = new Set<string>()
  stacks.forEach((name, index) => {
    if (!isValidStackName(name))
      errors[`compose_stacks[${index}]`] =
        'Use lowercase letters, digits, - and _ (1–63 chars, starting with a letter or digit)'
    else if (seen.has(name)) errors[`compose_stacks[${index}]`] = 'Duplicate stack name'
    seen.add(name)
  })
  return errors
}

/** Local errors for the lifecycle sections, keyed like the server's field map. */
export function validateLifecycleForm(state: LifecycleFormState): Record<string, string> {
  const errors: Record<string, string> = validateWindow(state.windowStart, state.windowLength)
  const group = state.updateGroup.trim()
  if (group && !UPDATE_GROUP_RE.test(group))
    errors.update_group = 'Letters, digits, . _ - (max 64), starting with a letter or digit'
  const version = validateComposeVersion(state.composeVersion)
  if (version) errors.compose_version = version
  return { ...errors, ...validateStacks(cleanList(state.composeStacks), state.composeVersion) }
}

/** The lifecycle part of a Flatcar profile payload (never sent for Ubuntu). */
export function buildLifecyclePayload(state: LifecycleFormState): FlatcarLifecycleInput {
  return {
    update_source: state.updateSource === 'default' ? '' : state.updateSource,
    update_group: state.updateGroup.trim(),
    reboot_strategy: state.rebootStrategy,
    window_start: state.windowStart.trim(),
    window_length: state.windowLength.trim(),
    data_disk_enabled: state.dataDiskEnabled,
    data_fs: state.dataFs,
    compose_version: state.composeVersion.trim(),
    compose_stacks: cleanList(state.composeStacks),
  }
}

/** Returns an error for a non-empty data disk path that isn't /dev/disk/by-id/…. */
export function validateDataDisk(value: string): string | null {
  const trimmed = value.trim()
  if (!trimmed) return null
  if (DATA_DISK_RE.test(trimmed) && !trimmed.includes('..')) return null
  return 'Use a stable /dev/disk/by-id/… path, e.g. /dev/disk/by-id/ata-…'
}

/** Local errors for a machine's data disk, window override and wipe flag. */
export function validateMachineLifecycle(state: MachineLifecycleState): Record<string, string> {
  const errors: Record<string, string> = {}
  const disk = validateDataDisk(state.dataDisk)
  if (disk) errors.data_disk = disk
  const override = state.windowStartOverride.trim()
  if (override && validateWindowStart(override))
    errors.window_start_override = validateWindowStart(override) as string
  if (state.wipeDataNextInstall && !state.dataDisk.trim())
    errors.wipe_data_next_install = 'Set a data disk before arming the wipe'
  return errors
}

/** True when saving would arm the one-shot wipe: false -> true, or kept on with a different disk. */
export function isWipeArming(
  initial: { wipe: boolean; dataDisk: string },
  state: MachineLifecycleState,
): boolean {
  // An armed wipe belongs to its disk: the server disarms it when data_disk
  // changes, so keeping it checked with a new disk arms it afresh.
  return state.wipeDataNextInstall && (!initial.wipe || state.dataDisk !== initial.dataDisk)
}

/** "Sun 03:00 for 2h", or '' when the profile defines no maintenance window. */
export function describeWindow(profile: Pick<Profile, 'window_start' | 'window_length'>): string {
  if (!profile.window_start) return ''
  return `${profile.window_start} for ${profile.window_length}`
}
