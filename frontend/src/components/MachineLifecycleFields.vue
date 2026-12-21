<script setup lang="ts">
/**
 * Per-machine lifecycle fields for the machine dialog (003, 004): the data
 * disk path, the maintenance-window start override (Flatcar only) and (editing only) the
 * one-shot wipe-on-next-install flag. Stateless: the parent owns the state
 * (v-model), passes field errors via `errors` (keyed data_disk,
 * window_start_override, wipe_data_next_install) and confirms arming the wipe
 * before saving. `profile` is the selected profile, used for the hints.
 */
import { computed } from 'vue'

import type { Profile } from '../api/types'
import {
  DATA_DISK_PLACEHOLDER,
  describeWindow,
  type MachineLifecycleState,
} from '../utils/lifecycle'

const props = defineProps<{
  modelValue: MachineLifecycleState
  profile: Profile | null
  /** The wipe flag can only be set on an existing machine. */
  allowWipe: boolean
  errors?: Readonly<Record<string, readonly string[]>>
}>()

const emit = defineEmits<{
  'update:modelValue': [value: MachineLifecycleState]
}>()

const dataDiskHint = computed(() => {
  const profile = props.profile
  if (profile?.data_disk_enabled)
    return `Required: the profile enables a data disk. It must differ from the install disk (${profile.install_disk || '/dev/sda'}).`
  return 'A stable /dev/disk/by-id/… path. Used only when the profile enables a data disk.'
})

/** Ubuntu cloud images have no maintenance window; keep a value set earlier visible. */
const isCloud = computed(() => props.profile?.os_family === 'ubuntu_cloud')
const showWindow = computed(() => !isCloud.value || Boolean(props.modelValue.windowStartOverride))

const windowHint = computed(() => {
  const window = props.profile ? describeWindow(props.profile) : ''
  if (window) return `Staggers this host's reboots. The profile's window is ${window}.`
  return 'Only effective when the profile defines a maintenance window.'
})

function update(patch: Partial<MachineLifecycleState>): void {
  emit('update:modelValue', { ...props.modelValue, ...patch })
}

function errorsFor(field: string): readonly string[] {
  return props.errors?.[field] ?? []
}
</script>

<template>
  <div class="text-body-2 text-medium-emphasis mb-2 d-flex align-center ga-1">
    <v-icon icon="mdi-harddisk-plus" size="16" />
    {{ isCloud ? 'Data disk' : 'Flatcar data disk &amp; maintenance' }}
  </div>
  <v-text-field
    class="mb-2 text-mono"
    data-testid="field-data-disk"
    :error-messages="errorsFor('data_disk')"
    :hint="dataDiskHint"
    label="Data disk (optional)"
    :model-value="modelValue.dataDisk"
    persistent-hint
    :placeholder="DATA_DISK_PLACEHOLDER"
    prepend-inner-icon="mdi-harddisk"
    variant="outlined"
    @update:model-value="update({ dataDisk: $event })"
  />
  <v-text-field
    v-if="showWindow"
    class="mb-2 text-mono"
    data-testid="field-window-override"
    :error-messages="errorsFor('window_start_override')"
    :hint="windowHint"
    label="Maintenance window start override (optional)"
    :model-value="modelValue.windowStartOverride"
    persistent-hint
    placeholder="Sun 04:00"
    prepend-inner-icon="mdi-calendar-clock"
    variant="outlined"
    @update:model-value="update({ windowStartOverride: $event })"
  />
  <v-checkbox
    v-if="allowWipe"
    color="error"
    data-testid="field-wipe-data"
    density="compact"
    :error-messages="errorsFor('wipe_data_next_install')"
    hint="One-shot: the next install formats the data disk, erasing all container data and apps. Netbootd clears the flag once a provisioning session uses it."
    label="Wipe the data disk on the next install"
    :model-value="modelValue.wipeDataNextInstall"
    persistent-hint
    @update:model-value="update({ wipeDataNextInstall: !!$event })"
  />
</template>

<style scoped>
.text-mono :deep(input) {
  font-family: 'Roboto Mono', ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 0.85rem;
}
</style>
