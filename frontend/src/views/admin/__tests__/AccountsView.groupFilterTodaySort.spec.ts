import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

import AccountsView from '../AccountsView.vue'

const { listAccounts, listWithEtag, getBatchTodayStats, getUpstreamBillingRatesWithEtag, getUpstreamBillingProbeSettings } =
  vi.hoisted(() => ({
    listAccounts: vi.fn(),
    listWithEtag: vi.fn(),
    getBatchTodayStats: vi.fn(),
    getUpstreamBillingRatesWithEtag: vi.fn(),
    getUpstreamBillingProbeSettings: vi.fn()
  }))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      list: listAccounts,
      listWithEtag,
      getUpstreamBillingRatesWithEtag,
      getBatchTodayStats,
      getUpstreamBillingProbeSettings,
      delete: vi.fn(),
      batchClearError: vi.fn(),
      batchRefresh: vi.fn(),
      probeUpstreamBilling: vi.fn(),
      probeUpstreamBillingBatch: vi.fn(),
      toggleSchedulable: vi.fn()
    },
    proxies: { getAllWithCount: vi.fn().mockResolvedValue([]) },
    groups: { getAll: vi.fn().mockResolvedValue([]) }
  }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError: vi.fn(), showSuccess: vi.fn(), showInfo: vi.fn() })
}))

vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ token: 'test-token' }) }))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

const FiltersStub = {
  props: ['filters', 'groups', 'searchQuery'],
  emits: ['update:filters', 'change', 'update:searchQuery'],
  template: '<div data-test="filters"></div>'
}

const DataTableStub = {
  props: ['columns', 'data'],
  emits: ['sort'],
  template: '<div data-test="data-table"><span v-for="column in columns" :key="column.key" data-test="column-key">{{ column.key }}</span></div>'
}

const mountView = () =>
  mount(AccountsView, {
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        TablePageLayout: { template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>' },
        DataTable: DataTableStub,
        Pagination: true,
        ConfirmDialog: true,
        AccountTableActions: { template: '<div><slot name="beforeCreate" /><slot name="after" /></div>' },
        AccountTableFilters: FiltersStub,
        AccountBulkActionsBar: true,
        AccountActionMenu: true,
        ImportDataModal: true,
        ReAuthAccountModal: true,
        AccountTestModal: true,
        AccountStatsModal: true,
        ScheduledTestsPanel: true,
        SyncFromCrsModal: true,
        TempUnschedStatusModal: true,
        ErrorPassthroughRulesModal: true,
        TLSFingerprintProfilesModal: true,
        CreateAccountModal: true,
        EditAccountModal: true,
        BulkEditAccountModal: true,
        PlatformTypeBadge: true,
        AccountCapacityCell: true,
        AccountStatusIndicator: true,
        AccountTodayStatsCell: true,
        AccountGroupsCell: true,
        AccountUsageCell: true,
        Icon: true
      }
    }
  })

const lastListFilters = () => listAccounts.mock.calls.at(-1)?.[2] as Record<string, unknown>

describe('admin AccountsView group filter and today sort', () => {
  beforeEach(() => {
    localStorage.clear()
    for (const mock of [listAccounts, listWithEtag, getBatchTodayStats, getUpstreamBillingRatesWithEtag, getUpstreamBillingProbeSettings]) {
      mock.mockReset()
    }
    listAccounts.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 0 })
    listWithEtag.mockResolvedValue({ notModified: true, etag: null, data: null })
    getUpstreamBillingRatesWithEtag.mockResolvedValue({ notModified: true, etag: null, data: null })
    getBatchTodayStats.mockResolvedValue({ stats: {} })
    getUpstreamBillingProbeSettings.mockResolvedValue({ enabled: true, interval_minutes: 30 })
  })

  it('sends a multi-group selection through the single group parameter', async () => {
    const wrapper = mountView()
    await flushPromises()

    wrapper.findComponent(FiltersStub).vm.$emit('update:filters', { group: '7,9', platform: '', type: '', status: '', privacy_mode: '' })
    wrapper.findComponent(FiltersStub).vm.$emit('change')
    await flushPromises()

    expect(lastListFilters().group).toBe('7,9')
  })

  it('sends the today-stats sort key to the list query', async () => {
    const wrapper = mountView()
    await flushPromises()

    wrapper.findComponent(DataTableStub).vm.$emit('sort', 'today_stats', 'desc')
    await flushPromises()

    expect(lastListFilters().sort_by).toBe('today_stats')
    expect(lastListFilters().sort_order).toBe('desc')
  })
})