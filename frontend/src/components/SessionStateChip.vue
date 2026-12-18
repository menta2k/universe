<script setup lang="ts">
/** Color-coded session-state chip; shows a spinner while the session is in flight. */
import { computed } from 'vue'

import type { SessionState } from '../api/types'

const props = defineProps<{ state: SessionState }>()

const STATE_COLORS: Readonly<Record<SessionState, string>> = {
  active: 'amber',
  verifying: 'info',
  completed: 'green',
  failed: 'red',
  stale: 'grey',
}

const STATE_LABELS: Readonly<Partial<Record<SessionState, string>>> = {
  verifying: 'Verifying',
}

const color = computed(() => STATE_COLORS[props.state] ?? 'grey')
const label = computed(() => STATE_LABELS[props.state] ?? props.state)
const inFlight = computed(() => props.state === 'active' || props.state === 'verifying')
</script>

<template>
  <v-chip :color="color" label size="small" variant="tonal">
    <v-progress-circular v-if="inFlight" class="mr-1" indeterminate size="12" width="2" />
    {{ label }}
  </v-chip>
</template>
