import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createVuetify } from 'vuetify'
import * as components from 'vuetify/components'
import * as directives from 'vuetify/directives'

import FlatcarFetchDialog from '../../src/components/FlatcarFetchDialog.vue'
import BootFilesPage from '../../src/pages/BootFilesPage.vue'

class ResizeObserverStub {
  observe(): void {}
  unobserve(): void {}
  disconnect(): void {}
}

/** Minimal EventSource stand-in that records instances and dispatched events. */
class MockEventSource {
  static instances: MockEventSource[] = []
  readonly url: string
  closed = false
  private readonly listeners: Record<string, Array<(event: unknown) => void>> = {}

  constructor(url: string) {
    this.url = url
    MockEventSource.instances.push(this)
  }

  addEventListener(type: string, cb: (event: unknown) => void): void {
    ;(this.listeners[type] ??= []).push(cb)
  }

  removeEventListener(type: string, cb: (event: unknown) => void): void {
    this.listeners[type] = (this.listeners[type] ?? []).filter((l) => l !== cb)
  }

  close(): void {
    this.closed = true
  }

  emit(payload: unknown): void {
    for (const cb of this.listeners['message'] ?? []) cb({ data: JSON.stringify(payload) })
  }
}

interface FetchDialogVm {
  form: { channel: string; version: string }
  submit: () => void
}

const base = {
  size_bytes: '1024',
  sha256: 'b'.repeat(64),
  uploaded_by: 'op-1',
  created_at: '2026-12-01T10:00:00Z',
  updated_at: '2026-12-01T10:00:00Z',
}
const rows = [
  { ...base, id: 'a1', kind: 'kernel', ubuntu_release: 'noble', filename: 'vmlinuz-noble' },
  {
    ...base,
    id: 'f1',
    kind: 'flatcar_image',
    os_family: 'flatcar',
    release: 'stable',
    version: '4081.2.0',
    filename: 'flatcar_production_image.bin.bz2',
  },
]

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

function listResponse(): Response {
  return jsonResponse({
    success: true,
    data: { artifacts: rows, meta: { total: String(rows.length), page: 1, page_size: 10 } },
    error: null,
  })
}

function mountPage() {
  const vuetify = createVuetify({ components, directives })
  return mount(BootFilesPage, { global: { plugins: [vuetify] }, attachTo: document.body })
}

describe('pages/BootFilesPage (flatcar)', () => {
  const fetchMock = vi.fn()
  let wrapper: ReturnType<typeof mountPage> | null = null

  beforeEach(() => {
    document.body.innerHTML = ''
    setActivePinia(createPinia())
    vi.stubGlobal('fetch', fetchMock)
    vi.stubGlobal('ResizeObserver', ResizeObserverStub)
    vi.stubGlobal('visualViewport', new EventTarget())
    vi.stubGlobal('EventSource', MockEventSource)
    MockEventSource.instances = []
    fetchMock.mockImplementation((url: string) =>
      Promise.resolve(
        url.includes('flatcar:fetch')
          ? jsonResponse({
              success: true,
              data: { channel: 'beta', version: '4116.1.0', state: 'accepted' },
              error: null,
            })
          : listResponse(),
      ),
    )
  })

  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
    fetchMock.mockReset()
    vi.unstubAllGlobals()
  })

  it('groups the boot files by OS family, release and version', async () => {
    wrapper = mountPage()
    await flushPromises()

    const text = document.body.textContent ?? ''
    expect(text).toContain('Flatcar · stable · 4081.2.0')
    expect(text).toContain('Ubuntu · noble')
    expect(text).toContain('flatcar_production_image.bin.bz2')
  })

  it('fetch dialog calls fetchFlatcar(channel, version) and reports the state', async () => {
    wrapper = mountPage()
    await flushPromises()

    await wrapper.get('[data-testid="fetch-flatcar-btn"]').trigger('click')
    await flushPromises()
    const dialog = wrapper.findComponent(FlatcarFetchDialog)
    const vm = dialog.vm as unknown as FetchDialogVm
    vm.form.channel = 'beta'
    vm.form.version = '4116.1.0'
    vm.submit()
    await flushPromises()

    const call = fetchMock.mock.calls.find(([url]) => String(url).includes('flatcar:fetch'))
    expect(call).toBeDefined()
    const init = (call as [string, RequestInit])[1]
    expect(init.method).toBe('POST')
    expect(JSON.parse(init.body as string)).toEqual({ channel: 'beta', version: '4116.1.0' })
    expect(document.body.textContent).toContain('4116.1.0')
  })

  it('rejects a malformed version in the fetch dialog without calling the API', async () => {
    wrapper = mountPage()
    await flushPromises()

    await wrapper.get('[data-testid="fetch-flatcar-btn"]').trigger('click')
    const vm = wrapper.findComponent(FlatcarFetchDialog).vm as unknown as FetchDialogVm
    vm.form.version = 'latest'
    vm.submit()
    await flushPromises()

    expect(fetchMock.mock.calls.some(([url]) => String(url).includes('flatcar:fetch'))).toBe(false)
  })

  it('shows live media_verify progress and errors from the SSE stream', async () => {
    wrapper = mountPage()
    await flushPromises()

    expect(MockEventSource.instances).toHaveLength(1)
    const source = MockEventSource.instances[0]
    source.emit({
      time: '2026-12-18T10:00:00Z',
      session_id: null,
      machine_mac: '',
      phase: 'media_verify',
      outcome: 'ok',
      detail: {
        file: 'flatcar_production_pxe.vmlinuz',
        version: '4116.1.0',
        triggered_by: 'op-1',
      },
    })
    source.emit({
      time: '2026-12-18T10:00:05Z',
      session_id: null,
      machine_mac: '',
      phase: 'media_verify',
      outcome: 'error',
      detail: {
        file: 'flatcar_production_image.bin.bz2',
        version: '4116.1.0',
        error: 'bad signature',
      },
    })
    // Unrelated phases are ignored.
    source.emit({
      time: '2026-12-18T10:00:06Z',
      session_id: 's1',
      machine_mac: 'aa:bb:cc:dd:ee:ff',
      phase: 'dhcp_ack',
      outcome: 'ok',
      detail: { file: 'should-not-appear' },
    })
    await flushPromises()

    const progress = wrapper.get('[data-testid="media-verify-progress"]')
    expect(progress.text()).toContain('flatcar_production_pxe.vmlinuz')
    expect(progress.text()).toContain('flatcar_production_pxe.vmlinuz (4116.1.0): verified')
    expect(progress.text()).toContain('bad signature')
    expect(progress.text()).not.toContain('should-not-appear')
    expect(progress.findAll('[data-testid="media-verify-event"]')).toHaveLength(2)
  })

  it('closes the event stream when the page unmounts', async () => {
    wrapper = mountPage()
    await flushPromises()
    const source = MockEventSource.instances[0]

    wrapper.unmount()
    wrapper = null

    expect(source.closed).toBe(true)
  })
})
