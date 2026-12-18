<script setup lang="ts">
/**
 * "Fetch Compose" dialog: enter a Docker Compose version (x.y.z). The server
 * checks the upstream SHA256SUMS, then downloads, verifies and pins the
 * sysext image in the background; the parent owns the API call, shows
 * progress from the `media_verify` events and passes failures back via
 * `errorText` (e.g. a hash mismatch or UPSTREAM_UNAVAILABLE).
 */
import { computed, ref, watch } from 'vue'

import { validateComposeVersion } from '../utils/lifecycle'

const props = defineProps<{
  modelValue: boolean
  busy?: boolean
  /** Failure from the last attempt. */
  errorText?: string | null
}>()

const emit = defineEmits<{
  'update:modelValue': [value: boolean]
  fetch: [version: string]
}>()

const form = ref<{ version: string }>({ version: '' })
const submitted = ref(false)

const versionError = computed(() => validateComposeVersion(form.value.version, true))

watch(
  () => props.modelValue,
  (open) => {
    if (!open) return
    submitted.value = false
    form.value = { version: '' }
  },
  { immediate: true },
)

function submit(): void {
  submitted.value = true
  if (versionError.value) return
  emit('fetch', form.value.version.trim())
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
      <v-card-title class="pt-4 px-6">Fetch Compose</v-card-title>
      <v-card-subtitle class="px-6 text-wrap">
        Downloads the Docker Compose system extension, verifies it against the upstream SHA256SUMS
        and pins its hash. Profiles can then use the version.
      </v-card-subtitle>
      <v-card-text class="px-6">
        <v-text-field
          v-model="form.version"
          data-testid="compose-fetch-version"
          :disabled="busy"
          :error-messages="submitted && versionError ? [versionError] : []"
          hint="The Compose release, e.g. 5.8.1."
          label="Version"
          persistent-hint
          placeholder="5.8.1"
          variant="outlined"
          @keyup.enter="submit"
        />
        <v-alert
          v-if="errorText"
          class="mt-4"
          data-testid="compose-fetch-error"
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
        <v-btn color="primary" data-testid="compose-fetch-submit" :loading="busy" @click="submit">
          Fetch
        </v-btn>
      </v-card-actions>
    </v-card>
  </v-dialog>
</template>
