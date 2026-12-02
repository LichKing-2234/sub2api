import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'

import AccountGroupFilterPopover from '../AccountGroupFilterPopover.vue'
import type { AdminGroup } from '@/types'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => (params ? `${key}:${JSON.stringify(params)}` : key) }),
}))

const groups = [
  { id: 7, name: 'codex', account_count: 3 },
  { id: 9, name: 'claude', account_count: 5 },
] as unknown as AdminGroup[]

const mountPopover = (value = '') =>
  mount(AccountGroupFilterPopover, {
    props: { value, groups },
    global: { stubs: { Icon: true } },
    attachTo: document.body,
  })

describe('AccountGroupFilterPopover', () => {
  it('labels an empty filter as all groups', () => {
    const wrapper = mountPopover('')
    expect(wrapper.get('[data-testid="account-group-filter-toggle"]').text()).toContain('admin.accounts.allGroups')
    wrapper.unmount()
  })

  it('keeps the legacy single group label', () => {
    const wrapper = mountPopover('7')
    expect(wrapper.get('[data-testid="account-group-filter-toggle"]').text()).toContain('codex')
    wrapper.unmount()
  })

  it('shows how many groups a multi selection holds', () => {
    const wrapper = mountPopover('7,9')
    expect(wrapper.get('[data-testid="account-group-filter-toggle"]').text())
      .toContain('admin.accounts.groupFilter.selected:{"count":2}')
    wrapper.unmount()
  })

  it('applies the checked groups as one comma separated value', async () => {
    const wrapper = mountPopover('7')
    await wrapper.get('[data-testid="account-group-filter-toggle"]').trigger('click')
    await wrapper.get('[data-testid="account-group-filter-option-9"]').setValue(true)
    await wrapper.get('[data-testid="account-group-filter-apply"]').trigger('click')

    expect(wrapper.emitted('apply')).toEqual([['7,9']])
    expect(wrapper.emitted('change')).toHaveLength(1)
    expect(wrapper.find('[data-testid="account-group-filter-panel"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('drops a group when unchecked', async () => {
    const wrapper = mountPopover('7,9')
    await wrapper.get('[data-testid="account-group-filter-toggle"]').trigger('click')
    await wrapper.get('[data-testid="account-group-filter-option-7"]').setValue(false)
    await wrapper.get('[data-testid="account-group-filter-apply"]').trigger('click')

    expect(wrapper.emitted('apply')).toEqual([['9']])
    wrapper.unmount()
  })

  it('clears the filter to the all-groups value', async () => {
    const wrapper = mountPopover('7,9')
    await wrapper.get('[data-testid="account-group-filter-toggle"]').trigger('click')
    await wrapper.get('[data-testid="account-group-filter-clear"]').trigger('click')

    expect(wrapper.emitted('apply')).toEqual([['']])
    wrapper.unmount()
  })
})