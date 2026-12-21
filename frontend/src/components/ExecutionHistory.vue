<script setup lang="ts">
/**
 * Script execution audit (005 US2): lists runs for one host or one script, with
 * host, version, outcome, exit status and timestamps, and an outcome filter so
 * operators can isolate failures, denials and timeouts. The parent passes
 * exactly one of machineId / scriptId.
 */
import { computed, onMounted, ref, watch } from 'vue'
import { ApiError } from '../api/http'
import { listExecutions, listMachineExecutions } from '../api/scripts'
import type { Execution, ExecutionOutcome } from '../api/types'

const props = defineProps<{
  machineId?: string
  scriptId?: string
}>()

const OUTCOMES: readonly ExecutionOutcome[] = [
  'running',
  'succeeded',
  'failed',
  'timed_out',
  'integrity_failed',
  'denied',
]

const executions = ref<readonly Execution[]>([])
const outcome = ref<ExecutionOutcome | null>(null)
const loading = ref(false)
const error = ref('')

const filtered = computed(() =>
  outcome.value ? executions.value.filter((e) => e.outcome === outcome.value) : executions.value,
)

async function refresh(): Promise<void> {
  loading.value = true
  error.value = ''
  try {
    executions.value = props.machineId
      ? await listMachineExecutions(props.machineId)
      : await listExecutions({ script_id: props.scriptId })
  } catch (err) {
    error.value = err instanceof ApiError ? err.message : 'Unexpected error'
  } finally {
    loading.value = false
  }
}

function outcomeColor(o: ExecutionOutcome): string {
  switch (o) {
    case 'succeeded':
      return 'success'
    case 'failed':
    case 'integrity_failed':
      return 'error'
    case 'denied':
      return 'warning'
    case 'timed_out':
      return 'orange'
    default:
      return 'default'
  }
}

watch(() => [props.machineId, props.scriptId], refresh)
onMounted(refresh)
defineExpose({ refresh, filtered })
</script>

<template>
  <div class="execution-history">
    <v-alert v-if="error" type="error" density="compact" class="mb-3">{{ error }}</v-alert>

    <div class="d-flex ga-2 align-center mb-2">
      <v-select
        v-model="outcome"
        :items="[...OUTCOMES]"
        label="Filter by outcome"
        clearable
        density="comfortable"
        hide-details
        style="max-width: 220px"
      />
      <v-btn variant="text" :loading="loading" @click="refresh">Refresh</v-btn>
    </div>

    <v-table density="compact">
      <thead>
        <tr>
          <th>Script</th>
          <th>Version</th>
          <th v-if="!machineId">Host</th>
          <th>Outcome</th>
          <th>Exit</th>
          <th>Reported</th>
        </tr>
      </thead>
      <tbody>
        <tr v-if="filtered.length === 0">
          <td colspan="6" class="text-medium-emphasis">No executions</td>
        </tr>
        <tr v-for="e in filtered" :key="e.id">
          <td>{{ e.script_name }}</td>
          <td>{{ e.version }}</td>
          <td v-if="!machineId">{{ e.machine_id }}</td>
          <td>
            <v-chip :color="outcomeColor(e.outcome)" size="small" label>{{ e.outcome }}</v-chip>
          </td>
          <td>{{ e.exit_status ?? '—' }}</td>
          <td>{{ e.reported_at ?? '—' }}</td>
        </tr>
      </tbody>
    </v-table>
  </div>
</template>
