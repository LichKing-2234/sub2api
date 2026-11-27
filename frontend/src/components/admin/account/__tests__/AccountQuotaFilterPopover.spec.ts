import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'

import AccountQuotaFilterPopover from '../AccountQuotaFilterPopover.vue'
import { emptyAccountQuotaFilterValues } from '@/utils/accountQuotaFilter'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
}))

const mountPopover = (filters: Record<string, unknown> = emptyAccountQuotaFilterValues()) =>
  mount(AccountQuotaFilterPopover, {
    props: { filters },
    global: { stubs: { Icon: true } },
    attachTo: document.body,
  })

describe('AccountQuotaFilterPopover', () => {
  it('shows how many ranges are active', () => {
    const wrapper = mountPopover({ ...emptyAccountQuotaFilterValues(), reset_credits_min: '1', reset_7d_days_max: '3' })
    expect(wrapper.get('[data-testid="account-quota-filter-toggle"]').text()).toContain('2')
    wrapper.unmount()
  })

  it('applies the edited bounds as strings', async () => {
    const wrapper = mountPopover()
    await wrapper.get('[data-testid="account-quota-filter-toggle"]').trigger('click')
    await wrapper.get('[data-testid="account-quota-filter-reset_credits_min"]').setValue('1')
    await wrapper.get('[data-testid="account-quota-filter-quota_7d_remaining_max"]').setValue('20')
    await wrapper.get('[data-testid="account-quota-filter-apply"]').trigger('click')

    expect(wrapper.emitted('apply')).toEqual([[{
      ...emptyAccountQuotaFilterValues(),
      reset_credits_min: '1',
      quota_7d_remaining_max: '20',
    }]])
    expect(wrapper.find('[data-testid="account-quota-filter-panel"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('blocks apply while a range is invalid', async () => {
    const wrapper = mountPopover()
    await wrapper.get('[data-testid="account-quota-filter-toggle"]').trigger('click')
    await wrapper.get('[data-testid="account-quota-filter-reset_7d_days_min"]').setValue('5')
    await wrapper.get('[data-testid="account-quota-filter-reset_7d_days_max"]').setValue('2')

    const apply = wrapper.get('[data-testid="account-quota-filter-apply"]')
    expect(apply.attributes('disabled')).toBeDefined()
    expect(wrapper.text()).toContain('admin.accounts.quotaFilter.errors.order')
    await apply.trigger('click')
    expect(wrapper.emitted('apply')).toBeUndefined()
    wrapper.unmount()
  })

  it('clear resets every bound', async () => {
    const wrapper = mountPopover({ ...emptyAccountQuotaFilterValues(), reset_credits_min: '1' })
    await wrapper.get('[data-testid="account-quota-filter-toggle"]').trigger('click')
    await wrapper.get('[data-testid="account-quota-filter-clear"]').trigger('click')
    expect(wrapper.emitted('apply')).toEqual([[emptyAccountQuotaFilterValues()]])
    wrapper.unmount()
  })
})
