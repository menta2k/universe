/**
 * Machine dialog form model: the editable state, its conversion from the
 * initial values, local validation (MAC, hostname, IPv4, network override,
 * and the Flatcar lifecycle fields) and the emitted values. Kept out of
 * MachineDialog.vue so the component stays a thin view over this logic.
 */
import type { CreateMachineInput, UpdateMachineInput } from '../api/machines'
import type { Firmware, InstallNetwork } from '../api/types'
import {
  emptyMachineLifecycle,
  validateMachineLifecycle,
  type MachineLifecycleState,
} from './lifecycle'
import {
  type NicForm,
  CIDR_RE,
  IPV4_RE,
  defaultNic,
  parseNetworkConfig,
  serializeNics,
  validateNics,
} from './netplan'

export interface MachineFormValues {
  readonly mac: string
  readonly name: string
  readonly firmware: Firmware
  readonly profile_id: string
  readonly reservation_ip: string
  readonly notes: string
  /** Per-machine netplan override as a JSON string; empty means "inherit profile". */
  readonly network_config: string
  /** Friendly production network; address "" means not configured. */
  readonly install_network: InstallNetwork
  /** Flatcar data disk (/dev/disk/by-id/…); '' = none. */
  readonly data_disk: string
  /** Maintenance-window start override; '' = the profile's. */
  readonly window_start_override: string
  /** One-shot wipe of the data disk on the next install (edit only). */
  readonly wipe_data_next_install: boolean
  /** SSH public keys for this machine only, added to the profile's keys. */
  readonly ssh_authorized_keys: readonly string[]
}

/** Network modes: inherit the profile, the friendly production form, or raw netplan. */
export type MachineNetworkMode = 'inherit' | 'production' | 'static' | 'advanced'

/** Mutable local edit state; v-select `clearable` may set profile_id to null. */
export interface MachineFormState {
  mac: string
  name: string
  firmware: Firmware
  profile_id: string | null
  reservation_ip: string
  notes: string
  networkMode: MachineNetworkMode
  nics: NicForm[]
  networkAdvanced: string
  prodAddress: string
  prodGateway: string
  prodDns: string
  lifecycle: MachineLifecycleState
  /** Extra SSH public keys, one per line. */
  sshKeys: string
}

/** An OpenSSH public key line: a known key type, then the base64 key. */
const SSH_KEY_REGEX =
  /^(ssh-(ed25519|rsa|dss)|ecdsa-sha2-nistp(256|384|521)|sk-(ssh-ed25519|ecdsa-sha2-nistp256)@openssh\.com)\s+\S+/

/** Splits the keys textarea into trimmed, non-empty lines. */
export function parseSshKeys(text: string): string[] {
  return text
    .split(/\r?\n/)
    .map((l) => l.trim())
    .filter(Boolean)
}

/** Reports the first line that is not an SSH public key, or ''. */
export function validateSshKeys(text: string): string {
  const keys = parseSshKeys(text)
  for (const [i, k] of keys.entries()) {
    if (k.includes('PRIVATE KEY'))
      return `Line ${i + 1} is a private key: paste the public key (the .pub file)`
    if (!SSH_KEY_REGEX.test(k))
      return `Line ${i + 1} is not an SSH public key (it should start with ssh-ed25519, ssh-rsa, ecdsa-sha2-… or sk-…)`
  }
  return ''
}

const MAC_REGEX = /^[0-9a-f]{2}(:[0-9a-f]{2}){5}$/i
const HOSTNAME_REGEX =
  /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$/i
const IPV4_REGEX = /^(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)(\.(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){3}$/

export const FIRMWARE_OPTIONS: readonly { title: string; value: Firmware }[] = [
  { title: 'BIOS', value: 'bios' },
  { title: 'UEFI x64', value: 'uefi_x64' },
  { title: 'Unknown', value: 'unknown' },
]

export const NETWORK_MODE_OPTIONS: readonly { title: string; value: MachineNetworkMode }[] = [
  { title: 'Inherit from profile', value: 'inherit' },
  { title: 'Production network (2-NIC install)', value: 'production' },
  { title: 'Override interfaces', value: 'static' },
  { title: 'Advanced (netplan JSON)', value: 'advanced' },
]

export function emptyMachineForm(): MachineFormState {
  return {
    mac: '',
    name: '',
    firmware: 'uefi_x64',
    profile_id: '',
    reservation_ip: '',
    notes: '',
    networkMode: 'inherit',
    nics: [defaultNic()],
    networkAdvanced: '',
    prodAddress: '',
    prodGateway: '',
    prodDns: '',
    lifecycle: emptyMachineLifecycle(),
    sshKeys: '',
  }
}

/** Applies a raw netplan override string to the state (static / advanced modes). */
function applyNetworkOverride(state: MachineFormState, networkConfig: string | undefined): void {
  const raw = (networkConfig ?? '').trim()
  if (!raw) return
  try {
    const parsed = parseNetworkConfig(JSON.parse(raw))
    if (parsed.mode === 'static') {
      state.networkMode = 'static'
      state.nics = parsed.nics.length > 0 ? parsed.nics : [defaultNic()]
    } else if (parsed.mode === 'advanced') {
      state.networkMode = 'advanced'
      state.networkAdvanced = parsed.raw
    }
    // parsed.mode === 'dhcp' only for an empty object, i.e. no real override.
  } catch {
    state.networkMode = 'advanced'
    state.networkAdvanced = raw
  }
}

/** Builds edit state from initial values, parsing the network override string. */
export function machineFormFromInitial(initial?: Partial<MachineFormValues>): MachineFormState {
  const base = emptyMachineForm()
  if (!initial) return base
  const {
    network_config,
    install_network,
    data_disk,
    window_start_override,
    wipe_data_next_install,
    ssh_authorized_keys,
    ...rest
  } = initial
  const state: MachineFormState = {
    ...base,
    ...rest,
    lifecycle: {
      dataDisk: data_disk ?? '',
      windowStartOverride: window_start_override ?? '',
      wipeDataNextInstall: wipe_data_next_install ?? false,
    },
    sshKeys: (ssh_authorized_keys ?? []).join('\n'),
  }
  // A configured production network takes precedence over a raw override.
  if (install_network && install_network.address) {
    state.networkMode = 'production'
    state.prodAddress = install_network.address
    state.prodGateway = install_network.gateway
    state.prodDns = (install_network.dns ?? []).join(', ')
    return state
  }
  applyNetworkOverride(state, network_config)
  return state
}

/** Serialises the raw netplan override ('' = inherit / production handled separately). */
function serializeNetworkOverride(state: MachineFormState): string {
  if (state.networkMode === 'static') return serializeNics(state.nics)
  if (state.networkMode === 'advanced') return state.networkAdvanced.trim()
  return ''
}

/** Builds the production network payload ('' address = not configured / cleared). */
function productionNetwork(state: MachineFormState): InstallNetwork {
  if (state.networkMode !== 'production') return { address: '', gateway: '', dns: [] }
  return {
    address: state.prodAddress.trim(),
    gateway: state.prodGateway.trim(),
    dns: state.prodDns
      .split(/[,\s]+/)
      .map((s) => s.trim())
      .filter(Boolean),
  }
}

function validateNetwork(state: MachineFormState, errors: Record<string, string>): void {
  if (state.networkMode === 'production') {
    if (!CIDR_RE.test(state.prodAddress.trim()))
      errors.prod_address = 'Enter an address in CIDR form, e.g. 10.0.0.10/24'
    if (state.prodGateway.trim() && !IPV4_RE.test(state.prodGateway.trim()))
      errors.prod_gateway = 'Enter a valid IPv4 gateway'
  } else if (state.networkMode === 'static') {
    Object.assign(errors, validateNics(state.nics))
  } else if (state.networkMode === 'advanced' && state.networkAdvanced.trim()) {
    try {
      JSON.parse(state.networkAdvanced)
    } catch {
      errors.network_config = 'Network override must be valid JSON'
    }
  }
}

/**
 * Local validation keyed by field name. Registering an unknown boot needs a
 * profile and has no network or lifecycle fields.
 */
export function validateMachineForm(
  state: MachineFormState,
  registerUnknown: boolean,
): Record<string, string> {
  const errors: Record<string, string> = {}
  if (!state.mac.trim()) errors.mac = 'MAC address is required'
  else if (!MAC_REGEX.test(state.mac.trim())) errors.mac = 'Enter a MAC like aa:bb:cc:dd:ee:ff'
  if (!state.name.trim()) errors.name = 'Name is required'
  else if (!HOSTNAME_REGEX.test(state.name.trim()))
    errors.name = 'Enter a valid hostname (letters, digits, hyphens)'
  if (state.reservation_ip.trim() && !IPV4_REGEX.test(state.reservation_ip.trim()))
    errors.reservation_ip = 'Enter a valid IPv4 address'
  if (registerUnknown && !state.profile_id)
    errors.profile_id = 'Profile is required when registering from an unknown boot'
  validateNetwork(state, errors)
  if (!registerUnknown) {
    Object.assign(errors, validateMachineLifecycle(state.lifecycle))
    const keyError = validateSshKeys(state.sshKeys)
    if (keyError) errors.ssh_authorized_keys = keyError
  }
  return errors
}

/** The normalised values the dialog emits on save. */
export function buildMachineValues(state: MachineFormState): MachineFormValues {
  return {
    mac: state.mac.trim().toLowerCase(),
    name: state.name.trim(),
    firmware: state.firmware,
    profile_id: state.profile_id ?? '',
    reservation_ip: state.reservation_ip.trim(),
    notes: state.notes.trim(),
    network_config: serializeNetworkOverride(state),
    install_network: productionNetwork(state),
    data_disk: state.lifecycle.dataDisk.trim(),
    window_start_override: state.lifecycle.windowStartOverride.trim(),
    wipe_data_next_install: state.lifecycle.wipeDataNextInstall,
    ssh_authorized_keys: parseSshKeys(state.sshKeys),
  }
}

/** PATCH body for an edit: every editable field, so clearing one is sent too. */
export function toUpdateMachineInput(values: MachineFormValues): UpdateMachineInput {
  return {
    name: values.name,
    profile_id: values.profile_id,
    reservation_ip: values.reservation_ip,
    notes: values.notes,
    network_config: values.network_config,
    install_network: values.install_network,
    data_disk: values.data_disk,
    window_start_override: values.window_start_override,
    wipe_data_next_install: values.wipe_data_next_install,
    ssh_authorized_keys: { keys: values.ssh_authorized_keys },
  }
}

/** POST body for a new machine: empty optional fields are omitted. */
export function toCreateMachineInput(values: MachineFormValues): CreateMachineInput {
  return {
    mac: values.mac,
    name: values.name,
    firmware: values.firmware,
    profile_id: values.profile_id || undefined,
    reservation_ip: values.reservation_ip || undefined,
    notes: values.notes || undefined,
    network_config: values.network_config || undefined,
    install_network: values.install_network.address ? values.install_network : undefined,
    data_disk: values.data_disk || undefined,
    window_start_override: values.window_start_override || undefined,
    ssh_authorized_keys: values.ssh_authorized_keys.length ? values.ssh_authorized_keys : undefined,
  }
}
