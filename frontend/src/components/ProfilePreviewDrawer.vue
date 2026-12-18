<script setup lang="ts">
/**
 * Profile preview drawer: renders the profile's install config and kernel
 * cmdline (credentials redacted server-side) in a readonly monospace block.
 * Ubuntu profiles show autoinstall YAML; Flatcar profiles show the Ignition
 * JSON, pretty-printed, with a copy button. Server warnings (no DNS, missing
 * boot files, ...) appear as alerts above. Loads via the profiles store.
 */
import { computed, ref, watch } from 'vue'

import type { OSFamily } from '../api/types'
import { useProfilesStore } from '../stores/profiles'

const props = defineProps<{
  modelValue: boolean
  profileId: string | null
  profileName?: string
  osFamily?: OSFamily
}>()

const emit = defineEmits<{
  'update:modelValue': [value: boolean]
}>()

const store = useProfilesStore()

const loading = ref(false)
const errorText = ref<string | null>(null)
const userData = ref('')
const cmdline = ref('')
const warnings = ref<readonly string[]>([])
const copied = ref(false)

const isFlatcar = computed(() => props.osFamily === 'flatcar')
const userDataLabel = computed(() =>
  isFlatcar.value ? 'Ignition config (JSON)' : 'Rendered user-data (YAML)',
)

/** Re-indent JSON so it reads well even if the server sent it compact. */
function prettyJson(text: string): string {
  try {
    return JSON.stringify(JSON.parse(text), null, 2)
  } catch {
    return text
  }
}

async function copyUserData(): Promise<void> {
  try {
    await navigator.clipboard?.writeText(userData.value)
    copied.value = true
  } catch {
    copied.value = false
  }
}

async function load(id: string): Promise<void> {
  loading.value = true
  errorText.value = null
  userData.value = ''
  cmdline.value = ''
  warnings.value = []
  copied.value = false
  try {
    const preview = await store.previewProfile(id)
    userData.value = isFlatcar.value ? prettyJson(preview.user_data) : preview.user_data
    cmdline.value = preview.cmdline
    warnings.value = preview.warnings
  } catch (e: unknown) {
    errorText.value = e instanceof Error ? e.message : 'Failed to render preview'
  } finally {
    loading.value = false
  }
}

watch(
  () => props.modelValue,
  (open) => {
    if (open && props.profileId) void load(props.profileId)
  },
)
</script>

<template>
  <v-navigation-drawer
    location="right"
    :model-value="modelValue"
    temporary
    width="640"
    @update:model-value="emit('update:modelValue', $event)"
  >
    <v-toolbar color="transparent" density="comfortable">
      <v-toolbar-title>Preview {{ profileName ?? '' }}</v-toolbar-title>
      <v-btn icon="mdi-close" @click="emit('update:modelValue', false)" />
    </v-toolbar>
    <v-divider />

    <div class="pa-4">
      <v-progress-linear v-if="loading" color="primary" indeterminate />
      <v-alert v-else-if="errorText" class="mb-2" density="compact" type="error" variant="tonal">
        {{ errorText }}
      </v-alert>

      <template v-else>
        <v-alert
          v-for="(warning, index) in warnings"
          :key="`warning-${index}`"
          class="mb-2"
          data-testid="preview-warning"
          density="compact"
          type="warning"
          variant="tonal"
        >
          {{ warning }}
        </v-alert>

        <div class="text-subtitle-2 mb-1">Kernel cmdline</div>
        <pre class="preview-block mb-4" data-testid="preview-cmdline">{{ cmdline || '—' }}</pre>

        <div class="d-flex align-center mb-1">
          <span class="text-subtitle-2">{{ userDataLabel }}</span>
          <v-spacer />
          <v-btn
            v-if="isFlatcar && userData"
            data-testid="preview-copy"
            :prepend-icon="copied ? 'mdi-check' : 'mdi-content-copy'"
            size="small"
            variant="text"
            @click="copyUserData"
          >
            {{ copied ? 'Copied' : 'Copy JSON' }}
          </v-btn>
        </div>
        <pre class="preview-block" data-testid="preview-user-data">{{ userData || '—' }}</pre>
      </template>
    </div>
  </v-navigation-drawer>
</template>

<style scoped>
.preview-block {
  background: rgba(var(--v-theme-on-surface), 0.05);
  border-radius: 6px;
  font-family: 'Roboto Mono', ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 0.8rem;
  overflow-x: auto;
  padding: 12px;
  white-space: pre-wrap;
  word-break: break-word;
}
</style>
