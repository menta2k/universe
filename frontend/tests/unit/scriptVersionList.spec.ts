import { mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createVuetify } from 'vuetify'
import * as components from 'vuetify/components'
import * as directives from 'vuetify/directives'

import ScriptVersionList from '../../src/components/ScriptVersionList.vue'
import type { AssignmentVersionMode, Script, ScriptVersion } from '../../src/api/types'

class ResizeObserverStub {
  observe(): void {}
  unobserve(): void {}
  disconnect(): void {}
}

interface VersionVm {
  mode: AssignmentVersionMode
  pinned: number | null
  publishedVersions: readonly number[]
}

function version(n: number, state: ScriptVersion['state']): ScriptVersion {
  return {
    version: n,
    state,
    content_hash: 'a'.repeat(64),
    size_bytes: 10,
    created_by: '',
    created_at: '',
    published_at: null,
    withdrawn_at: null,
  }
}

const script: Script = {
  id: 's1',
  name: 'task',
  description: '',
  owner: '',
  current_version: 2,
  versions: [version(1, 'withdrawn'), version(2, 'published'), version(3, 'draft')],
  created_at: '',
  updated_at: '',
}

function mountList() {
  return mount(ScriptVersionList, {
    props: { script },
    global: { plugins: [createVuetify({ components, directives })] },
  })
}

describe('ScriptVersionList', () => {
  beforeEach(() => {
    vi.stubGlobal('ResizeObserver', ResizeObserverStub)
  })

  it('offers only published versions for pinning', () => {
    const vm = mountList().vm as unknown as VersionVm
    expect(vm.publishedVersions).toEqual([2])
  })

  it('emits a current selection by default', async () => {
    const wrapper = mountList()
    const vm = wrapper.vm as unknown as VersionVm
    vm.mode = 'current'
    await wrapper.vm.$nextTick()
    const events = wrapper.emitted('update:selection')
    expect(events?.at(-1)?.[0]).toEqual({ version_mode: 'current' })
  })

  it('emits a pinned selection with the chosen version', async () => {
    const wrapper = mountList()
    const vm = wrapper.vm as unknown as VersionVm
    vm.mode = 'pinned'
    vm.pinned = 2
    await wrapper.vm.$nextTick()
    const events = wrapper.emitted('update:selection')
    expect(events?.at(-1)?.[0]).toEqual({ version_mode: 'pinned', pinned_version: 2 })
  })
})
