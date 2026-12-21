<script setup lang="ts">
/**
 * Create or edit a repository script and publish/withdraw its versions (005).
 * In create mode it posts a new script (first draft); in edit mode it saves a
 * new draft version of an existing script and can publish/withdraw versions.
 * Client-side validation mirrors the server's slug + non-empty-content rules;
 * server field errors (422) surface under the matching input.
 */
import { computed, ref, watch } from 'vue'
import { ApiError } from '../api/http'
import {
  createScript,
  publishVersion,
  saveVersion,
  withdrawVersion,
} from '../api/scripts'
import type { Script } from '../api/types'

const props = defineProps<{
  /** Existing script to edit; omit (or null) for create mode. */
  script?: Script | null
}>()

const emit = defineEmits<{
  saved: [script: Script]
}>()

const NAME_RE = /^[a-z0-9][a-z0-9-]{0,62}$/

const name = ref(props.script?.name ?? '')
const description = ref(props.script?.description ?? '')
const content = ref('')
const busy = ref(false)
const fieldErrors = ref<Record<string, string>>({})
const generalError = ref('')

const isEdit = computed(() => !!props.script)

watch(
  () => props.script,
  (s) => {
    name.value = s?.name ?? ''
    description.value = s?.description ?? ''
  },
)

const nameError = computed(() =>
  !isEdit.value && name.value !== '' && !NAME_RE.test(name.value)
    ? 'Lowercase letters, digits and dashes; 1–63 chars.'
    : (fieldErrors.value.name ?? ''),
)
const contentError = computed(() => fieldErrors.value.content ?? '')

const canSubmit = computed(
  () =>
    !busy.value &&
    content.value.trim() !== '' &&
    (isEdit.value || NAME_RE.test(name.value)),
)

function applyError(err: unknown): void {
  if (err instanceof ApiError) {
    fieldErrors.value = { ...(err.details ?? {}) }
    generalError.value = err.details ? '' : err.message
    return
  }
  generalError.value = 'Unexpected error'
}

async function submit(): Promise<void> {
  if (!canSubmit.value) return
  busy.value = true
  fieldErrors.value = {}
  generalError.value = ''
  try {
    const script = props.script
      ? await saveVersion(props.script.id, { content: content.value })
      : await createScript({
          name: name.value,
          description: description.value,
          content: content.value,
        })
    content.value = ''
    emit('saved', script)
  } catch (err) {
    applyError(err)
  } finally {
    busy.value = false
  }
}

async function publish(version: number): Promise<void> {
  if (!props.script) return
  busy.value = true
  try {
    emit('saved', await publishVersion(props.script.id, version))
  } catch (err) {
    applyError(err)
  } finally {
    busy.value = false
  }
}

async function withdraw(version: number): Promise<void> {
  if (!props.script) return
  busy.value = true
  try {
    emit('saved', await withdrawVersion(props.script.id, version))
  } catch (err) {
    applyError(err)
  } finally {
    busy.value = false
  }
}

defineExpose({ submit, publish, withdraw, canSubmit })
</script>

<template>
  <div class="script-editor">
    <v-alert v-if="generalError" type="error" density="compact" class="mb-3">
      {{ generalError }}
    </v-alert>

    <v-text-field
      v-if="!isEdit"
      v-model="name"
      label="Name"
      placeholder="harden-ssh"
      :error-messages="nameError"
      density="comfortable"
    />
    <v-text-field
      v-if="!isEdit"
      v-model="description"
      label="Description"
      density="comfortable"
    />
    <v-textarea
      v-model="content"
      label="Script contents"
      placeholder="#!/bin/bash&#10;..."
      :error-messages="contentError"
      auto-grow
      rows="8"
      spellcheck="false"
    />

    <div class="d-flex ga-2">
      <v-btn color="primary" :disabled="!canSubmit" :loading="busy" @click="submit">
        {{ isEdit ? 'Save new version' : 'Create script' }}
      </v-btn>
    </div>

    <v-table v-if="isEdit && script" class="mt-4" density="compact">
      <thead>
        <tr>
          <th>Version</th>
          <th>State</th>
          <th>Actions</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="v in script.versions" :key="v.version">
          <td>{{ v.version }}</td>
          <td>{{ v.state }}</td>
          <td>
            <v-btn
              v-if="v.state === 'draft'"
              size="small"
              variant="text"
              color="primary"
              :disabled="busy"
              @click="publish(v.version)"
            >
              Publish
            </v-btn>
            <v-btn
              v-if="v.state === 'published'"
              size="small"
              variant="text"
              color="warning"
              :disabled="busy"
              @click="withdraw(v.version)"
            >
              Withdraw
            </v-btn>
          </td>
        </tr>
      </tbody>
    </v-table>
  </div>
</template>
