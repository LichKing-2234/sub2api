import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'

import AccountTableFilters from '../AccountTableFilters.vue'
import { emptyAccountQuotaFilterValues } from '@/utils/accountQuotaFilter'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
}))

const SelectStub = defineComponent({
  name: 'SelectStub',
  props: ['modelValue', 'options'],
  emits: ['update:modelValue', 'change'],
  template: '<div />',
})
const PopoverStub = defineComponent({
  name: 'AccountQuotaFilterPopover',
  props: ['filters'],
  emits: ['apply'],
  template: '<div />',
})
const GroupFilterStub = defineComponent({
  name: 'AccountGroupFilterPopover',
  props: ['value', 'groups'],
  emits: ['apply', 'change'],
  template: '<div />',
})

const baseFilters = () => ({
  platform: '',
  type: '',
  status: '',
  privacy_mode: '',
  group: '',
  ...emptyAccountQuotaFilterValues(),
})

const mountFilters = (filters: Record<string, unknown>) =>
  mount(AccountTableFilters, {
    props: { searchQuery: '', filters },
    global: {
      stubs: {
        Select: SelectStub,
        SearchInput: true,
        AccountQuotaFilterPopover: PopoverStub,
        AccountGroupFilterPopover: GroupFilterStub,
      },
    },
  })

// Select order in the template: platform, type, status, privacy.
const selectAt = (wrapper: ReturnType<typeof mountFilters>, index: number) =>
  wrapper.findAllComponents(SelectStub)[index]

describe('AccountTableFilters quota filter scope', () => {
  it('switches platform and type to OpenAI OAuth when quota bounds are applied', async () => {
    const wrapper = mountFilters(baseFilters())
    wrapper.findComponent(PopoverStub).vm.$emit('apply', { ...emptyAccountQuotaFilterValues(), reset_credits_min: '1' })

    const [[filters]] = wrapper.emitted('update:filters') as [[Record<string, unknown>]]
    expect(filters).toMatchObject({ platform: 'openai', type: 'oauth', reset_credits_min: '1' })
    expect(wrapper.emitted('change')).toHaveLength(1)
  })

  it('leaves platform and type alone when the quota filters are cleared', () => {
    const wrapper = mountFilters({ ...baseFilters(), platform: 'openai', type: 'oauth', reset_credits_min: '1' })
    wrapper.findComponent(PopoverStub).vm.$emit('apply', emptyAccountQuotaFilterValues())

    const [[filters]] = wrapper.emitted('update:filters') as [[Record<string, unknown>]]
    expect(filters).toMatchObject({ platform: 'openai', type: 'oauth', reset_credits_min: '' })
  })

  it('clears quota bounds when the platform or type leaves OpenAI OAuth', () => {
    const active = { ...baseFilters(), platform: 'openai', type: 'oauth', quota_7d_remaining_max: '20' }

    const platformWrapper = mountFilters(active)
    selectAt(platformWrapper, 0).vm.$emit('update:modelValue', 'anthropic')
    const [[afterPlatform]] = platformWrapper.emitted('update:filters') as [[Record<string, unknown>]]
    expect(afterPlatform).toMatchObject({ platform: 'anthropic', quota_7d_remaining_max: '' })

    const typeWrapper = mountFilters(active)
    selectAt(typeWrapper, 1).vm.$emit('update:modelValue', '')
    const [[afterType]] = typeWrapper.emitted('update:filters') as [[Record<string, unknown>]]
    expect(afterType).toMatchObject({ type: '', quota_7d_remaining_max: '' })
  })

  it('keeps quota bounds while platform and type stay OpenAI OAuth', () => {
    const wrapper = mountFilters({ ...baseFilters(), platform: '', type: 'oauth', reset_credits_min: '1' })
    selectAt(wrapper, 0).vm.$emit('update:modelValue', 'openai')

    const [[filters]] = wrapper.emitted('update:filters') as [[Record<string, unknown>]]
    expect(filters).toMatchObject({ platform: 'openai', type: 'oauth', reset_credits_min: '1' })
  })

  it('writes a multi-group selection into the single group query parameter', async () => {
    const wrapper = mountFilters(baseFilters())
    wrapper.findComponent(GroupFilterStub).vm.$emit('apply', '7,9')
    wrapper.findComponent(GroupFilterStub).vm.$emit('change')

    const [[filters]] = wrapper.emitted('update:filters') as [[Record<string, unknown>]]
    expect(filters).toMatchObject({ group: '7,9' })
    expect(wrapper.emitted('change')).toHaveLength(1)
  })
})
