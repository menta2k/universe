import { mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createVuetify } from 'vuetify'
import * as components from 'vuetify/components'
import * as directives from 'vuetify/directives'

import type { CloudImageProfileInput } from '../../src/api/profiles'
import type { Profile } from '../../src/api/types'
import CloudImageFields from '../../src/components/CloudImageFields.vue'
import ProfileEditor from '../../src/components/ProfileEditor.vue'
import {
  buildCloudImagePayload,
  emptyCloudImageForm,
  validateCloudImageForm,
  validateDataMount,
} from '../../src/utils/cloudImage'
import { fromProfile, type ProfileFormState } from '../../src/utils/profileForm'

interface EditorVm {
  form: ProfileFormState
  localErrors: Readonly<Record<string, string>>
  submit: () => void
}

class ResizeObserverStub {
  observe(): void {}
  unobserve(): void {}
  disconnect(): void {}
}

function mountEditor(props: Record<string, unknown> = {}) {
  return mount(ProfileEditor, {
    props: { modelValue: true, mode: 'create' as const, ...props },
    global: { plugins: [createVuetify({ components, directives })] },
  })
}

const BY_ID = '/dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_drive-scsi0'

const stored = {
  id: 'p1',
  name: 'vm',
  os_family: 'ubuntu_cloud',
  release: 'noble',
  ubuntu_release: '',
  install_disk: BY_ID,
  cloud_image_version: '20261211',
  data_mount: '/srv/db',
  guest_agent: false,
  data_disk_enabled: true,
  firewall_allow: ['tcp/443'],
  packages: ['nginx-light'],
  late_commands: ['systemctl enable nginx'],
  ssh_authorized_keys: ['ssh-ed25519 AAAA k'],
  storage_layout: { mode: 'lvm' },
  network_config: {},
  timezone: 'Europe/Sofia',
  kernel_cmdline_extra: '',
} as unknown as Profile

describe('cloud image profile form', () => {
  beforeEach(() => {
    vi.stubGlobal('ResizeObserver', ResizeObserverStub)
    vi.stubGlobal('visualViewport', new EventTarget())
  })
  afterEach(() => vi.unstubAllGlobals())

  it('shows only the fields that fit the type', async () => {
    const wrapper = mountEditor()
    const vm = wrapper.vm as unknown as EditorVm
    vm.form.osFamily = 'ubuntu_cloud'
    await wrapper.vm.$nextTick()

    expect(wrapper.findComponent(CloudImageFields).exists()).toBe(true)
    for (const name of ['FlatcarFields', 'FlatcarLifecycleFields', 'UbuntuFields'])
      expect(wrapper.findComponent({ name }).exists(), name).toBe(false)
    const testIds = wrapper
      .findComponent(components.VCard)
      .findAllComponents(components.VTextField)
      .map((f) => f.attributes('data-testid'))
    expect(testIds).not.toContain('field-cmdline')
  })

  it('sends defaults, and nothing typed for another type', async () => {
    const wrapper = mountEditor()
    const vm = wrapper.vm as unknown as EditorVm
    vm.form.name = 'web-vm'
    vm.form.sshKeys = ['ssh-ed25519 AAAA k']
    vm.form.packages = ['typed-for-ubuntu']
    vm.form.kernelCmdlineExtra = 'quiet'
    vm.form.osFamily = 'ubuntu_cloud'
    vm.submit()
    await wrapper.vm.$nextTick()

    const payload = wrapper.emitted('save')?.[0]?.[0] as CloudImageProfileInput
    expect(payload).toEqual({
      name: 'web-vm',
      ssh_authorized_keys: ['ssh-ed25519 AAAA k'],
      install_username: '',
      default_dns: [],
      kernel_cmdline_extra: '',
      os_family: 'ubuntu_cloud',
      release: 'noble',
      cloud_image_version: '',
      install_disk: '/dev/sda',
      firewall_allow: [],
      guest_agent: true,
      data_disk_enabled: false,
      data_mount: '',
      timezone: '',
      packages: [],
      late_commands: [],
    })
  })

  it('needs an SSH key even with a password', () => {
    const vm = mountEditor().vm as unknown as EditorVm
    vm.form.name = 'web-vm'
    vm.form.osFamily = 'ubuntu_cloud'
    vm.form.password = 'secret'
    expect(vm.localErrors.ssh_authorized_keys).toContain('SSH key')
  })

  it('keeps every stored setting when a profile is edited', () => {
    const payload = buildCloudImagePayload(fromProfile(stored).cloudImage)
    expect(payload).toEqual({
      cloud_image_version: '20261211',
      install_disk: BY_ID,
      firewall_allow: ['tcp/443'],
      guest_agent: false,
      data_disk_enabled: true,
      data_mount: '/srv/db',
      timezone: 'Europe/Sofia',
      packages: ['nginx-light'],
      late_commands: ['systemctl enable nginx'],
    })
  })

  it('shows a server error on its field', () => {
    const wrapper = mountEditor({
      mode: 'edit',
      initial: stored,
      serverErrors: { cloud_image_version: 'not stored; available: none' },
    })
    expect(wrapper.findComponent(CloudImageFields).props('errors')).toMatchObject({
      cloud_image_version: ['not stored; available: none'],
    })
  })

  it('renders and edits packages and first-boot commands (US6)', async () => {
    const form = { ...emptyCloudImageForm(), packages: ['htop'], commands: ['echo hi'] }
    const wrapper = mount(CloudImageFields, {
      props: { modelValue: form },
      global: { plugins: [createVuetify({ components, directives })] },
    })
    expect(wrapper.find('[data-testid="field-cloud-packages"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="field-cloud-commands"]').exists()).toBe(true)
    // The note about needing a reachable package source is shown.
    expect(wrapper.text()).toContain('reachable package source')
    // Stored values are displayed.
    expect(wrapper.text()).toContain('htop')
    expect(wrapper.text()).toContain('echo hi')
  })

  it('checks version, disks and ports', () => {
    const form = emptyCloudImageForm()
    expect(validateCloudImageForm(form)).toEqual({})
    const errors = validateCloudImageForm({
      ...form,
      version: 'latest',
      dataDiskEnabled: true,
      dataMount: '/etc',
      firewallAllow: ['tcp/443', 'x'],
    })
    expect(Object.keys(errors).sort()).toEqual([
      'cloud_image_version',
      'data_mount',
      'firewall_allow[1]',
      'install_disk',
    ])
    const fine = { ...form, dataDiskEnabled: true, installDisk: BY_ID }
    expect(validateCloudImageForm(fine)).toEqual({})
  })

  it.each(['/data', '/srv/db', '/mnt/data', '/opt/app'])('allows the folder %s', (path) => {
    expect(validateDataMount(path)).toBeNull()
  })

  it.each(['/', 'data', '/data/../etc', '/my data', '/var/x', '/srv', '/opt/netbootd', '/home/x'])(
    'refuses the folder %s',
    (path) => {
      expect(validateDataMount(path)).not.toBeNull()
    },
  )
})
