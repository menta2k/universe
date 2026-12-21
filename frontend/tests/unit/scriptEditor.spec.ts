import { mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createVuetify } from 'vuetify'
import * as components from 'vuetify/components'
import * as directives from 'vuetify/directives'

import ScriptEditor from '../../src/components/ScriptEditor.vue'
import type { Script } from '../../src/api/types'

const api = vi.hoisted(() => ({
  createScript: vi.fn(),
  saveVersion: vi.fn(),
  publishVersion: vi.fn(),
  withdrawVersion: vi.fn(),
}))

vi.mock('../../src/api/scripts', () => api)

class ResizeObserverStub {
  observe(): void {}
  unobserve(): void {}
  disconnect(): void {}
}

interface EditorVm {
  canSubmit: boolean
  submit: () => Promise<void>
  publish: (v: number) => Promise<void>
}

function mountEditor(props: Record<string, unknown> = {}) {
  return mount(ScriptEditor, {
    props,
    global: { plugins: [createVuetify({ components, directives })] },
  })
}

const sampleScript: Script = {
  id: 's1',
  name: 'touch-marker',
  description: '',
  owner: '',
  current_version: 0,
  versions: [
    {
      version: 1,
      state: 'draft',
      content_hash: 'a'.repeat(64),
      size_bytes: 10,
      created_by: '',
      created_at: '',
      published_at: null,
      withdrawn_at: null,
    },
  ],
  created_at: '',
  updated_at: '',
}

describe('ScriptEditor', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.stubGlobal('ResizeObserver', ResizeObserverStub)
  })

  it('cannot submit until a valid name and content are present (create mode)', async () => {
    const wrapper = mountEditor()
    const vm = wrapper.vm as unknown as EditorVm
    expect(vm.canSubmit).toBe(false)

    await wrapper.findComponent({ name: 'VTextField' }).setValue('Bad Name')
    await wrapper.findComponent({ name: 'VTextarea' }).setValue('#!/bin/bash\n')
    expect(vm.canSubmit).toBe(false) // invalid slug

    await wrapper.findComponent({ name: 'VTextField' }).setValue('good-name')
    expect(vm.canSubmit).toBe(true)
  })

  it('creates a script and emits saved', async () => {
    api.createScript.mockResolvedValue(sampleScript)
    const wrapper = mountEditor()
    await wrapper.findComponent({ name: 'VTextField' }).setValue('touch-marker')
    await wrapper.findComponent({ name: 'VTextarea' }).setValue('#!/bin/bash\ntrue\n')
    await (wrapper.vm as unknown as EditorVm).submit()

    expect(api.createScript).toHaveBeenCalledWith({
      name: 'touch-marker',
      description: '',
      content: '#!/bin/bash\ntrue\n',
    })
    expect(wrapper.emitted('saved')?.[0]?.[0]).toEqual(sampleScript)
  })

  it('publishes a draft version in edit mode', async () => {
    api.publishVersion.mockResolvedValue({ ...sampleScript, current_version: 1 })
    const wrapper = mountEditor({ script: sampleScript })
    await (wrapper.vm as unknown as EditorVm).publish(1)
    expect(api.publishVersion).toHaveBeenCalledWith('s1', 1)
    expect(wrapper.emitted('saved')).toBeTruthy()
  })
})
