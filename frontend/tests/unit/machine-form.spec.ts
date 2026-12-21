import { describe, expect, it } from 'vitest'

import {
  buildMachineValues,
  machineFormFromInitial,
  toCreateMachineInput,
  toUpdateMachineInput,
  validateMachineForm,
  type MachineFormValues,
} from '../../src/utils/machineForm'
import { defaultNic, serializeNics } from '../../src/utils/netplan'

const values: MachineFormValues = {
  mac: 'aa:bb:cc:dd:ee:ff',
  name: 'node-01',
  firmware: 'uefi_x64',
  profile_id: '',
  reservation_ip: '',
  notes: '',
  network_config: '',
  install_network: { address: '', gateway: '', dns: [] },
  data_disk: '',
  window_start_override: '',
  wipe_data_next_install: false,
  ssh_authorized_keys: [],
}

const KEY = 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFormTestKey ops@host'

describe('utils/machineForm', () => {
  it('reads, validates and sends the extra SSH keys', () => {
    const state = machineFormFromInitial({ ...values, ssh_authorized_keys: [KEY] })
    expect(state.sshKeys).toBe(KEY)
    state.sshKeys = `\n  ${KEY}  \n\n`
    expect(validateMachineForm(state, false).ssh_authorized_keys).toBeUndefined()
    const built = buildMachineValues(state)
    expect(built.ssh_authorized_keys).toEqual([KEY])
    expect(toUpdateMachineInput(built).ssh_authorized_keys).toEqual({ keys: [KEY] })
    expect(toCreateMachineInput(built).ssh_authorized_keys).toEqual([KEY])
    // Clearing the field sends an empty list on edit, so the keys are removed.
    state.sshKeys = ''
    expect(toUpdateMachineInput(buildMachineValues(state)).ssh_authorized_keys).toEqual({
      keys: [],
    })
    state.sshKeys = 'not a key'
    expect(validateMachineForm(state, false).ssh_authorized_keys).toContain('Line 1')
    state.sshKeys = '-----BEGIN OPENSSH PRIVATE KEY-----'
    expect(validateMachineForm(state, false).ssh_authorized_keys).toContain('private key')
  })

  it('omits empty optional fields, lifecycle included, when creating', () => {
    expect(toCreateMachineInput(values)).toEqual({
      mac: 'aa:bb:cc:dd:ee:ff',
      name: 'node-01',
      firmware: 'uefi_x64',
      profile_id: undefined,
      reservation_ip: undefined,
      notes: undefined,
      network_config: undefined,
      install_network: undefined,
      data_disk: undefined,
      window_start_override: undefined,
    })
    const input = toCreateMachineInput({
      ...values,
      data_disk: '/dev/disk/by-id/ata-DATA',
      window_start_override: 'Sun 04:00',
    })
    expect(input).toMatchObject({
      data_disk: '/dev/disk/by-id/ata-DATA',
      window_start_override: 'Sun 04:00',
    })
    expect(input).not.toHaveProperty('wipe_data_next_install')
  })

  it('sends every editable field on update so clearing the data disk is explicit', () => {
    expect(toUpdateMachineInput({ ...values, wipe_data_next_install: true })).toMatchObject({
      data_disk: '',
      window_start_override: '',
      wipe_data_next_install: true,
    })
  })

  it('round-trips the lifecycle values through the form state', () => {
    const state = machineFormFromInitial({
      ...values,
      data_disk: '/dev/disk/by-id/ata-DATA',
      window_start_override: 'Sun 04:00',
      wipe_data_next_install: true,
    })
    expect(state.lifecycle).toEqual({
      dataDisk: '/dev/disk/by-id/ata-DATA',
      windowStartOverride: 'Sun 04:00',
      wipeDataNextInstall: true,
    })
    expect(buildMachineValues(state)).toMatchObject({
      data_disk: '/dev/disk/by-id/ata-DATA',
      window_start_override: 'Sun 04:00',
      wipe_data_next_install: true,
    })
  })

  it('skips the lifecycle checks when registering an unknown boot', () => {
    const state = machineFormFromInitial({ ...values, profile_id: 'p-1', data_disk: '/dev/sdb' })
    expect(validateMachineForm(state, false).data_disk).toBeDefined()
    expect(validateMachineForm(state, true)).toEqual({})
  })

  it('loads a static interface override and an empty override as inherit', () => {
    const json = serializeNics([{ ...defaultNic(), name: 'eno1', dhcp: true }])
    expect(machineFormFromInitial({ ...values, network_config: json }).networkMode).toBe('static')
    expect(machineFormFromInitial({ ...values, network_config: '{}' }).networkMode).toBe('inherit')
  })
})
