<script setup lang="ts">
/**
 * Create / edit profile dialog. An OS family toggle (Ubuntu, Flatcar or the
 * Ubuntu cloud image with CloudImageFields; fixed once the profile exists) picks the family-specific sections:
 * UbuntuFields (release, system settings, disk, network, packages) or
 * FlatcarFields (channel, version, install disk, firewall, Butane) plus
 * FlatcarLifecycleFields (data disk, updates & maintenance, Compose; fed the
 * mirrored Compose versions via `composeVersions`). Name, access, default
 * DNS and the kernel cmdline are shared. Validates locally
 * (utils/profileForm) and renders server-side 422 field errors inline,
 * including indexed keys such as `firewall_allow[1]` and `compose_stacks[0]`;
 * emits the per-family payload for the parent's API call.
 */
import { computed, ref, watch } from 'vue'

import type { ProfileInput } from '../api/profiles'
import type { OSFamily, Profile } from '../api/types'
import {
  buildProfilePayload,
  emptyForm,
  fromProfile,
  indexedFieldErrors,
  sshKeyState,
  validateProfileForm,
  type ProfileFormState,
} from '../utils/profileForm'
import CloudImageFields from './CloudImageFields.vue'
import FlatcarFields from './FlatcarFields.vue'
import FlatcarLifecycleFields from './FlatcarLifecycleFields.vue'
import UbuntuFields from './UbuntuFields.vue'

export type ProfileEditorMode = 'create' | 'edit'

const props = defineProps<{
  modelValue: boolean
  mode: ProfileEditorMode
  initial?: Profile | null
  serverErrors?: Readonly<Record<string, string>>
  saving?: boolean
  /** Mirrored Compose versions (newest first) for the Compose version select. */
  composeVersions?: readonly string[]
}>()

const emit = defineEmits<{
  'update:modelValue': [value: boolean]
  save: [values: ProfileInput]
}>()

const OS_OPTIONS: readonly { title: string; subtitle: string; icon: string; value: OSFamily }[] = [
  {
    title: 'Ubuntu',
    subtitle: 'Server, unattended autoinstall',
    icon: 'mdi-ubuntu',
    value: 'ubuntu',
  },
  {
    title: 'Flatcar Container Linux',
    subtitle: 'Immutable, container-optimised',
    icon: 'mdi-docker',
    value: 'flatcar',
  },
  {
    title: 'Ubuntu cloud image (VM)',
    subtitle: 'Minimal, for virtual machines',
    icon: 'mdi-cloud-outline',
    value: 'ubuntu_cloud',
  },
]

const FAMILY_SECTIONS: Readonly<Record<OSFamily, { title: string; icon: string }>> = {
  ubuntu: { title: 'Ubuntu', icon: 'mdi-ubuntu' },
  flatcar: { title: 'Flatcar', icon: 'mdi-docker' },
  ubuntu_cloud: { title: 'Ubuntu cloud image', icon: 'mdi-cloud-outline' },
}

const ACCESS_HINTS: Readonly<Record<OSFamily, string>> = {
  ubuntu:
    'Grant access with an SSH key, a login password, or both. SSH itself stays key-only — the password is for console/local login.',
  flatcar:
    'Flatcar needs at least one SSH key. A password is optional and only for console login — SSH stays key-only.',
  ubuntu_cloud:
    'At least one SSH key is needed. A password is optional and only for the Proxmox console — SSH stays key-only.',
}

const CLOUD_FIELDS = ['cloud_image_version', 'install_disk', 'data_mount', 'timezone'] as const

const FLATCAR_FIELDS = ['release', 'flatcar_version', 'install_disk', 'butane_extra'] as const
const LIFECYCLE_FIELDS = [
  'data_fs',
  'update_source',
  'update_group',
  'reboot_strategy',
  'window_start',
  'window_length',
  'compose_version',
] as const

const form = ref<ProfileFormState>(emptyForm())
const submitted = ref(false)
const advancedOpen = ref<number[]>([])
const showPassword = ref(false)

const title = computed(() => (props.mode === 'edit' ? 'Edit profile' : 'New profile'))
const isFlatcar = computed(() => form.value.osFamily === 'flatcar')
const isCloudImage = computed(() => form.value.osFamily === 'ubuntu_cloud')
const keyRequired = computed(() => isFlatcar.value || isCloudImage.value)

const localErrors = computed<Readonly<Record<string, string>>>(() =>
  validateProfileForm(form.value),
)

const isValid = computed(() => Object.keys(localErrors.value).length === 0)
const errorCount = computed(() => (submitted.value ? Object.keys(localErrors.value).length : 0))

function fieldErrors(field: string): readonly string[] {
  const messages: string[] = []
  if (submitted.value && localErrors.value[field]) messages.push(localErrors.value[field])
  const server = props.serverErrors?.[field]
  if (server) messages.push(server)
  return messages
}

// Indexed list errors (local or e.g. `firewall_allow[n]` from the server) are
// shown on the single combobox, prefixed with the offending entry.
function listErrors(field: string, entries: readonly string[]): readonly string[] {
  const keys = [
    ...Object.keys(submitted.value ? localErrors.value : {}),
    ...Object.keys(props.serverErrors ?? {}),
  ]
  return indexedFieldErrors(field, entries, keys, fieldErrors)
}

const flatcarErrors = computed<Readonly<Record<string, readonly string[]>>>(() => {
  const errors: Record<string, readonly string[]> = {
    firewall_allow: listErrors('firewall_allow', form.value.flatcar.firewallAllow),
  }
  for (const field of FLATCAR_FIELDS) errors[field] = fieldErrors(field)
  return errors
})

const cloudImageErrors = computed<Readonly<Record<string, readonly string[]>>>(() => {
  const errors: Record<string, readonly string[]> = {
    firewall_allow: listErrors('firewall_allow', form.value.cloudImage.firewallAllow),
  }
  for (const field of CLOUD_FIELDS) errors[field] = fieldErrors(field)
  return errors
})

const lifecycleErrors = computed<Readonly<Record<string, readonly string[]>>>(() => {
  const errors: Record<string, readonly string[]> = {
    compose_stacks: listErrors('compose_stacks', form.value.lifecycle.composeStacks),
  }
  for (const field of LIFECYCLE_FIELDS) errors[field] = fieldErrors(field)
  return errors
})

function hasAdvancedContent(state: ProfileFormState): boolean {
  return Boolean(
    state.lateCommands.some((c) => c.trim()) ||
    state.kernelCmdlineExtra.trim() ||
    state.userDataTemplate.trim(),
  )
}

watch(
  () => props.modelValue,
  (open) => {
    if (!open) return
    submitted.value = false
    form.value = props.initial ? fromProfile(props.initial) : emptyForm()
    advancedOpen.value = hasAdvancedContent(form.value) ? [0] : []
  },
  { immediate: true },
)

function addSshKey(): void {
  form.value.sshKeys = [...form.value.sshKeys, '']
}

function removeSshKey(index: number): void {
  form.value.sshKeys = form.value.sshKeys.filter((_, i) => i !== index)
}

function addLateCommand(): void {
  form.value.lateCommands = [...form.value.lateCommands, '']
}

function removeLateCommand(index: number): void {
  form.value.lateCommands = form.value.lateCommands.filter((_, i) => i !== index)
}

function close(): void {
  emit('update:modelValue', false)
}

function submit(): void {
  submitted.value = true
  if (!isValid.value) {
    if (localErrors.value.kernel_cmdline_extra) advancedOpen.value = [0]
    return
  }
  emit('save', buildProfilePayload(form.value))
}

defineExpose({ form, submit, localErrors })
</script>

<template>
  <v-dialog
    :model-value="modelValue"
    max-width="820"
    scrollable
    @update:model-value="emit('update:modelValue', $event)"
  >
    <v-card rounded="lg">
      <v-card-item class="pt-5 px-6 pb-2">
        <v-card-title class="d-flex align-center ga-2">
          <v-icon color="primary" icon="mdi-file-cog-outline" />
          {{ title }}
        </v-card-title>
        <v-card-subtitle class="text-wrap">
          A profile is a reusable recipe for an unattended install — pick the OS and release, grant
          SSH access, and choose disk and network.
        </v-card-subtitle>
      </v-card-item>

      <v-divider />

      <v-card-text class="px-6 py-4" style="max-height: 68vh">
        <v-form @submit.prevent="submit">
          <!-- 1. Basics -->
          <div class="section-label">
            <v-icon icon="mdi-tag-outline" size="18" />
            <span>Basics</span>
          </div>
          <v-text-field
            v-model="form.name"
            class="mb-1"
            data-testid="field-name"
            :error-messages="fieldErrors('name')"
            hint="A short name to recognise this profile, e.g. “web-server” or “db-noble”."
            label="Profile name"
            persistent-hint
            placeholder="web-server"
            prepend-inner-icon="mdi-rename"
            variant="outlined"
          />

          <div class="mt-4 mb-2 text-body-2 text-medium-emphasis">Operating system</div>
          <v-btn-toggle
            v-model="form.osFamily"
            class="mb-2 release-toggle"
            color="primary"
            data-testid="field-os-family"
            :disabled="mode === 'edit'"
            divided
            mandatory
            variant="outlined"
          >
            <v-btn
              v-for="opt in OS_OPTIONS"
              :key="opt.value"
              class="flex-grow-1 py-6"
              :prepend-icon="opt.icon"
              :value="opt.value"
            >
              <div class="d-flex flex-column align-start">
                <span class="text-body-1 font-weight-medium">{{ opt.title }}</span>
                <span class="text-caption text-medium-emphasis">{{ opt.subtitle }}</span>
              </div>
            </v-btn>
          </v-btn-toggle>
          <div v-if="mode === 'edit'" class="text-caption text-medium-emphasis mb-2">
            The operating system can't be changed after creation — clone the profile instead.
          </div>

          <v-alert class="mt-3" density="compact" icon="mdi-server" variant="tonal">
            <span class="text-body-2">
              Each machine's <strong>hostname</strong> is its name — you set that when you register
              the machine, so one profile can serve many hosts.
            </span>
          </v-alert>

          <!-- OS-specific sections -->
          <div class="section-label mt-6">
            <v-icon :icon="FAMILY_SECTIONS[form.osFamily].icon" size="18" />
            <span>{{ FAMILY_SECTIONS[form.osFamily].title }}</span>
          </div>
          <FlatcarFields v-if="isFlatcar" v-model="form.flatcar" :errors="flatcarErrors" />
          <FlatcarLifecycleFields
            v-if="isFlatcar"
            v-model="form.lifecycle"
            :channel="form.flatcar.channel"
            :compose-versions="composeVersions ?? []"
            :errors="lifecycleErrors"
          />
          <CloudImageFields
            v-if="isCloudImage"
            v-model="form.cloudImage"
            :errors="cloudImageErrors"
          />
          <UbuntuFields
            v-if="!isFlatcar && !isCloudImage"
            v-model:form="form"
            :field-errors="fieldErrors"
          />

          <!-- Access (shared) -->
          <div class="section-label mt-6">
            <v-icon icon="mdi-key-chain" size="18" />
            <span>Access</span>
          </div>
          <v-alert
            class="mb-3"
            density="compact"
            icon="mdi-shield-key-outline"
            :text="ACCESS_HINTS[form.osFamily]"
            type="info"
            variant="tonal"
          />
          <v-row dense>
            <v-col cols="12" sm="6">
              <v-text-field
                v-model="form.installUsername"
                data-testid="field-install-username"
                density="compact"
                :error-messages="fieldErrors('install_username')"
                hide-details="auto"
                label="Login username"
                :placeholder="isFlatcar ? 'core' : 'ubuntu'"
                prepend-inner-icon="mdi-account-outline"
                variant="outlined"
              />
            </v-col>
            <v-col cols="12" sm="6">
              <v-text-field
                v-model="form.password"
                autocomplete="new-password"
                :append-inner-icon="showPassword ? 'mdi-eye-off' : 'mdi-eye'"
                data-testid="field-install-password"
                density="compact"
                :disabled="form.clearPassword"
                hide-details="auto"
                label="Login password"
                :placeholder="
                  form.hasPassword ? '•••••••• (unchanged)' : 'Optional — blank means key-only'
                "
                prepend-inner-icon="mdi-lock-outline"
                :type="showPassword ? 'text' : 'password'"
                variant="outlined"
                @click:append-inner="showPassword = !showPassword"
              />
            </v-col>
          </v-row>
          <v-checkbox
            v-if="form.hasPassword"
            v-model="form.clearPassword"
            class="mt-1"
            color="warning"
            density="compact"
            hide-details
            label="Remove the stored password"
          />
          <div class="text-caption text-medium-emphasis mt-2 mb-1" data-testid="ssh-keys-label">
            SSH authorized keys<span v-if="keyRequired" class="text-error"> * (required)</span>
          </div>
          <div
            v-for="(_, index) in form.sshKeys"
            :key="`ssh-${index}`"
            class="d-flex align-start ga-2 mb-2"
          >
            <v-textarea
              v-model="form.sshKeys[index]"
              auto-grow
              class="text-mono"
              :data-testid="`field-ssh-${index}`"
              density="compact"
              :error-messages="index === 0 ? fieldErrors('ssh_authorized_keys') : []"
              hide-details="auto"
              placeholder="ssh-ed25519 AAAAC3Nza... user@laptop"
              rows="1"
              variant="outlined"
            >
              <template #prepend-inner>
                <v-icon
                  v-if="sshKeyState(form.sshKeys[index]) === 'valid'"
                  color="success"
                  icon="mdi-check-circle"
                  size="18"
                  title="Looks like a valid key"
                />
                <v-icon
                  v-else-if="sshKeyState(form.sshKeys[index]) === 'invalid'"
                  color="warning"
                  icon="mdi-alert-circle-outline"
                  size="18"
                  title="This doesn't look like an SSH public key"
                />
                <v-icon v-else color="disabled" icon="mdi-key-outline" size="18" />
              </template>
            </v-textarea>
            <v-btn
              :disabled="form.sshKeys.length <= 1"
              icon="mdi-close"
              size="small"
              title="Remove key"
              variant="text"
              @click="removeSshKey(index)"
            />
          </div>
          <v-btn prepend-icon="mdi-plus" size="small" variant="tonal" @click="addSshKey">
            Add another key
          </v-btn>

          <!-- Network defaults (shared) -->
          <v-text-field
            v-model="form.defaultDns"
            class="mt-6"
            data-testid="field-default-dns"
            hide-details="auto"
            hint="Comma-separated. Used as the default for machines' production networks."
            label="Default DNS servers"
            persistent-hint
            placeholder="1.1.1.1, 8.8.8.8"
            prepend-inner-icon="mdi-dns-outline"
            variant="outlined"
          />

          <!-- Advanced (collapsed) -->
          <v-expansion-panels
            v-if="!isCloudImage"
            v-model="advancedOpen"
            class="mt-6"
            multiple
            variant="accordion"
          >
            <v-expansion-panel elevation="0">
              <v-expansion-panel-title>
                <v-icon class="mr-2" icon="mdi-cog-outline" size="18" />
                Advanced options
                <span class="text-caption text-medium-emphasis ml-2">
                  {{ isFlatcar ? 'kernel cmdline' : 'late commands, kernel cmdline, raw template' }}
                </span>
              </v-expansion-panel-title>
              <v-expansion-panel-text>
                <template v-if="!isFlatcar">
                  <div class="mb-1 text-body-2 text-medium-emphasis">
                    Late commands — run in the installed system at the end of install
                  </div>
                  <div
                    v-for="(_, index) in form.lateCommands"
                    :key="`late-${index}`"
                    class="d-flex align-start ga-2 mb-2"
                  >
                    <v-text-field
                      v-model="form.lateCommands[index]"
                      class="text-mono"
                      density="compact"
                      hide-details="auto"
                      placeholder="systemctl enable my-service"
                      variant="outlined"
                    />
                    <v-btn
                      icon="mdi-close"
                      size="small"
                      title="Remove command"
                      variant="text"
                      @click="removeLateCommand(index)"
                    />
                  </div>
                  <v-btn
                    class="mb-4"
                    prepend-icon="mdi-plus"
                    size="small"
                    variant="tonal"
                    @click="addLateCommand"
                  >
                    Add command
                  </v-btn>
                </template>

                <v-text-field
                  v-model="form.kernelCmdlineExtra"
                  class="mb-3 text-mono"
                  data-testid="field-cmdline"
                  :error-messages="fieldErrors('kernel_cmdline_extra')"
                  hint="Extra kernel parameters appended at boot. Single line."
                  label="Kernel cmdline extra (optional)"
                  persistent-hint
                  placeholder="console=ttyS0"
                  variant="outlined"
                />
                <v-textarea
                  v-if="!isFlatcar"
                  v-model="form.userDataTemplate"
                  class="text-mono"
                  data-testid="field-user-data"
                  :error-messages="fieldErrors('user_data_template')"
                  hint="Overrides the generated autoinstall document entirely. Leave empty unless you know you need it."
                  label="User-data template (optional autoinstall override)"
                  persistent-hint
                  rows="3"
                  variant="outlined"
                />
              </v-expansion-panel-text>
            </v-expansion-panel>
          </v-expansion-panels>
        </v-form>
      </v-card-text>

      <v-divider />

      <v-card-actions class="px-6 py-3">
        <v-fade-transition>
          <div v-if="errorCount > 0" class="text-caption text-error d-flex align-center ga-1">
            <v-icon icon="mdi-alert-circle-outline" size="16" />
            {{ errorCount }} field{{ errorCount > 1 ? 's' : '' }} need attention
          </div>
        </v-fade-transition>
        <v-spacer />
        <v-btn :disabled="saving" variant="text" @click="close">Cancel</v-btn>
        <v-btn
          color="primary"
          data-testid="save-btn"
          :loading="saving"
          prepend-icon="mdi-content-save-outline"
          variant="flat"
          @click="submit"
        >
          {{ mode === 'edit' ? 'Save changes' : 'Create profile' }}
        </v-btn>
      </v-card-actions>
    </v-card>
  </v-dialog>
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

.text-mono :deep(input),
.text-mono :deep(textarea) {
  font-family: 'Roboto Mono', ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 0.85rem;
}
</style>
