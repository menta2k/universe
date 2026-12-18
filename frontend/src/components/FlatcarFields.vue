<script setup lang="ts">
/**
 * Flatcar-only profile fields: release channel, optional pinned version,
 * install disk, extra firewall ports and a Butane snippet. Stateless: the
 * parent owns the form (v-model) and passes field errors in via `errors`,
 * keyed by the server field names (flatcar_version, install_disk,
 * firewall_allow, butane_extra, release).
 */
import type { FlatcarChannel } from '../api/types'
import {
  DEFAULT_INSTALL_DISK,
  FLATCAR_CHANNEL_OPTIONS,
  validateFirewallEntry,
  type FlatcarFormState,
} from '../utils/flatcar'

const props = defineProps<{
  modelValue: FlatcarFormState
  errors?: Readonly<Record<string, readonly string[]>>
}>()

const emit = defineEmits<{
  'update:modelValue': [value: FlatcarFormState]
}>()

function update(patch: Partial<FlatcarFormState>): void {
  emit('update:modelValue', { ...props.modelValue, ...patch })
}

function errorsFor(field: string): readonly string[] {
  return props.errors?.[field] ?? []
}

function onFirewall(value: readonly string[] | null): void {
  update({ firewallAllow: (value ?? []).map((v) => v.trim()).filter(Boolean) })
}
</script>

<template>
  <div class="d-flex ga-3 flex-wrap">
    <v-select
      class="flex-grow-1"
      data-testid="field-flatcar-channel"
      :error-messages="errorsFor('release')"
      hint="Release channel. Stable is recommended for production."
      item-title="title"
      item-value="value"
      :items="FLATCAR_CHANNEL_OPTIONS"
      label="Channel"
      :model-value="modelValue.channel"
      persistent-hint
      prepend-inner-icon="mdi-source-branch"
      style="min-width: 200px"
      variant="outlined"
      @update:model-value="update({ channel: $event as FlatcarChannel })"
    />
    <v-text-field
      class="flex-grow-1 text-mono"
      data-testid="field-flatcar-version"
      :error-messages="errorsFor('flatcar_version')"
      hint="Optional. Leave blank to use the newest stored version of the channel."
      label="Pinned version (optional)"
      :model-value="modelValue.version"
      persistent-hint
      placeholder="4081.2.0"
      prepend-inner-icon="mdi-pin-outline"
      style="min-width: 200px"
      variant="outlined"
      @update:model-value="update({ version: $event })"
    />
  </div>

  <v-text-field
    class="mt-3 text-mono"
    data-testid="field-install-disk"
    :error-messages="errorsFor('install_disk')"
    hint="The whole disk is wiped. On hosts with several disks prefer a stable /dev/disk/by-id/… path."
    label="Install disk"
    :model-value="modelValue.installDisk"
    persistent-hint
    :placeholder="DEFAULT_INSTALL_DISK"
    prepend-inner-icon="mdi-harddisk"
    variant="outlined"
    @update:model-value="update({ installDisk: $event })"
  />

  <v-combobox
    chips
    class="mt-3"
    closable-chips
    data-testid="field-firewall"
    :error-messages="errorsFor('firewall_allow')"
    hint="Extra inbound ports, e.g. tcp/6443 or udp/30000-32767. Press Enter after each. SSH (tcp/22) is always allowed."
    label="Allowed inbound ports"
    :model-value="modelValue.firewallAllow"
    multiple
    persistent-hint
    prepend-inner-icon="mdi-wall-fire"
    variant="outlined"
    @update:model-value="onFirewall"
  >
    <template #chip="{ props: chipProps, item }">
      <v-chip
        v-bind="chipProps"
        :color="validateFirewallEntry(String(item.raw)) ? 'error' : undefined"
        size="small"
      />
    </template>
  </v-combobox>

  <v-textarea
    class="mt-3 text-mono"
    data-testid="field-butane"
    :error-messages="errorsFor('butane_extra')"
    hint="Optional Butane (variant: flatcar) merged into the installed system's config. It must not touch sshd, nftables or /opt/netbootd."
    label="Extra Butane config (optional)"
    :model-value="modelValue.butaneExtra"
    persistent-hint
    placeholder="variant: flatcar&#10;version: 1.1.0&#10;systemd:&#10;  units: []"
    rows="5"
    variant="outlined"
    @update:model-value="update({ butaneExtra: $event })"
  />
</template>

<style scoped>
.text-mono :deep(input),
.text-mono :deep(textarea) {
  font-family: 'Roboto Mono', ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 0.85rem;
}
</style>
