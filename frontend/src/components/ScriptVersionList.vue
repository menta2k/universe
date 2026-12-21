<script setup lang="ts">
/**
 * Version/state list for one script (005 US3), with a pinned-vs-current
 * selector the assignment form binds to. Shows every version and its state,
 * marks the current (latest published) version, and emits the resolved
 * assignment target (version_mode + pinned version) as the operator chooses.
 */
import { computed, ref, watch } from 'vue'
import type { AssignmentVersionMode, Script } from '../api/types'

const props = defineProps<{
  script: Script
}>()

const emit = defineEmits<{
  'update:selection': [value: { version_mode: AssignmentVersionMode; pinned_version?: number }]
}>()

const mode = ref<AssignmentVersionMode>('current')
const pinned = ref<number | null>(null)

const publishedVersions = computed(() =>
  props.script.versions.filter((v) => v.state === 'published').map((v) => v.version),
)

function emitSelection(): void {
  if (mode.value === 'current') {
    emit('update:selection', { version_mode: 'current' })
  } else if (pinned.value !== null) {
    emit('update:selection', { version_mode: 'pinned', pinned_version: pinned.value })
  }
}

watch([mode, pinned], emitSelection, { immediate: true })
watch(
  () => props.script,
  () => {
    if (pinned.value !== null && !publishedVersions.value.includes(pinned.value)) {
      pinned.value = null
    }
  },
)

defineExpose({ mode, pinned, publishedVersions })
</script>

<template>
  <div class="script-version-list">
    <v-table density="compact" class="mb-3">
      <thead>
        <tr>
          <th>Version</th>
          <th>State</th>
          <th></th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="v in script.versions" :key="v.version">
          <td>{{ v.version }}</td>
          <td>
            <v-chip
              :color="v.state === 'published' ? 'success' : v.state === 'withdrawn' ? 'warning' : 'default'"
              size="small"
              label
            >
              {{ v.state }}
            </v-chip>
          </td>
          <td>
            <v-chip v-if="v.version === script.current_version" size="x-small" color="primary">
              current
            </v-chip>
          </td>
        </tr>
      </tbody>
    </v-table>

    <div class="d-flex ga-2 align-center">
      <v-radio-group v-model="mode" inline hide-details>
        <v-radio label="Current" value="current" />
        <v-radio label="Pinned" value="pinned" />
      </v-radio-group>
      <v-select
        v-if="mode === 'pinned'"
        v-model="pinned"
        :items="publishedVersions"
        label="Pinned version"
        density="comfortable"
        hide-details
        style="max-width: 160px"
      />
    </div>
  </div>
</template>
