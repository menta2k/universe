<script setup lang="ts">
/**
 * Assign a script to a host or a group — pinned to a published version or
 * following "current" — and list/revoke a script's existing assignments
 * (005 US1/US3/US4). The parent passes the script id and its published version
 * numbers; this component owns the assign form, the group list and the table.
 */
import { computed, onMounted, ref } from 'vue'
import { ApiError } from '../api/http'
import { listMachines } from '../api/machines'
import {
  createAssignment,
  listAssignments,
  listGroups,
  revokeAssignment,
  type CreateAssignmentInput,
} from '../api/scripts'
import type {
  Assignment,
  AssignmentTargetKind,
  AssignmentVersionMode,
  HostGroup,
  Machine,
} from '../api/types'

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
const machines = ref<readonly Machine[]>([])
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

/** The server caps list pages at 200 rows. */
const MACHINE_PAGE = 200

/** Every machine, so the host is picked by name instead of typed as an id. */
async function loadMachines(): Promise<void> {
  const all: Machine[] = []
  for (let page = 1; ; page += 1) {
    const result = await listMachines({ page, page_size: MACHINE_PAGE })
    all.push(...result.machines)
    if (result.machines.length < MACHINE_PAGE || all.length >= result.meta.total) break
  }
  machines.value = all
}

/** The server's reason for a refused field, else its message. */
function errorText(err: unknown): string {
  if (!(err instanceof ApiError)) return 'Unexpected error'
  const field = err.details?.target_id ?? err.details?.pinned_version ?? err.details?.version_mode
  return field ? `${err.message}: ${field}` : err.message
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
    error.value = errorText(err)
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
const machineItems = computed(() =>
  machines.value.map((m) => ({ title: m.name ? `${m.name} (${m.mac})` : m.mac, value: m.id })),
)

/** "host: web-01 (52:54:…)" instead of the bare id; the id if it is unknown. */
function targetLabel(a: Assignment): string {
  const items = a.target_kind === 'group' ? groupItems.value : machineItems.value
  const name = items.find((i) => i.value === a.target_id)?.title ?? a.target_id
  return `${a.target_kind}: ${name}`
}

onMounted(async () => {
  // One failed list must not leave the others empty.
  const results = await Promise.allSettled([refresh(), loadGroups(), loadMachines()])
  const failed = results.find((r) => r.status === 'rejected')
  if (failed) error.value = errorText(failed.reason)
})
defineExpose({
  assign,
  revoke,
  refresh,
  canAssign,
  machineItems,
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
        @update:model-value="targetId = ''"
      />
      <v-autocomplete
        v-if="targetKind === 'host'"
        v-model="targetId"
        :items="machineItems"
        label="Host"
        density="comfortable"
        hide-details
        no-data-text="No machines"
        style="min-width: 260px"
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
          <td>{{ targetLabel(a) }}</td>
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
