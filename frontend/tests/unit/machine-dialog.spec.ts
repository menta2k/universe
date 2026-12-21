import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createVuetify } from 'vuetify'
import * as components from 'vuetify/components'
import * as directives from 'vuetify/directives'

import { listProfiles } from '../../src/api/profiles'
import type { Profile } from '../../src/api/types'
import ConfirmDialog from '../../src/components/ConfirmDialog.vue'
import MachineDialog from '../../src/components/MachineDialog.vue'
import type { MachineFormValues } from '../../src/components/MachineDialog.vue'

vi.mock('../../src/api/profiles', () => ({
  listProfiles: vi.fn().mockResolvedValue([]),
}))

/** Shape exposed by the component via defineExpose for tests. */
interface DialogVm {
  form: {
    mac: string
    name: string
    firmware: string
    profile_id: string | null
    reservation_ip: string
    notes: string
    networkMode: string
    prodAddress: string
    prodGateway: string
    networkAdvanced: string
    lifecycle: { dataDisk: string; windowStartOverride: string; wipeDataNextInstall: boolean }
  }
  localErrors: Readonly<Record<string, string>>
  submit: () => void
  confirmWipeOpen: boolean
}

class ResizeObserverStub {
  observe(): void {}
  unobserve(): void {}
  disconnect(): void {}
}

function mountDialog(props: Partial<InstanceType<typeof MachineDialog>['$props']> = {}) {
  const vuetify = createVuetify({ components, directives })
  return mount(MachineDialog, {
    props: {
      modelValue: true,
      mode: 'create' as const,
      ...props,
    },
    global: { plugins: [vuetify] },
  })
}

describe('components/MachineDialog', () => {
  beforeEach(() => {
    vi.stubGlobal('ResizeObserver', ResizeObserverStub)
    // Vuetify's VOverlay location strategy reads window.visualViewport.
    vi.stubGlobal('visualViewport', new EventTarget())
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('blocks submit and reports an error for an invalid MAC', async () => {
    const wrapper = mountDialog()
    const vm = wrapper.vm as unknown as DialogVm

    vm.form.mac = 'not-a-mac'
    vm.form.name = 'node-01'
    vm.submit()
    await wrapper.vm.$nextTick()

    expect(wrapper.emitted('save')).toBeUndefined()
    expect(vm.localErrors.mac).toContain('MAC')
  })

  it('blocks submit when required fields are empty', async () => {
    const wrapper = mountDialog()
    const vm = wrapper.vm as unknown as DialogVm

    vm.submit()
    await wrapper.vm.$nextTick()

    expect(wrapper.emitted('save')).toBeUndefined()
    expect(vm.localErrors.mac).toBe('MAC address is required')
    expect(vm.localErrors.name).toBe('Name is required')
  })

  it('blocks submit for an invalid hostname or reservation IP', async () => {
    const wrapper = mountDialog()
    const vm = wrapper.vm as unknown as DialogVm

    vm.form.mac = 'aa:bb:cc:dd:ee:ff'
    vm.form.name = 'bad name!'
    vm.form.reservation_ip = '999.1.1.1'
    vm.submit()
    await wrapper.vm.$nextTick()

    expect(wrapper.emitted('save')).toBeUndefined()
    expect(vm.localErrors.name).toContain('hostname')
    expect(vm.localErrors.reservation_ip).toContain('IPv4')
  })

  it('emits save with normalized values for valid input', async () => {
    const wrapper = mountDialog()
    const vm = wrapper.vm as unknown as DialogVm

    vm.form.mac = 'AA:BB:CC:DD:EE:FF'
    vm.form.name = ' node-01 '
    vm.form.reservation_ip = '10.0.0.50'
    vm.form.notes = 'rack 3'
    vm.submit()
    await wrapper.vm.$nextTick()

    const saved = wrapper.emitted('save')
    expect(saved).toHaveLength(1)
    const values = saved?.[0]?.[0] as MachineFormValues
    expect(values.mac).toBe('aa:bb:cc:dd:ee:ff')
    expect(values.name).toBe('node-01')
    expect(values.firmware).toBe('uefi_x64')
    expect(values.reservation_ip).toBe('10.0.0.50')
    expect(values.notes).toBe('rack 3')
  })

  it('requires a profile in register-unknown mode', async () => {
    const wrapper = mountDialog({ mode: 'register-unknown', initial: { mac: '11:22:33:44:55:66' } })
    const vm = wrapper.vm as unknown as DialogVm

    vm.form.name = 'node-02'
    vm.submit()
    await wrapper.vm.$nextTick()
    expect(wrapper.emitted('save')).toBeUndefined()
    expect(vm.localErrors.profile_id).toContain('Profile is required')

    vm.form.profile_id = 'p-1'
    vm.submit()
    await wrapper.vm.$nextTick()
    expect(wrapper.emitted('save')).toHaveLength(1)
  })
})

function flatcarProfile(overrides: Partial<Profile> = {}): Profile {
  return {
    id: 'p-fc',
    name: 'k8s-node',
    version: 1,
    os_family: 'flatcar',
    release: 'stable',
    ubuntu_release: '',
    flatcar_version: '',
    install_disk: '/dev/sda',
    firewall_allow: [],
    butane_extra: '',
    cloud_image_version: '',
    data_mount: '',
    guest_agent: false,
    update_source: '',
    update_group: '',
    reboot_strategy: 'reboot',
    window_start: 'Sun 03:00',
    window_length: '2h',
    data_disk_enabled: true,
    data_fs: 'ext4',
    compose_version: '',
    compose_stacks: [],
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
    ...overrides,
  }
}

const editInitial: Partial<MachineFormValues> = {
  mac: 'aa:bb:cc:dd:ee:ff',
  name: 'node-01',
  firmware: 'uefi_x64',
  profile_id: 'p-fc',
  data_disk: '/dev/disk/by-id/ata-DATA1',
  window_start_override: '',
  wipe_data_next_install: false,
}

function byTestId(id: string): HTMLElement | null {
  return document.querySelector(`[data-testid="${id}"]`)
}

describe('components/MachineDialog (flatcar lifecycle)', () => {
  let wrapper: ReturnType<typeof mountDialog> | null = null

  beforeEach(() => {
    document.body.innerHTML = ''
    vi.stubGlobal('ResizeObserver', ResizeObserverStub)
    vi.stubGlobal('visualViewport', new EventTarget())
    vi.mocked(listProfiles).mockResolvedValue([flatcarProfile()])
  })

  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
    vi.mocked(listProfiles).mockResolvedValue([])
    vi.unstubAllGlobals()
  })

  async function mountEdit(initial: Partial<MachineFormValues> = editInitial) {
    wrapper = mountDialog({ mode: 'edit' as const, initial })
    await flushPromises()
    return { w: wrapper, vm: wrapper.vm as unknown as DialogVm }
  }

  it('shows the data disk, window override and wipe fields for a Flatcar profile', async () => {
    await mountEdit()
    expect(byTestId('field-data-disk')).not.toBeNull()
    expect(byTestId('field-window-override')).not.toBeNull()
    expect(byTestId('field-wipe-data')).not.toBeNull()
    expect(byTestId('field-window-override')?.closest('.v-input')?.textContent).toContain(
      'Sun 03:00 for 2h',
    )
  })

  it('shows the data disk and wipe fields, without the window, for a cloud image profile', async () => {
    vi.mocked(listProfiles).mockResolvedValue([
      flatcarProfile({ os_family: 'ubuntu_cloud', release: 'noble' }),
    ])
    await mountEdit({ ...editInitial, data_disk: '' })
    expect(byTestId('field-data-disk')).not.toBeNull()
    expect(byTestId('field-wipe-data')).not.toBeNull()
    expect(byTestId('field-window-override')).toBeNull()
    expect(byTestId('field-data-disk')?.closest('.v-input')?.textContent).toContain('Required')
  })

  it('hides the lifecycle fields for an Ubuntu profile without lifecycle values', async () => {
    vi.mocked(listProfiles).mockResolvedValue([
      flatcarProfile({ os_family: 'ubuntu', release: 'noble' }),
    ])
    await mountEdit({ ...editInitial, data_disk: '' })
    expect(byTestId('field-data-disk')).toBeNull()
  })

  it('does not offer the wipe flag when registering a new machine', async () => {
    wrapper = mountDialog({ mode: 'create' as const })
    const vm = wrapper.vm as unknown as DialogVm
    await flushPromises()
    vm.form.profile_id = 'p-fc'
    await flushPromises()
    expect(byTestId('field-data-disk')).not.toBeNull()
    expect(byTestId('field-wipe-data')).toBeNull()
  })

  it('validates the data disk path', async () => {
    const { w, vm } = await mountEdit()
    vm.form.lifecycle.dataDisk = '/dev/sdb'
    vm.submit()
    await w.vm.$nextTick()

    expect(w.emitted('save')).toBeUndefined()
    expect(vm.localErrors.data_disk).toMatch(/by-id/)
    expect(byTestId('field-data-disk')?.closest('.v-input')?.textContent).toMatch(/by-id/)

    vm.form.lifecycle.dataDisk = ' /dev/disk/by-id/nvme-Samsung_SSD_970_S1 '
    vm.submit()
    await w.vm.$nextTick()
    const values = w.emitted('save')?.[0]?.[0] as MachineFormValues
    expect(values.data_disk).toBe('/dev/disk/by-id/nvme-Samsung_SSD_970_S1')
  })

  it('validates the window start override and emits it trimmed', async () => {
    const { w, vm } = await mountEdit()
    vm.form.lifecycle.windowStartOverride = 'tomorrow'
    vm.submit()
    await w.vm.$nextTick()
    expect(w.emitted('save')).toBeUndefined()
    expect(vm.localErrors.window_start_override).toMatch(/HH:MM/)

    vm.form.lifecycle.windowStartOverride = ' Sun 04:00 '
    vm.submit()
    await w.vm.$nextTick()
    const values = w.emitted('save')?.[0]?.[0] as MachineFormValues
    expect(values.window_start_override).toBe('Sun 04:00')
    expect(values.wipe_data_next_install).toBe(false)
  })

  it('shows server errors on the data disk field', async () => {
    wrapper = mountDialog({
      mode: 'edit' as const,
      initial: editInitial,
      serverErrors: { data_disk: 'must differ from install_disk' },
    })
    await flushPromises()
    expect(byTestId('field-data-disk')?.closest('.v-input')?.textContent).toContain(
      'must differ from install_disk',
    )
  })

  it('refuses to arm the wipe without a data disk', async () => {
    const { w, vm } = await mountEdit()
    vm.form.lifecycle.dataDisk = ''
    vm.form.lifecycle.wipeDataNextInstall = true
    vm.submit()
    await w.vm.$nextTick()
    expect(w.emitted('save')).toBeUndefined()
    expect(vm.confirmWipeOpen).toBe(false)
    expect(vm.localErrors.wipe_data_next_install).toMatch(/data disk/i)
  })

  it('arming the wipe opens a confirmation and saves nothing if it is cancelled', async () => {
    const { w, vm } = await mountEdit()
    vm.form.lifecycle.wipeDataNextInstall = true
    vm.submit()
    await flushPromises()

    const confirm = w.findComponent(ConfirmDialog)
    expect(confirm.props('modelValue')).toBe(true)
    expect(confirm.props('message')).toContain('/dev/disk/by-id/ata-DATA1')
    expect(w.emitted('save')).toBeUndefined()

    confirm.vm.$emit('update:modelValue', false)
    await flushPromises()
    expect(vm.confirmWipeOpen).toBe(false)
    expect(w.emitted('save')).toBeUndefined()
  })

  it('saves with the wipe armed once confirmed', async () => {
    const { w, vm } = await mountEdit()
    vm.form.lifecycle.wipeDataNextInstall = true
    vm.submit()
    await flushPromises()

    w.findComponent(ConfirmDialog).vm.$emit('confirm')
    await flushPromises()
    const saved = w.emitted('save')
    expect(saved).toHaveLength(1)
    expect((saved?.[0]?.[0] as MachineFormValues).wipe_data_next_install).toBe(true)
    expect(vm.confirmWipeOpen).toBe(false)
  })

  it('does not ask again when the wipe was already armed', async () => {
    const { w } = await mountEdit({ ...editInitial, wipe_data_next_install: true })
    ;(w.vm as unknown as DialogVm).submit()
    await flushPromises()
    expect(w.findComponent(ConfirmDialog).props('modelValue')).toBe(false)
    expect((w.emitted('save')?.[0]?.[0] as MachineFormValues).wipe_data_next_install).toBe(true)
  })
})

describe('components/MachineDialog (network form)', () => {
  beforeEach(() => {
    vi.stubGlobal('ResizeObserver', ResizeObserverStub)
    vi.stubGlobal('visualViewport', new EventTarget())
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('loads a production network and emits it with parsed DNS', async () => {
    const wrapper = mountDialog({
      mode: 'edit' as const,
      initial: {
        ...editInitial,
        install_network: { address: '10.0.0.10/24', gateway: '10.0.0.1', dns: ['1.1.1.1'] },
      },
    })
    const vm = wrapper.vm as unknown as DialogVm
    expect(vm.form.networkMode).toBe('production')
    vm.form.prodGateway = 'bad'
    vm.submit()
    await wrapper.vm.$nextTick()
    expect(vm.localErrors.prod_gateway).toBeDefined()

    vm.form.prodGateway = '10.0.0.254'
    vm.submit()
    await wrapper.vm.$nextTick()
    const values = wrapper.emitted('save')?.[0]?.[0] as MachineFormValues
    expect(values.install_network).toEqual({
      address: '10.0.0.10/24',
      gateway: '10.0.0.254',
      dns: ['1.1.1.1'],
    })
    expect(values.network_config).toBe('')
  })

  it('loads a raw override as advanced and validates its JSON', async () => {
    const wrapper = mountDialog({
      mode: 'edit' as const,
      initial: { ...editInitial, network_config: '{not json' },
    })
    const vm = wrapper.vm as unknown as DialogVm
    expect(vm.form.networkMode).toBe('advanced')
    vm.submit()
    await wrapper.vm.$nextTick()
    expect(vm.localErrors.network_config).toMatch(/JSON/)
  })
})
