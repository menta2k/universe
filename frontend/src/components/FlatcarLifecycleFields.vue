<script setup lang="ts">
/**
 * Flatcar day-2 lifecycle sections of the profile editor (003): Data disk,
 * Updates & maintenance, and Compose. Stateless like FlatcarFields: the
 * parent owns the form (v-model) and passes field errors in via `errors`,
 * keyed by the server field names (data_fs, update_source, update_group,
 * reboot_strategy, window_start, window_length, compose_version,
 * compose_stacks — the indexed `compose_stacks[n]` errors are merged into
 * `compose_stacks` by the parent). `composeVersions` lists the mirrored
 * Compose versions, newest first.
 */
import { computed } from 'vue'

import type { DataFS, FlatcarChannel, RebootStrategy } from '../api/types'
import {
  DATA_FS_OPTIONS,
  PUBLIC_SOURCE_NOTE,
  REBOOT_STRATEGY_OPTIONS,
  UPDATE_SOURCE_OPTIONS,
  isValidStackName,
  type LifecycleFormState,
  type UpdateSourceChoice,
} from '../utils/lifecycle'

const props = defineProps<{
  modelValue: LifecycleFormState
  channel: FlatcarChannel
  composeVersions: readonly string[]
  errors?: Readonly<Record<string, readonly string[]>>
}>()

const emit = defineEmits<{
  'update:modelValue': [value: LifecycleFormState]
}>()

/** Mirrored versions, plus the stored one so an unmirrored pin stays visible. */
const versionItems = computed(() => {
  const current = props.modelValue.composeVersion
  const versions = [...props.composeVersions]
  return current && !versions.includes(current) ? [current, ...versions] : versions
})

const publicNote = computed(
  () => PUBLIC_SOURCE_NOTE.charAt(0).toUpperCase() + PUBLIC_SOURCE_NOTE.slice(1),
)

function update(patch: Partial<LifecycleFormState>): void {
  emit('update:modelValue', { ...props.modelValue, ...patch })
}

function errorsFor(field: string): readonly string[] {
  return props.errors?.[field] ?? []
}

function onStacks(value: readonly string[] | null): void {
  update({ composeStacks: (value ?? []).map((v) => v.trim()).filter(Boolean) })
}
</script>

<template>
  <!-- Data disk -->
  <div class="section-label mt-6" data-testid="section-data-disk">
    <v-icon icon="mdi-harddisk-plus" size="18" />
    <span>Data disk</span>
  </div>
  <v-switch
    color="primary"
    data-testid="field-data-disk-enabled"
    density="compact"
    hide-details
    label="Keep container data and apps on a separate data disk"
    :model-value="modelValue.dataDiskEnabled"
    @update:model-value="update({ dataDiskEnabled: !!$event })"
  />
  <template v-if="modelValue.dataDiskEnabled">
    <v-select
      class="mt-2"
      data-testid="field-data-fs"
      :error-messages="errorsFor('data_fs')"
      hint="Used only when the disk is blank (or its wipe flag is armed)."
      :items="DATA_FS_OPTIONS"
      label="Filesystem"
      :model-value="modelValue.dataFs"
      persistent-hint
      prepend-inner-icon="mdi-file-tree-outline"
      variant="outlined"
      @update:model-value="update({ dataFs: $event as DataFS })"
    />
    <v-alert class="mt-3" density="compact" icon="mdi-information-outline" variant="tonal">
      <span class="text-body-2">
        Each machine names its data disk (a <code>/dev/disk/by-id/…</code> path) in the machine
        dialog. Docker's data and <code>/var/lib/apps</code> live on it, and it is kept across OS
        updates and reinstalls. A disk with a foreign filesystem fails the install instead of being
        wiped; arm the machine's one-shot wipe flag to start it afresh.
      </span>
    </v-alert>
  </template>

  <!-- Updates & maintenance -->
  <div class="section-label mt-6" data-testid="section-updates">
    <v-icon icon="mdi-update" size="18" />
    <span>Updates &amp; maintenance</span>
  </div>
  <div class="d-flex ga-3 flex-wrap">
    <v-select
      class="flex-grow-1"
      data-testid="field-update-source"
      :error-messages="errorsFor('update_source')"
      :items="UPDATE_SOURCE_OPTIONS"
      label="Update source"
      :model-value="modelValue.updateSource"
      prepend-inner-icon="mdi-cloud-sync-outline"
      style="min-width: 240px"
      variant="outlined"
      @update:model-value="update({ updateSource: $event as UpdateSourceChoice })"
    />
    <v-text-field
      class="flex-grow-1 text-mono"
      data-testid="field-update-group"
      :error-messages="errorsFor('update_group')"
      :hint="`Nebraska group. Leave blank to use the channel (${channel}).`"
      label="Update group (optional)"
      :model-value="modelValue.updateGroup"
      persistent-hint
      :placeholder="channel"
      prepend-inner-icon="mdi-account-group-outline"
      style="min-width: 200px"
      variant="outlined"
      @update:model-value="update({ updateGroup: $event })"
    />
  </div>
  <v-alert
    v-if="modelValue.updateSource === 'public'"
    class="mt-3"
    data-testid="public-source-note"
    density="compact"
    type="warning"
    variant="tonal"
  >
    {{ publicNote }}.
  </v-alert>
  <v-select
    class="mt-3"
    data-testid="field-reboot-strategy"
    :error-messages="errorsFor('reboot_strategy')"
    :items="REBOOT_STRATEGY_OPTIONS"
    label="Reboot strategy"
    :model-value="modelValue.rebootStrategy"
    prepend-inner-icon="mdi-restart"
    variant="outlined"
    @update:model-value="update({ rebootStrategy: $event as RebootStrategy })"
  />
  <div class="d-flex ga-3 flex-wrap mt-3">
    <v-text-field
      class="flex-grow-1 text-mono"
      data-testid="field-window-start"
      :error-messages="errorsFor('window_start')"
      hint="Optional. HH:MM or a weekday and time, e.g. Sun 03:00. Machines may override it."
      label="Maintenance window start"
      :model-value="modelValue.windowStart"
      persistent-hint
      placeholder="Sun 03:00"
      prepend-inner-icon="mdi-calendar-clock"
      style="min-width: 200px"
      variant="outlined"
      @update:model-value="update({ windowStart: $event })"
    />
    <v-text-field
      class="flex-grow-1 text-mono"
      data-testid="field-window-length"
      :error-messages="errorsFor('window_length')"
      hint="Required with a start: 30m to 168h, e.g. 2h or 1h30m."
      label="Window length"
      :model-value="modelValue.windowLength"
      persistent-hint
      placeholder="2h"
      prepend-inner-icon="mdi-timer-outline"
      style="min-width: 160px"
      variant="outlined"
      @update:model-value="update({ windowLength: $event })"
    />
  </div>

  <!-- Compose -->
  <div class="section-label mt-6" data-testid="section-compose">
    <v-icon icon="mdi-layers-outline" size="18" />
    <span>Compose</span>
  </div>
  <v-select
    clearable
    data-testid="field-compose-version"
    :error-messages="errorsFor('compose_version')"
    hint="Docker Compose, installed as a pinned system extension. Only mirrored versions can be used."
    :items="versionItems"
    label="Compose version (optional)"
    :model-value="modelValue.composeVersion || null"
    no-data-text="No Compose versions mirrored yet: fetch one on the Boot Files page."
    persistent-hint
    prepend-inner-icon="mdi-tag-outline"
    variant="outlined"
    @update:model-value="update({ composeVersion: ($event as string | null) ?? '' })"
  />
  <v-combobox
    chips
    class="mt-3"
    closable-chips
    data-testid="field-compose-stacks"
    :error-messages="errorsFor('compose_stacks')"
    hint="Stack names, e.g. web or db. Press Enter after each. Each starts at boot from /var/lib/apps/<name>/compose.yaml once you place the file there."
    label="Stacks"
    max-errors="5"
    :model-value="modelValue.composeStacks"
    multiple
    persistent-hint
    prepend-inner-icon="mdi-view-dashboard-outline"
    variant="outlined"
    @update:model-value="onStacks"
  >
    <template #chip="{ props: chipProps, item }">
      <v-chip
        v-bind="chipProps"
        :color="isValidStackName(String(item.raw)) ? undefined : 'error'"
        size="small"
      />
    </template>
  </v-combobox>
  <v-alert
    class="mt-3"
    data-testid="compose-ports-note"
    density="compact"
    icon="mdi-wall-fire"
    type="warning"
    variant="tonal"
  >
    <span class="text-body-2">
      Published container ports bypass <code>firewall_allow</code>: Docker forwards them through its
      own DNAT/forward rules, so any <code>ports:</code> mapping is reachable whether or not it is
      listed under allowed inbound ports.
    </span>
  </v-alert>
</template>

<style scoped>
.section-label {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 0.95rem;
  font-weight: 600;
  margin-bottom: 12px;
  color: rgb(var(--v-theme-primary));
}

.text-mono :deep(input) {
  font-family: 'Roboto Mono', ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 0.85rem;
}
</style>
