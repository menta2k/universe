<script setup lang="ts">
/**
 * "Fetch Flatcar" dialog: pick a channel and optionally a version (blank =
 * the channel's current release). The server downloads and verifies the
 * files in the background; the parent owns the API call, shows progress from
 * the `media_verify` events and passes failures back via `errorText`.
 */
import { computed, ref, watch } from 'vue'

import type { FlatcarChannel } from '../api/types'
import { FLATCAR_CHANNEL_OPTIONS, validateFlatcarVersion } from '../utils/flatcar'

export interface FlatcarFetchValues {
  readonly channel: FlatcarChannel
  readonly version: string
}

const props = defineProps<{
  modelValue: boolean
  busy?: boolean
  /** Failure from the last attempt, e.g. UPSTREAM_UNAVAILABLE. */
  errorText?: string | null
}>()

const emit = defineEmits<{
  'update:modelValue': [value: boolean]
  fetch: [values: FlatcarFetchValues]
}>()

const form = ref<{ channel: FlatcarChannel; version: string }>({ channel: 'stable', version: '' })
const submitted = ref(false)

const versionError = computed(() => validateFlatcarVersion(form.value.version))

watch(
  () => props.modelValue,
  (open) => {
    if (!open) return
    submitted.value = false
    form.value = { channel: 'stable', version: '' }
  },
  { immediate: true },
)

function submit(): void {
  submitted.value = true
  if (versionError.value) return
  emit('fetch', { channel: form.value.channel, version: form.value.version.trim() })
}

defineExpose({ form, submit })
</script>

<template>
  <v-dialog
    :model-value="modelValue"
    max-width="480"
    @update:model-value="emit('update:modelValue', $event)"
  >
    <v-card rounded="lg">
      <v-card-title class="pt-4 px-6">Fetch Flatcar</v-card-title>
      <v-card-subtitle class="px-6 text-wrap">
        Downloads the PXE kernel, initrd and install image, then verifies their signatures.
      </v-card-subtitle>
      <v-card-text class="px-6">
        <v-select
          v-model="form.channel"
          class="mb-2"
          data-testid="fetch-channel"
          :disabled="busy"
          :items="FLATCAR_CHANNEL_OPTIONS"
          label="Channel"
          variant="outlined"
        />
        <v-text-field
          v-model="form.version"
          data-testid="fetch-version"
          :disabled="busy"
          :error-messages="submitted && versionError ? [versionError] : []"
          hint="Optional. Leave blank for the channel's current version."
          label="Version (optional)"
          persistent-hint
          placeholder="4081.2.0"
          variant="outlined"
        />
        <v-alert
          v-if="errorText"
          class="mt-4"
          data-testid="fetch-error"
          density="compact"
          type="error"
          variant="tonal"
        >
          {{ errorText }}
        </v-alert>
      </v-card-text>
      <v-card-actions class="px-6 pb-4">
        <v-spacer />
        <v-btn :disabled="busy" variant="text" @click="emit('update:modelValue', false)">
          Cancel
        </v-btn>
        <v-btn color="primary" data-testid="fetch-submit" :loading="busy" @click="submit">
          Fetch
        </v-btn>
      </v-card-actions>
    </v-card>
  </v-dialog>
</template>
