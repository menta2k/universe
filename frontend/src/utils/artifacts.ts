/**
 * Boot-file grouping for the Boot Files table: Flatcar versions first (by
 * channel, newest version first), then Ubuntu releases, then the shared,
 * unscoped files (iPXE binaries, other). Rows keep their server order inside
 * a group.
 */
import type { BootArtifact, ProvisioningEvent } from '../api/types'

export interface ArtifactRow extends BootArtifact {
  /** Group header label, e.g. "Flatcar · stable · 4081.2.0". */
  readonly group: string
}

export const SHARED_GROUP = 'Shared files'

const FAMILY_RANK: Readonly<Record<string, number>> = { flatcar: 0, ubuntu: 1, '': 2 }

export function artifactGroup(artifact: BootArtifact): string {
  if (artifact.os_family === 'flatcar') {
    const version = artifact.version ? ` · ${artifact.version}` : ''
    return `Flatcar · ${artifact.release || 'unknown'}${version}`
  }
  if (artifact.os_family === 'ubuntu') return `Ubuntu · ${artifact.release || 'unknown'}`
  return SHARED_GROUP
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
  const rank = (FAMILY_RANK[a.os_family] ?? 2) - (FAMILY_RANK[b.os_family] ?? 2)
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

/** One-line summary of a `media_verify` event for the progress list. */
export function describeMediaVerify(event: ProvisioningEvent): string {
  const detail = event.detail
  const text = (key: string): string => (typeof detail[key] === 'string' ? detail[key] : '')
  const file = text('file') || 'file'
  const version = text('version')
  const subject = version ? `${file} (${version})` : file
  if (event.outcome === 'ok') return `${subject}: verified`
  const reason = text('error') || text('reason') || 'verification failed'
  return `${subject}: ${reason}`
}
