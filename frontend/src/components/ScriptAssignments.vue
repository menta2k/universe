<script setup lang="ts">
/**
 * Assign a script to a host or a group — pinned to a published version or
 * following "current" — and list/revoke a script's existing assignments
 * (005 US1/US3/US4). The parent passes the script id and its published version
 * numbers; this component owns the assign form, the group list and the table.
 */
import { computed, onMounted, ref } from 'vue'
import { ApiError } from '../api/http'
import {
  createAssignment,
  listAssignments,
  listGroups,
  revokeAssignment,
  type CreateAssignmentInput,
} from '../api/scripts'
import type { Assignment, AssignmentTargetKind, AssignmentVersionMode, HostGroup } from '../api/types'

const props = defineProps<{
  scriptId: string
  /** Published version numbers assignable with version_mode=pinned. */
  publishedVersions: readonly number[]
}>()

const targetKind = ref<AssignmentTargetKind>('host')
const targetId = ref('')
const versionMode = ref<AssignmentVersionMode>('pinned')
const pinnedVersion = ref<number | null>(null)
const assignments = ref<readonly Assignment[]>([])
const groups = ref<readonly HostGroup[]>([])
const busy = ref(false)
const error = ref('')

const canAssign = computed(() => {
  if (busy.value || targetId.value.trim() === '') return false
  return versionMode.value === 'current' || pinnedVersion.value !== null
})

async function refresh(): Promise<void> {
  assignments.value = await listAssignments(props.scriptId)
}

async function loadGroups(): Promise<void> {
  groups.value = await listGroups()
}

async function assign(): Promise<void> {
  if (!canAssign.value) return
  busy.value = true
  error.value = ''
  try {
    const input: CreateAssignmentInput = {
      target_kind: targetKind.value,
      target_id: targetId.value.trim(),
      version_mode: versionMode.value,
      ...(versionMode.value === 'pinned' && pinnedVersion.value !== null
        ? { pinned_version: pinnedVersion.value }
        : {}),
    }
    await createAssignment(props.scriptId, input)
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

const groupItems = computed(() => groups.value.map((g) => ({ title: g.name, value: g.id })))

onMounted(async () => {
  await refresh()
  await loadGroups()
})
defineExpose({
  assign,
  revoke,
  refresh,
  canAssign,
  assignments,
  targetKind,
  targetId,
  versionMode,
  pinnedVersion,
})
</script>

<template>
  <div class="script-assignments">
    <v-alert v-if="error" type="error" density="compact" class="mb-3">{{ error }}</v-alert>

    <div class="d-flex ga-2 align-center flex-wrap">
      <v-select
        v-model="targetKind"
        :items="['host', 'group']"
        label="Target"
        density="comfortable"
        hide-details
        style="max-width: 120px"
      />
      <v-text-field
        v-if="targetKind === 'host'"
        v-model="targetId"
        label="Host (machine id)"
        density="comfortable"
        hide-details
      />
      <v-select
        v-else
        v-model="targetId"
        :items="groupItems"
        label="Group"
        density="comfortable"
        hide-details
        style="max-width: 220px"
      />
      <v-select
        v-model="versionMode"
        :items="['pinned', 'current']"
        label="Version mode"
        density="comfortable"
        hide-details
        style="max-width: 150px"
      />
      <v-select
        v-if="versionMode === 'pinned'"
        v-model="pinnedVersion"
        :items="[...publishedVersions]"
        label="Version"
        density="comfortable"
        hide-details
        style="max-width: 140px"
      />
      <v-btn color="primary" :disabled="!canAssign" :loading="busy" @click="assign">Assign</v-btn>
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
