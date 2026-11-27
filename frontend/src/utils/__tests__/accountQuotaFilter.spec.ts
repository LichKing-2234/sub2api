import { describe, expect, it } from 'vitest'

import type { Account } from '@/types'
import {
  accountMatchesQuotaFilter,
  accountQuotaFilterQueryParams,
  countActiveAccountQuotaFilterRanges,
  emptyAccountQuotaFilterValues,
  parseAccountQuotaFilterBounds,
  validateAccountQuotaFilterValues
} from '../accountQuotaFilter'

const NOW = Date.parse('2026-11-27T00:00:00Z')
const iso = (offsetHours: number) => new Date(NOW + offsetHours * 3_600_000).toISOString()

const account = (extra: Record<string, unknown> | undefined): Account =>
  ({ id: 1, name: 'a', platform: 'openai', type: 'oauth', extra } as unknown as Account)

describe('accountQuotaFilter', () => {
  it('counts unexpired reset credits like the quota cell', () => {
    const acc = account({
      codex_reset_credit_snapshot: {
        available_count: 3,
        credits: [{ expires_at: iso(-1) }, { expires_at: iso(24) }, { expires_at: 'not-a-time' }]
      }
    })
    expect(accountMatchesQuotaFilter(acc, { reset_credits_min: 2, reset_credits_max: 2 }, NOW)).toBe(true)
    expect(accountMatchesQuotaFilter(acc, { reset_credits_min: 3 }, NOW)).toBe(false)
  })

  it('excludes accounts without cached data once a range is set', () => {
    const acc = account(undefined)
    expect(accountMatchesQuotaFilter(acc, {}, NOW)).toBe(true)
    expect(accountMatchesQuotaFilter(acc, { reset_credits_max: 0 }, NOW)).toBe(false)
    expect(accountMatchesQuotaFilter(acc, { quota_7d_remaining_min: 0 }, NOW)).toBe(false)
    expect(accountMatchesQuotaFilter(acc, { reset_7d_days_min: 0 }, NOW)).toBe(false)
  })

  it('treats an expired 7d window as fully remaining with no known next reset', () => {
    const acc = account({ codex_7d_used_percent: 100, codex_7d_reset_at: iso(-2) })
    expect(accountMatchesQuotaFilter(acc, { quota_7d_remaining_min: 100 }, NOW)).toBe(true)
    expect(accountMatchesQuotaFilter(acc, { reset_7d_days_max: 7 }, NOW)).toBe(false)
  })

  it('compares 7d remaining percent and days until reset', () => {
    const acc = account({ codex_7d_used_percent: 85, codex_7d_reset_at: iso(72) })
    expect(accountMatchesQuotaFilter(acc, { quota_7d_remaining_max: 15 }, NOW)).toBe(true)
    expect(accountMatchesQuotaFilter(acc, { quota_7d_remaining_max: 14 }, NOW)).toBe(false)
    expect(accountMatchesQuotaFilter(acc, { reset_7d_days_min: 3, reset_7d_days_max: 3 }, NOW)).toBe(true)
    expect(accountMatchesQuotaFilter(acc, { reset_7d_days_max: 2 }, NOW)).toBe(false)
  })

  it('parses, counts and serializes only the bounds that are set', () => {
    const values = { ...emptyAccountQuotaFilterValues(), reset_credits_min: '1', reset_7d_days_max: ' 3.5 ' }
    expect(parseAccountQuotaFilterBounds(values)).toEqual({ reset_credits_min: 1, reset_7d_days_max: 3.5 })
    expect(countActiveAccountQuotaFilterRanges(values)).toBe(2)
    expect(accountQuotaFilterQueryParams(values)).toEqual({ reset_credits_min: '1', reset_7d_days_max: '3.5' })
  })

  it('validates input the way the backend does', () => {
    const base = emptyAccountQuotaFilterValues()
    expect(validateAccountQuotaFilterValues(base)).toEqual({})
    expect(validateAccountQuotaFilterValues({ ...base, reset_credits_min: '1.5' })).toEqual({ reset_credits: 'integer' })
    expect(validateAccountQuotaFilterValues({ ...base, quota_7d_remaining_max: '120' })).toEqual({ quota_7d_remaining: 'range' })
    expect(validateAccountQuotaFilterValues({ ...base, reset_7d_days_min: '-1' })).toEqual({ reset_7d_days: 'range' })
    expect(validateAccountQuotaFilterValues({ ...base, reset_7d_days_min: '5', reset_7d_days_max: '2' })).toEqual({ reset_7d_days: 'order' })
  })
})
