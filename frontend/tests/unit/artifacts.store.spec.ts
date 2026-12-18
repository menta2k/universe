import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { ApiError } from '../../src/api/http'
import { useArtifactsStore } from '../../src/stores/artifacts'

const artifact = {
  id: 'b1000000-0000-4000-8000-000000000001',
  kind: 'kernel',
  ubuntu_release: 'noble',
  filename: 'vmlinuz-noble',
  size_bytes: '10485760',
  sha256: 'a'.repeat(64),
  uploaded_by: 'op-1',
  created_at: '2026-07-18T10:00:00Z',
  updated_at: '2026-07-18T10:00:00Z',
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

function listResponse(artifacts: unknown[], total = artifacts.length): Response {
  return jsonResponse({
    success: true,
    data: { artifacts, meta: { total: String(total), page: 1, page_size: 10 } },
    error: null,
  })
}

function newFile(): File {
  return new File([new Uint8Array([1, 2, 3])], 'vmlinuz-noble', {
    type: 'application/octet-stream',
  })
}

describe('stores/artifacts', () => {
  const fetchMock = vi.fn()

  beforeEach(() => {
    setActivePinia(createPinia())
    vi.stubGlobal('fetch', fetchMock)
  })

  afterEach(() => {
    fetchMock.mockReset()
    vi.unstubAllGlobals()
  })

  it('fetchArtifacts stores the list and coerces int64 size and total', async () => {
    fetchMock.mockResolvedValueOnce(listResponse([artifact], 7))

    const store = useArtifactsStore()
    await store.fetchArtifacts()

    expect(store.artifacts).toHaveLength(1)
    expect(store.artifacts[0].size_bytes).toBe(10485760)
    expect(store.artifacts[0].ubuntu_release).toBe('noble')
    expect(store.total).toBe(7)
    expect(store.loading).toBe(false)
    expect(store.error).toBeNull()
    const [url] = fetchMock.mock.calls[0] as [string]
    expect(url).toContain('/api/v1/artifacts?')
    expect(url).toContain('page=1')
  })

  it('fetchArtifacts surfaces server errors and clears the list', async () => {
    fetchMock.mockResolvedValueOnce(
      jsonResponse(
        { success: false, data: null, error: { reason: 'INTERNAL', message: 'boom' } },
        500,
      ),
    )

    const store = useArtifactsStore()
    await store.fetchArtifacts()

    expect(store.error).toBe('boom')
    expect(store.artifacts).toEqual([])
    expect(store.total).toBe(0)
  })

  it('uploadArtifact posts multipart form data and refreshes the list', async () => {
    fetchMock
      .mockResolvedValueOnce(jsonResponse({ success: true, data: artifact, error: null }))
      .mockResolvedValueOnce(listResponse([artifact]))

    const store = useArtifactsStore()
    await store.uploadArtifact({ kind: 'kernel', ubuntu_release: 'noble', file: newFile() })

    expect(fetchMock).toHaveBeenCalledTimes(2)
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(url).toBe('/api/v1/artifacts')
    expect(init.method).toBe('POST')
    expect(init.body).toBeInstanceOf(FormData)
    const form = init.body as FormData
    expect(form.get('kind')).toBe('kernel')
    expect(form.get('ubuntu_release')).toBe('noble')
    expect(form.get('file')).toBeInstanceOf(File)
    // Browser must set the multipart boundary itself; we never send Content-Type.
    const headers = (init.headers ?? {}) as Record<string, string>
    expect(headers['Content-Type']).toBeUndefined()
    expect(store.artifacts).toHaveLength(1)
    expect(store.uploading).toBe(false)
  })

  it('uploadArtifact surfaces 422 field details to the caller', async () => {
    fetchMock.mockResolvedValueOnce(
      jsonResponse(
        {
          success: false,
          data: null,
          error: {
            reason: 'VALIDATION_FAILED',
            message: 'validation failed',
            details: { file: 'unsupported file type' },
          },
        },
        422,
      ),
    )

    const store = useArtifactsStore()
    const failure = await store
      .uploadArtifact({ kind: 'other', ubuntu_release: '', file: newFile() })
      .then(() => null)
      .catch((e: unknown) => e)

    expect(failure).toBeInstanceOf(ApiError)
    expect((failure as ApiError).details).toEqual({ file: 'unsupported file type' })
    expect(store.error).toBe('validation failed')
    expect(store.uploading).toBe(false)
  })

  it('replaceArtifact issues PUT and updates the row immutably', async () => {
    fetchMock.mockResolvedValueOnce(listResponse([artifact]))
    const store = useArtifactsStore()
    await store.fetchArtifacts()
    const before = store.artifacts

    const replaced = { ...artifact, sha256: 'b'.repeat(64), size_bytes: '2048' }
    fetchMock.mockResolvedValueOnce(jsonResponse({ success: true, data: replaced, error: null }))
    await store.replaceArtifact(artifact.id, {
      kind: 'kernel',
      ubuntu_release: 'noble',
      file: newFile(),
    })

    expect(store.artifacts).not.toBe(before)
    expect(store.artifacts[0].sha256).toBe('b'.repeat(64))
    expect(store.artifacts[0].size_bytes).toBe(2048)
    const [url, init] = fetchMock.mock.calls[1] as [string, RequestInit]
    expect(url).toBe(`/api/v1/artifacts/${artifact.id}`)
    expect(init.method).toBe('PUT')
  })

  it('deleteArtifact issues DELETE and refreshes the list', async () => {
    fetchMock
      .mockResolvedValueOnce(jsonResponse({ success: true, data: null, error: null }))
      .mockResolvedValueOnce(listResponse([]))

    const store = useArtifactsStore()
    await store.deleteArtifact(artifact.id)

    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(url).toBe(`/api/v1/artifacts/${artifact.id}`)
    expect(init.method).toBe('DELETE')
    expect(store.artifacts).toEqual([])
  })

  it('deleteArtifact rethrows a 409 conflict when referenced by a profile', async () => {
    fetchMock.mockResolvedValueOnce(
      jsonResponse(
        {
          success: false,
          data: null,
          error: { reason: 'CONFLICT', message: 'referenced by a profile' },
        },
        409,
      ),
    )

    const store = useArtifactsStore()
    const failure = await store
      .deleteArtifact(artifact.id)
      .then(() => null)
      .catch((e: unknown) => e)

    expect(failure).toBeInstanceOf(ApiError)
    expect((failure as ApiError).status).toBe(409)
    expect(store.error).toBe('referenced by a profile')
  })

  it('fetchTransfers stores rows, coerces bytes_sent, and applies the filename filter', async () => {
    fetchMock.mockResolvedValueOnce(
      jsonResponse({
        success: true,
        data: {
          transfers: [
            {
              time: '2026-07-18T09:00:00Z',
              client_ip: '10.0.0.5',
              filename: 'vmlinuz-noble',
              bytes_sent: '10485760',
              success: true,
              error: '',
              protocol: 'tftp',
            },
          ],
          meta: { total: '1', page: 1, page_size: 50 },
        },
        error: null,
      }),
    )

    const store = useArtifactsStore()
    store.transfersFilename = 'vmlinuz'
    await store.fetchTransfers()

    expect(store.transfers).toHaveLength(1)
    expect(store.transfers[0].bytes_sent).toBe(10485760)
    expect(store.transfers[0].protocol).toBe('tftp')
    expect(store.transfers[0].success).toBe(true)
    const [url] = fetchMock.mock.calls[0] as [string]
    expect(url).toContain('/api/v1/artifacts/transfers?')
    expect(url).toContain('filename=vmlinuz')
  })
})

describe('stores/artifacts (flatcar)', () => {
  const fetchMock = vi.fn()

  const flatcarKernel = {
    ...artifact,
    id: 'b1000000-0000-4000-8000-0000000000f1',
    kind: 'kernel',
    ubuntu_release: '',
    os_family: 'flatcar',
    release: 'stable',
    version: '4081.2.0',
    filename: 'flatcar_production_pxe.vmlinuz',
  }
  const flatcarImage = {
    ...flatcarKernel,
    id: 'b1000000-0000-4000-8000-0000000000f2',
    kind: 'flatcar_image',
    filename: 'flatcar_production_image.bin.bz2',
  }
  const ipxe = {
    ...artifact,
    id: 'b1000000-0000-4000-8000-0000000000a1',
    kind: 'ipxe_bin',
    ubuntu_release: '',
    filename: 'undionly.kpxe',
  }

  beforeEach(() => {
    setActivePinia(createPinia())
    vi.stubGlobal('fetch', fetchMock)
  })

  afterEach(() => {
    fetchMock.mockReset()
    vi.unstubAllGlobals()
  })

  it('normalises os_family, release and version, inferring ubuntu for legacy rows', async () => {
    fetchMock.mockResolvedValueOnce(listResponse([artifact, flatcarKernel, ipxe]))
    const store = useArtifactsStore()
    await store.fetchArtifacts()

    expect(store.artifacts[0]).toMatchObject({ os_family: 'ubuntu', release: 'noble', version: '' })
    expect(store.artifacts[1]).toMatchObject({
      os_family: 'flatcar',
      release: 'stable',
      version: '4081.2.0',
      ubuntu_release: null,
    })
    expect(store.artifacts[2]).toMatchObject({ os_family: '', release: '', version: '' })
  })

  it('groups rows by OS family, then release and version', async () => {
    fetchMock.mockResolvedValueOnce(listResponse([ipxe, flatcarImage, artifact, flatcarKernel]))
    const store = useArtifactsStore()
    await store.fetchArtifacts()

    const groups = store.artifactRows.map((row) => row.group)
    expect(groups).toEqual([
      'Flatcar · stable · 4081.2.0',
      'Flatcar · stable · 4081.2.0',
      'Ubuntu · noble',
      'Shared files',
    ])
    expect(store.artifactRows[0].id).toBe(flatcarImage.id)
  })

  it('fetchFlatcar POSTs the channel and version and returns the resolved state', async () => {
    fetchMock.mockResolvedValueOnce(
      jsonResponse({
        success: true,
        data: { channel: 'beta', version: '4116.1.0', state: 'accepted' },
        error: null,
      }),
    )
    const store = useArtifactsStore()
    const result = await store.fetchFlatcar('beta', '4116.1.0')

    expect(result).toEqual({ channel: 'beta', version: '4116.1.0', state: 'accepted' })
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(url).toBe('/api/v1/artifacts/flatcar:fetch')
    expect(init.method).toBe('POST')
    expect(JSON.parse(init.body as string)).toEqual({ channel: 'beta', version: '4116.1.0' })
    expect(store.fetching).toBe(false)
  })

  it('fetchFlatcar omits an empty version (the channel current)', async () => {
    fetchMock.mockResolvedValueOnce(
      jsonResponse({
        success: true,
        data: { channel: 'stable', version: '4081.2.0', state: 'already_present' },
        error: null,
      }),
    )
    const store = useArtifactsStore()
    const result = await store.fetchFlatcar('stable', '')

    expect(result.state).toBe('already_present')
    const [, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(JSON.parse(init.body as string)).toEqual({ channel: 'stable' })
  })

  it('fetchFlatcar surfaces UPSTREAM_UNAVAILABLE with its reason', async () => {
    fetchMock.mockResolvedValueOnce(
      jsonResponse(
        {
          success: false,
          data: null,
          error: { reason: 'UPSTREAM_UNAVAILABLE', message: 'cannot resolve stable' },
        },
        502,
      ),
    )
    const store = useArtifactsStore()
    const failure = await store
      .fetchFlatcar('stable', '')
      .then(() => null)
      .catch((e: unknown) => e)

    expect(failure).toBeInstanceOf(ApiError)
    expect((failure as ApiError).status).toBe(502)
    expect((failure as ApiError).reason).toBe('UPSTREAM_UNAVAILABLE')
    expect(store.error).toBe('cannot resolve stable')
  })

  it('uploadArtifact sends the flatcar fields and the signature part', async () => {
    fetchMock
      .mockResolvedValueOnce(jsonResponse({ success: true, data: flatcarKernel, error: null }))
      .mockResolvedValueOnce(listResponse([flatcarKernel]))
    const store = useArtifactsStore()
    const signature = new File([new Uint8Array([9])], 'vmlinuz.sig')
    await store.uploadArtifact({
      kind: 'kernel',
      ubuntu_release: '',
      os_family: 'flatcar',
      release: 'stable',
      version: '4081.2.0',
      file: newFile(),
      signature,
    })

    const form = (fetchMock.mock.calls[0] as [string, RequestInit])[1].body as FormData
    expect(form.get('os_family')).toBe('flatcar')
    expect(form.get('kind')).toBe('kernel')
    expect(form.get('release')).toBe('stable')
    expect(form.get('version')).toBe('4081.2.0')
    expect(form.get('file')).toBeInstanceOf(File)
    expect(form.get('signature')).toBeInstanceOf(File)
    expect(form.has('ubuntu_release')).toBe(false)
  })
})

describe('stores/artifacts (lifecycle media)', () => {
  const fetchMock = vi.fn()

  const base = {
    size_bytes: '1024',
    uploaded_by: 'op-1',
    created_at: '2026-12-01T10:00:00Z',
    updated_at: '2026-12-01T10:00:00Z',
  }
  const compose = (version: string) => ({
    ...base,
    id: `c-${version}`,
    kind: 'compose_sysext',
    os_family: '',
    release: '',
    version,
    filename: `docker-compose-${version}-x86-64.raw`,
    sha256: 'c'.repeat(64),
  })
  const update = {
    ...base,
    id: 'u-1',
    kind: 'flatcar_update',
    os_family: 'flatcar',
    release: 'stable',
    version: '4081.2.0',
    filename: 'flatcar_production_update.gz',
    sha256: 'd'.repeat(64),
  }
  const kernel = {
    ...base,
    id: 'k-1',
    kind: 'kernel',
    os_family: 'flatcar',
    release: 'stable',
    version: '4081.2.0',
    filename: 'flatcar_production_pxe.vmlinuz',
    sha256: 'e'.repeat(64),
  }

  function errorResponse(status: number, reason: string, message: string): Response {
    return jsonResponse({ success: false, data: null, error: { reason, message } }, status)
  }

  beforeEach(() => {
    setActivePinia(createPinia())
    vi.stubGlobal('fetch', fetchMock)
  })

  afterEach(() => {
    fetchMock.mockReset()
    vi.unstubAllGlobals()
  })

  it('groups update payloads under "Flatcar updates" and Compose images under "Compose"', async () => {
    fetchMock.mockResolvedValueOnce(
      listResponse([artifact, compose('5.7.0'), update, compose('5.8.1'), kernel]),
    )
    const store = useArtifactsStore()
    await store.fetchArtifacts()

    expect(store.artifactRows.map((row) => row.group)).toEqual([
      'Flatcar · stable · 4081.2.0',
      'Flatcar updates',
      'Compose',
      'Compose',
      'Ubuntu · noble',
    ])
    expect(store.artifactRows[2].version).toBe('5.8.1')
  })

  it('fetchCompose POSTs the version and returns the state and pin', async () => {
    fetchMock.mockResolvedValueOnce(
      jsonResponse({
        success: true,
        data: { version: '5.8.1', state: 'already_present', sha256: 'f'.repeat(64) },
        error: null,
      }),
    )
    const store = useArtifactsStore()
    const result = await store.fetchCompose(' 5.8.1 ')

    expect(result).toEqual({ version: '5.8.1', state: 'already_present', sha256: 'f'.repeat(64) })
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(url).toBe('/api/v1/artifacts/compose:fetch')
    expect(init.method).toBe('POST')
    expect(JSON.parse(init.body as string)).toEqual({ version: '5.8.1' })
    expect(store.fetching).toBe(false)
  })

  it('fetchCompose defaults a missing reply to accepted and rethrows a hash mismatch', async () => {
    fetchMock
      .mockResolvedValueOnce(jsonResponse({ success: true, data: {}, error: null }))
      .mockResolvedValueOnce(errorResponse(400, 'SIGNATURE_INVALID', 'hash mismatch'))
    const store = useArtifactsStore()
    expect(await store.fetchCompose('5.8.1')).toEqual({
      version: '5.8.1',
      state: 'accepted',
      sha256: '',
    })

    const failure = await store
      .fetchCompose('5.8.1')
      .then(() => null)
      .catch((e: unknown) => e)
    expect((failure as ApiError).reason).toBe('SIGNATURE_INVALID')
    expect(store.error).toBe('hash mismatch')
  })

  it('deleteComposePin DELETEs the pin and refreshes; a 409 is rethrown', async () => {
    fetchMock
      .mockResolvedValueOnce(jsonResponse({ success: true, data: {}, error: null }))
      .mockResolvedValueOnce(listResponse([]))
      .mockResolvedValueOnce(errorResponse(409, 'CONFLICT', 'compose version in use'))
    const store = useArtifactsStore()
    await store.deleteComposePin('5.8.1')

    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit]
    expect(url).toBe('/api/v1/artifacts/compose-pins/5.8.1')
    expect(init.method).toBe('DELETE')
    expect(fetchMock).toHaveBeenCalledTimes(2)

    const failure = await store
      .deleteComposePin('5.8.1')
      .then(() => null)
      .catch((e: unknown) => e)
    expect((failure as ApiError).status).toBe(409)
  })

  it('loadUpdatePackage normalises the int64 size and caches per version', async () => {
    fetchMock.mockResolvedValueOnce(
      jsonResponse({
        success: true,
        data: {
          version: '4081.2.0',
          channel: 'stable',
          url: 'http://netboot.lan/updates/',
          filename: 'flatcar-amd64-4081.2.0.gz',
          size: '471859200',
          hash: 'c2hhMQ==',
          sha256: 'c2hhMjU2',
          published: true,
        },
        error: null,
      }),
    )
    const store = useArtifactsStore()
    const pkg = await store.loadUpdatePackage('4081.2.0')
    expect(pkg).toEqual({
      version: '4081.2.0',
      channel: 'stable',
      url: 'http://netboot.lan/updates/',
      filename: 'flatcar-amd64-4081.2.0.gz',
      size: 471859200,
      hash: 'c2hhMQ==',
      sha256: 'c2hhMjU2',
      published: true,
    })
    expect((fetchMock.mock.calls[0] as [string])[0]).toBe(
      '/api/v1/artifacts/update-packages/4081.2.0',
    )

    await store.loadUpdatePackage('4081.2.0')
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it('loadUpdatePackage fills defaults for an empty reply', async () => {
    fetchMock.mockResolvedValueOnce(jsonResponse({ success: true, data: {}, error: null }))
    const store = useArtifactsStore()
    expect(await store.loadUpdatePackage('4081.2.0')).toMatchObject({
      version: '4081.2.0',
      url: '',
      size: 0,
      published: false,
    })
  })

  it('loadComposeVersions pages through all artifacts and lists Compose versions newest first', async () => {
    const fullPage = Array.from({ length: 200 }, (_, i) => ({ ...artifact, id: `a-${i}` }))
    fetchMock
      .mockResolvedValueOnce(listResponse([...fullPage.slice(0, 199), compose('5.7.0')], 202))
      .mockResolvedValueOnce(listResponse([compose('5.10.0'), compose('5.7.0')], 202))
    const store = useArtifactsStore()

    expect(await store.loadComposeVersions()).toEqual(['5.10.0', '5.7.0'])
    expect(store.composeVersions).toEqual(['5.10.0', '5.7.0'])
    const urls = fetchMock.mock.calls.map(([url]) => String(url))
    expect(urls[0]).toContain('page_size=200')
    expect(urls[1]).toContain('page=2')
  })

  it('loadComposeVersions keeps the previous list when the request fails', async () => {
    fetchMock
      .mockResolvedValueOnce(listResponse([compose('5.8.1')]))
      .mockResolvedValueOnce(errorResponse(500, 'INTERNAL', 'boom'))
    const store = useArtifactsStore()
    await store.loadComposeVersions()
    expect(await store.loadComposeVersions()).toEqual(['5.8.1'])
  })

  it('uploads a Compose image with its version and declared sha256, without os_family', async () => {
    fetchMock
      .mockResolvedValueOnce(jsonResponse({ success: true, data: compose('5.8.1'), error: null }))
      .mockResolvedValueOnce(listResponse([compose('5.8.1')]))
    const store = useArtifactsStore()
    await store.uploadArtifact({
      kind: 'compose_sysext',
      ubuntu_release: '',
      os_family: '',
      version: '5.8.1',
      sha256: ` ${'A'.repeat(64)} `,
      file: newFile(),
    })

    const form = (fetchMock.mock.calls[0] as [string, RequestInit])[1].body as FormData
    expect(form.get('kind')).toBe('compose_sysext')
    expect(form.get('version')).toBe('5.8.1')
    expect(form.get('sha256')).toBe('a'.repeat(64))
    expect(form.get('file')).toBeInstanceOf(File)
    expect(form.has('os_family')).toBe(false)
    expect(form.has('signature')).toBe(false)
  })

  it('uploads a Flatcar update payload with its channel, version and sha256', async () => {
    fetchMock
      .mockResolvedValueOnce(jsonResponse({ success: true, data: update, error: null }))
      .mockResolvedValueOnce(listResponse([update]))
    const store = useArtifactsStore()
    await store.uploadArtifact({
      kind: 'flatcar_update',
      ubuntu_release: '',
      os_family: 'flatcar',
      release: 'stable',
      version: '4081.2.0',
      sha256: 'd'.repeat(64),
      file: newFile(),
    })

    const form = (fetchMock.mock.calls[0] as [string, RequestInit])[1].body as FormData
    expect(form.get('kind')).toBe('flatcar_update')
    expect(form.get('os_family')).toBe('flatcar')
    expect(form.get('release')).toBe('stable')
    expect(form.get('version')).toBe('4081.2.0')
    expect(form.get('sha256')).toBe('d'.repeat(64))
  })
})
