import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import OpenAIFastPolicyAccountSelector from '../OpenAIFastPolicyAccountSelector.vue'

const messages: Record<string, string> = {
  'admin.settings.openaiFastPolicy.accountIdFallback': 'Account #{id}',
  'admin.settings.openaiFastPolicy.removeAccount': 'Remove account',
  'admin.settings.openaiFastPolicy.accountSearchPlaceholder': 'Search accounts',
  'admin.settings.openaiFastPolicy.accountSearchEmpty': 'No accounts found',
  'common.loading': 'Loading',
}

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) => {
      const message = messages[key] ?? key
      return params
        ? Object.entries(params).reduce(
            (value, [name, replacement]) => value.replace(`{${name}}`, String(replacement)),
            message,
          )
        : message
    },
  }),
}))

const mockListAccounts = vi.fn()
const mockGetAccountById = vi.fn()

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      list: (...args: unknown[]) => mockListAccounts(...args),
      getById: (...args: unknown[]) => mockGetAccountById(...args),
    },
  },
}))

describe('OpenAIFastPolicyAccountSelector', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    mockListAccounts.mockReset()
    mockGetAccountById.mockReset()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('hydrates existing IDs to account names without changing the saved IDs', async () => {
    mockGetAccountById.mockResolvedValue({ id: 7, name: 'codex-main', platform: 'openai' })

    const wrapper = mount(OpenAIFastPolicyAccountSelector, {
      props: { modelValue: [7] },
      global: { stubs: { Icon: true } },
    })
    await flushPromises()

    expect(mockGetAccountById).toHaveBeenCalledWith(7)
    expect(wrapper.text()).toContain('codex-main')
    expect(wrapper.text()).toContain('#7')
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
  })

  it('searches accounts by name and adds the selected account ID', async () => {
    mockListAccounts.mockResolvedValue({
      items: [{ id: 9, name: 'codex-backup', platform: 'openai' }],
      total: 1,
    })

    const wrapper = mount(OpenAIFastPolicyAccountSelector, {
      props: { modelValue: [] },
      global: { stubs: { Icon: true } },
    })
    const input = wrapper.get('input')
    await input.trigger('focus')
    await input.setValue('codex')
    await input.trigger('input')
    vi.advanceTimersByTime(300)
    await flushPromises()

    expect(mockListAccounts).toHaveBeenCalledWith(1, 20, { search: 'codex', lite: '1' })
    const result = wrapper.findAll('button').find((button) => button.text().includes('codex-backup'))
    expect(result).toBeDefined()
    await result!.trigger('click')

    expect(wrapper.emitted('update:modelValue')).toEqual([[[9]]])
  })

  it('keeps an unresolved saved ID visible and removable', async () => {
    mockGetAccountById.mockRejectedValue(new Error('not found'))

    const wrapper = mount(OpenAIFastPolicyAccountSelector, {
      props: { modelValue: [42] },
      global: { stubs: { Icon: true } },
    })
    await flushPromises()

    expect(wrapper.text()).toContain('Account #42')
    await wrapper.get('button[aria-label="Remove account"]').trigger('click')
    expect(wrapper.emitted('update:modelValue')).toEqual([[[]]])
  })
})
