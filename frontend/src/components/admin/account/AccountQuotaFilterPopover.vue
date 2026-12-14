<template>
  <div ref="containerRef" class="relative">
    <button
      type="button"
      class="btn btn-secondary flex w-full items-center justify-center gap-1.5 sm:w-auto"
      :class="activeCount > 0 ? 'text-primary-600 dark:text-primary-400' : ''"
      :aria-expanded="open"
      data-testid="account-quota-filter-toggle"
      @click="toggle"
    >
      <Icon name="filter" size="sm" />
      <span>{{ t('admin.accounts.quotaFilter.button') }}</span>
      <span
        v-if="activeCount > 0"
        class="inline-flex h-4 min-w-4 items-center justify-center rounded-full bg-primary-600 px-1 text-[10px] font-semibold text-white"
      >
        {{ activeCount }}
      </span>
    </button>

    <div
      v-if="open"
      class="absolute left-0 z-50 mt-2 w-80 rounded-lg border border-gray-200 bg-white p-4 shadow-lg dark:border-dark-600 dark:bg-dark-800"
      data-testid="account-quota-filter-panel"
    >
      <p class="text-sm font-medium text-gray-900 dark:text-white">
        {{ t('admin.accounts.quotaFilter.title') }}
      </p>
      <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
        {{ t('admin.accounts.quotaFilter.hint') }}
      </p>

      <div class="mt-3 space-y-3">
        <div v-for="range in ACCOUNT_QUOTA_FILTER_RANGES" :key="range.id">
          <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-300">
            {{ t(rangeLabelKeys[range.id]) }}
          </label>
          <div class="flex items-center gap-2">
            <input
              v-model="draft[range.min]"
              type="number"
              min="0"
              :max="Number.isFinite(range.upper) ? range.upper : undefined"
              :step="range.integer ? 1 : 'any'"
              inputmode="decimal"
              class="input input-sm w-full"
              :placeholder="t('admin.accounts.quotaFilter.min')"
              :data-testid="`account-quota-filter-${range.min}`"
              @keydown.enter.prevent="apply"
            />
            <span class="text-gray-400">–</span>
            <input
              v-model="draft[range.max]"
              type="number"
              min="0"
              :max="Number.isFinite(range.upper) ? range.upper : undefined"
              :step="range.integer ? 1 : 'any'"
              inputmode="decimal"
              class="input input-sm w-full"
              :placeholder="t('admin.accounts.quotaFilter.max')"
              :data-testid="`account-quota-filter-${range.max}`"
              @keydown.enter.prevent="apply"
            />
          </div>
          <p v-if="errors[range.id]" class="mt-1 text-xs text-red-600 dark:text-red-400">
            {{ errorMessage(range) }}
          </p>
        </div>
      </div>

      <div class="mt-4 flex justify-end gap-2">
        <button type="button" class="btn btn-secondary btn-sm" data-testid="account-quota-filter-clear" @click="clear">
          {{ t('admin.accounts.quotaFilter.clear') }}
        </button>
        <button
          type="button"
          class="btn btn-primary btn-sm"
          :disabled="hasErrors"
          data-testid="account-quota-filter-apply"
          @click="apply"
        >
          {{ t('admin.accounts.quotaFilter.apply') }}
        </button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import {
  ACCOUNT_QUOTA_FILTER_RANGES,
  countActiveAccountQuotaFilterRanges,
  emptyAccountQuotaFilterValues,
  pickAccountQuotaFilterValues,
  validateAccountQuotaFilterValues,
  type AccountQuotaFilterRange,
  type AccountQuotaFilterRangeId,
  type AccountQuotaFilterValues
} from '@/utils/accountQuotaFilter'

const props = defineProps<{ filters: Record<string, unknown> }>()
const emit = defineEmits<{ apply: [values: AccountQuotaFilterValues] }>()
const { t } = useI18n()

const rangeLabelKeys: Record<AccountQuotaFilterRangeId, string> = {
  reset_credits: 'admin.accounts.quotaFilter.resetCredits',
  quota_7d_remaining: 'admin.accounts.quotaFilter.remaining7d',
  reset_7d_days: 'admin.accounts.quotaFilter.reset7dDays'
}

const containerRef = ref<HTMLElement | null>(null)
const open = ref(false)
const draft = ref<AccountQuotaFilterValues>(emptyAccountQuotaFilterValues())

const activeCount = computed(() => countActiveAccountQuotaFilterRanges(props.filters))
// <input type="number"> binds numbers once edited; normalize before validating.
const normalizedDraft = computed(() => pickAccountQuotaFilterValues(draft.value))
const errors = computed(() => validateAccountQuotaFilterValues(normalizedDraft.value))
const hasErrors = computed(() => Object.keys(errors.value).length > 0)

const errorMessage = (range: AccountQuotaFilterRange) => {
  const error = errors.value[range.id]
  if (error === 'range') {
    return t(range.upper === 100
      ? 'admin.accounts.quotaFilter.errors.rangePercent'
      : 'admin.accounts.quotaFilter.errors.rangeNonNegative')
  }
  return error ? t(`admin.accounts.quotaFilter.errors.${error}`) : ''
}

const toggle = () => {
  if (!open.value) draft.value = pickAccountQuotaFilterValues(props.filters)
  open.value = !open.value
}

const apply = () => {
  if (hasErrors.value) return
  emit('apply', normalizedDraft.value)
  open.value = false
}

const clear = () => {
  draft.value = emptyAccountQuotaFilterValues()
  emit('apply', emptyAccountQuotaFilterValues())
  open.value = false
}

const handleDocumentClick = (event: MouseEvent) => {
  const target = event.target as Node | null
  if (open.value && target && !containerRef.value?.contains(target)) open.value = false
}

onMounted(() => document.addEventListener('click', handleDocumentClick))
onUnmounted(() => document.removeEventListener('click', handleDocumentClick))
</script>
