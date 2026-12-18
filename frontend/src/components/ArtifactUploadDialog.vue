<script setup lang="ts">
/**
 * Upload / replace boot-file dialog. Picks the OS family (upload only), a
 * kind and, for Ubuntu kernel/initrd, a release, then a file. Flatcar files
 * (kernel, initrd, image) also need the channel, the version and the
 * detached `.sig` signature, which the server verifies before storing.
 * Validates locally and renders server-side field errors inline. The parent
 * owns the API call and passes failures back via `serverErrors`; an
 * indeterminate progress bar shows while `saving`.
 */
import { computed, ref, watch } from 'vue'

import type { ArtifactKind, FlatcarChannel, OSFamily, UbuntuRelease } from '../api/types'
import { FLATCAR_CHANNEL_OPTIONS, validateFlatcarVersion } from '../utils/flatcar'

export type ArtifactDialogMode = 'upload' | 'replace'

export interface ArtifactFormValues {
  readonly os_family: OSFamily
  readonly kind: ArtifactKind
  readonly ubuntu_release: UbuntuRelease | ''
  readonly file: File
  /** Flatcar only: channel, version and the detached signature. */
  readonly release?: FlatcarChannel
  readonly version?: string
  readonly signature?: File
}

interface ArtifactFormState {
  os_family: OSFamily
  kind: ArtifactKind
  ubuntu_release: UbuntuRelease | ''
  release: FlatcarChannel | ''
  version: string
  file: File | null
  signature: File | null
}

const props = defineProps<{
  modelValue: boolean
  mode: ArtifactDialogMode
  /** Kind/release to prefill when replacing an existing artifact. */
  initialKind?: ArtifactKind
  initialRelease?: UbuntuRelease | ''
  replaceFilename?: string
  serverErrors?: Readonly<Record<string, string>>
  saving?: boolean
}>()

const emit = defineEmits<{
  'update:modelValue': [value: boolean]
  save: [values: ArtifactFormValues]
}>()

const KIND_OPTIONS: readonly { title: string; value: ArtifactKind }[] = [
  { title: 'Kernel', value: 'kernel' },
  { title: 'Initrd', value: 'initrd' },
  { title: 'iPXE binary', value: 'ipxe_bin' },
  { title: 'Other', value: 'other' },
]

const FLATCAR_KIND_OPTIONS: readonly { title: string; value: ArtifactKind }[] = [
  { title: 'Kernel (flatcar_production_pxe.vmlinuz)', value: 'kernel' },
  { title: 'Initrd (flatcar_production_pxe_image.cpio.gz)', value: 'initrd' },
  { title: 'Install image (flatcar_production_image.bin.bz2)', value: 'flatcar_image' },
]

const OS_OPTIONS: readonly { title: string; value: OSFamily }[] = [
  { title: 'Ubuntu / shared', value: 'ubuntu' },
  { title: 'Flatcar', value: 'flatcar' },
]

const RELEASE_OPTIONS: readonly { title: string; value: UbuntuRelease }[] = [
  { title: 'Jammy (22.04)', value: 'jammy' },
  { title: 'Noble (24.04)', value: 'noble' },
]

function emptyForm(): ArtifactFormState {
  return {
    os_family: 'ubuntu',
    kind: 'kernel',
    ubuntu_release: '',
    release: 'stable',
    version: '',
    file: null,
    signature: null,
  }
}

const form = ref<ArtifactFormState>(emptyForm())
const submitted = ref(false)

const isReplace = computed(() => props.mode === 'replace')
const title = computed(() => (isReplace.value ? 'Replace boot file' : 'Upload boot file'))

const isFlatcar = computed(() => form.value.os_family === 'flatcar')
const kindOptions = computed(() => (isFlatcar.value ? FLATCAR_KIND_OPTIONS : KIND_OPTIONS))

/** Ubuntu release is only meaningful (and required) for Ubuntu kernel/initrd artifacts. */
const releaseRequired = computed(
  () => !isFlatcar.value && (form.value.kind === 'kernel' || form.value.kind === 'initrd'),
)

function flatcarErrors(errors: Record<string, string>): void {
  if (!form.value.release) errors.release = 'Channel is required'
  if (!form.value.version.trim()) errors.version = 'Version is required'
  else {
    const version = validateFlatcarVersion(form.value.version)
    if (version) errors.version = version
  }
  if (!form.value.signature) errors.signature = 'The detached .sig signature file is required'
}

const localErrors = computed<Readonly<Record<string, string>>>(() => {
  const errors: Record<string, string> = {}
  if (releaseRequired.value && !form.value.ubuntu_release)
    errors.ubuntu_release = 'Ubuntu release is required for kernel and initrd files'
  if (isFlatcar.value) flatcarErrors(errors)
  if (!form.value.file) errors.file = 'A file is required'
  return errors
})

const isValid = computed(() => Object.keys(localErrors.value).length === 0)

function fieldErrors(field: string): readonly string[] {
  const messages: string[] = []
  if (submitted.value && localErrors.value[field]) messages.push(localErrors.value[field])
  const server = props.serverErrors?.[field]
  if (server) messages.push(server)
  return messages
}

watch(
  () => props.modelValue,
  (open) => {
    if (!open) return
    submitted.value = false
    form.value = {
      ...emptyForm(),
      kind: props.initialKind ?? 'kernel',
      ubuntu_release: props.initialRelease ?? '',
    }
  },
  { immediate: true },
)

// Clear the release when it becomes irrelevant (kind switched away from kernel/initrd).
watch(releaseRequired, (required) => {
  if (!required) form.value.ubuntu_release = ''
})

// Switching OS family: fall back to a kind the new family offers.
watch(kindOptions, (options) => {
  if (!options.some((o) => o.value === form.value.kind)) form.value.kind = 'kernel'
})

function close(): void {
  emit('update:modelValue', false)
}

function flatcarValues(file: File): ArtifactFormValues {
  return {
    os_family: 'flatcar',
    kind: form.value.kind,
    ubuntu_release: '',
    release: form.value.release || 'stable',
    version: form.value.version.trim(),
    file,
    signature: form.value.signature ?? undefined,
  }
}

function submit(): void {
  submitted.value = true
  const file = form.value.file
  if (!isValid.value || !file) return
  if (isFlatcar.value) {
    emit('save', flatcarValues(file))
    return
  }
  emit('save', {
    os_family: 'ubuntu',
    kind: form.value.kind,
    ubuntu_release: releaseRequired.value ? form.value.ubuntu_release : '',
    file,
  })
}

defineExpose({ form, submit, localErrors, kindOptions })
</script>

<template>
  <v-dialog
    :model-value="modelValue"
    max-width="560"
    persistent
    @update:model-value="emit('update:modelValue', $event)"
  >
    <v-card rounded="lg">
      <v-card-title class="pt-4 px-6">{{ title }}</v-card-title>
      <v-card-subtitle v-if="isReplace && replaceFilename" class="px-6">
        Replacing {{ replaceFilename }}
      </v-card-subtitle>
      <v-progress-linear v-if="saving" color="primary" indeterminate />
      <v-card-text class="px-6">
        <v-form @submit.prevent="submit">
          <v-btn-toggle
            v-if="!isReplace"
            v-model="form.os_family"
            class="mb-4"
            color="primary"
            data-testid="field-os-family"
            density="comfortable"
            :disabled="saving"
            divided
            mandatory
            variant="outlined"
          >
            <v-btn v-for="opt in OS_OPTIONS" :key="opt.value" :value="opt.value">
              {{ opt.title }}
            </v-btn>
          </v-btn-toggle>
          <v-select
            v-model="form.kind"
            class="mb-2"
            data-testid="field-kind"
            :disabled="saving"
            :error-messages="fieldErrors('kind')"
            :items="kindOptions"
            label="Kind"
            variant="outlined"
          />
          <div v-if="isFlatcar" class="d-flex ga-3">
            <v-select
              v-model="form.release"
              class="mb-2 flex-grow-1"
              data-testid="field-flatcar-channel"
              :disabled="saving"
              :error-messages="fieldErrors('release')"
              :items="FLATCAR_CHANNEL_OPTIONS"
              label="Channel"
              variant="outlined"
            />
            <v-text-field
              v-model="form.version"
              class="mb-2 flex-grow-1"
              data-testid="field-flatcar-version"
              :disabled="saving"
              :error-messages="fieldErrors('version')"
              label="Version"
              placeholder="4081.2.0"
              variant="outlined"
            />
          </div>
          <v-select
            v-if="releaseRequired"
            v-model="form.ubuntu_release"
            class="mb-2"
            data-testid="field-release"
            :disabled="saving"
            :error-messages="fieldErrors('ubuntu_release')"
            :items="RELEASE_OPTIONS"
            label="Ubuntu release"
            variant="outlined"
          />
          <v-file-input
            v-model="form.file"
            data-testid="field-file"
            :disabled="saving"
            :error-messages="fieldErrors('file')"
            label="File"
            prepend-icon="mdi-file-upload"
            show-size
            variant="outlined"
          />
          <v-file-input
            v-if="isFlatcar"
            v-model="form.signature"
            accept=".sig,.asc"
            class="mt-2"
            data-testid="field-signature"
            :disabled="saving"
            :error-messages="fieldErrors('signature')"
            hint="The detached OpenPGP signature (.sig) published next to the file. It is verified before anything is stored."
            label="Signature (.sig)"
            persistent-hint
            prepend-icon="mdi-file-certificate-outline"
            variant="outlined"
          />
        </v-form>
      </v-card-text>
      <v-card-actions class="px-6 pb-4">
        <v-spacer />
        <v-btn :disabled="saving" variant="text" @click="close">Cancel</v-btn>
        <v-btn color="primary" data-testid="save-btn" :loading="saving" @click="submit">
          {{ isReplace ? 'Replace' : 'Upload' }}
        </v-btn>
      </v-card-actions>
    </v-card>
  </v-dialog>
</template>
