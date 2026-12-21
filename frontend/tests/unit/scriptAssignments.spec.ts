import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createVuetify } from 'vuetify'
import * as components from 'vuetify/components'
import * as directives from 'vuetify/directives'

import ScriptAssignments from '../../src/components/ScriptAssignments.vue'
import type { Assignment } from '../../src/api/types'

const api = vi.hoisted(() => ({
  listAssignments: vi.fn(),
  createAssignment: vi.fn(),
  revokeAssignment: vi.fn(),
  listGroups: vi.fn(),
}))

vi.mock('../../src/api/scripts', () => api)

class ResizeObserverStub {
  observe(): void {}
  unobserve(): void {}
  disconnect(): void {}
}

interface AssignVm {
  canAssign: boolean
  targetId: string
  pinnedVersion: number | null
  assign: () => Promise<void>
  revoke: (id: string) => Promise<void>
}

const existing: Assignment = {
  id: 'a1',
  script_id: 's1',
  target_kind: 'host',
  target_id: 'm1',
  version_mode: 'pinned',
  pinned_version: 1,
  rerun_rule: 'once_per_version',
  created_at: '',
  revoked_at: null,
}

function mountAssignments() {
  return mount(ScriptAssignments, {
    props: { scriptId: 's1', publishedVersions: [1, 2] },
    global: { plugins: [createVuetify({ components, directives })] },
  })
}

describe('ScriptAssignments', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.stubGlobal('ResizeObserver', ResizeObserverStub)
    api.listAssignments.mockResolvedValue([existing])
    api.listGroups.mockResolvedValue([
      { id: 'g1', name: 'webservers', members: [], created_at: '', updated_at: '' },
    ])
  })

  it('loads existing assignments on mount', async () => {
    const wrapper = mountAssignments()
    await flushPromises()
    expect(api.listAssignments).toHaveBeenCalledWith('s1')
    expect(wrapper.text()).toContain('host:m1')
  })

  it('requires a target and a version before assigning', async () => {
    const wrapper = mountAssignments()
    await flushPromises()
    const vm = wrapper.vm as unknown as AssignVm
    expect(vm.canAssign).toBe(false)
    vm.targetId = 'm2'
    vm.pinnedVersion = 2
    await wrapper.vm.$nextTick()
    expect(vm.canAssign).toBe(true)
  })

  it('creates a pinned host assignment and refreshes', async () => {
    api.createAssignment.mockResolvedValue({
      ...existing,
      id: 'a2',
      target_id: 'm2',
      pinned_version: 2,
    })
    const wrapper = mountAssignments()
    await flushPromises()
    const vm = wrapper.vm as unknown as AssignVm
    vm.targetId = 'm2'
    vm.pinnedVersion = 2
    await vm.assign()
    expect(api.createAssignment).toHaveBeenCalledWith('s1', {
      target_kind: 'host',
      target_id: 'm2',
      version_mode: 'pinned',
      pinned_version: 2,
    })
    expect(api.listAssignments).toHaveBeenCalledTimes(2) // mount + after assign
  })

  it('revokes an assignment', async () => {
    api.revokeAssignment.mockResolvedValue(undefined)
    const wrapper = mountAssignments()
    await flushPromises()
    await (wrapper.vm as unknown as AssignVm).revoke('a1')
    expect(api.revokeAssignment).toHaveBeenCalledWith('s1', 'a1')
  })

  it('creates a group assignment in current mode (no pinned_version)', async () => {
    api.createAssignment.mockResolvedValue({
      ...existing,
      id: 'a3',
      target_kind: 'group',
      target_id: 'g1',
      version_mode: 'current',
      pinned_version: null,
    })
    const wrapper = mountAssignments()
    await flushPromises()
    const vm = wrapper.vm as unknown as AssignVm & {
      targetKind: 'host' | 'group'
      versionMode: 'pinned' | 'current'
    }
    vm.targetKind = 'group'
    vm.versionMode = 'current'
    vm.targetId = 'g1'
    await wrapper.vm.$nextTick()
    expect(vm.canAssign).toBe(true)
    await vm.assign()
    expect(api.createAssignment).toHaveBeenCalledWith('s1', {
      target_kind: 'group',
      target_id: 'g1',
      version_mode: 'current',
    })
  })
})
