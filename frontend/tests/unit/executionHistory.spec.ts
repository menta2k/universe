import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createVuetify } from 'vuetify'
import * as components from 'vuetify/components'
import * as directives from 'vuetify/directives'

import ExecutionHistory from '../../src/components/ExecutionHistory.vue'
import type { Execution, ExecutionOutcome } from '../../src/api/types'

const api = vi.hoisted(() => ({
  listExecutions: vi.fn(),
  listMachineExecutions: vi.fn(),
}))

vi.mock('../../src/api/scripts', () => api)

class ResizeObserverStub {
  observe(): void {}
  unobserve(): void {}
  disconnect(): void {}
}

interface HistoryVm {
  outcome: ExecutionOutcome | null
  filtered: readonly Execution[]
  refresh: () => Promise<void>
}

function exec(id: string, outcome: ExecutionOutcome): Execution {
  return {
    id,
    assignment_id: 'a1',
    machine_id: 'm1',
    script_id: 's1',
    script_name: 'task',
    version: 1,
    content_hash: 'a'.repeat(64),
    outcome,
    exit_status: outcome === 'succeeded' ? 0 : 7,
    output_excerpt: '',
    started_at: null,
    finished_at: null,
    reported_at: '2026-01-01T00:00:00Z',
    created_at: '2026-01-01T00:00:00Z',
  }
}

describe('ExecutionHistory', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.stubGlobal('ResizeObserver', ResizeObserverStub)
  })

  it('loads a host history via listMachineExecutions', async () => {
    api.listMachineExecutions.mockResolvedValue([exec('e1', 'succeeded')])
    const wrapper = mount(ExecutionHistory, {
      props: { machineId: 'm1' },
      global: { plugins: [createVuetify({ components, directives })] },
    })
    await flushPromises()
    expect(api.listMachineExecutions).toHaveBeenCalledWith('m1')
    expect(wrapper.text()).toContain('succeeded')
  })

  it('loads a script history via listExecutions and filters by outcome', async () => {
    api.listExecutions.mockResolvedValue([exec('e1', 'succeeded'), exec('e2', 'failed')])
    const wrapper = mount(ExecutionHistory, {
      props: { scriptId: 's1' },
      global: { plugins: [createVuetify({ components, directives })] },
    })
    await flushPromises()
    expect(api.listExecutions).toHaveBeenCalledWith({ script_id: 's1' })
    const vm = wrapper.vm as unknown as HistoryVm
    expect(vm.filtered).toHaveLength(2)
    vm.outcome = 'failed'
    await wrapper.vm.$nextTick()
    expect(vm.filtered).toHaveLength(1)
    expect(vm.filtered[0]?.outcome).toBe('failed')
  })
})
