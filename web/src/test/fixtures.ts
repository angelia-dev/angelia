import type { components } from '@/api/schema'

type S = components['schemas']

export const me = (over: Partial<S['Me']> = {}): S['Me'] => ({
  principal_id: 'github:1',
  name: 'octocat',
  scope: 'admin',
  kind: 'session',
  role: 'admin',
  user: { provider: 'github', subject: '1', login: 'octocat', name: 'The Octocat', avatar_url: 'https://avatars.example/1.png' },
  session_id: null,
  ...over,
})

export const watch = (name: string, over: Partial<S['Watch']> = {}, status: Partial<S['WatchStatus']> = {}): S['Watch'] => ({
  name,
  id: `ID-${name}`,
  managed_by: 'api',
  source: 'pypi',
  coordinates: { package: name },
  interval: '1h',
  scheme: 'pep440',
  labels: { team: 'platform' },
  policy: { prerelease: 'none', include: [], exclude: [], constraint: '', bump: [], cooldown: '0s', baseline: true },
  status: {
    baseline_done: true,
    effective_interval: '1h',
    last_checked_at: new Date(Date.now() - 3 * 60_000).toISOString(),
    next_check_at: new Date(Date.now() + 57 * 60_000).toISOString(),
    error_count: 0,
    ...status,
  },
  ...over,
})

export const page = <T>(items: T[], next_cursor: string | null = null) => ({ items, next_cursor })

export const eventRecord = (seq: number, over: { version?: string; time?: string; type?: string; source?: string } = {}): S['EventRecord'] => {
  const version = over.version ?? `1.${seq}.0`
  return {
    seq,
    ref_event_id: null,
    event: {
      specversion: '1.0',
      type: (over.type ?? 'dev.angelia.release.published.v1') as S['v1-2']['type'],
      source: 'angelia://test/watches/ID-requests',
      id: `EVT${String(seq).padStart(23, '0')}`,
      subject: `pypi:requests@${version}`,
      time: over.time ?? new Date(Date.now() - seq * 60_000).toISOString(),
      datacontenttype: 'application/json',
      dataschema: 'https://github.com/angelia-dev/spec/schemas/release/v1.json',
      data: {
        source: over.source ?? 'pypi',
        package: 'requests',
        version,
        normalized_version: version,
        previous_version: null,
        scheme: 'pep440',
        bump: null,
        backport: false,
        prerelease: false,
        yanked: false,
        published_at: null,
        detected_at: new Date().toISOString(),
        cooldown_satisfied_at: null,
        urls: { release: null, changelog: null, artifact: null, repository: null },
        notes: null,
        watch: { id: 'ID-requests', name: 'requests', labels: {} },
        purl: null,
        $defs: { openToken: '', timestamp: '', ulid: '', urlOrNull: null },
      },
    },
  }
}

/** An event of a type this spec version does not define (spec: the event-type set is open). */
export const unknownEventRecord = (seq: number, time = new Date(Date.now() - seq * 60_000).toISOString()): S['EventRecord'] => ({
  seq,
  ref_event_id: null,
  event: {
    specversion: '1.0',
    type: 'dev.angelia.example.future.v1',
    source: 'angelia://test/watches/ID-requests',
    id: `EVT${String(seq).padStart(23, '0')}`,
    subject: 'example:requests#EX-0001',
    time,
    datacontenttype: 'application/json',
    dataschema: 'https://example.com/schemas/future/v1.json',
    data: { ref: 'EX-0001' },
  },
})

export const eventPage = (items: S['EventRecord'][], has_more = false): S['EventPage'] => ({
  items,
  next_after: items.length ? (items[items.length - 1] as S['EventRecord']).seq : 0,
  has_more,
  next_before: null,
})

/**
 * A page of `order=desc`: `items` newest first; `head` is the highest seq scanned (default the
 * first item's), `next_before` the lowest (default the last item's).
 */
export const eventPageDesc = (
  items: S['EventRecord'][],
  has_more = false,
  over: { head?: number; next_before?: number | null } = {},
): S['EventPage'] => ({
  items,
  next_after: over.head ?? items[0]?.seq ?? 0,
  has_more,
  next_before: over.next_before !== undefined ? over.next_before : (items[items.length - 1]?.seq ?? null),
})

export const delivery = (id: string, over: Partial<S['Delivery']> = {}): S['Delivery'] => ({
  id,
  event_id: 'EVT00000000000000000000001',
  subscription_id: 'SUB1',
  subscription_name: 'to-slack',
  sink: 'slack',
  idempotency_key: `key-${id}`,
  status: 'pending',
  attempts: 0,
  next_attempt_at: new Date(Date.now() + 60_000).toISOString(),
  held_until: null,
  last_error: null,
  ...over,
})

export const subscription = (name: string, sink: string, id = 'SUB1'): S['Subscription'] => ({
  name,
  id,
  managed_by: 'file',
  sink,
  filter: { source: [], labels: {}, bump: [], package: '', type: ['release.published'] },
  policy: { prerelease: null, cooldown: '0s' },
  template: '',
  labels: {},
})

export const sink = (name: string, over: Partial<S['Sink']> = {}): S['Sink'] => ({
  name,
  id: `SINK-${name}`,
  managed_by: 'file',
  kind: 'webhook',
  config: { url: 'https://hooks.example/***' },
  labels: {},
  url_redacted: true,
  masked_fields: ['secret_ref'],
  ...over,
})

export const plugin = (kind: string, iface: 'source' | 'sink', config_schema: object | null = null): S['Plugin'] => ({
  kind,
  interface: iface,
  runtime: 'builtin',
  version: null,
  abi: null,
  config_schema: config_schema as S['Plugin']['config_schema'],
  allowed_hosts: [],
})

export const secret = (name: string, over: Partial<S['Secret']> = {}): S['Secret'] => ({
  name,
  hosts: [],
  key_id: '0123456789abcdef',
  created_at: new Date(Date.now() - 86_400_000).toISOString(),
  updated_at: new Date(Date.now() - 3_600_000).toISOString(),
  referenced_by: [],
  ...over,
})
