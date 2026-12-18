import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createVuetify } from 'vuetify'
import * as components from 'vuetify/components'
import * as directives from 'vuetify/directives'

import ComposeFetchDialog from '../../src/components/ComposeFetchDialog.vue'
import ConfirmDialog from '../../src/components/ConfirmDialog.vue'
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

describe('pages/BootFilesPage (flatcar updates and compose)', () => {
  const fetchMock = vi.fn()
  const writeText = vi.fn()
  let wrapper: ReturnType<typeof mountPage> | null = null

  const lifecycleRows = [
    ...rows,
    {
      ...base,
      id: 'u1',
      kind: 'flatcar_update',
      os_family: 'flatcar',
      release: 'stable',
      version: '4081.2.0',
      filename: 'flatcar_production_update.gz',
    },
    {
      ...base,
      id: 'c1',
      kind: 'compose_sysext',
      os_family: '',
      release: '',
      version: '5.8.1',
      filename: 'docker-compose-5.8.1-x86-64.raw',
    },
  ]

  const updatePackage = {
    version: '4081.2.0',
    channel: 'stable',
    url: 'http://netboot.lan:8080/flatcar/update/',
    filename: 'flatcar-amd64-4081.2.0.gz',
    size: '471859200',
    hash: 'c2hhMS1iYXNlNjQ=',
    sha256: 'c2hhMjU2LWJhc2U2NA==',
    published: true,
  }

  type Route = (url: string, init?: RequestInit) => Response | undefined
  let route: Route = () => undefined

  function ok(data: unknown): Response {
    return jsonResponse({ success: true, data, error: null })
  }

  function fail(status: number, reason: string, message: string): Response {
    return jsonResponse({ success: false, data: null, error: { reason, message } }, status)
  }

  beforeEach(() => {
    document.body.innerHTML = ''
    setActivePinia(createPinia())
    vi.stubGlobal('fetch', fetchMock)
    vi.stubGlobal('ResizeObserver', ResizeObserverStub)
    vi.stubGlobal('visualViewport', new EventTarget())
    vi.stubGlobal('EventSource', MockEventSource)
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText },
      configurable: true,
    })
    writeText.mockResolvedValue(undefined)
    MockEventSource.instances = []
    route = () => undefined
    fetchMock.mockImplementation((url: string, init?: RequestInit) =>
      Promise.resolve(
        route(url, init) ??
          (url.includes('update-packages')
            ? ok(updatePackage)
            : jsonResponse({
                success: true,
                data: {
                  artifacts: lifecycleRows,
                  meta: { total: String(lifecycleRows.length), page: 1, page_size: 10 },
                },
                error: null,
              })),
      ),
    )
  })

  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
    fetchMock.mockReset()
    writeText.mockReset()
    vi.unstubAllGlobals()
  })

  function calls(fragment: string): [string, RequestInit | undefined][] {
    return fetchMock.mock.calls.filter(([url]) => String(url).includes(fragment)) as [
      string,
      RequestInit | undefined,
    ][]
  }

  it('shows the "Flatcar updates" and "Compose" groups', async () => {
    wrapper = mountPage()
    await flushPromises()
    const groups = [...document.querySelectorAll('[data-testid="artifact-group"]')].map(
      (el) => el.textContent,
    )
    expect(groups).toContain('Flatcar updates')
    expect(groups).toContain('Compose')
    expect(document.body.textContent).toContain('Update payload')
    expect(document.body.textContent).toContain('Compose sysext')
  })

  it('expands an update payload to show the Nebraska registration values with copy buttons', async () => {
    wrapper = mountPage()
    await flushPromises()
    expect(calls('update-packages')).toHaveLength(0)

    await wrapper.get('[data-testid="update-package-btn"]').trigger('click')
    await flushPromises()

    expect(calls('update-packages')[0][0]).toBe('/api/v1/artifacts/update-packages/4081.2.0')
    const card = wrapper.get('[data-testid="update-package"]')
    expect(card.get('[data-testid="package-url"]').text()).toContain(updatePackage.url)
    expect(card.get('[data-testid="package-filename"]').text()).toContain(
      'flatcar-amd64-4081.2.0.gz',
    )
    expect(card.get('[data-testid="package-size"]').text()).toContain('471859200')
    expect(card.get('[data-testid="package-hash"]').text()).toContain(updatePackage.hash)
    expect(card.get('[data-testid="package-sha256"]').text()).toContain(updatePackage.sha256)
    expect(card.get('[data-testid="package-published"]').text()).toBe('published')

    for (const key of ['version', 'channel', 'url', 'filename', 'size', 'hash', 'sha256'])
      expect(card.find(`[data-testid="copy-package-${key}"]`).exists(), key).toBe(true)

    await card.get('[data-testid="copy-package-hash"]').trigger('click')
    await card.get('[data-testid="copy-package-size"]').trigger('click')
    await flushPromises()
    expect(writeText).toHaveBeenCalledWith(updatePackage.hash)
    expect(writeText).toHaveBeenCalledWith('471859200')
  })

  it('shows an error in the package card when the values cannot be loaded', async () => {
    route = (url) =>
      url.includes('update-packages') ? fail(404, 'NOT_FOUND', 'no such payload') : undefined
    wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="update-package-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="update-package"]').text()).toContain('no such payload')
  })

  it('Fetch Compose posts the version and reports the state', async () => {
    route = (url) =>
      url.includes('compose:fetch')
        ? ok({ version: '5.8.1', state: 'accepted', sha256: '' })
        : undefined
    wrapper = mountPage()
    await flushPromises()

    await wrapper.get('[data-testid="fetch-compose-btn"]').trigger('click')
    await flushPromises()
    const dialog = wrapper.findComponent(ComposeFetchDialog)
    expect(dialog.props('modelValue')).toBe(true)
    const vm = dialog.vm as unknown as { form: { version: string }; submit: () => void }
    vm.form.version = '5.8.1'
    vm.submit()
    await flushPromises()

    const [, init] = calls('compose:fetch')[0]
    expect(init?.method).toBe('POST')
    expect(JSON.parse(init?.body as string)).toEqual({ version: '5.8.1' })
    expect(dialog.props('modelValue')).toBe(false)
    expect(wrapper.get('[data-testid="media-verify-last-fetch"]').text()).toBe(
      'Compose 5.8.1: download started',
    )
  })

  it('Fetch Compose rejects a malformed version without calling the API', async () => {
    wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="fetch-compose-btn"]').trigger('click')
    const vm = wrapper.findComponent(ComposeFetchDialog).vm as unknown as {
      form: { version: string }
      submit: () => void
    }
    vm.form.version = 'latest'
    vm.submit()
    await flushPromises()
    expect(calls('compose:fetch')).toHaveLength(0)
    expect(document.body.textContent).toContain('x.y.z')
  })

  it('Fetch Compose shows a hash mismatch and keeps the dialog open', async () => {
    route = (url) =>
      url.includes('compose:fetch') ? fail(400, 'SIGNATURE_INVALID', 'hash mismatch') : undefined
    wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="fetch-compose-btn"]').trigger('click')
    const dialog = wrapper.findComponent(ComposeFetchDialog)
    ;(dialog.vm as unknown as { form: { version: string } }).form.version = '5.8.1'
    ;(dialog.vm as unknown as { submit: () => void }).submit()
    await flushPromises()

    expect(dialog.props('modelValue')).toBe(true)
    expect(dialog.props('errorText')).toMatch(/^Hash mismatch/)
    expect(document.querySelector('[data-testid="compose-fetch-error"]')?.textContent).toContain(
      'Hash mismatch',
    )
  })

  it('forgets a Compose pin after confirmation and explains a 409', async () => {
    route = (url, init) =>
      url.includes('compose-pins') && init?.method === 'DELETE'
        ? fail(409, 'CONFLICT', 'in use')
        : undefined
    wrapper = mountPage()
    await flushPromises()

    await wrapper.get('[data-testid="delete-pin-btn"]').trigger('click')
    await flushPromises()
    const confirm = wrapper
      .findAllComponents(ConfirmDialog)
      .find((c) => c.props('title') === 'Forget Compose pin')
    expect(confirm?.props('modelValue')).toBe(true)
    expect(confirm?.props('message')).toContain('5.8.1')

    confirm?.vm.$emit('confirm')
    await flushPromises()
    expect(calls('compose-pins/5.8.1')[0][1]?.method).toBe('DELETE')
    expect(document.body.textContent).toContain('a profile uses Compose 5.8.1')
  })

  it('closes the pin confirmation once the pin is forgotten', async () => {
    route = (url, init) =>
      url.includes('compose-pins') && init?.method === 'DELETE' ? ok({}) : undefined
    wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="delete-pin-btn"]').trigger('click')
    const confirm = wrapper
      .findAllComponents(ConfirmDialog)
      .find((c) => c.props('title') === 'Forget Compose pin')
    confirm?.vm.$emit('confirm')
    await flushPromises()
    expect(confirm?.props('modelValue')).toBe(false)
  })
})
