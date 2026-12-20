/**
 * Profile editor form model: the editable state, its conversion from a
 * stored Profile, local validation and the per-family save payload. Kept out
 * of ProfileEditor.vue so the component stays a thin view over this logic.
 *
 * Ubuntu payloads never carry Flatcar fields and Flatcar payloads never carry
 * Ubuntu-only fields (storage, network, packages, keyboard, ...): the server
 * rejects them (002-flatcar admin-api.md). The Flatcar lifecycle fields
 * (003: updates, data disk, Compose) live in `lifecycle` (utils/lifecycle).
 */
import type {
  CloudImageProfileInput,
  FlatcarProfileInput,
  ProfileInput,
  UbuntuProfileInput,
} from '../api/profiles'
import type { FlatcarChannel, OSFamily, Profile, StorageMode, UbuntuRelease } from '../api/types'
import {
  buildCloudImagePayload,
  cloudImageFromProfile,
  emptyCloudImageForm,
  validateCloudImageForm,
  type CloudImageFormState,
} from './cloudImage'
import {
  DEFAULT_INSTALL_DISK,
  emptyFlatcarForm,
  validateFlatcarForm,
  type FlatcarFormState,
} from './flatcar'
import {
  buildLifecyclePayload,
  emptyLifecycleForm,
  lifecycleFromProfile,
  validateLifecycleForm,
  type LifecycleFormState,
} from './lifecycle'
import {
  defaultNic,
  parseNetworkConfig,
  serializeNics,
  validateNics,
  type NicForm,
} from './netplan'

export type NetworkMode = 'dhcp' | 'static' | 'advanced'

export interface ProfileFormState {
  name: string
  osFamily: OSFamily
  ubuntu_release: UbuntuRelease
  keyboardLayout: string
  timezone: string
  defaultDns: string
  storageMode: StorageMode
  storageCustom: string
  networkMode: NetworkMode
  nics: NicForm[]
  networkConfig: string
  packages: string[]
  sshKeys: string[]
  installUsername: string
  /** New plaintext password to set (empty = keep existing / none). */
  password: string
  /** Remove the currently stored password (edit only). */
  clearPassword: boolean
  /** Whether the profile being edited already has a password stored. */
  hasPassword: boolean
  lateCommands: string[]
  kernelCmdlineExtra: string
  userDataTemplate: string
  flatcar: FlatcarFormState
  lifecycle: LifecycleFormState
  cloudImage: CloudImageFormState
}

const SSH_KEY_RE = /^(ssh-(rsa|ed25519|dss)|ecdsa-sha2-\S+|sk-ssh-\S+)\s+\S+/
const INSTALL_USERNAME_RE = /^[a-z_][a-z0-9_-]{0,31}$/

export function emptyForm(): ProfileFormState {
  return {
    name: '',
    osFamily: 'ubuntu',
    ubuntu_release: 'noble',
    keyboardLayout: 'us',
    timezone: '',
    defaultDns: '',
    storageMode: 'lvm',
    storageCustom: '',
    networkMode: 'dhcp',
    nics: [defaultNic()],
    networkConfig: '',
    packages: [],
    sshKeys: [''],
    installUsername: '',
    password: '',
    clearPassword: false,
    hasPassword: false,
    lateCommands: [],
    kernelCmdlineExtra: '',
    userDataTemplate: '',
    flatcar: emptyFlatcarForm(),
    lifecycle: emptyLifecycleForm(),
    cloudImage: emptyCloudImageForm(),
  }
}

// networkFromConfig maps the parsed netplan config onto the form so editing
// round-trips cleanly (DHCP / per-NIC static / raw advanced JSON).
function networkFromConfig(config: Record<string, unknown>): Partial<ProfileFormState> {
  const parsed = parseNetworkConfig(config)
  if (parsed.mode === 'static') return { networkMode: 'static', nics: parsed.nics }
  if (parsed.mode === 'advanced') return { networkMode: 'advanced', networkConfig: parsed.raw }
  return { networkMode: 'dhcp' }
}

function flatcarFromProfile(profile: Profile): FlatcarFormState {
  return {
    channel: (profile.release as FlatcarChannel) || 'stable',
    version: profile.flatcar_version ?? '',
    installDisk: profile.install_disk || DEFAULT_INSTALL_DISK,
    firewallAllow: [...(profile.firewall_allow ?? [])],
    butaneExtra: profile.butane_extra ?? '',
  }
}

export function fromProfile(profile: Profile): ProfileFormState {
  const base = emptyForm()
  const family: OSFamily = profile.os_family || 'ubuntu'
  const ubuntuRelease =
    family === 'ubuntu' ? ((profile.release as UbuntuRelease) ?? profile.ubuntu_release) : ''
  return {
    ...base,
    name: profile.name,
    osFamily: family,
    ubuntu_release: ubuntuRelease || profile.ubuntu_release || 'noble',
    keyboardLayout: profile.keyboard_layout || 'us',
    timezone: profile.timezone ?? '',
    defaultDns: (profile.default_dns ?? []).join(', '),
    storageMode: profile.storage_layout.mode,
    storageCustom: profile.storage_layout.custom ?? '',
    packages: [...profile.packages],
    sshKeys: profile.ssh_authorized_keys.length > 0 ? [...profile.ssh_authorized_keys] : [''],
    installUsername: profile.install_username ?? '',
    hasPassword: profile.has_password ?? false,
    lateCommands: [...profile.late_commands],
    kernelCmdlineExtra: profile.kernel_cmdline_extra,
    userDataTemplate: profile.user_data_template ?? '',
    ...networkFromConfig(profile.network_config),
    flatcar: family === 'flatcar' ? flatcarFromProfile(profile) : base.flatcar,
    lifecycle: family === 'flatcar' ? lifecycleFromProfile(profile) : base.lifecycle,
    cloudImage: family === 'ubuntu_cloud' ? cloudImageFromProfile(profile) : base.cloudImage,
  }
}

export function sshKeyState(key: string): 'empty' | 'valid' | 'invalid' {
  const trimmed = key.trim()
  if (!trimmed) return 'empty'
  return SSH_KEY_RE.test(trimmed) ? 'valid' : 'invalid'
}

function cleanList(values: readonly string[]): string[] {
  return values.map((v) => v.trim()).filter(Boolean)
}

function validateAccess(form: ProfileFormState, errors: Record<string, string>): void {
  const keys = cleanList(form.sshKeys)
  const hasEffectivePassword = form.password.length > 0 || (form.hasPassword && !form.clearPassword)
  if (form.osFamily === 'flatcar') {
    // Flatcar's SSH is the only remote access path, so a key is always required.
    if (keys.length === 0)
      errors.ssh_authorized_keys =
        'Flatcar requires at least one SSH key (a password is not enough)'
  } else if (form.osFamily === 'ubuntu_cloud') {
    if (keys.length === 0)
      errors.ssh_authorized_keys =
        'At least one SSH key is required (a password only works on the console)'
  } else if (keys.length === 0 && !hasEffectivePassword) {
    errors.ssh_authorized_keys = 'Provide at least one SSH key or a login password'
  }
  if (form.installUsername && !INSTALL_USERNAME_RE.test(form.installUsername))
    errors.install_username = 'Start with a letter or underscore; use only a–z, 0–9, - or _'
}

function validateUbuntu(form: ProfileFormState, errors: Record<string, string>): void {
  if (form.storageMode === 'custom' && !form.storageCustom.trim())
    errors.storage_layout = 'Custom storage layout requires a configuration body'
  if (form.networkMode === 'static') {
    Object.assign(errors, validateNics(form.nics))
  } else if (form.networkMode === 'advanced') {
    const network = form.networkConfig.trim()
    if (network) {
      try {
        JSON.parse(network)
      } catch {
        errors.network_config = 'Network config must be valid JSON'
      }
    }
  }
}

/** Local validation, keyed by the server's field names. */
export function validateProfileForm(form: ProfileFormState): Record<string, string> {
  const errors: Record<string, string> = {}
  if (!form.name.trim()) errors.name = 'Name is required'
  validateAccess(form, errors)
  if (form.osFamily !== 'ubuntu_cloud' && form.kernelCmdlineExtra.includes('\n'))
    errors.kernel_cmdline_extra = 'Kernel cmdline must not contain newlines'
  if (form.osFamily === 'flatcar')
    Object.assign(errors, validateFlatcarForm(form.flatcar), validateLifecycleForm(form.lifecycle))
  else if (form.osFamily === 'ubuntu_cloud')
    Object.assign(errors, validateCloudImageForm(form.cloudImage))
  else validateUbuntu(form, errors)
  return errors
}

function serializeStorage(form: ProfileFormState): string {
  if (form.storageMode === 'custom')
    return JSON.stringify({ mode: 'custom', custom: form.storageCustom.trim() })
  return JSON.stringify({ mode: form.storageMode })
}

// serializeNetwork turns the friendly network form into a netplan JSON string.
// Automatic → empty (installer defaults to DHCP); Static → one ethernet per
// configured NIC; Advanced → the raw JSON verbatim.
function serializeNetwork(form: ProfileFormState): string {
  if (form.networkMode === 'dhcp') return ''
  if (form.networkMode === 'advanced') {
    const raw = form.networkConfig.trim()
    return raw ? JSON.stringify(JSON.parse(raw)) : ''
  }
  return serializeNics(form.nics)
}

function sharedPayload(form: ProfileFormState) {
  return {
    name: form.name.trim(),
    ssh_authorized_keys: cleanList(form.sshKeys),
    install_username: form.installUsername.trim(),
    ...(form.password.length > 0 ? { password: form.password } : {}),
    ...(form.clearPassword ? { clear_password: true } : {}),
    default_dns: form.defaultDns
      .split(/[,\s]+/)
      .map((s) => s.trim())
      .filter(Boolean),
    kernel_cmdline_extra: form.kernelCmdlineExtra.trim(),
  }
}

function ubuntuPayload(form: ProfileFormState): UbuntuProfileInput {
  return {
    ...sharedPayload(form),
    os_family: 'ubuntu',
    release: form.ubuntu_release,
    ubuntu_release: form.ubuntu_release,
    keyboard_layout: form.keyboardLayout,
    keyboard_variant: '',
    locale: '',
    timezone: form.timezone.trim(),
    storage_layout: serializeStorage(form),
    network_config: serializeNetwork(form),
    packages: cleanList(form.packages),
    user_data_template: form.userDataTemplate.trim() || null,
    late_commands: cleanList(form.lateCommands),
  }
}

function flatcarPayload(form: ProfileFormState): FlatcarProfileInput {
  const fc = form.flatcar
  return {
    ...sharedPayload(form),
    os_family: 'flatcar',
    release: fc.channel,
    flatcar_version: fc.version.trim(),
    install_disk: fc.installDisk.trim(),
    firewall_allow: cleanList(fc.firewallAllow),
    butane_extra: fc.butaneExtra.trim() ? fc.butaneExtra : '',
    ...buildLifecyclePayload(form.lifecycle),
  }
}

function cloudImagePayload(form: ProfileFormState): CloudImageProfileInput {
  return {
    ...sharedPayload(form),
    kernel_cmdline_extra: '', // not offered: the image has its own boot loader
    os_family: 'ubuntu_cloud',
    release: 'noble',
    ...buildCloudImagePayload(form.cloudImage),
  }
}

/** Build the create/update payload for the form's OS family. */
export function buildProfilePayload(form: ProfileFormState): ProfileInput {
  if (form.osFamily === 'flatcar') return flatcarPayload(form)
  return form.osFamily === 'ubuntu_cloud' ? cloudImagePayload(form) : ubuntuPayload(form)
}

/**
 * Messages for a list field whose errors may be indexed (`firewall_allow[1]`,
 * `compose_stacks[0]`): the list-level messages first, then each indexed one
 * prefixed with its entry, so they can all show on a single combobox.
 */
export function indexedFieldErrors(
  field: string,
  entries: readonly string[],
  keys: Iterable<string>,
  lookup: (key: string) => readonly string[],
): string[] {
  const prefix = `${field}[`
  const indexed = [...new Set(keys)].flatMap((key) => {
    if (!key.startsWith(prefix) || !key.endsWith(']')) return []
    const index = Number(key.slice(prefix.length, -1))
    if (!Number.isInteger(index) || index < 0) return []
    const entry = entries[index] ?? `entry ${index + 1}`
    return lookup(key).map((message) => `${entry}: ${message}`)
  })
  return [...lookup(field), ...indexed]
}
