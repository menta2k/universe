/**
 * Boot-file grouping and labels for the Boot Files table: Flatcar versions
 * first (by channel, newest version first), then the Flatcar update payloads
 * and the Compose images (003), then Ubuntu releases, then the shared,
 * unscoped files (iPXE binaries, other). Rows keep their server order inside
 * a group. Also: the mirrored Compose versions, the Nebraska package fields
 * and the fetch/verify progress texts.
 */
import type { ComposeFetchResult, FlatcarFetchResult, UpdatePackage } from '../api/artifacts'
import { ApiError } from '../api/http'
import type { ArtifactKind, BootArtifact, ProvisioningEvent } from '../api/types'
import { formatBytes } from './bytes'

export interface ArtifactRow extends BootArtifact {
  /** Group header label, e.g. "Flatcar · stable · 4081.2.0". */
  readonly group: string
}

export const SHARED_GROUP = 'Shared files'
export const FLATCAR_UPDATES_GROUP = 'Flatcar updates'
export const COMPOSE_GROUP = 'Compose'
export const CLOUD_IMAGE_GROUP = 'Ubuntu cloud image'

export const KIND_LABELS: Readonly<Record<ArtifactKind, string>> = {
  kernel: 'Kernel',
  initrd: 'Initrd',
  ipxe_bin: 'iPXE binary',
  other: 'Other',
  flatcar_image: 'Flatcar image',
  signature: 'Signature',
  flatcar_update: 'Update payload',
  compose_sysext: 'Compose sysext',
  cloud_image: 'Cloud image',
  support_packages: 'Support packages',
}

export const KIND_COLORS: Readonly<Record<ArtifactKind, string>> = {
  kernel: 'primary',
  initrd: 'indigo',
  ipxe_bin: 'teal',
  other: 'grey',
  flatcar_image: 'blue',
  signature: 'blue-grey',
  flatcar_update: 'cyan',
  compose_sysext: 'purple',
  cloud_image: 'deep-purple',
  support_packages: 'brown',
}

export function artifactGroup(artifact: BootArtifact): string {
  if (artifact.kind === 'flatcar_update') return FLATCAR_UPDATES_GROUP
  if (artifact.kind === 'compose_sysext') return COMPOSE_GROUP
  if (artifact.os_family === 'flatcar') {
    const version = artifact.version ? ` · ${artifact.version}` : ''
    return `Flatcar · ${artifact.release || 'unknown'}${version}`
  }
  if (artifact.os_family === 'ubuntu_cloud') return CLOUD_IMAGE_GROUP
  if (artifact.os_family === 'ubuntu') return `Ubuntu · ${artifact.release || 'unknown'}`
  return SHARED_GROUP
}

function groupRank(artifact: BootArtifact): number {
  if (artifact.kind === 'flatcar_update') return 1
  if (artifact.kind === 'compose_sysext') return 2
  if (artifact.os_family === 'flatcar') return 0
  if (artifact.os_family === 'ubuntu_cloud') return 3
  if (artifact.os_family === 'ubuntu') return 4
  return 5
}

/** Compare dotted numeric versions, newest first. */
function compareVersionsDesc(a: string, b: string): number {
  const pa = a.split('.').map(Number)
  const pb = b.split('.').map(Number)
  for (let i = 0; i < Math.max(pa.length, pb.length); i += 1) {
    const diff = (pb[i] ?? 0) - (pa[i] ?? 0)
    if (diff !== 0) return diff
  }
  return 0
}

function compareArtifacts(a: BootArtifact, b: BootArtifact): number {
  const rank = groupRank(a) - groupRank(b)
  if (rank !== 0) return rank
  const release = a.release.localeCompare(b.release)
  if (release !== 0) return release
  return compareVersionsDesc(a.version, b.version)
}

/** Sorted rows with their group label (Array.prototype.sort is stable). */
export function groupArtifacts(artifacts: readonly BootArtifact[]): readonly ArtifactRow[] {
  return [...artifacts]
    .sort(compareArtifacts)
    .map((artifact) => ({ ...artifact, group: artifactGroup(artifact) }))
}

/** Distinct versions of the stored Compose images, newest first. */
export function composeVersionsOf(artifacts: readonly BootArtifact[]): readonly string[] {
  const versions = artifacts
    .filter((a) => a.kind === 'compose_sysext' && a.version)
    .map((a) => a.version)
  return [...new Set(versions)].sort(compareVersionsDesc)
}

export interface PackageField {
  readonly key: string
  readonly label: string
  /** The exact text to copy. */
  readonly value: string
  /** Optional human-friendly addition, e.g. "1.2 MB". */
  readonly note?: string
}

/** The Nebraska "Add Package" values, in the form's order. */
export function updatePackageFields(pkg: UpdatePackage): readonly PackageField[] {
  return [
    { key: 'version', label: 'Version', value: pkg.version },
    { key: 'channel', label: 'Channel', value: pkg.channel },
    { key: 'url', label: 'URL', value: pkg.url },
    { key: 'filename', label: 'Filename', value: pkg.filename },
    { key: 'size', label: 'Size (bytes)', value: String(pkg.size), note: formatBytes(pkg.size) },
    { key: 'hash', label: 'Hash (SHA-1, base64)', value: pkg.hash },
    { key: 'sha256', label: 'SHA-256 (base64)', value: pkg.sha256 },
  ]
}

/** Friendly text for a failed Compose fetch (hash mismatch, upstream down, bad version). */
export function composeFetchErrorText(error: unknown): string {
  if (error instanceof ApiError) {
    if (error.reason === 'SIGNATURE_INVALID')
      return `Hash mismatch: the download does not match the upstream SHA256SUMS or the existing pin (${error.message}).`
    if (error.reason === 'UPSTREAM_UNAVAILABLE') return `Upstream unavailable: ${error.message}`
    const field = error.details?.version
    if (field) return `Version: ${field}`
  }
  return error instanceof Error ? error.message : 'Fetch failed'
}

const FETCH_STATE_TEXT: Readonly<Record<FlatcarFetchResult['state'], string>> = {
  accepted: 'download started',
  already_present: 'already stored',
  in_progress: 'already downloading',
}

/** "Flatcar stable 4081.2.0: download started" / "Compose 5.8.1: already stored". */
export function describeLastFetch(result: FlatcarFetchResult | ComposeFetchResult): string {
  const subject =
    'channel' in result
      ? `Flatcar ${result.channel} ${result.version}`
      : `Compose ${result.version}`
  return `${subject}: ${FETCH_STATE_TEXT[result.state]}`
}

/** One-line summary of a `media_verify` or `media_prepare` event for the progress list. */
export function describeMediaVerify(event: ProvisioningEvent): string {
  const detail = event.detail
  const text = (key: string): string => (typeof detail[key] === 'string' ? detail[key] : '')
  const kind = text('kind') as ArtifactKind
  const file = text('file') || KIND_LABELS[kind] || 'file'
  const version = text('version')
  const subject = version ? `${file} (${version})` : file
  if (event.outcome === 'ok')
    return `${subject}: ${event.phase === 'media_prepare' ? 'ready to install' : 'verified'}`
  const reason = text('error') || text('reason') || 'verification failed'
  return `${subject}: ${reason}`
}
