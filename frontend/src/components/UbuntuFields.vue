<script setup lang="ts">
/**
 * Ubuntu-only profile sections: release, keyboard and time zone, disk
 * layout, network (DHCP / static per-NIC / raw netplan JSON) and packages.
 * The parent ProfileEditor owns the form state (shared through the `form`
 * model) and the validation; field errors come in through `fieldErrors`.
 */
import type { StorageMode, UbuntuRelease } from '../api/types'
import { emptyNic, type NicForm } from '../utils/netplan'
import type { NetworkMode, ProfileFormState } from '../utils/profileForm'

const form = defineModel<ProfileFormState>('form', { required: true })

defineProps<{
  fieldErrors: (field: string) => readonly string[]
}>()

const RELEASE_OPTIONS: readonly {
  title: string
  subtitle: string
  value: UbuntuRelease
}[] = [
  { title: 'Ubuntu 24.04 LTS', subtitle: 'Noble Numbat · latest', value: 'noble' },
  { title: 'Ubuntu 22.04 LTS', subtitle: 'Jammy Jellyfish', value: 'jammy' },
]

// Common keyboard layouts (subiquity layout codes) with human labels.
const KEYBOARD_OPTIONS: readonly { title: string; value: string }[] = [
  { title: 'English (US)', value: 'us' },
  { title: 'English (UK)', value: 'gb' },
  { title: 'German', value: 'de' },
  { title: 'French', value: 'fr' },
  { title: 'Spanish', value: 'es' },
  { title: 'Italian', value: 'it' },
  { title: 'Portuguese', value: 'pt' },
  { title: 'Portuguese (Brazil)', value: 'br' },
  { title: 'Dutch', value: 'nl' },
  { title: 'Swedish', value: 'se' },
  { title: 'Norwegian', value: 'no' },
  { title: 'Danish', value: 'dk' },
  { title: 'Finnish', value: 'fi' },
  { title: 'Polish', value: 'pl' },
  { title: 'Czech', value: 'cz' },
  { title: 'Russian', value: 'ru' },
  { title: 'Turkish', value: 'tr' },
  { title: 'Japanese', value: 'jp' },
  { title: 'Bulgarian', value: 'bg' },
]

// A curated timezone list; the field also accepts a free-typed IANA name.
const TIMEZONE_OPTIONS: readonly string[] = [
  'Etc/UTC',
  'America/New_York',
  'America/Chicago',
  'America/Denver',
  'America/Los_Angeles',
  'America/Sao_Paulo',
  'Europe/London',
  'Europe/Paris',
  'Europe/Berlin',
  'Europe/Madrid',
  'Europe/Sofia',
  'Europe/Moscow',
  'Africa/Johannesburg',
  'Asia/Dubai',
  'Asia/Kolkata',
  'Asia/Shanghai',
  'Asia/Tokyo',
  'Australia/Sydney',
]

const STORAGE_OPTIONS: readonly {
  title: string
  description: string
  icon: string
  value: StorageMode
}[] = [
  {
    title: 'LVM',
    description: 'Flexible, resizable volumes on the whole disk. Recommended for servers.',
    icon: 'mdi-harddisk',
    value: 'lvm',
  },
  {
    title: 'Direct',
    description: 'Simple single partition using the entire disk. No volume manager.',
    icon: 'mdi-database',
    value: 'direct',
  },
  {
    title: 'Custom',
    description: 'Provide your own curtin storage configuration for full control.',
    icon: 'mdi-tune',
    value: 'custom',
  },
]

const NETWORK_OPTIONS: readonly {
  title: string
  description: string
  icon: string
  value: NetworkMode
}[] = [
  {
    title: 'Automatic (DHCP)',
    description: 'Get an address automatically on all interfaces. Best for most setups.',
    icon: 'mdi-lan',
    value: 'dhcp',
  },
  {
    title: 'Static IP',
    description: 'Configure one or more interfaces with fixed addresses, gateways and DNS.',
    icon: 'mdi-ip-network',
    value: 'static',
  },
  {
    title: 'Advanced',
    description: 'Write raw netplan JSON for full control.',
    icon: 'mdi-code-json',
    value: 'advanced',
  },
]

const PACKAGE_SUGGESTIONS: readonly string[] = [
  'openssh-server',
  'curl',
  'vim',
  'htop',
  'git',
  'ca-certificates',
  'net-tools',
  'nginx',
  'docker.io',
  'ufw',
]

function addSuggestedPackage(pkg: string): void {
  if (!form.value.packages.includes(pkg)) form.value.packages = [...form.value.packages, pkg]
}

function addNic(): void {
  form.value.nics = [...form.value.nics, emptyNic()]
}

function removeNic(index: number): void {
  form.value.nics = form.value.nics.filter((_, i) => i !== index)
}

function updateNic(index: number, patch: Partial<NicForm>): void {
  form.value.nics = form.value.nics.map((nic, i) => (i === index ? { ...nic, ...patch } : nic))
}
</script>

<template>
  <div class="mb-2 text-body-2 text-medium-emphasis">Ubuntu release</div>
  <v-btn-toggle
    v-model="form.ubuntu_release"
    class="mb-2 release-toggle"
    color="primary"
    data-testid="field-release"
    divided
    mandatory
    variant="outlined"
  >
    <v-btn
      v-for="opt in RELEASE_OPTIONS"
      :key="opt.value"
      class="flex-grow-1 py-6"
      :value="opt.value"
    >
      <div class="d-flex flex-column align-start">
        <span class="text-body-1 font-weight-medium">{{ opt.title }}</span>
        <span class="text-caption text-medium-emphasis">{{ opt.subtitle }}</span>
      </div>
    </v-btn>
  </v-btn-toggle>

  <!-- System -->
  <div class="section-label mt-6">
    <v-icon icon="mdi-cog-outline" size="18" />
    <span>System settings</span>
  </div>
  <div class="d-flex ga-3 flex-wrap">
    <v-select
      v-model="form.keyboardLayout"
      class="flex-grow-1"
      data-testid="field-keyboard"
      hint="Keyboard layout for the console."
      item-title="title"
      item-value="value"
      :items="KEYBOARD_OPTIONS"
      label="Keyboard layout"
      persistent-hint
      prepend-inner-icon="mdi-keyboard-outline"
      style="min-width: 220px"
      variant="outlined"
    />
    <v-combobox
      v-model="form.timezone"
      class="flex-grow-1"
      data-testid="field-timezone"
      hint="Leave blank to keep UTC."
      :items="TIMEZONE_OPTIONS"
      label="Time zone"
      persistent-hint
      prepend-inner-icon="mdi-clock-outline"
      style="min-width: 220px"
      variant="outlined"
    />
  </div>

  <!-- Storage -->
  <div class="section-label mt-6">
    <v-icon icon="mdi-harddisk" size="18" />
    <span>Disk layout</span>
  </div>
  <v-radio-group
    v-model="form.storageMode"
    class="choice-group"
    data-testid="field-storage-mode"
    hide-details
  >
    <v-sheet
      v-for="opt in STORAGE_OPTIONS"
      :key="opt.value"
      border
      class="choice-card mb-2 pa-3"
      :class="{ 'choice-card--active': form.storageMode === opt.value }"
      rounded="lg"
      @click="form.storageMode = opt.value"
    >
      <div class="d-flex align-center ga-3">
        <v-radio :value="opt.value" />
        <v-icon :icon="opt.icon" />
        <div>
          <div class="text-body-1 font-weight-medium">{{ opt.title }}</div>
          <div class="text-caption text-medium-emphasis">{{ opt.description }}</div>
        </div>
      </div>
    </v-sheet>
  </v-radio-group>
  <v-textarea
    v-if="form.storageMode === 'custom'"
    v-model="form.storageCustom"
    class="mt-2 text-mono"
    data-testid="field-storage-custom"
    :error-messages="fieldErrors('storage_layout')"
    hint="curtin storage config (YAML or JSON) served verbatim to the installer."
    label="Custom storage configuration"
    persistent-hint
    rows="5"
    variant="outlined"
  />

  <!-- Network -->
  <div class="section-label mt-6">
    <v-icon icon="mdi-ip-network-outline" size="18" />
    <span>Network</span>
  </div>
  <v-radio-group
    v-model="form.networkMode"
    class="choice-group"
    data-testid="field-network-mode"
    hide-details
  >
    <v-sheet
      v-for="opt in NETWORK_OPTIONS"
      :key="opt.value"
      border
      class="choice-card mb-2 pa-3"
      :class="{ 'choice-card--active': form.networkMode === opt.value }"
      rounded="lg"
      @click="form.networkMode = opt.value"
    >
      <div class="d-flex align-center ga-3">
        <v-radio :value="opt.value" />
        <v-icon :icon="opt.icon" />
        <div>
          <div class="text-body-1 font-weight-medium">{{ opt.title }}</div>
          <div class="text-caption text-medium-emphasis">{{ opt.description }}</div>
        </div>
      </div>
    </v-sheet>
  </v-radio-group>

  <div v-if="form.networkMode === 'static'" class="mt-2">
    <v-alert
      v-if="fieldErrors('network_config').length > 0"
      class="mb-3"
      density="compact"
      :text="fieldErrors('network_config').join(' ')"
      type="error"
      variant="tonal"
    />
    <v-sheet
      v-for="(nic, index) in form.nics"
      :key="`nic-${index}`"
      border
      class="mb-3 pa-3"
      rounded="lg"
    >
      <div class="d-flex align-center mb-3">
        <v-icon class="mr-2" icon="mdi-expansion-card" size="18" />
        <span class="text-body-2 font-weight-medium">Interface {{ index + 1 }}</span>
        <v-spacer />
        <v-btn-toggle
          color="primary"
          :data-testid="`field-nic-${index}-mode`"
          density="compact"
          divided
          mandatory
          :model-value="nic.dhcp"
          variant="outlined"
          @update:model-value="updateNic(index, { dhcp: $event === true })"
        >
          <v-btn size="small" :value="false">Static</v-btn>
          <v-btn size="small" :value="true">DHCP</v-btn>
        </v-btn-toggle>
        <v-btn
          class="ml-1"
          :disabled="form.nics.length <= 1"
          icon="mdi-close"
          size="small"
          title="Remove interface"
          variant="text"
          @click="removeNic(index)"
        />
      </div>
      <div class="d-flex ga-2 flex-wrap">
        <v-text-field
          class="flex-grow-1 text-mono"
          :data-testid="`field-nic-${index}-name`"
          density="compact"
          :error-messages="fieldErrors(`nic_${index}_name`)"
          hint="Exact name (eno1) or pattern (en*)."
          label="Interface name"
          :model-value="nic.name"
          persistent-hint
          placeholder="eno1"
          prepend-inner-icon="mdi-ethernet"
          style="min-width: 180px"
          variant="outlined"
          @update:model-value="updateNic(index, { name: $event })"
        />
        <v-text-field
          class="flex-grow-1 text-mono"
          :data-testid="`field-nic-${index}-mac`"
          density="compact"
          :error-messages="fieldErrors(`nic_${index}_mac`)"
          hint="Match the NIC by hardware address instead."
          label="MAC address (optional)"
          :model-value="nic.mac"
          persistent-hint
          placeholder="aa:bb:cc:dd:ee:ff"
          prepend-inner-icon="mdi-hexadecimal"
          style="min-width: 200px"
          variant="outlined"
          @update:model-value="updateNic(index, { mac: $event })"
        />
      </div>
      <template v-if="!nic.dhcp">
        <div class="d-flex ga-2 flex-wrap mt-2">
          <v-text-field
            class="flex-grow-1 text-mono"
            :data-testid="`field-nic-${index}-address`"
            density="compact"
            :error-messages="fieldErrors(`nic_${index}_address`)"
            hint="IP address with prefix length."
            label="IP address / CIDR"
            :model-value="nic.address"
            persistent-hint
            placeholder="192.168.1.50/24"
            prepend-inner-icon="mdi-ip"
            style="min-width: 200px"
            variant="outlined"
            @update:model-value="updateNic(index, { address: $event })"
          />
          <v-text-field
            class="flex-grow-1 text-mono"
            :data-testid="`field-nic-${index}-gateway`"
            density="compact"
            :error-messages="fieldErrors(`nic_${index}_gateway`)"
            label="Gateway (optional)"
            :model-value="nic.gateway"
            placeholder="192.168.1.1"
            prepend-inner-icon="mdi-router-network"
            style="min-width: 180px"
            variant="outlined"
            @update:model-value="updateNic(index, { gateway: $event })"
          />
        </div>
        <v-combobox
          chips
          class="mt-2"
          closable-chips
          :data-testid="`field-nic-${index}-dns`"
          density="compact"
          hint="DNS servers. Press Enter to add each one."
          label="DNS servers (optional)"
          :model-value="nic.dns"
          multiple
          persistent-hint
          prepend-inner-icon="mdi-dns"
          variant="outlined"
          @update:model-value="updateNic(index, { dns: $event })"
        />
      </template>
    </v-sheet>
    <v-btn
      data-testid="add-nic"
      prepend-icon="mdi-plus"
      size="small"
      variant="tonal"
      @click="addNic"
    >
      Add interface
    </v-btn>
  </div>
  <v-textarea
    v-else-if="form.networkMode === 'advanced'"
    v-model="form.networkConfig"
    class="mt-2 text-mono"
    data-testid="field-network"
    :error-messages="fieldErrors('network_config')"
    hint="Netplan-shaped JSON served under autoinstall.network."
    label="Netplan configuration (JSON)"
    persistent-hint
    placeholder='{ "version": 2, "ethernets": { "any": { "match": {}, "dhcp4": true } } }'
    rows="4"
    variant="outlined"
  />

  <!-- Software -->
  <div class="section-label mt-6">
    <v-icon icon="mdi-package-variant-closed" size="18" />
    <span>Packages</span>
  </div>
  <v-combobox
    v-model="form.packages"
    chips
    closable-chips
    data-testid="field-packages"
    :error-messages="fieldErrors('packages')"
    hint="apt packages to install. Press Enter to add a custom one."
    label="Packages to install"
    multiple
    persistent-hint
    prepend-inner-icon="mdi-magnify"
    variant="outlined"
  />
  <div class="mt-2 d-flex flex-wrap ga-1 align-center">
    <span class="text-caption text-medium-emphasis mr-1">Suggestions:</span>
    <v-chip
      v-for="pkg in PACKAGE_SUGGESTIONS"
      :key="pkg"
      :disabled="form.packages.includes(pkg)"
      size="small"
      variant="outlined"
      @click="addSuggestedPackage(pkg)"
    >
      <v-icon icon="mdi-plus" size="14" start />
      {{ pkg }}
    </v-chip>
  </div>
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

.release-toggle {
  width: 100%;
  height: auto;
}

.choice-card {
  cursor: pointer;
  transition:
    border-color 0.15s ease,
    background-color 0.15s ease;
}

.choice-card--active {
  border-color: rgb(var(--v-theme-primary)) !important;
  background-color: rgba(var(--v-theme-primary), 0.06);
}

.text-mono :deep(input),
.text-mono :deep(textarea) {
  font-family: 'Roboto Mono', ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 0.85rem;
}
</style>
