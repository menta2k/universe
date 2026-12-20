import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createVuetify } from 'vuetify'
import * as components from 'vuetify/components'
import * as directives from 'vuetify/directives'

import * as api from '../../src/api/artifacts'
import type { BootArtifact, ProvisioningEvent } from '../../src/api/types'
import CloudImageCard from '../../src/components/CloudImageCard.vue'
import { openEventStream } from '../../src/plugins/sse'
import { useArtifactsStore } from '../../src/stores/artifacts'
import { artifactGroup, describeMediaVerify } from '../../src/utils/artifacts'

vi.mock('../../src/api/artifacts', async (original) => ({
  ...(await original<typeof api>()),
  listCloudImages: vi.fn(),
  fetchCloudImage: vi.fn(),
}))
vi.mock('../../src/plugins/sse', () => ({ openEventStream: vi.fn(() => () => undefined) }))

class ResizeObserverStub {
  observe(): void {}
  unobserve(): void {}
  disconnect(): void {}
}

const image = (over: Partial<api.CloudImage>): api.CloudImage => ({
  version: '20261211',
  state: 'ready',
  error: '',
  size_bytes: 1024,
  disk_bytes: 4096,
  source: 'fetched',
  in_use: false,
  updated_at: '',
  ...over,
})

const event = (phase: string, detail: Record<string, unknown>, outcome = 'ok') =>
  ({ time: '', session_id: null, machine_mac: '', phase, outcome, detail }) as ProvisioningEvent

describe('components/CloudImageCard', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.stubGlobal('ResizeObserver', ResizeObserverStub)
    vi.stubGlobal('visualViewport', new EventTarget())
    vi.mocked(api.listCloudImages).mockReset().mockResolvedValue([])
    vi.mocked(api.fetchCloudImage).mockReset()
  })
  afterEach(() => vi.unstubAllGlobals())

  async function mountCard() {
    const wrapper = mount(CloudImageCard, {
      global: { plugins: [createVuetify({ components, directives })] },
    })
    await flushPromises()
    return wrapper
  }

  it('shows each version with state, error and use', async () => {
    vi.mocked(api.listCloudImages).mockResolvedValue([
      image({ in_use: true }),
      image({ version: '20260101', state: 'failed', error: 'hash mismatch' }),
    ])
    const rows = (await mountCard()).findAll('[data-testid="cloud-image-row"]')
    expect(rows[0].text()).toContain('20261211')
    expect(rows[0].text()).toContain('Ready')
    expect(rows[0].text()).toContain('In use')
    expect(rows[1].text()).toContain('Failed')
    expect(rows[1].text()).toContain('hash mismatch')
  })

  it('fetches a version and shows its progress', async () => {
    vi.mocked(api.fetchCloudImage).mockResolvedValue({ version: '20260101', state: 'accepted' })
    const wrapper = await mountCard()
    expect(wrapper.text()).toContain('No image yet')
    vi.mocked(api.listCloudImages).mockResolvedValue([
      image({ version: '20260101', state: 'downloading' }),
    ])
    await wrapper.find('[data-testid="cloud-image-version"] input').setValue('20260101')
    await wrapper.find('[data-testid="fetch-cloud-image-btn"]').trigger('click')
    await flushPromises()
    expect(api.fetchCloudImage).toHaveBeenCalledWith('20260101')
    expect(wrapper.find('[data-testid="cloud-image-row"]').text()).toContain('Downloading')
  })

  it('shows why a fetch was refused', async () => {
    vi.mocked(api.fetchCloudImage).mockRejectedValue(new Error('release server unavailable'))
    const wrapper = await mountCard()
    await wrapper.find('[data-testid="fetch-cloud-image-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('release server unavailable')
  })

  it('follows the event stream', async () => {
    const wrapper = await mountCard()
    useArtifactsStore().subscribeMediaVerify()
    const handlers = vi.mocked(openEventStream).mock.calls.at(-1)![1]
    vi.mocked(api.listCloudImages).mockResolvedValue([image({})])
    handlers.onEvent(event('media_prepare', { kind: 'cloud_image', version: '20261211' }))
    await flushPromises()
    expect(wrapper.find('[data-testid="cloud-image-row"]').text()).toContain('Ready')
    useArtifactsStore().unsubscribeMediaVerify()
  })

  it('keeps a delete successful when only the reload fails', async () => {
    const store = useArtifactsStore()
    store.cloudImages = [image({})]
    vi.stubGlobal(
      'fetch',
      vi.fn(() =>
        Promise.resolve(new Response('{"success":true,"data":{},"error":null}', { status: 200 })),
      ),
    )
    vi.mocked(api.listCloudImages).mockRejectedValue(new Error('offline'))
    await expect(store.deleteArtifact('a1')).resolves.toBeUndefined()
    expect(store.error).toBe('offline')
  })

  it('names the files and events', () => {
    expect(artifactGroup({ os_family: 'ubuntu_cloud', kind: 'cloud_image' } as BootArtifact)).toBe(
      'Ubuntu cloud image',
    )
    const detail = { kind: 'cloud_image', version: '20261211' }
    expect(describeMediaVerify(event('media_prepare', detail))).toContain('ready to install')
    expect(describeMediaVerify(event('media_verify', detail))).toContain('verified')
  })
})
