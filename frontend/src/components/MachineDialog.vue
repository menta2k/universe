<script setup lang="ts">
/**
 * Register / edit machine dialog. Validates locally (MAC, hostname, IPv4,
 * and the Flatcar data disk / window override; see utils/machineForm) and
 * renders server-side 422 field errors inline. Arming the one-shot data-disk
 * wipe asks for confirmation before anything is emitted. The parent owns the
 * API call and passes failures back via `serverErrors`.
 */
import { computed, ref, watch } from 'vue'

import { listProfiles } from '../api/profiles'
import type { Profile } from '../api/types'
import { isWipeArming } from '../utils/lifecycle'
import {
  FIRMWARE_OPTIONS,
  NETWORK_MODE_OPTIONS,
  buildMachineValues,
  emptyMachineForm,
  machineFormFromInitial,
  validateMachineForm,
  type MachineFormState,
  type MachineFormValues,
} from '../utils/machineForm'
import { type NicForm, emptyNic } from '../utils/netplan'
import ConfirmDialog from './ConfirmDialog.vue'
import MachineLifecycleFields from './MachineLifecycleFields.vue'

export type { MachineFormValues } from '../utils/machineForm'

export type MachineDialogMode = 'create' | 'edit' | 'register-unknown'

const props = defineProps<{
  modelValue: boolean
  mode: MachineDialogMode
  initial?: Partial<MachineFormValues>
  serverErrors?: Readonly<Record<string, string>>
  saving?: boolean
}>()

const emit = defineEmits<{
  'update:modelValue': [value: boolean]
  save: [values: MachineFormValues]
}>()

const form = ref<MachineFormState>(emptyMachineForm())
const submitted = ref(false)
/** The stored wipe flag when the dialog opened: arming is a false -> true change. */
const initialWipe = ref({ wipe: false, dataDisk: '' })
const confirmWipeOpen = ref(false)

const profiles = ref<readonly Profile[]>([])
const profilesError = ref<string | null>(null)

const isEdit = computed(() => props.mode === 'edit')
const isRegisterUnknown = computed(() => props.mode === 'register-unknown')
const title = computed(() => {
  if (isEdit.value) return 'Edit machine'
  if (isRegisterUnknown.value) return 'Register unknown machine'
  return 'Register machine'
})

const selectedProfile = computed(
  () => profiles.value.find((p) => p.id === form.value.profile_id) ?? null,
)

/**
 * Shown for profiles with a data disk (Flatcar and Ubuntu cloud image), and
 * whenever a lifecycle value is already set.
 */
const showLifecycle = computed(() => {
  if (isRegisterUnknown.value) return false
  const lc = form.value.lifecycle
  const hasValues = Boolean(lc.dataDisk || lc.windowStartOverride || lc.wipeDataNextInstall)
  const family = selectedProfile.value?.os_family
  return hasValues || family === 'flatcar' || family === 'ubuntu_cloud'
})

const profileItems = computed(() =>
  profiles.value.map((p) => ({ title: `${p.name} (${p.os_family} ${p.release})`, value: p.id })),
)

/** Local validation, evaluated per field (empty array = valid). */
const localErrors = computed<Readonly<Record<string, string>>>(() =>
  validateMachineForm(form.value, isRegisterUnknown.value),
)

const isValid = computed(() => Object.keys(localErrors.value).length === 0)

function fieldErrors(field: string): readonly string[] {
  const messages: string[] = []
  if (submitted.value && localErrors.value[field]) messages.push(localErrors.value[field])
  const server = props.serverErrors?.[field]
  if (server) messages.push(server)
  return messages
}

const lifecycleErrors = computed<Readonly<Record<string, readonly string[]>>>(() => ({
  data_disk: fieldErrors('data_disk'),
  window_start_override: fieldErrors('window_start_override'),
  wipe_data_next_install: fieldErrors('wipe_data_next_install'),
}))

const wipeMessage = computed(
  () =>
    `The next install of ${form.value.name.trim() || 'this machine'} will format its data disk ` +
    `${form.value.lifecycle.dataDisk.trim()}, erasing all container data and apps on it. Continue?`,
)

async function loadProfiles(): Promise<void> {
  profilesError.value = null
  try {
    profiles.value = await listProfiles()
  } catch (e: unknown) {
    profilesError.value = e instanceof Error ? e.message : 'Failed to load profiles'
  }
}

watch(
  () => props.modelValue,
  (open) => {
    if (!open) return
    submitted.value = false
    confirmWipeOpen.value = false
    form.value = machineFormFromInitial(props.initial)
    initialWipe.value = {
      wipe: form.value.lifecycle.wipeDataNextInstall,
      dataDisk: form.value.lifecycle.dataDisk,
    }
    void loadProfiles()
  },
  { immediate: true },
)

function close(): void {
  emit('update:modelValue', false)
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

function submit(): void {
  submitted.value = true
  if (!isValid.value) return
  // Arming the one-shot wipe is destructive: confirm before emitting anything.
  if (isWipeArming(initialWipe.value, form.value.lifecycle)) {
    confirmWipeOpen.value = true
    return
  }
  emit('save', buildMachineValues(form.value))
}

function confirmWipe(): void {
  confirmWipeOpen.value = false
  emit('save', buildMachineValues(form.value))
}

defineExpose({ form, submit, localErrors, confirmWipeOpen, confirmWipe })
</script>

<template>
  <v-dialog
    :model-value="modelValue"
    max-width="560"
    @update:model-value="emit('update:modelValue', $event)"
  >
    <v-card rounded="lg">
      <v-card-title class="pt-4 px-6">{{ title }}</v-card-title>
      <v-card-text class="px-6">
        <v-form @submit.prevent="submit">
          <v-text-field
            v-model="form.mac"
            class="mb-2"
            data-testid="field-mac"
            :disabled="isEdit || isRegisterUnknown"
            :error-messages="fieldErrors('mac')"
            label="MAC address"
            placeholder="aa:bb:cc:dd:ee:ff"
            variant="outlined"
          />
          <v-text-field
            v-model="form.name"
            class="mb-2"
            data-testid="field-name"
            :error-messages="fieldErrors('name')"
            label="Name"
            placeholder="node-01"
            variant="outlined"
          />
          <v-select
            v-if="!isEdit && !isRegisterUnknown"
            v-model="form.firmware"
            class="mb-2"
            data-testid="field-firmware"
            :error-messages="fieldErrors('firmware')"
            :items="FIRMWARE_OPTIONS"
            label="Firmware"
            variant="outlined"
          />
          <v-select
            v-model="form.profile_id"
            class="mb-2"
            clearable
            data-testid="field-profile"
            :error-messages="fieldErrors('profile_id')"
            :items="profileItems"
            label="Profile"
            :messages="profilesError ?? undefined"
            variant="outlined"
          />
          <template v-if="!isRegisterUnknown">
            <v-text-field
              v-model="form.reservation_ip"
              class="mb-2"
              data-testid="field-ip"
              :error-messages="fieldErrors('reservation_ip')"
              label="Reservation IP (optional)"
              placeholder="10.0.0.50"
              variant="outlined"
            />
            <v-textarea
              v-model="form.notes"
              class="mb-2"
              data-testid="field-notes"
              :error-messages="fieldErrors('notes')"
              label="Notes"
              rows="2"
              variant="outlined"
            />
            <v-textarea
              v-model="form.sshKeys"
              class="mb-2 font-monospace"
              data-testid="field-ssh-keys"
              :error-messages="fieldErrors('ssh_authorized_keys')"
              hint="One public key per line. Added at install time to the profile's keys; takes effect on the next install."
              label="Additional SSH keys (optional)"
              persistent-hint
              placeholder="ssh-ed25519 AAAA… user@host"
              rows="2"
              variant="outlined"
            />

            <MachineLifecycleFields
              v-if="showLifecycle"
              v-model="form.lifecycle"
              :allow-wipe="isEdit"
              class="mb-2"
              :errors="lifecycleErrors"
              :profile="selectedProfile"
            />

            <!-- Per-machine network override -->
            <v-select
              v-model="form.networkMode"
              class="mb-2"
              data-testid="field-network-mode"
              hide-details="auto"
              :items="NETWORK_MODE_OPTIONS"
              label="Network"
              variant="outlined"
            />
            <div
              v-if="form.networkMode !== 'inherit'"
              class="text-caption text-medium-emphasis mb-2"
            >
              Overrides the profile's network for this machine only.
            </div>

            <template v-if="form.networkMode === 'production'">
              <div class="text-caption text-medium-emphasis mb-2">
                Install over the provisioning NIC (DHCP), then bring it down and configure the
                production NIC statically as the only default route. The production NIC is detected
                automatically as the non-boot interface.
              </div>
              <v-text-field
                v-model="form.prodAddress"
                class="mb-2"
                data-testid="field-prod-address"
                density="compact"
                :error-messages="fieldErrors('prod_address')"
                hide-details="auto"
                label="Production IP (CIDR)"
                placeholder="10.20.0.10/24"
                prepend-inner-icon="mdi-ip-outline"
                variant="outlined"
              />
              <v-text-field
                v-model="form.prodGateway"
                class="mb-2"
                data-testid="field-prod-gateway"
                density="compact"
                :error-messages="fieldErrors('prod_gateway')"
                hide-details="auto"
                label="Default gateway"
                placeholder="10.20.0.1"
                prepend-inner-icon="mdi-router-network"
                variant="outlined"
              />
              <v-text-field
                v-model="form.prodDns"
                class="mb-2"
                data-testid="field-prod-dns"
                density="compact"
                hide-details="auto"
                hint="Comma-separated. Leave blank to use the profile's default DNS."
                label="DNS servers"
                persistent-hint
                placeholder="1.1.1.1, 8.8.8.8"
                prepend-inner-icon="mdi-dns-outline"
                variant="outlined"
              />
            </template>

            <template v-if="form.networkMode === 'static'">
              <div
                v-for="(nic, index) in form.nics"
                :key="`nic-${index}`"
                class="pa-3 mb-2 rounded border"
              >
                <div class="d-flex align-center ga-2 mb-2">
                  <v-text-field
                    class="flex-grow-1"
                    density="compact"
                    hide-details="auto"
                    label="Interface (name or glob, e.g. en*)"
                    :model-value="nic.name"
                    variant="outlined"
                    @update:model-value="updateNic(index, { name: $event })"
                  />
                  <v-switch
                    color="primary"
                    density="compact"
                    hide-details
                    label="DHCP"
                    :model-value="nic.dhcp"
                    @update:model-value="updateNic(index, { dhcp: !!$event })"
                  />
                  <v-btn
                    :disabled="form.nics.length <= 1"
                    icon="mdi-close"
                    size="small"
                    title="Remove interface"
                    variant="text"
                    @click="removeNic(index)"
                  />
                </div>
                <template v-if="!nic.dhcp">
                  <v-text-field
                    class="mb-2"
                    density="compact"
                    :error-messages="fieldErrors(`nic_${index}_address`)"
                    hide-details="auto"
                    label="Address (CIDR, e.g. 10.0.0.5/24)"
                    :model-value="nic.address"
                    variant="outlined"
                    @update:model-value="updateNic(index, { address: $event })"
                  />
                  <div class="d-flex ga-2">
                    <v-text-field
                      density="compact"
                      :error-messages="fieldErrors(`nic_${index}_gateway`)"
                      hide-details="auto"
                      label="Gateway"
                      :model-value="nic.gateway"
                      variant="outlined"
                      @update:model-value="updateNic(index, { gateway: $event })"
                    />
                    <v-text-field
                      density="compact"
                      hide-details="auto"
                      label="DNS (comma-separated)"
                      :model-value="nic.dns.join(', ')"
                      variant="outlined"
                      @update:model-value="
                        updateNic(index, {
                          dns: $event
                            .split(/[,\s]+/)
                            .map((s: string) => s.trim())
                            .filter(Boolean),
                        })
                      "
                    />
                  </div>
                </template>
              </div>
              <v-btn prepend-icon="mdi-plus" size="small" variant="tonal" @click="addNic">
                Add interface
              </v-btn>
            </template>

            <v-textarea
              v-if="form.networkMode === 'advanced'"
              v-model="form.networkAdvanced"
              class="text-mono"
              data-testid="field-network-advanced"
              :error-messages="fieldErrors('network_config')"
              hide-details="auto"
              label="netplan JSON"
              placeholder='{"version":2,"ethernets":{"en*":{"dhcp4":true}}}'
              rows="4"
              variant="outlined"
            />
          </template>
        </v-form>
      </v-card-text>
      <v-card-actions class="px-6 pb-4">
        <v-spacer />
        <v-btn :disabled="saving" variant="text" @click="close">Cancel</v-btn>
        <v-btn color="primary" data-testid="save-btn" :loading="saving" @click="submit">
          Save
        </v-btn>
      </v-card-actions>
      <ConfirmDialog
        v-model="confirmWipeOpen"
        confirm-color="error"
        confirm-label="Arm wipe and save"
        :message="wipeMessage"
        title="Wipe the data disk?"
        @confirm="confirmWipe"
      />
    </v-card>
  </v-dialog>
</template>
