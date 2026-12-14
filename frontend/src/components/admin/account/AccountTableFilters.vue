<template>
  <!-- 窄屏两列网格铺满宽度，sm 起恢复单行流式排布 -->
  <div class="grid w-full grid-cols-2 gap-3 sm:flex sm:w-auto sm:flex-wrap sm:items-center">
    <SearchInput
      :model-value="searchQuery"
      :placeholder="t('admin.accounts.searchAccounts')"
      class="col-span-2 sm:w-52"
      @update:model-value="$emit('update:searchQuery', $event)"
      @search="$emit('change')"
    />
    <Select :model-value="filters.platform" class="min-w-0 sm:w-40" :options="pOpts" @update:model-value="updatePlatform" @change="$emit('change')" />
    <Select :model-value="filters.type" class="min-w-0 sm:w-40" :options="tOpts" @update:model-value="updateType" @change="$emit('change')" />
    <Select :model-value="filters.status" class="min-w-0 sm:w-40" :options="sOpts" @update:model-value="updateStatus" @change="$emit('change')" />
    <Select :model-value="filters.privacy_mode" class="min-w-0 sm:w-48" :options="privacyOpts" @update:model-value="updatePrivacyMode" @change="$emit('change')" />
    <AccountGroupFilterPopover
      class="col-span-2 min-w-0 sm:w-40"
      :value="groupFilterValue"
      :groups="groups"
      data-testid="account-table-group-filter"
      @apply="updateGroup"
      @change="$emit('change')"
    />
    <AccountQuotaFilterPopover class="col-span-2 sm:col-span-1" :filters="filters" @apply="updateQuotaFilters" />
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'; import { useI18n } from 'vue-i18n'; import Select from '@/components/common/Select.vue'; import SearchInput from '@/components/common/SearchInput.vue'
import AccountQuotaFilterPopover from '@/components/admin/account/AccountQuotaFilterPopover.vue'
import AccountGroupFilterPopover from '@/components/admin/account/AccountGroupFilterPopover.vue'
import { countActiveAccountQuotaFilterRanges, emptyAccountQuotaFilterValues, type AccountQuotaFilterValues } from '@/utils/accountQuotaFilter'
import type { AdminGroup } from '@/types'
import { CONCRETE_PLATFORM_OPTIONS } from '@/constants/platforms'
const props = defineProps<{ searchQuery: string; filters: Record<string, any>; groups?: AdminGroup[] }>()
const emit = defineEmits(['update:searchQuery', 'update:filters', 'change']); const { t } = useI18n()
const updatePlatform = (value: string | number | boolean | null) => { emit('update:filters', { ...props.filters, platform: value, ...quotaFiltersClearedUnlessOpenAIOAuth({ platform: value }) }) }
const updateType = (value: string | number | boolean | null) => { emit('update:filters', { ...props.filters, type: value, ...quotaFiltersClearedUnlessOpenAIOAuth({ type: value }) }) }
const updateStatus = (value: string | number | boolean | null) => { emit('update:filters', { ...props.filters, status: value }) }
const updatePrivacyMode = (value: string | number | boolean | null) => { emit('update:filters', { ...props.filters, privacy_mode: value }) }
// The group filter is a comma separated list of group IDs ("ungrouped" included),
// so one or several groups travel through the single existing query parameter.
const groupFilterValue = computed(() => String(props.filters.group ?? ''))
const updateGroup = (value: string) => { emit('update:filters', { ...props.filters, group: value }) }
// 额度筛选只对 OpenAI OAuth 账号有缓存数据：启用时把平台和类型切到 OpenAI / OAuth，
// 平台或类型改成别的值时清空额度筛选，避免列表静默变空。
const QUOTA_FILTER_PLATFORM = 'openai'
const QUOTA_FILTER_TYPE = 'oauth'
const quotaFiltersClearedUnlessOpenAIOAuth = (next: { platform?: unknown; type?: unknown }) => {
  const platform = 'platform' in next ? next.platform : props.filters.platform
  const type = 'type' in next ? next.type : props.filters.type
  if (platform === QUOTA_FILTER_PLATFORM && type === QUOTA_FILTER_TYPE) return {}
  return countActiveAccountQuotaFilterRanges(props.filters) > 0 ? emptyAccountQuotaFilterValues() : {}
}
const updateQuotaFilters = (values: AccountQuotaFilterValues) => {
  const scope = countActiveAccountQuotaFilterRanges(values) > 0 ? { platform: QUOTA_FILTER_PLATFORM, type: QUOTA_FILTER_TYPE } : {}
  emit('update:filters', { ...props.filters, ...values, ...scope })
  emit('change')
}
const pOpts = computed(() => [{ value: '', label: t('admin.accounts.allPlatforms') }, ...CONCRETE_PLATFORM_OPTIONS])
const tOpts = computed(() => [{ value: '', label: t('admin.accounts.allTypes') }, { value: 'oauth', label: t('admin.accounts.oauthType') }, { value: 'setup-token', label: t('admin.accounts.setupToken') }, { value: 'apikey', label: t('admin.accounts.apiKey') }, { value: 'bedrock', label: 'AWS Bedrock' }])
const sOpts = computed(() => [{ value: '', label: t('admin.accounts.allStatus') }, { value: 'active', label: t('admin.accounts.status.active') }, { value: 'inactive', label: t('admin.accounts.status.inactive') }, { value: 'error', label: t('admin.accounts.status.error') }, { value: 'rate_limited', label: t('admin.accounts.status.rateLimited') }, { value: 'temp_unschedulable', label: t('admin.accounts.status.tempUnschedulable') }, { value: 'unschedulable', label: t('admin.accounts.status.unschedulable') }])
const privacyOpts = computed(() => [
  { value: '', label: t('admin.accounts.allPrivacyModes') },
  { value: '__unset__', label: t('admin.accounts.privacyUnset') },
  { value: 'training_off', label: 'Privacy' },
  { value: 'training_set_cf_blocked', label: 'CF' },
  { value: 'training_set_failed', label: 'Fail' }
])
</script>
