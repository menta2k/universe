import { describe, expect, it } from 'vitest'

import type { Profile } from '../../src/api/types'
import {
  buildLifecyclePayload,
  describeWindow,
  emptyLifecycleForm,
  emptyMachineLifecycle,
  isWipeArming,
  lifecycleFromProfile,
  parseGoDuration,
  validateComposeVersion,
  validateDataDisk,
  validateLifecycleForm,
  validateMachineLifecycle,
  validateWindow,
  validateWindowStart,
} from '../../src/utils/lifecycle'

function profile(overrides: Partial<Profile> = {}): Profile {
  return {
    id: 'p-1',
    name: 'node',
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
    window_start: '',
    window_length: '',
    data_disk_enabled: false,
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
    ssh_authorized_keys: [],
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

describe('utils/lifecycle', () => {
  it('defaults to the server defaults: default source, reboot, ext4, no data disk', () => {
    expect(emptyLifecycleForm()).toEqual({
      dataDiskEnabled: false,
      dataFs: 'ext4',
      updateSource: 'default',
      updateGroup: '',
      rebootStrategy: 'reboot',
      windowStart: '',
      windowLength: '',
      composeVersion: '',
      composeStacks: [],
    })
  })

  it('round-trips a stored profile through the form and back to a payload', () => {
    const form = lifecycleFromProfile(
      profile({
        update_source: 'public',
        update_group: 'canary',
        reboot_strategy: 'off',
        window_start: 'Sun 03:00',
        window_length: '2h',
        data_disk_enabled: true,
        data_fs: 'xfs',
        compose_version: '5.8.1',
        compose_stacks: ['web', 'db'],
      }),
    )
    expect(form.updateSource).toBe('public')
    expect(buildLifecyclePayload(form)).toEqual({
      update_source: 'public',
      update_group: 'canary',
      reboot_strategy: 'off',
      window_start: 'Sun 03:00',
      window_length: '2h',
      data_disk_enabled: true,
      data_fs: 'xfs',
      compose_version: '5.8.1',
      compose_stacks: ['web', 'db'],
    })
  })

  it('maps an empty stored update source and unknown values onto the defaults', () => {
    const form = lifecycleFromProfile(
      profile({ update_source: '', data_fs: '' as never, reboot_strategy: '' as never }),
    )
    expect(form).toMatchObject({
      updateSource: 'default',
      dataFs: 'ext4',
      rebootStrategy: 'reboot',
    })
    expect(buildLifecyclePayload(form).update_source).toBe('')
  })

  it('trims text fields and drops blank stacks in the payload', () => {
    const payload = buildLifecyclePayload({
      ...emptyLifecycleForm(),
      updateGroup: ' beta ',
      windowStart: ' 04:00 ',
      windowLength: ' 90m ',
      composeVersion: ' 5.8.1 ',
      composeStacks: [' web ', ''],
    })
    expect(payload).toMatchObject({
      update_group: 'beta',
      window_start: '04:00',
      window_length: '90m',
      compose_version: '5.8.1',
      compose_stacks: ['web'],
    })
  })

  it('parses Go durations to milliseconds', () => {
    expect(parseGoDuration('2h')).toBe(7_200_000)
    expect(parseGoDuration('1h30m')).toBe(5_400_000)
    expect(parseGoDuration('90m')).toBe(5_400_000)
    expect(parseGoDuration('1.5h')).toBe(5_400_000)
    expect(parseGoDuration('0')).toBe(0)
    expect(parseGoDuration('1800s')).toBe(1_800_000)
    expect(parseGoDuration('500ms')).toBe(500)
    expect(parseGoDuration('2')).toBeNull()
    expect(parseGoDuration('two hours')).toBeNull()
    expect(parseGoDuration('')).toBeNull()
    expect(parseGoDuration('2h ')).toBeNull()
  })

  it('accepts HH:MM and "Day HH:MM" window starts in any case', () => {
    for (const ok of ['03:00', 'Sun 03:00', 'thu 23:59', 'MON 00:00'])
      expect(validateWindowStart(ok), ok).toBeNull()
    for (const bad of ['3:00', '24:00', 'Sunday 03:00', 'Sun03:00', '03:60', 'noon'])
      expect(validateWindowStart(bad), bad).not.toBeNull()
  })

  it('validates the window start and length as a pair', () => {
    expect(validateWindow('', '')).toEqual({})
    expect(validateWindow('Sun 03:00', '2h')).toEqual({})
    expect(validateWindow('Sun 03:00', '').window_length).toMatch(/required/i)
    expect(validateWindow('', '2h').window_start).toMatch(/required/i)
    expect(validateWindow('later', '2h').window_start).toMatch(/HH:MM/)
    expect(validateWindow('03:00', 'soon').window_length).toMatch(/duration/i)
    expect(validateWindow('03:00', '10m').window_length).toMatch(/30m and 168h/)
    expect(validateWindow('03:00', '169h').window_length).toMatch(/30m and 168h/)
    expect(validateWindow('03:00', '168h')).toEqual({})
    expect(validateWindow('03:00', '30m')).toEqual({})
  })

  it('validates the update group, Compose version and stack list', () => {
    const errors = validateLifecycleForm({
      ...emptyLifecycleForm(),
      updateGroup: '-bad',
      composeVersion: 'latest',
      composeStacks: ['web', 'Web!', 'web'],
    })
    expect(errors.update_group).toBeDefined()
    expect(errors.compose_version).toMatch(/x\.y\.z/)
    expect(errors['compose_stacks[0]']).toBeUndefined()
    expect(errors['compose_stacks[1]']).toMatch(/lowercase/)
    expect(errors['compose_stacks[2]']).toMatch(/duplicate/i)
  })

  it('requires a Compose version for stacks and caps the list at 32', () => {
    expect(
      validateLifecycleForm({ ...emptyLifecycleForm(), composeStacks: ['web'] }).compose_stacks,
    ).toMatch(/Compose version/)
    const many = Array.from({ length: 33 }, (_, i) => `s${i}`)
    expect(
      validateLifecycleForm({
        ...emptyLifecycleForm(),
        composeVersion: '5.8.1',
        composeStacks: many,
      }).compose_stacks,
    ).toMatch(/32/)
    expect(validateLifecycleForm(emptyLifecycleForm())).toEqual({})
  })

  it('validates Compose versions, optionally required', () => {
    expect(validateComposeVersion('')).toBeNull()
    expect(validateComposeVersion('', true)).toMatch(/required/i)
    expect(validateComposeVersion('5.8.1', true)).toBeNull()
    expect(validateComposeVersion('v5.8')).toMatch(/x\.y\.z/)
  })

  it('accepts only /dev/disk/by-id/ data disk paths', () => {
    expect(validateDataDisk('')).toBeNull()
    expect(validateDataDisk('/dev/disk/by-id/ata-WDC_WD40-part1')).toBeNull()
    expect(validateDataDisk('/dev/sdb')).toMatch(/by-id/)
    expect(validateDataDisk('/dev/disk/by-id/')).toMatch(/by-id/)
    expect(validateDataDisk('/dev/disk/by-id/../sda')).toMatch(/by-id/)
  })

  it('validates the machine lifecycle fields; the wipe flag needs a data disk', () => {
    expect(validateMachineLifecycle(emptyMachineLifecycle())).toEqual({})
    const errors = validateMachineLifecycle({
      dataDisk: '/dev/sdb',
      windowStartOverride: '25:00',
      wipeDataNextInstall: false,
    })
    expect(errors.data_disk).toBeDefined()
    expect(errors.window_start_override).toBeDefined()
    expect(
      validateMachineLifecycle({ ...emptyMachineLifecycle(), wipeDataNextInstall: true })
        .wipe_data_next_install,
    ).toMatch(/data disk/i)
  })

  it('detects arming the wipe flag on a false -> true change or a new disk', () => {
    const disk = '/dev/disk/by-id/virtio-DATA0'
    const armed = { ...emptyMachineLifecycle(), dataDisk: disk, wipeDataNextInstall: true }
    const initial = { wipe: false, dataDisk: disk }
    expect(isWipeArming(initial, armed)).toBe(true)
    expect(isWipeArming({ ...initial, wipe: true }, armed)).toBe(false)
    expect(isWipeArming(initial, emptyMachineLifecycle())).toBe(false)
    // The server disarms a wipe whose disk changes; sending it again with
    // the new disk re-arms it, so that needs confirming too.
    expect(isWipeArming({ wipe: true, dataDisk: '/dev/disk/by-id/old' }, armed)).toBe(true)
  })

  it('describes a profile window', () => {
    expect(describeWindow(profile({ window_start: 'Sun 03:00', window_length: '2h' }))).toBe(
      'Sun 03:00 for 2h',
    )
    expect(describeWindow(profile())).toBe('')
  })
})
