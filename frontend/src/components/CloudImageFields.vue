<script setup lang="ts">
/**
 * Ubuntu cloud image fields of a profile: image version, install disk, guest
 * agent, time zone, firewall ports and the data disk. Stateless: the parent
 * owns the form (v-model) and passes field errors in via `errors`, keyed by
 * the server's field names.
 */
import { DEFAULT_DATA_MOUNT, type CloudImageFormState } from '../utils/cloudImage'
import { DEFAULT_INSTALL_DISK, validateFirewallEntry } from '../utils/flatcar'

const props = defineProps<{
  modelValue: CloudImageFormState
  errors?: Readonly<Record<string, readonly string[]>>
}>()

const emit = defineEmits<{
  'update:modelValue': [value: CloudImageFormState]
}>()

function update(patch: Partial<CloudImageFormState>): void {
  emit('update:modelValue', { ...props.modelValue, ...patch })
}

function errorsFor(field: string): readonly string[] {
  return props.errors?.[field] ?? []
}

function onFirewall(value: readonly string[] | null): void {
  update({ firewallAllow: (value ?? []).map((v) => v.trim()).filter(Boolean) })
}

function onPackages(value: readonly string[] | null): void {
  update({ packages: (value ?? []).map((v) => v.trim()).filter(Boolean) })
}

function onCommands(value: readonly string[] | null): void {
  // Commands keep their order and inner spacing; only blank entries are dropped.
  update({ commands: (value ?? []).map((v) => v.trim()).filter(Boolean) })
}
</script>

<template>
  <v-alert class="mb-4" density="compact" icon="mdi-monitor" type="info" variant="tonal">
    Ubuntu 24.04 minimal, for virtual machines only: the image has no drivers for physical servers.
    The system disk is one partition that grows with the disk.
  </v-alert>

  <div class="d-flex ga-3 flex-wrap">
    <v-text-field
      class="flex-grow-1 text-mono"
      data-testid="field-cloud-version"
      :error-messages="errorsFor('cloud_image_version')"
      hint="Optional. Leave blank to use the newest image that is ready."
      label="Pinned image version (optional)"
      :model-value="modelValue.version"
      persistent-hint
      placeholder="20261211"
      prepend-inner-icon="mdi-pin-outline"
      style="min-width: 200px"
      variant="outlined"
      @update:model-value="update({ version: $event })"
    />
    <v-text-field
      class="flex-grow-1"
      data-testid="field-cloud-timezone"
      :error-messages="errorsFor('timezone')"
      hint="Optional. Leave blank for UTC."
      label="Time zone (optional)"
      :model-value="modelValue.timezone"
      persistent-hint
      placeholder="Europe/Sofia"
      prepend-inner-icon="mdi-clock-outline"
      style="min-width: 200px"
      variant="outlined"
      @update:model-value="update({ timezone: $event })"
    />
  </div>

  <v-text-field
    class="mt-3 text-mono"
    data-testid="field-install-disk"
    :error-messages="errorsFor('install_disk')"
    hint="The whole disk is erased. VMs with more than one disk need a stable /dev/disk/by-id/… path."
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
    hint="Extra inbound ports, e.g. tcp/443 or udp/30000-32767. Press Enter after each. SSH (tcp/22) is always allowed."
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

  <v-combobox
    chips
    class="mt-3"
    closable-chips
    data-testid="field-cloud-packages"
    :error-messages="errorsFor('packages')"
    hint="Debian package names, installed on first boot. Needs a reachable package source (the test network has none). Press Enter after each."
    label="Extra packages (optional)"
    :model-value="modelValue.packages"
    multiple
    persistent-hint
    prepend-inner-icon="mdi-package-variant-closed"
    variant="outlined"
    @update:model-value="onPackages"
  />

  <v-combobox
    chips
    class="mt-3"
    closable-chips
    data-testid="field-cloud-commands"
    :error-messages="errorsFor('late_commands')"
    hint="Shell commands run once, in order, after the packages. The install stops at the first that fails. Press Enter after each."
    label="First-boot commands (optional)"
    :model-value="modelValue.commands"
    multiple
    persistent-hint
    prepend-inner-icon="mdi-console-line"
    variant="outlined"
    @update:model-value="onCommands"
  />

  <v-switch
    class="mt-3"
    color="primary"
    data-testid="field-guest-agent"
    density="compact"
    hint="Lets Proxmox show the VM's addresses and shut it down cleanly. Also turn on “QEMU Guest Agent” in the VM's options."
    label="Proxmox guest agent"
    :model-value="modelValue.guestAgent"
    persistent-hint
    @update:model-value="update({ guestAgent: Boolean($event) })"
  />

  <v-switch
    class="mt-3"
    color="primary"
    data-testid="field-cloud-data-disk"
    density="compact"
    hint="Keeps its files when the machine is installed again. Choose the disk on each machine."
    label="Use a second disk for data"
    :model-value="modelValue.dataDiskEnabled"
    persistent-hint
    @update:model-value="update({ dataDiskEnabled: Boolean($event) })"
  />
  <v-text-field
    v-if="modelValue.dataDiskEnabled"
    class="mt-3 text-mono"
    data-testid="field-data-mount"
    :error-messages="errorsFor('data_mount')"
    hint="Folder where the data disk appears (ext4)."
    label="Data folder"
    :model-value="modelValue.dataMount"
    persistent-hint
    :placeholder="DEFAULT_DATA_MOUNT"
    prepend-inner-icon="mdi-folder-outline"
    variant="outlined"
    @update:model-value="update({ dataMount: $event })"
  />
</template>

<style scoped>
.text-mono :deep(input) {
  font-family: 'Roboto Mono', ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 0.85rem;
}
</style>
