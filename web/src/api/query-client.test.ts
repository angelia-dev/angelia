import { describe, expect, it } from 'vitest'
import { ApiError } from './problem'
import { createQueryClient, shouldRetry } from './query-client'

describe('query client', () => {
  it('does not retry a 401 or a 429', () => {
    expect(shouldRetry(0, new ApiError(401))).toBe(false)
    expect(shouldRetry(0, new ApiError(429))).toBe(false)
  })

  it('retries other failures three times', () => {
    for (const err of [new ApiError(503), new TypeError('network')]) {
      expect([0, 1, 2, 3].map((n) => shouldRetry(n, err))).toEqual([true, true, true, false])
    }
    expect(createQueryClient().getDefaultOptions().queries?.retry).toBe(shouldRetry)
  })
})
