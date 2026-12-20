import { useQuery } from '@tanstack/react-query'
import { api } from './client'
import { unwrap } from './problem'
import type { ServerVersion } from './types'

export type { ServerVersion }

export const fetchVersion = (): Promise<ServerVersion> => unwrap(api.GET('/v1/version'))

/** The instance's build, fetched once per page load: it only changes with a restart. */
export function useServerVersion() {
  return useQuery({ queryKey: ['version'], queryFn: fetchVersion, retry: false, staleTime: Infinity, gcTime: Infinity })
}

/** "0.3.0", "dev · 4f2a9c1": the release, or a dev build with its short commit. */
export function versionLabel(v: ServerVersion): string {
  const label = v.version === 'dev' ? 'dev' : `v${v.version}`
  return v.commit && v.version === 'dev' ? `${label} · ${v.commit.slice(0, 7)}` : label
}
