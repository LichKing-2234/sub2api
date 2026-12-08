<template>
  <!-- Fork-only (LichKing-2234/sub2api): request archive settings card. -->
  <div class="card p-6" data-testid="request-archive-settings">
    <div class="mb-4 flex flex-wrap items-center justify-between gap-3">
      <div>
        <h3 class="text-base font-semibold text-gray-900 dark:text-white">
          {{ t('admin.backup.requestArchive.title') }}
        </h3>
        <p class="mt-1 text-sm text-gray-500 dark:text-gray-400">
          {{ t('admin.backup.requestArchive.description') }}
        </p>
      </div>
      <label class="inline-flex items-center gap-2 text-sm text-gray-700 dark:text-gray-300">
        <input v-model="form.enabled" data-testid="request-archive-enabled" type="checkbox" />
        <span>{{ t('admin.backup.requestArchive.enabled') }}</span>
      </label>
    </div>

    <label class="inline-flex items-center gap-2 text-sm text-gray-700 dark:text-gray-300">
      <input v-model="form.reuse_backup_s3" type="checkbox" />
      <span>{{ t('admin.backup.requestArchive.reuseBackupS3') }}</span>
    </label>

    <div class="mt-3 grid grid-cols-1 gap-3 md:grid-cols-2">
      <div>
        <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-400">{{ t('admin.backup.requestArchive.bucket') }}</label>
        <input v-model="form.bucket" class="input w-full" :placeholder="form.reuse_backup_s3 ? t('admin.backup.requestArchive.bucketInherited') : ''" />
      </div>
      <div>
        <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-400">{{ t('admin.backup.requestArchive.prefix') }}</label>
        <input v-model="form.prefix" class="input w-full" placeholder="request-archive/" />
      </div>
      <div>
        <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-400">{{ t('admin.backup.requestArchive.retentionDays') }}</label>
        <input v-model.number="form.retention_days" type="number" min="0" class="input w-full" data-testid="request-archive-retention" />
      </div>

      <template v-if="!form.reuse_backup_s3">
        <div>
          <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-400">{{ t('admin.backup.s3.endpoint') }}</label>
          <input v-model="form.endpoint" class="input w-full" placeholder="https://<account_id>.r2.cloudflarestorage.com" />
        </div>
        <div>
          <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-400">{{ t('admin.backup.s3.region') }}</label>
          <input v-model="form.region" class="input w-full" placeholder="auto" />
        </div>
        <div>
          <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-400">{{ t('admin.backup.s3.accessKeyId') }}</label>
          <input v-model="form.access_key_id" class="input w-full" />
        </div>
        <div>
          <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-400">{{ t('admin.backup.s3.secretAccessKey') }}</label>
          <input v-model="form.secret_access_key" type="password" class="input w-full" :placeholder="secretConfigured ? t('admin.backup.s3.secretConfigured') : ''" />
        </div>
        <label class="inline-flex items-center gap-2 text-sm text-gray-700 dark:text-gray-300 md:col-span-2">
          <input v-model="form.force_path_style" type="checkbox" />
          <span>{{ t('admin.backup.s3.forcePathStyle') }}</span>
        </label>
      </template>
    </div>

    <div v-if="status" class="mt-4 space-y-1 text-sm text-gray-600 dark:text-gray-400" data-testid="request-archive-status">
      <div>
        <span :class="status.active ? 'font-medium text-green-600 dark:text-green-400' : 'font-medium text-gray-500'">
          {{ status.active ? t('admin.backup.requestArchive.statusActive') : t('admin.backup.requestArchive.statusInactive') }}
        </span>
        <span v-if="status.active && status.bucket"> · {{ status.bucket }}/{{ status.prefix }}</span>
        <span v-if="!status.active && status.note"> · {{ status.note }}</span>
      </div>
      <div>
        {{ t('admin.backup.requestArchive.statusCounts', { records: status.uploaded_records, objects: status.uploaded_objects, size: formatBytes(status.uploaded_bytes) }) }}
      </div>
      <div v-if="droppedTotal > 0">{{ t('admin.backup.requestArchive.statusDropped', { count: droppedTotal }) }}</div>
      <div v-if="status.last_upload_at">{{ t('admin.backup.requestArchive.lastUpload', { time: formatTime(status.last_upload_at) }) }}</div>
      <div v-if="status.last_error" class="text-red-600 dark:text-red-400">{{ t('admin.backup.requestArchive.lastError', { error: status.last_error }) }}</div>
    </div>

    <div class="mt-4 flex flex-wrap gap-2">
      <button type="button" class="btn btn-secondary btn-sm" :disabled="testing" @click="testConnection">
        {{ testing ? t('common.loading') : t('admin.backup.s3.testConnection') }}
      </button>
      <button type="button" class="btn btn-primary btn-sm" :disabled="saving" data-testid="request-archive-save" @click="save">
        {{ saving ? t('common.loading') : t('common.save') }}
      </button>
    </div>

    <TotpStepUpDialog :controller="stepUp" />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores'
import { useStepUp, isStepUpBlocked, isStepUpCancelled, stepUpBlockReason } from '@/composables/useStepUp'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'
import requestArchiveAPI, { type RequestArchiveConfig, type RequestArchiveStatus } from '@/api/admin/requestArchive'

const { t } = useI18n()
const appStore = useAppStore()
const stepUp = useStepUp()

// Defaults mirror the backend: on, reuse the backup S3 settings, keep 90 days.
const form = ref<RequestArchiveConfig>({
  enabled: true,
  reuse_backup_s3: true,
  bucket: '',
  prefix: 'request-archive/',
  retention_days: 90,
  endpoint: '',
  region: 'auto',
  access_key_id: '',
  secret_access_key: '',
  force_path_style: false,
})
const secretConfigured = ref(false)
const status = ref<RequestArchiveStatus | null>(null)
const saving = ref(false)
const testing = ref(false)

const droppedTotal = computed(() => {
  const s = status.value
  return s ? s.dropped_budget + s.dropped_queue + s.dropped_upload + s.dropped_inactive : 0
})

function errorMessage(error: unknown): string {
  return (error as { message?: string })?.message || t('errors.networkError')
}

function formatBytes(bytes: number): string {
  if (!bytes) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  const exp = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1)
  return `${(bytes / 1024 ** exp).toFixed(exp === 0 ? 0 : 1)} ${units[exp]}`
}

function formatTime(value: string): string {
  return new Date(value).toLocaleString()
}

function reportStepUpBlocked(error: unknown): boolean {
  if (!isStepUpBlocked(error)) return false
  appStore.showError(
    stepUpBlockReason(error) === 'STEP_UP_ADMIN_API_KEY_FORBIDDEN'
      ? t('stepUp.adminApiKeyForbidden')
      : t('stepUp.notEnabled'),
  )
  return true
}

async function load() {
  try {
    const res = await requestArchiveAPI.getRequestArchiveConfig()
    form.value = {
      ...res.config,
      prefix: res.config.prefix || 'request-archive/',
      region: res.config.region || 'auto',
      secret_access_key: '',
    }
    secretConfigured.value = res.secret_configured
    status.value = res.status
  } catch (error) {
    appStore.showError(errorMessage(error))
  }
}

async function save() {
  saving.value = true
  try {
    await stepUp.run(() => requestArchiveAPI.updateRequestArchiveConfig(form.value))
    appStore.showSuccess(t('admin.backup.requestArchive.saved'))
    await load()
  } catch (error) {
    if (isStepUpCancelled(error) || reportStepUpBlocked(error)) return
    appStore.showError(errorMessage(error))
  } finally {
    saving.value = false
  }
}

async function testConnection() {
  testing.value = true
  try {
    const result = await requestArchiveAPI.testRequestArchiveConnection(form.value)
    if (result.ok) {
      appStore.showSuccess(result.message || t('admin.backup.s3.testSuccess'))
    } else {
      appStore.showError(result.message || t('admin.backup.s3.testFailed'))
    }
  } catch (error) {
    appStore.showError(errorMessage(error))
  } finally {
    testing.value = false
  }
}

onMounted(load)
</script>
