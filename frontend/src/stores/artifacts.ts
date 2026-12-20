/**
 * Artifacts store: server-paginated boot-file list (grouped by OS family,
 * release and version), TFTP/HTTP transfer activity, upload/replace/delete
 * actions, the Flatcar and Compose fetch triggers, Compose pin removal, the
 * cached Nebraska package values of the update payloads, the mirrored
 * Compose versions (for the profile editor) and the live `media_verify`
 * progress from the SSE stream. Components never call the artifacts API directly.
 * All state updates replace arrays/objects immutably.
 */
import { defineStore } from 'pinia'
import { computed, ref } from 'vue'

import * as artifactsApi from '../api/artifacts'
import type {
  ArtifactUploadInput,
  CloudImage,
  CloudImageFetchResult,
  ComposeFetchResult,
  FlatcarFetchResult,
  Transfer,
  UpdatePackage,
} from '../api/artifacts'
import type { BootArtifact, FlatcarChannel, ProvisioningEvent } from '../api/types'
import { openEventStream, type CloseStream } from '../plugins/sse'
import { composeVersionsOf, groupArtifacts } from '../utils/artifacts'
import { debounce } from '../utils/debounce'

/** Keep the progress list short: it is a live feed, not a history. */
const MAX_MEDIA_EVENTS = 50
/** Coalesce the per-file "ok" events of one fetch into a single list refresh. */
const REFRESH_DELAY_MS = 1500

function errorMessage(error: unknown): string {
  if (error instanceof Error) return error.message
  return 'Unexpected error'
}

export const useArtifactsStore = defineStore('artifacts', () => {
  const artifacts = ref<readonly BootArtifact[]>([])
  const total = ref(0)
  const page = ref(1)
  const pageSize = ref(10)
  const loading = ref(false)
  const error = ref<string | null>(null)

  const uploading = ref(false)
  const fetching = ref(false)
  const mediaEvents = ref<readonly ProvisioningEvent[]>([])
  let closeMediaStream: CloseStream | null = null

  const artifactRows = computed(() => groupArtifacts(artifacts.value))

  /** Mirrored Compose versions, newest first (loaded across all list pages). */
  const composeVersions = ref<readonly string[]>([])
  const updatePackages = ref<Readonly<Record<string, UpdatePackage>>>({})

  const cloudImages = ref<readonly CloudImage[]>([])

  const transfers = ref<readonly Transfer[]>([])
  const transfersTotal = ref(0)
  const transfersFilename = ref('')
  const transfersLoading = ref(false)

  async function fetchArtifacts(): Promise<void> {
    loading.value = true
    error.value = null
    try {
      const result = await artifactsApi.listArtifacts({
        page: page.value,
        page_size: pageSize.value,
      })
      artifacts.value = result.artifacts
      total.value = result.meta.total
    } catch (e: unknown) {
      error.value = errorMessage(e)
      artifacts.value = []
      total.value = 0
    } finally {
      loading.value = false
    }
  }

  /** Run a mutation, surface its failure in `error`, and rethrow for callers. */
  async function mutate<T>(action: () => Promise<T>): Promise<T> {
    error.value = null
    try {
      return await action()
    } catch (e: unknown) {
      error.value = errorMessage(e)
      throw e
    }
  }

  async function uploadArtifact(input: ArtifactUploadInput): Promise<BootArtifact> {
    uploading.value = true
    try {
      const created = await mutate(() => artifactsApi.uploadArtifact(input))
      await fetchArtifacts()
      return created
    } finally {
      uploading.value = false
    }
  }

  async function replaceArtifact(id: string, input: ArtifactUploadInput): Promise<BootArtifact> {
    uploading.value = true
    try {
      const updated = await mutate(() => artifactsApi.replaceArtifact(id, input))
      artifacts.value = artifacts.value.map((a) => (a.id === updated.id ? updated : a))
      return updated
    } finally {
      uploading.value = false
    }
  }

  async function deleteArtifact(id: string): Promise<void> {
    await mutate(() => artifactsApi.deleteArtifact(id))
    await fetchArtifacts()
    // The file is gone: a failed reload (kept in `error`) is not a failed delete.
    if (cloudImages.value.length > 0) await loadCloudImages().catch(() => undefined)
  }

  async function fetchFlatcar(
    channel: FlatcarChannel,
    version: string,
  ): Promise<FlatcarFetchResult> {
    fetching.value = true
    try {
      return await mutate(() => artifactsApi.fetchFlatcar(channel, version))
    } finally {
      fetching.value = false
    }
  }

  async function fetchCompose(version: string): Promise<ComposeFetchResult> {
    fetching.value = true
    try {
      return await mutate(() => artifactsApi.fetchCompose(version))
    } finally {
      fetching.value = false
    }
  }

  async function loadCloudImages(): Promise<void> {
    cloudImages.value = await mutate(() => artifactsApi.listCloudImages())
  }

  /** Start mirroring an Ubuntu cloud image ('' = newest) and show its state. */
  async function fetchCloudImage(version: string): Promise<CloudImageFetchResult> {
    const result = await artifactsApi.fetchCloudImage(version)
    await loadCloudImages()
    return result
  }

  async function deleteComposePin(version: string): Promise<void> {
    await mutate(() => artifactsApi.deleteComposePin(version))
    await fetchArtifacts()
  }

  /** Nebraska package values for an update payload version, cached per version. */
  async function loadUpdatePackage(version: string): Promise<UpdatePackage> {
    const cached = updatePackages.value[version]
    if (cached) return cached
    const pkg = await artifactsApi.getUpdatePackage(version)
    updatePackages.value = { ...updatePackages.value, [version]: pkg }
    return pkg
  }

  /** Refresh the mirrored Compose versions; a failure keeps the previous list. */
  async function loadComposeVersions(): Promise<readonly string[]> {
    try {
      composeVersions.value = composeVersionsOf(await artifactsApi.listAllArtifacts())
    } catch {
      // The editor still works (the server checks compose_version); keep the old list.
    }
    return composeVersions.value
  }

  const refreshSoon = debounce(() => void fetchArtifacts(), REFRESH_DELAY_MS)

  function onMediaEvent(event: ProvisioningEvent): void {
    if (event.phase !== 'media_verify' && event.phase !== 'media_prepare') return
    mediaEvents.value = [event, ...mediaEvents.value].slice(0, MAX_MEDIA_EVENTS)
    if (event.outcome === 'ok') refreshSoon()
    // A failure is stored in `error`, which the page shows.
    if (event.detail.kind === 'cloud_image') loadCloudImages().catch(() => undefined)
  }

  /** Follow `media_verify` events (Flatcar fetches and uploads) on the SSE stream. */
  function subscribeMediaVerify(): void {
    unsubscribeMediaVerify()
    closeMediaStream = openEventStream(
      {},
      {
        onEvent: onMediaEvent,
        // Transport/parse errors are non-fatal; the browser reconnects.
        onError: () => {},
      },
    )
  }

  function unsubscribeMediaVerify(): void {
    refreshSoon.cancel()
    closeMediaStream?.()
    closeMediaStream = null
  }

  async function fetchTransfers(): Promise<void> {
    transfersLoading.value = true
    error.value = null
    try {
      const result = await artifactsApi.listTransfers({
        page: 1,
        page_size: 50,
        filename: transfersFilename.value.trim() || undefined,
      })
      transfers.value = result.transfers
      transfersTotal.value = result.meta.total
    } catch (e: unknown) {
      error.value = errorMessage(e)
      transfers.value = []
      transfersTotal.value = 0
    } finally {
      transfersLoading.value = false
    }
  }

  return {
    artifacts,
    total,
    page,
    pageSize,
    loading,
    error,
    uploading,
    fetching,
    artifactRows,
    composeVersions,
    updatePackages,
    cloudImages,
    mediaEvents,
    transfers,
    transfersTotal,
    transfersFilename,
    transfersLoading,
    fetchArtifacts,
    uploadArtifact,
    replaceArtifact,
    deleteArtifact,
    fetchTransfers,
    fetchFlatcar,
    fetchCompose,
    loadCloudImages,
    fetchCloudImage,
    deleteComposePin,
    loadUpdatePackage,
    loadComposeVersions,
    subscribeMediaVerify,
    unsubscribeMediaVerify,
  }
})
