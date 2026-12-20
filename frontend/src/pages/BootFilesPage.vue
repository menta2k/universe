<script setup lang="ts">
/**
 * Boot Files page: kernel/initrd/iPXE and Flatcar artifact management plus a
 * tab of TFTP/HTTP transfer activity. The table is grouped by OS family, then
 * release and version, with "Flatcar updates" and "Compose" groups (003). The
 * store owns all API access; this page wires the upload/replace dialog, the
 * "Fetch Flatcar" and "Fetch Compose" dialogs with their live `media_verify`
 * progress (SSE), the expandable Nebraska package values of each update
 * payload, the state of the Ubuntu cloud images (004), delete confirmations for files and Compose pins (surfacing 409
 * "referenced by a profile" conflicts), and the transfer filter.
 */
import { storeToRefs } from 'pinia'
import { computed, defineComponent, onMounted, onUnmounted, ref, watch } from 'vue'

import { PINNED_KINDS, type ComposeFetchResult, type FlatcarFetchResult } from '../api/artifacts'
import { ApiError } from '../api/http'
import type { ArtifactKind, BootArtifact } from '../api/types'
import ArtifactUploadDialog from '../components/ArtifactUploadDialog.vue'
import type { ArtifactDialogMode, ArtifactFormValues } from '../components/ArtifactUploadDialog.vue'
import CloudImageCard from '../components/CloudImageCard.vue'
import ComposeFetchDialog from '../components/ComposeFetchDialog.vue'
import ConfirmDialog from '../components/ConfirmDialog.vue'
import FlatcarFetchDialog from '../components/FlatcarFetchDialog.vue'
import type { FlatcarFetchValues } from '../components/FlatcarFetchDialog.vue'
import MediaVerifyProgress from '../components/MediaVerifyProgress.vue'
import UpdatePackageCard from '../components/UpdatePackageCard.vue'
import { useComposeFetch, useComposePinDelete } from '../composables/useComposeMedia'
import { useArtifactsStore } from '../stores/artifacts'
import { KIND_COLORS, KIND_LABELS } from '../utils/artifacts'
import { formatBytes } from '../utils/bytes'

const store = useArtifactsStore()
const {
  artifactRows,
  total,
  loading,
  error,
  uploading,
  fetching,
  mediaEvents,
  transfers,
  transfersFilename,
  transfersLoading,
} = storeToRefs(store)

const tab = ref<'artifacts' | 'transfers'>('artifacts')

/** Expanded rows (update payloads show their Nebraska package values). */
const expanded = ref<string[]>([])

// Vuetify starts every group collapsed; open each group once when its header
// first renders, so a later collapse by the operator sticks.
const autoOpened = new Set<string>()
const GroupAutoOpen = defineComponent({
  props: { open: { type: Function, required: true } },
  setup(props) {
    onMounted(() => props.open())
    return () => null
  },
})

function autoOpenGroup(key: string, toggle: () => void): void {
  autoOpened.add(key)
  toggle()
}

const artifactHeaders = [
  { title: 'Filename', key: 'filename', sortable: false },
  { title: 'Kind', key: 'kind', sortable: false },
  { title: 'Size', key: 'size_bytes', sortable: false },
  { title: 'SHA-256', key: 'sha256', sortable: false },
  { title: 'Actions', key: 'actions', sortable: false, align: 'end' as const },
]

const transferHeaders = [
  { title: 'Time', key: 'time', sortable: false },
  { title: 'Client IP', key: 'client_ip', sortable: false },
  { title: 'Filename', key: 'filename', sortable: false },
  { title: 'Bytes', key: 'bytes_sent', sortable: false },
  { title: 'Protocol', key: 'protocol', sortable: false },
  { title: 'Result', key: 'success', sortable: false },
]

function onArtifactOptions(options: { page: number; itemsPerPage: number }): void {
  store.page = options.page
  store.pageSize = options.itemsPerPage
  void store.fetchArtifacts()
}

function truncateHash(hash: string): string {
  return hash.length > 16 ? `${hash.slice(0, 16)}…` : hash
}

async function copyHash(hash: string): Promise<void> {
  try {
    await navigator.clipboard?.writeText(hash)
  } catch {
    // Clipboard access can be denied; failing silently is acceptable here.
  }
}

function formatTime(iso: string): string {
  const date = new Date(iso)
  return Number.isNaN(date.getTime()) ? iso : date.toLocaleString()
}

// --- Upload / replace dialog ---
const dialogOpen = ref(false)
const dialogMode = ref<ArtifactDialogMode>('upload')
const dialogInitialKind = ref<ArtifactKind>('kernel')
const dialogInitialRelease = ref<'jammy' | 'noble' | ''>('')
const dialogReplaceFilename = ref('')
const dialogServerErrors = ref<Readonly<Record<string, string>>>({})
const replacingId = ref<string | null>(null)

function openUpload(): void {
  dialogMode.value = 'upload'
  dialogInitialKind.value = 'kernel'
  dialogInitialRelease.value = ''
  replacingId.value = null
  dialogServerErrors.value = {}
  dialogOpen.value = true
}

function openReplace(artifact: BootArtifact): void {
  dialogMode.value = 'replace'
  dialogInitialKind.value = artifact.kind
  dialogInitialRelease.value = artifact.ubuntu_release ?? ''
  dialogReplaceFilename.value = artifact.filename
  replacingId.value = artifact.id
  dialogServerErrors.value = {}
  dialogOpen.value = true
}

async function onDialogSave(values: ArtifactFormValues): Promise<void> {
  dialogServerErrors.value = {}
  try {
    if (dialogMode.value === 'replace' && replacingId.value !== null) {
      await store.replaceArtifact(replacingId.value, values)
    } else {
      await store.uploadArtifact(values)
    }
    dialogOpen.value = false
  } catch (e: unknown) {
    if (e instanceof ApiError && e.reason === 'SIGNATURE_INVALID') {
      // Pinned kinds fail on their declared hash; signed Flatcar files on the signature.
      dialogServerErrors.value = { [values.sha256 ? 'sha256' : 'signature']: e.message }
    } else if (e instanceof ApiError && e.details) {
      dialogServerErrors.value = e.details
    }
    // Non-field errors surface via the store error snackbar.
  }
}

// --- Delete confirmation ---
const deleteTarget = ref<BootArtifact | null>(null)
const deleteBusy = ref(false)

const deleteMessage = computed(() => {
  const target = deleteTarget.value
  if (!target) return ''
  return `Delete "${target.filename}"? This cannot be undone.`
})

async function onConfirmDelete(): Promise<void> {
  const target = deleteTarget.value
  if (!target) return
  deleteBusy.value = true
  try {
    await store.deleteArtifact(target.id)
    deleteTarget.value = null
  } catch (e: unknown) {
    if (e instanceof ApiError && e.status === 409) {
      store.error = 'Cannot delete: this file is referenced by a profile release set.'
    }
    // Other errors surface via the store error snackbar.
  } finally {
    deleteBusy.value = false
  }
}

// --- Fetch Flatcar ---
const fetchOpen = ref(false)
const fetchError = ref<string | null>(null)
const lastFetch = ref<FlatcarFetchResult | ComposeFetchResult | null>(null)

function openFetch(): void {
  fetchError.value = null
  fetchOpen.value = true
}

async function onFetch(values: FlatcarFetchValues): Promise<void> {
  fetchError.value = null
  try {
    lastFetch.value = await store.fetchFlatcar(values.channel, values.version)
    fetchOpen.value = false
  } catch (e: unknown) {
    fetchError.value = e instanceof Error ? e.message : 'Fetch failed'
  }
}

// --- Fetch Compose / forget a Compose pin ---
const { composeOpen, composeError, openComposeFetch, onComposeFetch } = useComposeFetch(
  store,
  lastFetch,
)
const { pinTarget, pinBusy, pinMessage, onConfirmDeletePin } = useComposePinDelete(store)

onMounted(() => store.subscribeMediaVerify())
onUnmounted(() => store.unsubscribeMediaVerify())

// --- Transfers ---
function refreshTransfers(): void {
  void store.fetchTransfers()
}

watch(tab, (value) => {
  if (value === 'transfers' && transfers.value.length === 0) refreshTransfers()
})

// --- Error snackbar ---
const snackbar = ref(false)
watch(error, (message) => {
  if (message !== null) snackbar.value = true
})
</script>

<template>
  <v-card border rounded="lg" variant="flat">
    <v-card-item>
      <v-card-title>Boot Files</v-card-title>
      <v-card-subtitle>Kernel, initrd, iPXE and Flatcar artifacts</v-card-subtitle>
    </v-card-item>

    <v-tabs v-model="tab" class="px-4">
      <v-tab value="artifacts">Artifacts</v-tab>
      <v-tab value="transfers">Transfer activity</v-tab>
    </v-tabs>
    <v-divider />

    <v-window v-model="tab">
      <v-window-item value="artifacts">
        <v-toolbar color="transparent" density="comfortable">
          <v-spacer />
          <v-btn
            class="mr-2"
            data-testid="fetch-flatcar-btn"
            prepend-icon="mdi-cloud-download-outline"
            variant="tonal"
            @click="openFetch"
          >
            Fetch Flatcar
          </v-btn>
          <v-btn
            class="mr-2"
            data-testid="fetch-compose-btn"
            prepend-icon="mdi-layers-plus"
            variant="tonal"
            @click="openComposeFetch"
          >
            Fetch Compose
          </v-btn>
          <v-btn
            class="mr-4"
            color="primary"
            data-testid="upload-btn"
            prepend-icon="mdi-upload"
            @click="openUpload"
          >
            Upload
          </v-btn>
        </v-toolbar>

        <CloudImageCard />
        <MediaVerifyProgress :events="mediaEvents" :last-fetch="lastFetch" />

        <v-data-table-server
          v-model:expanded="expanded"
          :group-by="[{ key: 'group', order: 'asc' }]"
          :headers="artifactHeaders"
          item-value="id"
          :items="artifactRows"
          :items-length="total"
          :loading="loading"
          @update:options="onArtifactOptions"
        >
          <template #[`item.filename`]="{ item }">
            <span class="text-mono">{{ item.filename }}</span>
          </template>
          <template #[`item.kind`]="{ item }">
            <v-chip :color="KIND_COLORS[item.kind]" label size="small" variant="tonal">
              {{ KIND_LABELS[item.kind] }}
            </v-chip>
          </template>
          <template #group-header="{ item, columns, toggleGroup, isGroupOpen }">
            <tr>
              <td class="group-header" :colspan="columns.length">
                <GroupAutoOpen
                  v-if="!isGroupOpen(item) && !autoOpened.has(String(item.value))"
                  :open="() => autoOpenGroup(String(item.value), () => toggleGroup(item))"
                />
                <v-btn
                  :icon="isGroupOpen(item) ? 'mdi-chevron-down' : 'mdi-chevron-right'"
                  size="small"
                  variant="text"
                  @click="toggleGroup(item)"
                />
                <span class="font-weight-medium" data-testid="artifact-group">{{
                  item.value
                }}</span>
              </td>
            </tr>
          </template>
          <template #[`item.size_bytes`]="{ item }">
            {{ formatBytes(item.size_bytes) }}
          </template>
          <template #[`item.sha256`]="{ item }">
            <span class="text-mono" :title="item.sha256">{{ truncateHash(item.sha256) }}</span>
            <v-btn
              class="ml-1"
              icon="mdi-content-copy"
              size="x-small"
              title="Copy full SHA-256"
              variant="text"
              @click="copyHash(item.sha256)"
            />
          </template>
          <template #[`item.actions`]="{ item, internalItem, isExpanded, toggleExpand }">
            <v-btn
              v-if="item.kind === 'flatcar_update'"
              :aria-expanded="isExpanded(internalItem)"
              data-testid="update-package-btn"
              :icon="isExpanded(internalItem) ? 'mdi-chevron-up' : 'mdi-package-variant-closed'"
              size="small"
              title="Nebraska package values"
              variant="text"
              @click="toggleExpand(internalItem)"
            />
            <v-btn
              v-if="item.kind === 'compose_sysext'"
              data-testid="delete-pin-btn"
              icon="mdi-pin-off-outline"
              size="small"
              title="Forget the pinned hash"
              variant="text"
              @click="pinTarget = item"
            />
            <v-btn
              v-if="
                item.os_family !== 'flatcar' &&
                item.os_family !== 'ubuntu_cloud' &&
                !PINNED_KINDS.includes(item.kind)
              "
              icon="mdi-swap-horizontal"
              size="small"
              title="Replace"
              variant="text"
              @click="openReplace(item)"
            />
            <v-btn
              color="red"
              icon="mdi-delete"
              size="small"
              title="Delete"
              variant="text"
              @click="deleteTarget = item"
            />
          </template>
          <template #expanded-row="{ columns, item }">
            <tr>
              <td :colspan="columns.length">
                <UpdatePackageCard :version="item.version" />
              </td>
            </tr>
          </template>
          <template #no-data>
            <div class="py-6 text-medium-emphasis">No boot files uploaded yet.</div>
          </template>
        </v-data-table-server>
      </v-window-item>

      <v-window-item value="transfers">
        <v-toolbar color="transparent" density="comfortable">
          <v-text-field
            v-model="transfersFilename"
            class="ml-4"
            clearable
            density="compact"
            hide-details
            label="Filter by filename"
            max-width="280"
            prepend-inner-icon="mdi-magnify"
            variant="outlined"
            @keyup.enter="refreshTransfers"
          />
          <v-spacer />
          <v-btn
            class="mr-4"
            data-testid="refresh-transfers-btn"
            prepend-icon="mdi-refresh"
            variant="tonal"
            @click="refreshTransfers"
          >
            Refresh
          </v-btn>
        </v-toolbar>

        <v-data-table
          :headers="transferHeaders"
          item-value="time"
          :items="transfers"
          :loading="transfersLoading"
        >
          <template #[`item.time`]="{ item }">
            {{ formatTime(item.time) }}
          </template>
          <template #[`item.client_ip`]="{ item }">
            <span class="text-mono">{{ item.client_ip }}</span>
          </template>
          <template #[`item.filename`]="{ item }">
            <span class="text-mono">{{ item.filename }}</span>
          </template>
          <template #[`item.bytes_sent`]="{ item }">
            {{ formatBytes(item.bytes_sent) }}
          </template>
          <template #[`item.protocol`]="{ item }">
            <v-chip :color="item.protocol === 'http' ? 'teal' : 'blue-grey'" label size="small">
              {{ item.protocol.toUpperCase() }}
            </v-chip>
          </template>
          <template #[`item.success`]="{ item }">
            <v-icon v-if="item.success" color="success" icon="mdi-check-circle" />
            <span v-else class="d-inline-flex align-center text-error">
              <v-icon class="mr-1" icon="mdi-close-circle" />
              <span v-if="item.error">{{ item.error }}</span>
            </span>
          </template>
          <template #no-data>
            <div class="py-6 text-medium-emphasis">No transfer activity recorded.</div>
          </template>
        </v-data-table>
      </v-window-item>
    </v-window>
  </v-card>

  <ArtifactUploadDialog
    v-model="dialogOpen"
    :initial-kind="dialogInitialKind"
    :initial-release="dialogInitialRelease"
    :mode="dialogMode"
    :replace-filename="dialogReplaceFilename"
    :saving="uploading"
    :server-errors="dialogServerErrors"
    @save="onDialogSave"
  />

  <FlatcarFetchDialog
    v-model="fetchOpen"
    :busy="fetching"
    :error-text="fetchError"
    @fetch="onFetch"
  />

  <ComposeFetchDialog
    v-model="composeOpen"
    :busy="fetching"
    :error-text="composeError"
    @fetch="onComposeFetch"
  />

  <ConfirmDialog
    :busy="pinBusy"
    confirm-color="red"
    confirm-label="Forget pin"
    :message="pinMessage"
    :model-value="pinTarget !== null"
    title="Forget Compose pin"
    @confirm="onConfirmDeletePin"
    @update:model-value="pinTarget = null"
  />

  <ConfirmDialog
    :busy="deleteBusy"
    confirm-color="red"
    confirm-label="Delete"
    :message="deleteMessage"
    :model-value="deleteTarget !== null"
    title="Delete boot file"
    @confirm="onConfirmDelete"
    @update:model-value="deleteTarget = null"
  />

  <v-snackbar v-model="snackbar" color="error" timeout="6000">
    {{ error }}
  </v-snackbar>
</template>

<style scoped>
.group-header {
  background: rgba(var(--v-theme-on-surface), 0.04);
}

.text-mono {
  font-family: 'Roboto Mono', ui-monospace, SFMono-Regular, Menlo, monospace;
}
</style>
