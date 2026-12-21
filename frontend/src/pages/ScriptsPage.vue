<script setup lang="ts">
/**
 * Script repository (005): browse scripts, create a new one, edit/version and
 * publish an existing one, assign it to a host or group, and read its execution
 * audit. Composes the ScriptEditor / ScriptVersionList / ScriptAssignments /
 * ExecutionHistory components around a master list.
 */
import { computed, onMounted, ref } from 'vue'

import { ApiError } from '../api/http'
import { getScript, listScripts } from '../api/scripts'
import type { Script } from '../api/types'
import ExecutionHistory from '../components/ExecutionHistory.vue'
import ScriptAssignments from '../components/ScriptAssignments.vue'
import ScriptEditor from '../components/ScriptEditor.vue'
import ScriptVersionList from '../components/ScriptVersionList.vue'

const scripts = ref<readonly Script[]>([])
const selected = ref<Script | null>(null)
const creating = ref(false)
const loading = ref(false)
const error = ref('')

const publishedVersions = computed(() =>
  (selected.value?.versions ?? []).filter((v) => v.state === 'published').map((v) => v.version),
)

function applyError(err: unknown): void {
  error.value = err instanceof ApiError ? err.message : 'Unexpected error'
}

async function loadList(): Promise<void> {
  loading.value = true
  error.value = ''
  try {
    scripts.value = await listScripts()
  } catch (err) {
    applyError(err)
  } finally {
    loading.value = false
  }
}

async function select(id: string): Promise<void> {
  creating.value = false
  error.value = ''
  try {
    selected.value = await getScript(id)
  } catch (err) {
    applyError(err)
  }
}

function startCreate(): void {
  creating.value = true
  selected.value = null
}

async function onSaved(script: Script): Promise<void> {
  creating.value = false
  error.value = ''
  try {
    selected.value = await getScript(script.id)
  } catch (err) {
    applyError(err)
  }
  await loadList()
}

onMounted(loadList)
</script>

<template>
  <div>
    <div class="d-flex align-center mb-4">
      <h1 class="text-h5">Scripts</h1>
      <v-spacer />
      <v-btn color="primary" prepend-icon="mdi-plus" @click="startCreate">New script</v-btn>
    </div>

    <v-alert v-if="error" type="error" density="compact" class="mb-4">{{ error }}</v-alert>

    <v-row>
      <v-col cols="12" md="4" lg="3">
        <v-card>
          <v-list density="comfortable" nav>
            <v-list-subheader>Repository</v-list-subheader>
            <v-list-item v-if="loading" title="Loading…" />
            <v-list-item
              v-else-if="scripts.length === 0"
              title="No scripts yet"
              subtitle="Create one to get started"
            />
            <v-list-item
              v-for="s in scripts"
              :key="s.id"
              :title="s.name"
              :subtitle="s.description || '—'"
              :active="selected?.id === s.id"
              color="primary"
              @click="select(s.id)"
            >
              <template #append>
                <v-chip size="x-small" label>v{{ s.current_version }}</v-chip>
              </template>
            </v-list-item>
          </v-list>
        </v-card>
      </v-col>

      <v-col cols="12" md="8" lg="9">
        <v-card v-if="creating">
          <v-card-title>New script</v-card-title>
          <v-card-text>
            <ScriptEditor :script="null" @saved="onSaved" />
          </v-card-text>
        </v-card>

        <template v-else-if="selected">
          <v-card class="mb-4">
            <v-card-title>{{ selected.name }}</v-card-title>
            <v-card-subtitle>{{ selected.description || '—' }}</v-card-subtitle>
            <v-card-text>
              <ScriptEditor :script="selected" @saved="onSaved" />
            </v-card-text>
          </v-card>

          <v-card class="mb-4">
            <v-card-title>Versions</v-card-title>
            <v-card-text>
              <ScriptVersionList :key="selected.id" :script="selected" />
            </v-card-text>
          </v-card>

          <v-card class="mb-4">
            <v-card-title>Assignments</v-card-title>
            <v-card-text>
              <ScriptAssignments
                :key="selected.id"
                :script-id="selected.id"
                :published-versions="publishedVersions"
              />
            </v-card-text>
          </v-card>

          <v-card>
            <v-card-title>Execution history</v-card-title>
            <v-card-text>
              <ExecutionHistory :key="selected.id" :script-id="selected.id" />
            </v-card-text>
          </v-card>
        </template>

        <v-card v-else>
          <v-card-text class="text-medium-emphasis">
            Select a script from the list, or create a new one.
          </v-card-text>
        </v-card>
      </v-col>
    </v-row>
  </div>
</template>
