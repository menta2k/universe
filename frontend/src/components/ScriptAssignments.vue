<script setup lang="ts">
/**
 * Assign a script to a host (pinned to a published version) and list/revoke a
 * script's existing assignments (005). The parent passes the script id and its
 * published version numbers; this component owns the assign form and the list.
 */
import { computed, onMounted, ref } from 'vue'
import { ApiError } from '../api/http'
import { createAssignment, listAssignments, revokeAssignment } from '../api/scripts'
import type { Assignment } from '../api/types'

const props = defineProps<{
  scriptId: string
  /** Published version numbers assignable with version_mode=pinned. */
  publishedVersions: readonly number[]
}>()

const targetId = ref('')
const pinnedVersion = ref<number | null>(null)
const assignments = ref<readonly Assignment[]>([])
const busy = ref(false)
const error = ref('')

const canAssign = computed(
  () => !busy.value && targetId.value.trim() !== '' && pinnedVersion.value !== null,
)

async function refresh(): Promise<void> {
  assignments.value = await listAssignments(props.scriptId)
}

async function assign(): Promise<void> {
  if (!canAssign.value || pinnedVersion.value === null) return
  busy.value = true
  error.value = ''
  try {
    await createAssignment(props.scriptId, {
      target_kind: 'host',
      target_id: targetId.value.trim(),
      version_mode: 'pinned',
      pinned_version: pinnedVersion.value,
    })
    targetId.value = ''
    pinnedVersion.value = null
    await refresh()
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : 'Unexpected error'
  } finally {
    busy.value = false
  }
}

async function revoke(id: string): Promise<void> {
  busy.value = true
  try {
    await revokeAssignment(props.scriptId, id)
    await refresh()
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : 'Unexpected error'
  } finally {
    busy.value = false
  }
}

onMounted(refresh)
defineExpose({ assign, revoke, refresh, canAssign, assignments })
</script>

<template>
  <div class="script-assignments">
    <v-alert v-if="error" type="error" density="compact" class="mb-3">{{ error }}</v-alert>

    <div class="d-flex ga-2 align-center">
      <v-text-field
        v-model="targetId"
        label="Host (machine id)"
        density="comfortable"
        hide-details
      />
      <v-select
        v-model="pinnedVersion"
        :items="[...publishedVersions]"
        label="Version"
        density="comfortable"
        hide-details
        style="max-width: 140px"
      />
      <v-btn color="primary" :disabled="!canAssign" :loading="busy" @click="assign">
        Assign
      </v-btn>
    </div>

    <v-table class="mt-4" density="compact">
      <thead>
        <tr>
          <th>Target</th>
          <th>Mode</th>
          <th>Version</th>
          <th>State</th>
          <th></th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="a in assignments" :key="a.id">
          <td>{{ a.target_kind }}:{{ a.target_id }}</td>
          <td>{{ a.version_mode }}</td>
          <td>{{ a.pinned_version ?? 'current' }}</td>
          <td>{{ a.revoked_at ? 'revoked' : 'active' }}</td>
          <td>
            <v-btn
              v-if="!a.revoked_at"
              size="small"
              variant="text"
              color="warning"
              :disabled="busy"
              @click="revoke(a.id)"
            >
              Revoke
            </v-btn>
          </td>
        </tr>
      </tbody>
    </v-table>
  </div>
</template>
