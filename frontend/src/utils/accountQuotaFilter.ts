import type { Account } from '@/types'

/**
 * Account list filters over the OpenAI Codex quota state cached in
 * account.extra. Mirrors backend service.AccountListQuotaFilter: every bound
 * is optional and inclusive, and an account without the cached value never
 * matches an active bound.
 */
export const ACCOUNT_QUOTA_FILTER_RANGES = [
  { id: 'reset_credits', min: 'reset_credits_min', max: 'reset_credits_max', integer: true, upper: Infinity },
  { id: 'quota_7d_remaining', min: 'quota_7d_remaining_min', max: 'quota_7d_remaining_max', integer: false, upper: 100 },
  { id: 'reset_7d_days', min: 'reset_7d_days_min', max: 'reset_7d_days_max', integer: false, upper: Infinity }
] as const

export type AccountQuotaFilterRange = (typeof ACCOUNT_QUOTA_FILTER_RANGES)[number]
export type AccountQuotaFilterRangeId = AccountQuotaFilterRange['id']
export type AccountQuotaFilterKey = AccountQuotaFilterRange['min'] | AccountQuotaFilterRange['max']

export const ACCOUNT_QUOTA_FILTER_KEYS: AccountQuotaFilterKey[] = ACCOUNT_QUOTA_FILTER_RANGES.flatMap(
  (range) => [range.min, range.max]
)

/** Raw input values, as held in the account list query params. */
export type AccountQuotaFilterValues = Record<AccountQuotaFilterKey, string>
/** Parsed bounds; unset keys are omitted. */
export type AccountQuotaFilterBounds = Partial<Record<AccountQuotaFilterKey, number>>

export const emptyAccountQuotaFilterValues = (): AccountQuotaFilterValues =>
  Object.fromEntries(ACCOUNT_QUOTA_FILTER_KEYS.map((key) => [key, ''])) as AccountQuotaFilterValues

export const pickAccountQuotaFilterValues = (source: Record<string, unknown>): AccountQuotaFilterValues => {
  const values = emptyAccountQuotaFilterValues()
  for (const key of ACCOUNT_QUOTA_FILTER_KEYS) {
    const raw = source[key]
    if (typeof raw === 'number' && Number.isFinite(raw)) values[key] = String(raw)
    else if (typeof raw === 'string') values[key] = raw.trim()
  }
  return values
}

const parseBound = (raw: string): number | undefined => {
  if (raw.trim() === '') return undefined
  const value = Number(raw)
  return Number.isFinite(value) ? value : undefined
}

/** Parses the bounds that are set and numeric. Use validate for user input. */
export const parseAccountQuotaFilterBounds = (source: Record<string, unknown>): AccountQuotaFilterBounds => {
  const values = pickAccountQuotaFilterValues(source)
  const bounds: AccountQuotaFilterBounds = {}
  for (const key of ACCOUNT_QUOTA_FILTER_KEYS) {
    const value = parseBound(values[key])
    if (value !== undefined) bounds[key] = value
  }
  return bounds
}

export type AccountQuotaFilterError = 'number' | 'integer' | 'range' | 'order'

/** Returns the first problem per range, matching backend validation. */
export const validateAccountQuotaFilterValues = (
  values: AccountQuotaFilterValues
): Partial<Record<AccountQuotaFilterRangeId, AccountQuotaFilterError>> => {
  const errors: Partial<Record<AccountQuotaFilterRangeId, AccountQuotaFilterError>> = {}
  for (const range of ACCOUNT_QUOTA_FILTER_RANGES) {
    const bounds: (number | undefined)[] = []
    for (const key of [range.min, range.max]) {
      const raw = values[key].trim()
      if (raw === '') {
        bounds.push(undefined)
        continue
      }
      const value = Number(raw)
      if (!Number.isFinite(value)) errors[range.id] ??= 'number'
      else if (range.integer && !Number.isInteger(value)) errors[range.id] ??= 'integer'
      else if (value < 0 || value > range.upper) errors[range.id] ??= 'range'
      bounds.push(value)
    }
    const [min, max] = bounds
    if (!errors[range.id] && min !== undefined && max !== undefined && min > max) errors[range.id] = 'order'
  }
  return errors
}

export const countActiveAccountQuotaFilterRanges = (source: Record<string, unknown>): number => {
  const bounds = parseAccountQuotaFilterBounds(source)
  return ACCOUNT_QUOTA_FILTER_RANGES.filter((range) => bounds[range.min] !== undefined || bounds[range.max] !== undefined).length
}

// RFC 3339 with an explicit offset, the only form the backend casts.
const TIMESTAMP_PATTERN =
  /^\d{4}-(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])[T ]([01]\d|2[0-3]):[0-5]\d:[0-5]\d(\.\d+)?(Z|[+-]([01]\d|2[0-3]):?[0-5]\d)$/

const parseTimestamp = (value: unknown): number | null => {
  if (typeof value !== 'string') return null
  const trimmed = value.trim()
  if (!TIMESTAMP_PATTERN.test(trimmed)) return null
  const time = new Date(trimmed).getTime()
  return Number.isNaN(time) ? null : time
}

const readNumber = (value: unknown): number | null => {
  if (typeof value === 'number') return Number.isFinite(value) ? value : null
  if (typeof value === 'string' && /^-?\d+(\.\d+)?$/.test(value.trim())) return Number(value.trim())
  return null
}

/** Unexpired reset credits, the count shown next to the "次数" button. */
export const accountResetCreditCount = (account: Account, now: number): number | null => {
  const snapshot = account.extra?.codex_reset_credit_snapshot as Record<string, unknown> | undefined
  if (!snapshot || typeof snapshot !== 'object') return null
  const count = snapshot.available_count
  if (typeof count !== 'number' || !Number.isFinite(count)) return null
  const credits = Array.isArray(snapshot.credits) ? snapshot.credits : []
  const listed = credits.filter((credit) => {
    if (!credit || typeof credit !== 'object') return false
    const expiresAt = (credit as { expires_at?: unknown }).expires_at
    if (typeof expiresAt !== 'string' || expiresAt.trim() === '') return false
    const time = parseTimestamp(expiresAt)
    return time === null || time > now
  }).length
  return Math.min(Math.max(count, 0), listed)
}

/** Remaining 7d percentage; an expired window counts as 100. */
export const accountCodex7dRemainingPercent = (account: Account, now: number): number | null => {
  const used = readNumber(account.extra?.codex_7d_used_percent)
  if (used === null) return null
  const resetAt = parseTimestamp(account.extra?.codex_7d_reset_at)
  if (resetAt !== null && resetAt <= now) return 100
  return Math.min(Math.max(100 - used, 0), 100)
}

/** Days until the 7d window resets; null when unknown or already passed. */
export const accountCodex7dResetInDays = (account: Account, now: number): number | null => {
  const resetAt = parseTimestamp(account.extra?.codex_7d_reset_at)
  if (resetAt === null || resetAt <= now) return null
  return (resetAt - now) / 86_400_000
}

const RANGE_VALUE_READERS: Record<AccountQuotaFilterRangeId, (account: Account, now: number) => number | null> = {
  reset_credits: accountResetCreditCount,
  quota_7d_remaining: accountCodex7dRemainingPercent,
  reset_7d_days: accountCodex7dResetInDays
}

export const accountMatchesQuotaFilter = (
  account: Account,
  bounds: AccountQuotaFilterBounds,
  now: number = Date.now()
): boolean => {
  for (const range of ACCOUNT_QUOTA_FILTER_RANGES) {
    const min = bounds[range.min]
    const max = bounds[range.max]
    if (min === undefined && max === undefined) continue
    const value = RANGE_VALUE_READERS[range.id](account, now)
    if (value === null) return false
    if (min !== undefined && value < min) return false
    if (max !== undefined && value > max) return false
  }
  return true
}

/** Non-empty raw values, for query strings that should omit unset bounds. */
export const accountQuotaFilterQueryParams = (source: Record<string, unknown>): Partial<AccountQuotaFilterValues> => {
  const values = pickAccountQuotaFilterValues(source)
  const params: Partial<AccountQuotaFilterValues> = {}
  for (const key of ACCOUNT_QUOTA_FILTER_KEYS) {
    if (values[key] !== '') params[key] = values[key]
  }
  return params
}
