/**
 * ArtifactService client: boot-file CRUD (kernel, initrd, iPXE binaries,
 * Flatcar images and signatures, and the hash-pinned Flatcar update payloads
 * and Compose sysext images of 003), the Flatcar and Compose fetch triggers,
 * Compose pin removal, Nebraska package values, plus TFTP/HTTP transfer
 * activity. Uploads and replacements are raw multipart
 * requests; everything else flows through the shared JSON http helper.
 * int64 wire fields (sizes, byte counts, meta.total) arrive as strings under
 * protojson and are coerced with Number().
 */
import { nestPageQuery, request, requestMultipart } from './http'
import type { ArtifactKind, BootArtifact, FlatcarChannel, OSFamily, UbuntuRelease } from './types'

const BASE = '/api/v1/artifacts'

export interface PageMeta {
  readonly total: number
  readonly page: number
  readonly page_size: number
}

export interface ArtifactListPage {
  readonly artifacts: readonly BootArtifact[]
  readonly meta: PageMeta
}

export type TransferProtocol = 'tftp' | 'http'

export interface Transfer {
  readonly time: string
  readonly client_ip: string
  readonly filename: string
  readonly bytes_sent: number
  readonly success: boolean
  readonly error: string
  readonly protocol: TransferProtocol
}

export interface TransferListPage {
  readonly transfers: readonly Transfer[]
  readonly meta: PageMeta
}

export interface ArtifactUploadInput {
  readonly kind: ArtifactKind
  readonly ubuntu_release: UbuntuRelease | ''
  readonly file: File
  /** Omitted or "ubuntu" keeps the original Ubuntu upload form; '' for Compose. */
  readonly os_family?: OSFamily | ''
  /** Flatcar channel. */
  readonly release?: string
  /** Flatcar version. */
  readonly version?: string
  /** Detached OpenPGP signature of `file` (required for Flatcar boot files). */
  readonly signature?: File
  /** Declared SHA-256 (64 lowercase hex) for the pinned kinds (flatcar_update, compose_sysext). */
  readonly sha256?: string
}

export type FlatcarFetchState = 'accepted' | 'already_present' | 'in_progress'

export interface ComposeFetchResult {
  readonly version: string
  readonly state: FlatcarFetchState
  /** The pin, when the version is already present. */
  readonly sha256: string
}

/** The values Nebraska's "Add Package" form needs for a mirrored update payload. */
export interface UpdatePackage {
  readonly version: string
  readonly channel: string
  /** Package URL base; empty when netbootd has no update package URL configured. */
  readonly url: string
  readonly filename: string
  readonly size: number
  /** Base64 SHA-1 of the payload. */
  readonly hash: string
  /** Base64 SHA-256 of the payload. */
  readonly sha256: string
  /** Whether the payload was written to the package directory. */
  readonly published: boolean
}

export interface FlatcarFetchResult {
  readonly channel: string
  /** The resolved version (the channel's current one when none was asked for). */
  readonly version: string
  readonly state: FlatcarFetchState
}

/** Wire shapes: protojson serialises int64 fields as strings. */
interface WireMeta {
  readonly total?: number | string
  readonly page?: number
  readonly page_size?: number
}

interface WireArtifact {
  readonly id: string
  readonly kind: ArtifactKind
  readonly ubuntu_release?: string
  readonly os_family?: string
  readonly release?: string
  readonly version?: string
  readonly filename: string
  readonly size_bytes?: number | string
  readonly sha256: string
  readonly uploaded_by: string
  readonly created_at: string
  readonly updated_at: string
}

interface WireArtifactList {
  readonly artifacts?: readonly WireArtifact[]
  readonly meta?: WireMeta
}

interface WireTransfer {
  readonly time: string
  readonly client_ip?: string
  readonly filename?: string
  readonly bytes_sent?: number | string
  readonly success?: boolean
  readonly error?: string
  readonly protocol?: string
}

interface WireTransferList {
  readonly transfers?: readonly WireTransfer[]
  readonly meta?: WireMeta
}

function normalizeMeta(meta: WireMeta | undefined, fallbackCount: number): PageMeta {
  return {
    total: Number(meta?.total ?? fallbackCount),
    page: Number(meta?.page ?? 1),
    page_size: Number(meta?.page_size ?? fallbackCount),
  }
}

function normalizeRelease(value: string | undefined): UbuntuRelease | null {
  return value === 'jammy' || value === 'noble' ? value : null
}

/** Legacy rows predate os_family: a row with an Ubuntu release is Ubuntu. */
function normalizeOSFamily(wire: WireArtifact): OSFamily | '' {
  if (
    wire.os_family === 'flatcar' ||
    wire.os_family === 'ubuntu_cloud' ||
    wire.os_family === 'ubuntu'
  )
    return wire.os_family
  return normalizeRelease(wire.ubuntu_release) ? 'ubuntu' : ''
}

function normalizeArtifact(wire: WireArtifact): BootArtifact {
  return {
    id: wire.id,
    kind: wire.kind,
    ubuntu_release: normalizeRelease(wire.ubuntu_release),
    os_family: normalizeOSFamily(wire),
    release: wire.release || wire.ubuntu_release || '',
    version: wire.version ?? '',
    filename: wire.filename,
    size_bytes: Number(wire.size_bytes ?? 0),
    sha256: wire.sha256,
    uploaded_by: wire.uploaded_by,
    created_at: wire.created_at,
    updated_at: wire.updated_at,
  }
}

function normalizeTransfer(wire: WireTransfer): Transfer {
  return {
    time: wire.time,
    client_ip: wire.client_ip ?? '',
    filename: wire.filename ?? '',
    bytes_sent: Number(wire.bytes_sent ?? 0),
    success: wire.success ?? false,
    error: wire.error ?? '',
    protocol: wire.protocol === 'http' ? 'http' : 'tftp',
  }
}

export interface ArtifactListFilters {
  readonly page?: number
  readonly page_size?: number
}

export async function listArtifacts(filters: ArtifactListFilters = {}): Promise<ArtifactListPage> {
  // ListArtifacts takes a bare PageRequest — flat page/page_size keys.
  const data = await request<WireArtifactList>(BASE, { query: { ...filters } })
  const artifacts = (data.artifacts ?? []).map(normalizeArtifact)
  return { artifacts, meta: normalizeMeta(data.meta, artifacts.length) }
}

export async function getArtifact(id: string): Promise<BootArtifact> {
  const data = await request<WireArtifact>(`${BASE}/${encodeURIComponent(id)}`)
  return normalizeArtifact(data)
}

/** Kinds stored against a declared SHA-256 pin instead of a signature (003). */
export const PINNED_KINDS: readonly ArtifactKind[] = ['flatcar_update', 'compose_sysext']

function buildPinnedForm(input: ArtifactUploadInput): FormData {
  const form = new FormData()
  form.append('kind', input.kind)
  if (input.kind === 'flatcar_update') {
    form.append('os_family', 'flatcar')
    form.append('release', input.release ?? '')
  }
  form.append('version', input.version ?? '')
  form.append('sha256', (input.sha256 ?? '').trim().toLowerCase())
  form.append('file', input.file)
  return form
}

function buildUploadForm(input: ArtifactUploadInput): FormData {
  if (PINNED_KINDS.includes(input.kind)) return buildPinnedForm(input)
  const form = new FormData()
  if (input.os_family === 'flatcar') {
    form.append('os_family', 'flatcar')
    form.append('kind', input.kind)
    form.append('release', input.release ?? '')
    form.append('version', input.version ?? '')
    form.append('file', input.file)
    if (input.signature) form.append('signature', input.signature)
    return form
  }
  form.append('kind', input.kind)
  form.append('ubuntu_release', input.ubuntu_release)
  form.append('file', input.file)
  return form
}

export async function uploadArtifact(input: ArtifactUploadInput): Promise<BootArtifact> {
  const data = await requestMultipart<WireArtifact>(BASE, buildUploadForm(input), {
    method: 'POST',
  })
  return normalizeArtifact(data)
}

export async function replaceArtifact(
  id: string,
  input: ArtifactUploadInput,
): Promise<BootArtifact> {
  const data = await requestMultipart<WireArtifact>(
    `${BASE}/${encodeURIComponent(id)}`,
    buildUploadForm(input),
    { method: 'PUT' },
  )
  return normalizeArtifact(data)
}

interface WireFetchReply {
  readonly channel?: string
  readonly version?: string
  readonly state?: string
}

/**
 * Ask the server to download and verify a Flatcar version (empty = the
 * channel's current one). Progress arrives as `media_verify` SSE events.
 */
export async function fetchFlatcar(
  channel: FlatcarChannel,
  version = '',
): Promise<FlatcarFetchResult> {
  const trimmed = version.trim()
  const data = await request<WireFetchReply>(`${BASE}/flatcar:fetch`, {
    method: 'POST',
    body: trimmed ? { channel, version: trimmed } : { channel },
  })
  return {
    channel: data.channel ?? channel,
    version: data.version ?? trimmed,
    state: normalizeFetchState(data.state),
  }
}

function normalizeFetchState(state: string | undefined): FlatcarFetchState {
  return state === 'already_present' || state === 'in_progress' ? state : 'accepted'
}

export type CloudImageState = 'downloading' | 'verifying' | 'preparing' | 'ready' | 'failed'

/** One version of the Ubuntu cloud image on the server (004). */
export interface CloudImage {
  readonly version: string
  readonly state: CloudImageState
  readonly error: string
  readonly size_bytes: number
  readonly disk_bytes: number
  readonly source: string
  readonly in_use: boolean
  readonly updated_at: string
}

type WireCloudImage = Partial<Omit<CloudImage, 'size_bytes' | 'disk_bytes'>> & {
  readonly size_bytes?: number | string
  readonly disk_bytes?: number | string
}

export interface CloudImageFetchResult {
  readonly version: string
  readonly state: FlatcarFetchState
}

/** The server's Ubuntu cloud images, newest first. */
export async function listCloudImages(): Promise<readonly CloudImage[]> {
  const data = await request<{ readonly images?: readonly WireCloudImage[] }>(
    `${BASE}/cloud-images`,
  )
  return (data.images ?? []).map((image) => ({
    version: image.version ?? '',
    state: image.state ?? 'failed',
    error: image.error ?? '',
    size_bytes: Number(image.size_bytes ?? 0),
    disk_bytes: Number(image.disk_bytes ?? 0),
    source: image.source ?? '',
    in_use: image.in_use ?? false,
    updated_at: image.updated_at ?? '',
  }))
}

/**
 * Ask the server to mirror an Ubuntu cloud image (empty = the newest).
 * Progress arrives as `media_verify` and `media_prepare` events.
 */
export async function fetchCloudImage(version = ''): Promise<CloudImageFetchResult> {
  const trimmed = version.trim()
  const data = await request<WireFetchReply>(`${BASE}/cloud-image:fetch`, {
    method: 'POST',
    body: trimmed ? { version: trimmed } : {},
  })
  return { version: data.version ?? trimmed, state: normalizeFetchState(data.state) }
}

interface WireComposeFetchReply {
  readonly version?: string
  readonly state?: string
  readonly sha256?: string
}

/**
 * Ask the server to mirror a Compose version: it checks the upstream
 * SHA256SUMS, then downloads, verifies and pins the sysext image in the
 * background. Progress arrives as `media_verify` events (kind=compose_sysext).
 */
export async function fetchCompose(version: string): Promise<ComposeFetchResult> {
  const trimmed = version.trim()
  const data = await request<WireComposeFetchReply>(`${BASE}/compose:fetch`, {
    method: 'POST',
    body: { version: trimmed },
  })
  return {
    version: data.version || trimmed,
    state: normalizeFetchState(data.state),
    sha256: data.sha256 ?? '',
  }
}

/** Forget a Compose version's pinned hash (409 while a profile references it). */
export function deleteComposePin(version: string): Promise<void> {
  return request<void>(`${BASE}/compose-pins/${encodeURIComponent(version)}`, {
    method: 'DELETE',
  })
}

interface WireUpdatePackage {
  readonly version?: string
  readonly channel?: string
  readonly url?: string
  readonly filename?: string
  readonly size?: number | string
  readonly hash?: string
  readonly sha256?: string
  readonly published?: boolean
}

/** Nebraska "Add Package" values for a mirrored Flatcar update payload. */
export async function getUpdatePackage(version: string): Promise<UpdatePackage> {
  const data = await request<WireUpdatePackage>(
    `${BASE}/update-packages/${encodeURIComponent(version)}`,
  )
  return {
    version: data.version || version,
    channel: data.channel ?? '',
    url: data.url ?? '',
    filename: data.filename ?? '',
    size: Number(data.size ?? 0),
    hash: data.hash ?? '',
    sha256: data.sha256 ?? '',
    published: data.published ?? false,
  }
}

/** The server caps list pages at 200 rows. */
const MAX_PAGE_SIZE = 200

/** Every artifact row, paging through the list (e.g. to find the mirrored Compose versions). */
export async function listAllArtifacts(): Promise<readonly BootArtifact[]> {
  const all: BootArtifact[] = []
  for (let page = 1; ; page += 1) {
    const result = await listArtifacts({ page, page_size: MAX_PAGE_SIZE })
    all.push(...result.artifacts)
    if (result.artifacts.length < MAX_PAGE_SIZE || all.length >= result.meta.total) return all
  }
}

export function deleteArtifact(id: string): Promise<void> {
  return request<void>(`${BASE}/${encodeURIComponent(id)}`, { method: 'DELETE' })
}

export interface TransferListFilters {
  readonly page?: number
  readonly page_size?: number
  readonly filename?: string
}

export async function listTransfers(filters: TransferListFilters = {}): Promise<TransferListPage> {
  const data = await request<WireTransferList>(`${BASE}/transfers`, {
    query: nestPageQuery(filters),
  })
  const transfers = (data.transfers ?? []).map(normalizeTransfer)
  return { transfers, meta: normalizeMeta(data.meta, transfers.length) }
}
