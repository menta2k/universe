import { mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createVuetify } from 'vuetify'
import * as components from 'vuetify/components'
import * as directives from 'vuetify/directives'

import type { FlatcarProfileInput, UbuntuProfileInput } from '../../src/api/profiles'
import type { Profile } from '../../src/api/types'
import FlatcarFields from '../../src/components/FlatcarFields.vue'
import FlatcarLifecycleFields from '../../src/components/FlatcarLifecycleFields.vue'
import ProfileEditor from '../../src/components/ProfileEditor.vue'
import UbuntuFields from '../../src/components/UbuntuFields.vue'

interface NicVm {
  name: string
  mac: string
  dhcp: boolean
  address: string
  gateway: string
  dns: string[]
}

interface EditorVm {
  form: {
    name: string
    osFamily: 'ubuntu' | 'flatcar'
    ubuntu_release: string
    password: string
    flatcar: {
      channel: string
      version: string
      installDisk: string
      firewallAllow: string[]
      butaneExtra: string
    }
    lifecycle: {
      dataDiskEnabled: boolean
      dataFs: string
      updateSource: string
      updateGroup: string
      rebootStrategy: string
      windowStart: string
      windowLength: string
      composeVersion: string
      composeStacks: string[]
    }
    keyboardLayout: string
    timezone: string
    storageMode: string
    storageCustom: string
    networkMode: string
    nics: NicVm[]
    networkConfig: string
    packages: string[]
    sshKeys: string[]
    lateCommands: string[]
    kernelCmdlineExtra: string
    userDataTemplate: string
  }
  localErrors: Readonly<Record<string, string>>
  submit: () => void
}

class ResizeObserverStub {
  observe(): void {}
  unobserve(): void {}
  disconnect(): void {}
}

function mountEditor(props: Partial<InstanceType<typeof ProfileEditor>['$props']> = {}) {
  const vuetify = createVuetify({ components, directives })
  return mount(ProfileEditor, {
    props: {
      modelValue: true,
      mode: 'create' as const,
      ...props,
    },
    global: { plugins: [vuetify] },
  })
}

describe('components/ProfileEditor', () => {
  beforeEach(() => {
    vi.stubGlobal('ResizeObserver', ResizeObserverStub)
    vi.stubGlobal('visualViewport', new EventTarget())
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('blocks submit when no SSH key is provided', async () => {
    const wrapper = mountEditor()
    const vm = wrapper.vm as unknown as EditorVm

    vm.form.name = 'ubuntu-server'
    vm.form.sshKeys = ['']
    vm.submit()
    await wrapper.vm.$nextTick()

    expect(wrapper.emitted('save')).toBeUndefined()
    expect(vm.localErrors.ssh_authorized_keys).toContain('SSH')
  })

  it('blocks submit when custom storage has no body', async () => {
    const wrapper = mountEditor()
    const vm = wrapper.vm as unknown as EditorVm

    vm.form.name = 'ubuntu-server'
    vm.form.sshKeys = ['ssh-ed25519 AAAA']
    vm.form.storageMode = 'custom'
    vm.form.storageCustom = '   '
    vm.submit()
    await wrapper.vm.$nextTick()

    expect(wrapper.emitted('save')).toBeUndefined()
    expect(vm.localErrors.storage_layout).toContain('Custom storage')
  })

  it('blocks submit when the kernel cmdline contains a newline', async () => {
    const wrapper = mountEditor()
    const vm = wrapper.vm as unknown as EditorVm

    vm.form.name = 'ubuntu-server'
    vm.form.sshKeys = ['ssh-ed25519 AAAA']
    vm.form.kernelCmdlineExtra = 'console=ttyS0\nquiet'
    vm.submit()
    await wrapper.vm.$nextTick()

    expect(wrapper.emitted('save')).toBeUndefined()
    expect(vm.localErrors.kernel_cmdline_extra).toContain('newline')
  })

  it('blocks submit when the network config is not valid JSON', async () => {
    const wrapper = mountEditor()
    const vm = wrapper.vm as unknown as EditorVm

    vm.form.name = 'ubuntu-server'
    vm.form.sshKeys = ['ssh-ed25519 AAAA']
    vm.form.networkMode = 'advanced'
    vm.form.networkConfig = '{not json}'
    vm.submit()
    await wrapper.vm.$nextTick()

    expect(wrapper.emitted('save')).toBeUndefined()
    expect(vm.localErrors.network_config).toContain('JSON')
  })

  it('emits save with serialized JSON strings for valid input', async () => {
    const wrapper = mountEditor()
    const vm = wrapper.vm as unknown as EditorVm

    vm.form.name = '  ubuntu-server  '
    vm.form.ubuntu_release = 'jammy'
    vm.form.keyboardLayout = 'gb'
    vm.form.timezone = 'Europe/London'
    vm.form.storageMode = 'lvm'
    vm.form.networkMode = 'advanced'
    vm.form.networkConfig = '{ "version": 2 }'
    vm.form.packages = ['vim', ' ']
    vm.form.sshKeys = ['ssh-ed25519 AAAA', '']
    vm.form.lateCommands = ['echo hi', '']
    vm.form.kernelCmdlineExtra = 'console=ttyS0'
    vm.submit()
    await wrapper.vm.$nextTick()

    const saved = wrapper.emitted('save')
    expect(saved).toHaveLength(1)
    const values = saved?.[0]?.[0] as UbuntuProfileInput
    expect(values.name).toBe('ubuntu-server')
    expect(values.ubuntu_release).toBe('jammy')
    expect(values.keyboard_layout).toBe('gb')
    expect(values.timezone).toBe('Europe/London')
    expect(values.storage_layout).toBe('{"mode":"lvm"}')
    expect(values.network_config).toBe('{"version":2}')
    expect(values.packages).toEqual(['vim'])
    expect(values.ssh_authorized_keys).toEqual(['ssh-ed25519 AAAA'])
    expect(values.late_commands).toEqual(['echo hi'])
    expect(values.user_data_template).toBeNull()
  })

  it('serializes a static network into netplan', async () => {
    const wrapper = mountEditor()
    const vm = wrapper.vm as unknown as EditorVm

    vm.form.name = 'ubuntu-server'
    vm.form.sshKeys = ['ssh-ed25519 AAAA']
    vm.form.networkMode = 'static'
    vm.form.nics = [
      {
        name: 'en*',
        mac: '',
        dhcp: false,
        address: '192.168.1.50/24',
        gateway: '192.168.1.1',
        dns: ['1.1.1.1'],
      },
    ]
    vm.submit()
    await wrapper.vm.$nextTick()

    const values = wrapper.emitted('save')?.[0]?.[0] as UbuntuProfileInput
    const netplan = JSON.parse(values.network_config)
    expect(netplan.ethernets.nic0.match).toEqual({ name: 'en*' })
    expect(netplan.ethernets.nic0.addresses).toEqual(['192.168.1.50/24'])
    expect(netplan.ethernets.nic0.routes).toEqual([{ to: 'default', via: '192.168.1.1' }])
    expect(netplan.ethernets.nic0.nameservers).toEqual({ addresses: ['1.1.1.1'] })
  })

  it('serializes multiple NICs into netplan', async () => {
    const wrapper = mountEditor()
    const vm = wrapper.vm as unknown as EditorVm

    vm.form.name = 'ubuntu-server'
    vm.form.sshKeys = ['ssh-ed25519 AAAA']
    vm.form.networkMode = 'static'
    vm.form.nics = [
      {
        name: 'eno1',
        mac: '',
        dhcp: false,
        address: '10.0.0.5/24',
        gateway: '10.0.0.1',
        dns: ['10.0.0.2'],
      },
      { name: '', mac: 'AA:BB:CC:DD:EE:FF', dhcp: true, address: '', gateway: '', dns: [] },
    ]
    vm.submit()
    await wrapper.vm.$nextTick()

    const values = wrapper.emitted('save')?.[0]?.[0] as UbuntuProfileInput
    const netplan = JSON.parse(values.network_config)
    expect(netplan.ethernets.eno1).toEqual({
      addresses: ['10.0.0.5/24'],
      routes: [{ to: 'default', via: '10.0.0.1' }],
      nameservers: { addresses: ['10.0.0.2'] },
    })
    expect(netplan.ethernets.nic1).toEqual({
      match: { macaddress: 'aa:bb:cc:dd:ee:ff' },
      dhcp4: true,
    })
  })

  it('blocks a static network with an invalid address', async () => {
    const wrapper = mountEditor()
    const vm = wrapper.vm as unknown as EditorVm

    vm.form.name = 'ubuntu-server'
    vm.form.sshKeys = ['ssh-ed25519 AAAA']
    vm.form.networkMode = 'static'
    vm.form.nics = [
      { name: 'en*', mac: '', dhcp: false, address: 'not-an-ip', gateway: '', dns: [] },
    ]
    vm.submit()
    await wrapper.vm.$nextTick()

    expect(wrapper.emitted('save')).toBeUndefined()
    expect(vm.localErrors.nic_0_address).toContain('192.168')
  })

  it('blocks duplicate interface names and invalid MACs', async () => {
    const wrapper = mountEditor()
    const vm = wrapper.vm as unknown as EditorVm

    vm.form.name = 'ubuntu-server'
    vm.form.sshKeys = ['ssh-ed25519 AAAA']
    vm.form.networkMode = 'static'
    vm.form.nics = [
      { name: 'eno1', mac: '', dhcp: true, address: '', gateway: '', dns: [] },
      { name: 'eno1', mac: 'nope', dhcp: true, address: '', gateway: '', dns: [] },
    ]
    vm.submit()
    await wrapper.vm.$nextTick()

    expect(wrapper.emitted('save')).toBeUndefined()
    expect(vm.localErrors.nic_1_name).toContain('twice')
    expect(vm.localErrors.nic_1_mac).toContain('MAC')
  })

  it('round-trips a multi-NIC profile back into the static form', async () => {
    const networkConfig = {
      version: 2,
      ethernets: {
        eno1: {
          addresses: ['10.0.0.5/24'],
          routes: [{ to: 'default', via: '10.0.0.1' }],
          nameservers: { addresses: ['10.0.0.2'] },
        },
        nic1: { match: { macaddress: 'aa:bb:cc:dd:ee:ff' }, dhcp4: true },
      },
    }
    const wrapper = mountEditor({
      mode: 'edit' as const,
      initial: {
        id: 'p1',
        name: 'multi-nic',
        ubuntu_release: 'noble' as const,
        keyboard_layout: 'us',
        keyboard_variant: '',
        locale: '',
        timezone: '',
        storage_layout: { mode: 'lvm' as const },
        network_config: networkConfig,
        packages: [],
        ssh_authorized_keys: ['ssh-ed25519 AAAA'],
        user_data_template: null,
        late_commands: [],
        kernel_cmdline_extra: '',
        created_at: '',
        updated_at: '',
      } as never,
    })
    await wrapper.vm.$nextTick()
    const vm = wrapper.vm as unknown as EditorVm

    expect(vm.form.networkMode).toBe('static')
    expect(vm.form.nics).toHaveLength(2)
    expect(vm.form.nics[0]).toMatchObject({ name: 'eno1', dhcp: false, address: '10.0.0.5/24' })
    expect(vm.form.nics[1]).toMatchObject({ mac: 'aa:bb:cc:dd:ee:ff', dhcp: true })
  })

  it('serializes custom storage with its body', async () => {
    const wrapper = mountEditor()
    const vm = wrapper.vm as unknown as EditorVm

    vm.form.name = 'ubuntu-server'
    vm.form.sshKeys = ['ssh-ed25519 AAAA']
    vm.form.storageMode = 'custom'
    vm.form.storageCustom = 'config: {}'
    vm.submit()
    await wrapper.vm.$nextTick()

    const values = wrapper.emitted('save')?.[0]?.[0] as UbuntuProfileInput
    expect(values.storage_layout).toBe('{"mode":"custom","custom":"config: {}"}')
  })
})

const UBUNTU_ONLY_KEYS = [
  'ubuntu_release',
  'storage_layout',
  'network_config',
  'packages',
  'late_commands',
  'user_data_template',
  'keyboard_layout',
  'keyboard_variant',
  'locale',
  'timezone',
] as const

const FLATCAR_ONLY_KEYS = [
  'flatcar_version',
  'install_disk',
  'firewall_allow',
  'butane_extra',
  'update_source',
  'update_group',
  'reboot_strategy',
  'window_start',
  'window_length',
  'data_disk_enabled',
  'data_fs',
  'compose_version',
  'compose_stacks',
]

function flatcarProfile(): Profile {
  return {
    id: 'p-fc',
    name: 'k8s-node',
    version: 1,
    os_family: 'flatcar',
    release: 'beta',
    ubuntu_release: '',
    flatcar_version: '4081.2.0',
    install_disk: '/dev/nvme0n1',
    firewall_allow: ['tcp/6443'],
    butane_extra: 'variant: flatcar',
    cloud_image_version: '',
    data_mount: '',
    guest_agent: false,
    update_source: 'disabled',
    update_group: 'canary',
    reboot_strategy: 'off',
    window_start: 'Sun 03:00',
    window_length: '2h',
    data_disk_enabled: true,
    data_fs: 'xfs',
    compose_version: '5.8.1',
    compose_stacks: ['web'],
    keyboard_layout: '',
    keyboard_variant: '',
    locale: '',
    timezone: '',
    storage_layout: { mode: 'lvm' },
    network_config: {},
    packages: [],
    ssh_authorized_keys: ['ssh-ed25519 AAAA'],
    user_data_template: null,
    late_commands: [],
    kernel_cmdline_extra: '',
    install_username: '',
    has_password: false,
    created_at: '',
    updated_at: '',
    default_dns: [],
    assigned_machines: 0,
  }
}

function byTestId(id: string): HTMLElement | null {
  return document.querySelector(`[data-testid="${id}"]`)
}

describe('components/ProfileEditor (flatcar)', () => {
  let wrapper: ReturnType<typeof mountEditor> | null = null

  beforeEach(() => {
    // Dialogs teleport to <body>; drop any left behind by earlier suites.
    document.body.innerHTML = ''
    vi.stubGlobal('ResizeObserver', ResizeObserverStub)
    vi.stubGlobal('visualViewport', new EventTarget())
  })

  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
    vi.unstubAllGlobals()
  })

  async function mountFlatcar(props: Parameters<typeof mountEditor>[0] = {}) {
    wrapper = mountEditor(props)
    const vm = wrapper.vm as unknown as EditorVm
    vm.form.osFamily = 'flatcar'
    await wrapper.vm.$nextTick()
    return { w: wrapper, vm }
  }

  it('shows the Ubuntu sections by default and no Flatcar fields', () => {
    wrapper = mountEditor()
    expect(wrapper.findComponent(UbuntuFields).exists()).toBe(true)
    expect(wrapper.findComponent(FlatcarFields).exists()).toBe(false)
  })

  it('selecting Flatcar hides the Ubuntu sections and shows the Flatcar fields', async () => {
    const { w } = await mountFlatcar()

    expect(w.findComponent(UbuntuFields).exists()).toBe(false)
    expect(w.findComponent(FlatcarFields).exists()).toBe(true)
    for (const id of [
      'field-flatcar-channel',
      'field-flatcar-version',
      'field-install-disk',
      'field-firewall',
      'field-butane',
    ])
      expect(byTestId(id), id).not.toBeNull()
    expect(byTestId('field-storage-mode')).toBeNull()
    expect(byTestId('field-packages')).toBeNull()
    expect(byTestId('field-keyboard')).toBeNull()
  })

  it('marks the SSH keys field required for Flatcar, even with a password', async () => {
    const { w, vm } = await mountFlatcar()
    expect(byTestId('ssh-keys-label')?.textContent).toMatch(/required/i)

    vm.form.name = 'k8s-node'
    vm.form.sshKeys = ['']
    vm.form.password = 'secret-pass'
    vm.submit()
    await w.vm.$nextTick()

    expect(w.emitted('save')).toBeUndefined()
    expect(vm.localErrors.ssh_authorized_keys).toMatch(/Flatcar/)
  })

  it('does not mark SSH keys required for Ubuntu', () => {
    wrapper = mountEditor()
    expect(byTestId('ssh-keys-label')?.textContent).not.toMatch(/required/i)
  })

  it('disables the OS selector when editing and loads the Flatcar fields', async () => {
    wrapper = mountEditor({ mode: 'edit' as const, initial: flatcarProfile() })
    await wrapper.vm.$nextTick()
    const vm = wrapper.vm as unknown as EditorVm

    expect(vm.form.osFamily).toBe('flatcar')
    expect(vm.form.flatcar).toMatchObject({
      channel: 'beta',
      version: '4081.2.0',
      installDisk: '/dev/nvme0n1',
      firewallAllow: ['tcp/6443'],
      butaneExtra: 'variant: flatcar',
    })
    const buttons = byTestId('field-os-family')?.querySelectorAll('button') ?? []
    expect(buttons.length).toBe(3)
    buttons.forEach((b) => expect(b.hasAttribute('disabled')).toBe(true))
  })

  it('keeps the OS selector enabled when creating', () => {
    wrapper = mountEditor()
    const buttons = byTestId('field-os-family')?.querySelectorAll('button') ?? []
    expect(buttons.length).toBe(3)
    buttons.forEach((b) => expect(b.hasAttribute('disabled')).toBe(false))
  })

  it('emits a Flatcar payload without any Ubuntu-only field', async () => {
    const { w, vm } = await mountFlatcar()
    vm.form.name = ' k8s-node '
    vm.form.sshKeys = ['ssh-ed25519 AAAA']
    vm.form.flatcar.channel = 'beta'
    vm.form.flatcar.version = '4081.2.0'
    vm.form.flatcar.installDisk = '/dev/disk/by-id/nvme-a'
    vm.form.flatcar.firewallAllow = ['tcp/6443', ' udp/30000-32767 ']
    vm.form.flatcar.butaneExtra = 'variant: flatcar\n'
    vm.submit()
    await w.vm.$nextTick()

    const values = w.emitted('save')?.[0]?.[0] as FlatcarProfileInput
    expect(values).toBeDefined()
    expect(values).toMatchObject({
      name: 'k8s-node',
      os_family: 'flatcar',
      release: 'beta',
      flatcar_version: '4081.2.0',
      install_disk: '/dev/disk/by-id/nvme-a',
      firewall_allow: ['tcp/6443', 'udp/30000-32767'],
      butane_extra: 'variant: flatcar\n',
      ssh_authorized_keys: ['ssh-ed25519 AAAA'],
    })
    for (const key of UBUNTU_ONLY_KEYS) expect(values, key).not.toHaveProperty(key)
  })

  it('emits an Ubuntu payload without any Flatcar-only field', async () => {
    wrapper = mountEditor()
    const vm = wrapper.vm as unknown as EditorVm
    vm.form.name = 'web'
    vm.form.sshKeys = ['ssh-ed25519 AAAA']
    vm.form.ubuntu_release = 'jammy'
    vm.submit()
    await wrapper.vm.$nextTick()

    const values = wrapper.emitted('save')?.[0]?.[0] as UbuntuProfileInput
    expect(values.os_family).toBe('ubuntu')
    expect(values.release).toBe('jammy')
    for (const key of FLATCAR_ONLY_KEYS) expect(values, key).not.toHaveProperty(key)
  })

  it('validates the install disk, version and firewall entries locally', async () => {
    const { w, vm } = await mountFlatcar()
    vm.form.name = 'k8s-node'
    vm.form.sshKeys = ['ssh-ed25519 AAAA']
    vm.form.flatcar.installDisk = '/dev/../etc/passwd'
    vm.form.flatcar.version = 'latest'
    vm.form.flatcar.firewallAllow = ['tcp/6443', 'http/80', 'udp/70000', 'tcp/900-800']
    vm.submit()
    await w.vm.$nextTick()

    expect(w.emitted('save')).toBeUndefined()
    expect(vm.localErrors.install_disk).toMatch(/\/dev/)
    expect(vm.localErrors.flatcar_version).toBeDefined()
    expect(vm.localErrors['firewall_allow[0]']).toBeUndefined()
    expect(vm.localErrors['firewall_allow[1]']).toMatch(/tcp|udp/)
    expect(vm.localErrors['firewall_allow[2]']).toBeDefined()
    expect(vm.localErrors['firewall_allow[3]']).toBeDefined()
  })

  it('defaults the install disk to /dev/sda', async () => {
    const { vm } = await mountFlatcar()
    expect(vm.form.flatcar.installDisk).toBe('/dev/sda')
  })

  it('maps server field errors onto butane_extra and firewall_allow[n]', async () => {
    const { w } = await mountFlatcar({
      serverErrors: {
        butane_extra: 'conflicts with the managed sshd config',
        'firewall_allow[1]': 'port out of range',
        install_disk: 'must be an absolute /dev path',
      },
    })
    const fields = w.findComponent(FlatcarFields)
    const errors = fields.props('errors') as Record<string, readonly string[]>
    expect(errors.butane_extra).toEqual(['conflicts with the managed sshd config'])
    expect(errors.install_disk).toEqual(['must be an absolute /dev path'])
    expect(errors.firewall_allow.join(' ')).toContain('port out of range')

    expect(byTestId('field-butane')?.closest('.v-input')?.textContent).toContain(
      'conflicts with the managed sshd config',
    )
    expect(byTestId('field-firewall')?.closest('.v-input')?.textContent).toContain(
      'port out of range',
    )
  })
})

describe('components/ProfileEditor (flatcar lifecycle)', () => {
  let wrapper: ReturnType<typeof mountEditor> | null = null

  beforeEach(() => {
    document.body.innerHTML = ''
    vi.stubGlobal('ResizeObserver', ResizeObserverStub)
    vi.stubGlobal('visualViewport', new EventTarget())
  })

  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
    vi.unstubAllGlobals()
  })

  async function mountFlatcar(props: Parameters<typeof mountEditor>[0] = {}) {
    wrapper = mountEditor(props)
    const vm = wrapper.vm as unknown as EditorVm
    vm.form.osFamily = 'flatcar'
    vm.form.name = 'k8s-node'
    vm.form.sshKeys = ['ssh-ed25519 AAAA']
    await wrapper.vm.$nextTick()
    return { w: wrapper, vm }
  }

  function lifecycleErrors(w: NonNullable<typeof wrapper>): Record<string, readonly string[]> {
    return w.findComponent(FlatcarLifecycleFields).props('errors') as Record<
      string,
      readonly string[]
    >
  }

  // --- T022: Data disk ---
  it('shows the Data disk section only for Flatcar', async () => {
    wrapper = mountEditor()
    expect(byTestId('section-data-disk')).toBeNull()
    expect(wrapper.findComponent(FlatcarLifecycleFields).exists()).toBe(false)

    const vm = wrapper.vm as unknown as EditorVm
    vm.form.osFamily = 'flatcar'
    await wrapper.vm.$nextTick()
    expect(byTestId('section-data-disk')).not.toBeNull()
    expect(byTestId('field-data-disk-enabled')).not.toBeNull()
  })

  it('defaults the data filesystem to ext4 and shows it once the data disk is enabled', async () => {
    const { w, vm } = await mountFlatcar()
    expect(vm.form.lifecycle.dataDiskEnabled).toBe(false)
    expect(vm.form.lifecycle.dataFs).toBe('ext4')
    expect(byTestId('field-data-fs')).toBeNull()

    vm.form.lifecycle.dataDiskEnabled = true
    await w.vm.$nextTick()
    expect(byTestId('field-data-fs')?.closest('.v-input')?.textContent).toContain('ext4')

    vm.submit()
    await w.vm.$nextTick()
    const values = w.emitted('save')?.[0]?.[0] as FlatcarProfileInput
    expect(values).toMatchObject({ data_disk_enabled: true, data_fs: 'ext4' })
  })

  it('loads the lifecycle fields when editing a Flatcar profile', async () => {
    wrapper = mountEditor({ mode: 'edit' as const, initial: flatcarProfile() })
    await wrapper.vm.$nextTick()
    const vm = wrapper.vm as unknown as EditorVm
    expect(vm.form.lifecycle).toEqual({
      dataDiskEnabled: true,
      dataFs: 'xfs',
      updateSource: 'disabled',
      updateGroup: 'canary',
      rebootStrategy: 'off',
      windowStart: 'Sun 03:00',
      windowLength: '2h',
      composeVersion: '5.8.1',
      composeStacks: ['web'],
    })
  })

  // --- T041: Updates & maintenance ---
  it('renders the Updates & maintenance section with a source select', async () => {
    const { w } = await mountFlatcar()
    expect(byTestId('section-updates')?.textContent).toContain('Updates & maintenance')
    const source = w
      .findAllComponents({ name: 'VSelect' })
      .find((c) => c.attributes('data-testid') === 'field-update-source')
    expect(source).toBeDefined()
    const items = source?.props('items') as { value: string }[]
    expect(items.map((i) => i.value)).toEqual(['default', 'internal', 'public', 'disabled'])
    expect(source?.props('modelValue')).toBe('default')
  })

  it('notes that a public update source needs internet access', async () => {
    const { w, vm } = await mountFlatcar()
    expect(byTestId('public-source-note')).toBeNull()

    vm.form.lifecycle.updateSource = 'public'
    await w.vm.$nextTick()
    expect(byTestId('public-source-note')?.textContent).toMatch(
      /update source is public: hosts need internet access/i,
    )
  })

  it('validates the window start and length as a pair', async () => {
    const { w, vm } = await mountFlatcar()
    vm.form.lifecycle.windowStart = 'Sun 03:00'
    vm.submit()
    await w.vm.$nextTick()
    expect(w.emitted('save')).toBeUndefined()
    expect(vm.localErrors.window_length).toMatch(/required/i)
    expect(byTestId('field-window-length')?.closest('.v-input')?.textContent).toMatch(/required/i)

    vm.form.lifecycle.windowStart = ''
    vm.form.lifecycle.windowLength = '2h'
    await w.vm.$nextTick()
    expect(vm.localErrors.window_start).toMatch(/required/i)

    vm.form.lifecycle.windowStart = 'Sun 03:00'
    vm.form.lifecycle.windowLength = '10m'
    await w.vm.$nextTick()
    expect(vm.localErrors.window_length).toMatch(/30m and 168h/)
  })

  it('emits the update and window settings in the Flatcar payload', async () => {
    const { w, vm } = await mountFlatcar()
    vm.form.lifecycle.updateSource = 'internal'
    vm.form.lifecycle.updateGroup = ' canary '
    vm.form.lifecycle.rebootStrategy = 'off'
    vm.form.lifecycle.windowStart = 'thu 04:00'
    vm.form.lifecycle.windowLength = '90m'
    vm.submit()
    await w.vm.$nextTick()

    const values = w.emitted('save')?.[0]?.[0] as FlatcarProfileInput
    expect(values).toMatchObject({
      update_source: 'internal',
      update_group: 'canary',
      reboot_strategy: 'off',
      window_start: 'thu 04:00',
      window_length: '90m',
      compose_version: '',
      compose_stacks: [],
    })
  })

  it('sends an empty update source for the default', async () => {
    const { w, vm } = await mountFlatcar()
    vm.submit()
    await w.vm.$nextTick()
    const values = w.emitted('save')?.[0]?.[0] as FlatcarProfileInput
    expect(values.update_source).toBe('')
    expect(values.reboot_strategy).toBe('reboot')
  })

  it('shows server errors on the update source and window fields', async () => {
    const { w } = await mountFlatcar({
      serverErrors: {
        update_source: 'internal update server is not configured',
        window_length: 'must be between 30m and 168h',
      },
    })
    expect(lifecycleErrors(w).update_source).toEqual(['internal update server is not configured'])
    expect(byTestId('field-update-source')?.closest('.v-input')?.textContent).toContain(
      'internal update server is not configured',
    )
    expect(lifecycleErrors(w).window_length).toEqual(['must be between 30m and 168h'])
  })

  // --- T056: Compose ---
  it('feeds the Compose version select from the mirrored versions', async () => {
    const { w, vm } = await mountFlatcar({ composeVersions: ['5.8.1', '5.7.0'] })
    const select = w
      .findAllComponents({ name: 'VSelect' })
      .find((c) => c.attributes('data-testid') === 'field-compose-version')
    expect(select?.props('items')).toEqual(['5.8.1', '5.7.0'])
    expect(select?.props('modelValue')).toBeNull()

    select?.vm.$emit('update:modelValue', '5.7.0')
    await w.vm.$nextTick()
    expect(vm.form.lifecycle.composeVersion).toBe('5.7.0')

    select?.vm.$emit('update:modelValue', null)
    await w.vm.$nextTick()
    expect(vm.form.lifecycle.composeVersion).toBe('')
  })

  it('keeps a stored Compose version selectable even if it is no longer mirrored', async () => {
    wrapper = mountEditor({
      mode: 'edit' as const,
      initial: flatcarProfile(),
      composeVersions: ['5.9.0'],
    })
    await wrapper.vm.$nextTick()
    const select = wrapper
      .findAllComponents({ name: 'VSelect' })
      .find((c) => c.attributes('data-testid') === 'field-compose-version')
    expect(select?.props('items')).toEqual(['5.8.1', '5.9.0'])
  })

  it('trims the stacks from the combobox and emits them with the Compose version', async () => {
    const { w, vm } = await mountFlatcar({ composeVersions: ['5.8.1'] })
    const combo = w
      .findAllComponents({ name: 'VCombobox' })
      .find((c) => c.attributes('data-testid') === 'field-compose-stacks')
    combo?.vm.$emit('update:modelValue', [' web ', 'db', ''])
    vm.form.lifecycle.composeVersion = '5.8.1'
    await w.vm.$nextTick()
    expect(vm.form.lifecycle.composeStacks).toEqual(['web', 'db'])

    vm.submit()
    await w.vm.$nextTick()
    const values = w.emitted('save')?.[0]?.[0] as FlatcarProfileInput
    expect(values).toMatchObject({ compose_version: '5.8.1', compose_stacks: ['web', 'db'] })
  })

  it('reports invalid and duplicate stacks locally with their index', async () => {
    const { w, vm } = await mountFlatcar()
    vm.form.lifecycle.composeVersion = '5.8.1'
    vm.form.lifecycle.composeStacks = ['web', 'Bad Name', 'web']
    vm.submit()
    await w.vm.$nextTick()

    expect(w.emitted('save')).toBeUndefined()
    expect(vm.localErrors['compose_stacks[1]']).toMatch(/lowercase/)
    expect(vm.localErrors['compose_stacks[2]']).toMatch(/duplicate/i)
    const stacks = lifecycleErrors(w).compose_stacks.join(' | ')
    expect(stacks).toContain('Bad Name: ')
    expect(stacks).toMatch(/web: Duplicate/)
  })

  it('requires a Compose version for stacks', async () => {
    const { w, vm } = await mountFlatcar()
    vm.form.lifecycle.composeStacks = ['web']
    vm.submit()
    await w.vm.$nextTick()
    expect(w.emitted('save')).toBeUndefined()
    expect(vm.localErrors.compose_stacks).toMatch(/Compose version/)
  })

  it('maps server compose_stacks[n] and compose_version errors onto the Compose fields', async () => {
    wrapper = mountEditor({
      mode: 'edit' as const,
      initial: { ...flatcarProfile(), compose_stacks: ['web', 'db'] },
      serverErrors: {
        'compose_stacks[1]': 'duplicate',
        compose_stacks: 'requires compose_version',
        compose_version: 'not mirrored; available: 5.8.1, 5.7.0',
      },
    })
    await wrapper.vm.$nextTick()
    const errors = lifecycleErrors(wrapper)
    expect(errors.compose_stacks).toEqual(['requires compose_version', 'db: duplicate'])
    expect(errors.compose_version).toEqual(['not mirrored; available: 5.8.1, 5.7.0'])
    expect(byTestId('field-compose-stacks')?.closest('.v-input')?.textContent).toContain(
      'db: duplicate',
    )
  })

  it('notes that published container ports bypass firewall_allow', async () => {
    await mountFlatcar()
    expect(byTestId('compose-ports-note')?.textContent).toMatch(/bypass\s+firewall_allow/)
  })
})
