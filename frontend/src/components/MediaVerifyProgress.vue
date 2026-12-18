<script setup lang="ts">
/**
 * Live Flatcar download/verification feed for the Boot Files page: the last
 * fetch request's resolved version and state, then the `media_verify` events
 * (newest first) from the SSE stream, each marked verified or failed.
 */
import type { FlatcarFetchResult } from '../api/artifacts'
import type { ProvisioningEvent } from '../api/types'
import { describeMediaVerify } from '../utils/artifacts'

defineProps<{
  events: readonly ProvisioningEvent[]
  lastFetch: FlatcarFetchResult | null
}>()

const STATE_TEXT: Readonly<Record<FlatcarFetchResult['state'], string>> = {
  accepted: 'download started',
  already_present: 'already stored',
  in_progress: 'already downloading',
}

function formatTime(iso: string): string {
  const date = new Date(iso)
  return Number.isNaN(date.getTime()) ? iso : date.toLocaleTimeString()
}
</script>

<template>
  <v-sheet
    v-if="events.length > 0 || lastFetch"
    border
    class="mx-4 mb-2 pa-3"
    data-testid="media-verify-progress"
    rounded="lg"
  >
    <div class="d-flex align-center ga-2 mb-1 text-subtitle-2">
      <v-icon icon="mdi-shield-check-outline" size="18" />
      Flatcar downloads and verification
    </div>
    <div v-if="lastFetch" class="text-body-2 mb-1" data-testid="media-verify-last-fetch">
      Flatcar {{ lastFetch.channel }} {{ lastFetch.version }}: {{ STATE_TEXT[lastFetch.state] }}
    </div>
    <div
      v-for="(event, index) in events"
      :key="`${event.time}-${index}`"
      class="d-flex align-center ga-2 text-body-2"
      data-testid="media-verify-event"
    >
      <v-icon
        :color="event.outcome === 'ok' ? 'success' : 'error'"
        :icon="event.outcome === 'ok' ? 'mdi-check-circle' : 'mdi-alert-circle'"
        size="16"
      />
      <span class="text-medium-emphasis">{{ formatTime(event.time) }}</span>
      <span :class="{ 'text-error': event.outcome !== 'ok' }">
        {{ describeMediaVerify(event) }}
      </span>
    </div>
  </v-sheet>
</template>
