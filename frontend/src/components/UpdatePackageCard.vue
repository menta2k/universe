<script setup lang="ts">
/**
 * Nebraska registration values for one mirrored Flatcar update payload,
 * shown when its row in the Boot Files "Flatcar updates" group is expanded.
 * Loads the values through the artifacts store on mount (cached per
 * version) and offers a copy button per value for Nebraska's "Add Package"
 * form.
 */
import { onMounted, ref } from 'vue'

import type { UpdatePackage } from '../api/artifacts'
import { useArtifactsStore } from '../stores/artifacts'
import { updatePackageFields, type PackageField } from '../utils/artifacts'

const props = defineProps<{
  version: string
}>()

const store = useArtifactsStore()

const pkg = ref<UpdatePackage | null>(null)
const fields = ref<readonly PackageField[]>([])
const loading = ref(false)
const loadError = ref<string | null>(null)
const copied = ref<string | null>(null)

async function load(): Promise<void> {
  loading.value = true
  loadError.value = null
  try {
    pkg.value = await store.loadUpdatePackage(props.version)
    fields.value = updatePackageFields(pkg.value)
  } catch (e: unknown) {
    loadError.value = e instanceof Error ? e.message : 'Failed to load the package values'
  } finally {
    loading.value = false
  }
}

async function copy(field: PackageField): Promise<void> {
  try {
    await navigator.clipboard?.writeText(field.value)
    copied.value = field.key
  } catch {
    // Clipboard access can be denied; the value stays selectable on screen.
  }
}

onMounted(() => void load())
</script>

<template>
  <v-sheet border class="my-2 pa-3" data-testid="update-package" rounded="lg">
    <div class="d-flex align-center ga-2 mb-2 text-subtitle-2">
      <v-icon icon="mdi-package-variant-closed" size="18" />
      Nebraska package for {{ version }}
      <v-chip
        v-if="pkg"
        :color="pkg.published ? 'success' : 'warning'"
        data-testid="package-published"
        label
        size="x-small"
        variant="tonal"
      >
        {{ pkg.published ? 'published' : 'not published' }}
      </v-chip>
    </div>
    <v-progress-linear v-if="loading" color="primary" indeterminate />
    <v-alert v-else-if="loadError" density="compact" type="error" variant="tonal">
      {{ loadError }}
    </v-alert>
    <div v-else class="package-grid">
      <template v-for="field in fields" :key="field.key">
        <span class="text-caption text-medium-emphasis">{{ field.label }}</span>
        <span class="text-mono text-body-2 value" :data-testid="`package-${field.key}`">
          {{ field.value || '—' }}
          <span v-if="field.note" class="text-caption text-medium-emphasis">
            ({{ field.note }})
          </span>
        </span>
        <v-btn
          :aria-label="`Copy ${field.label}`"
          :data-testid="`copy-package-${field.key}`"
          :disabled="!field.value"
          :icon="copied === field.key ? 'mdi-check' : 'mdi-content-copy'"
          size="x-small"
          :title="`Copy ${field.label}`"
          variant="text"
          @click="copy(field)"
        />
      </template>
    </div>
  </v-sheet>
</template>

<style scoped>
.package-grid {
  display: grid;
  grid-template-columns: max-content 1fr auto;
  align-items: center;
  column-gap: 12px;
}

.value {
  word-break: break-all;
}

.text-mono {
  font-family: 'Roboto Mono', ui-monospace, SFMono-Regular, Menlo, monospace;
}
</style>
