import { QueryClient } from '@tanstack/react-query'
import { ApiError } from './problem'

/** TanStack Query's default of 3 retries, but none on 401 and 429: a retry only adds a failed authentication. */
export function shouldRetry(failureCount: number, err: unknown): boolean {
  if (err instanceof ApiError && (err.status === 401 || err.status === 429)) return false
  return failureCount < 3
}

export const createQueryClient = () => new QueryClient({ defaultOptions: { queries: { retry: shouldRetry } } })
