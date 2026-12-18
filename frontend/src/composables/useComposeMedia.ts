/**
 * Boot Files page actions for the Compose images (003): the "Fetch Compose"
 * dialog state with its friendly error text, and the "forget pin"
 * confirmation (a 409 means a profile still uses the version). The store
 * owns the API calls; a successful fetch is reported through `lastFetch`
 * so the progress panel can show it.
 */
import { computed, ref, type Ref } from 'vue'

import type { ComposeFetchResult, FlatcarFetchResult } from '../api/artifacts'
import { ApiError } from '../api/http'
import type { BootArtifact } from '../api/types'
import type { useArtifactsStore } from '../stores/artifacts'
import { composeFetchErrorText } from '../utils/artifacts'

type ArtifactsStore = ReturnType<typeof useArtifactsStore>

/** "Fetch Compose" dialog: open state, last error, and the fetch action. */
export function useComposeFetch(
  store: ArtifactsStore,
  lastFetch: Ref<FlatcarFetchResult | ComposeFetchResult | null>,
) {
  const composeOpen = ref(false)
  const composeError = ref<string | null>(null)

  function openComposeFetch(): void {
    composeError.value = null
    composeOpen.value = true
  }

  async function onComposeFetch(version: string): Promise<void> {
    composeError.value = null
    try {
      lastFetch.value = await store.fetchCompose(version)
      composeOpen.value = false
    } catch (e: unknown) {
      composeError.value = composeFetchErrorText(e)
    }
  }

  return { composeOpen, composeError, openComposeFetch, onComposeFetch }
}

/** "Forget pin" confirmation for a Compose image row. */
export function useComposePinDelete(store: ArtifactsStore) {
  const pinTarget = ref<BootArtifact | null>(null)
  const pinBusy = ref(false)

  const pinMessage = computed(() =>
    pinTarget.value
      ? `Forget the pinned SHA-256 of Compose ${pinTarget.value.version}? The next fetch or upload pins whatever hash it brings.`
      : '',
  )

  async function onConfirmDeletePin(): Promise<void> {
    const target = pinTarget.value
    if (!target) return
    pinBusy.value = true
    try {
      await store.deleteComposePin(target.version)
      pinTarget.value = null
    } catch (e: unknown) {
      if (e instanceof ApiError && e.status === 409)
        store.error = `Cannot remove the pin: a profile uses Compose ${target.version}.`
    } finally {
      pinBusy.value = false
    }
  }

  return { pinTarget, pinBusy, pinMessage, onConfirmDeletePin }
}
