<script setup lang="ts">
/**
 * Ubuntu cloud images on the Boot Files page: each version with its state,
 * and a button that fetches the newest or a given version. The store follows
 * the event stream and reloads the list, so the states update by themselves.
 */
import { storeToRefs } from 'pinia'
import { onMounted, ref } from 'vue'

import type { CloudImageState } from '../api/artifacts'
import { useArtifactsStore } from '../stores/artifacts'
import { formatBytes } from '../utils/bytes'

const store = useArtifactsStore()
const { cloudImages } = storeToRefs(store)

const STATES: Readonly<Record<CloudImageState, { text: string; color: string }>> = {
  downloading: { text: 'Downloading', color: 'info' },
  verifying: { text: 'Verifying', color: 'info' },
  preparing: { text: 'Preparing', color: 'info' },
  ready: { text: 'Ready', color: 'success' },
  failed: { text: 'Failed', color: 'error' },
}

const version = ref('')
const busy = ref(false)
const message = ref('')
const errorText = ref('')

async function onFetch(): Promise<void> {
  busy.value = true
  message.value = ''
  errorText.value = ''
  try {
    const result = await store.fetchCloudImage(version.value)
    if (result.state === 'already_present') message.value = `${result.version} is already stored.`
    version.value = ''
  } catch (e: unknown) {
    errorText.value = e instanceof Error ? e.message : 'Fetch failed'
  } finally {
    busy.value = false
  }
}

// A failure is stored in the store's `error`, which the page shows.
onMounted(() => store.loadCloudImages().catch(() => undefined))
</script>

<template>
  <v-sheet border class="mx-4 mb-2 pa-3" data-testid="cloud-image-card" rounded="lg">
    <div class="d-flex align-center flex-wrap ga-2">
      <v-icon icon="mdi-cloud-outline" size="18" />
      <span class="text-subtitle-2">Ubuntu cloud image</span>
      <v-spacer />
      <v-text-field
        v-model="version"
        data-testid="cloud-image-version"
        density="compact"
        hide-details
        label="Version (blank = newest)"
        max-width="240"
        placeholder="20261211"
        variant="outlined"
        @keyup.enter="onFetch"
      />
      <v-btn
        data-testid="fetch-cloud-image-btn"
        :loading="busy"
        prepend-icon="mdi-cloud-download-outline"
        variant="tonal"
        @click="onFetch"
      >
        Fetch
      </v-btn>
    </div>

    <v-alert v-if="errorText" class="mt-2" density="compact" type="error" variant="tonal">
      {{ errorText }}
    </v-alert>
    <div v-if="message" class="text-body-2 mt-2">{{ message }}</div>
    <div v-if="cloudImages.length === 0" class="text-body-2 text-medium-emphasis mt-2">
      No image yet. Profiles of type “Ubuntu cloud image” need one.
    </div>

    <div
      v-for="image in cloudImages"
      :key="image.version"
      class="d-flex align-center flex-wrap ga-2 mt-2 text-body-2"
      data-testid="cloud-image-row"
    >
      <span class="font-weight-medium">{{ image.version }}</span>
      <v-chip :color="STATES[image.state].color" label size="small" variant="tonal">
        {{ STATES[image.state].text }}
      </v-chip>
      <span v-if="image.state === 'ready'" class="text-medium-emphasis">
        {{ formatBytes(image.size_bytes) }}, {{ formatBytes(image.disk_bytes) }} on disk
      </span>
      <v-chip v-if="image.in_use" label size="small" variant="outlined">In use</v-chip>
      <span v-if="image.error" class="text-error">{{ image.error }}</span>
    </div>
  </v-sheet>
</template>
