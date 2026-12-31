# Metrics

`angelia serve` exposes Prometheus metrics at `GET /metrics` on the `listen` address, next to `/healthz` and `/readyz`, or on [its own address](#separate-listen-address) when `metrics.listen` is set ([ADR 0019](../adr/0019-prometheus-metrics-on-the-listen-address.md)). `--metrics=false` turns the endpoint off.

```yaml
scrape_configs:
  - job_name: angelia
    static_configs:
      - targets: ["angelia:8080"]
```

The endpoint has no authentication, like the probes. It carries no secrets, package names, watch names or URLs (see [Cardinality](#cardinality)), but it does reveal host names of upstream registries and queue sizes: do not publish it to the internet. Set `metrics.listen`, or restrict it with a network policy or a reverse proxy, as you would the probes.

## Separate listen address

When the `listen` address is public, move the metrics to an address only Prometheus can reach ([configuration](../configuration.md), env `ANGELIA_METRICS_LISTEN`):

```yaml
listen: ":8080"
metrics:
  listen: "127.0.0.1:9090"   # in a container: ":9090", and do not publish the port
```

- `/metrics` is then served only there, and the `listen` address answers `404` for it. That server serves nothing else: `/healthz` and `/readyz` stay on `listen`.
- It works with every `--roles` selection. If the address cannot be bound, `serve` fails at start.
- It has no authentication either, and no TLS: bind it to an internal interface or protect it with a network policy.
- `--metrics=false` turns metrics off; nothing listens on `metrics.listen` then.

Point the scrape target at the metrics port (`angelia:9090` in the example above with `":9090"`).

## Grafana

A Grafana dashboard is in [`deploy/grafana/angelia.json`](../../deploy/grafana/angelia.json) (import it, then pick your Prometheus data source).

## Conventions

- Every Angelia metric starts with `angelia_`. Names are `snake_case`, durations are in seconds (`_seconds`), counters end in `_total`, and each metric has one unit (checked with `promlint` in the tests).
- Go runtime (`go_*`) and process (`process_*`) metrics are exported too.

## Metrics

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `angelia_build_info` | gauge | `version` | Always 1. |
| `angelia_scheduler_due_targets` | gauge | none | Targets due for a check and not leased, counted by the scheduler at most once per poll interval (1 s). A backlog that keeps growing means the scheduler cannot keep up. |
| `angelia_api_event_streams` | gauge | none | Open event streams (`GET /v1/events/stream`) of this process. The api role refuses a stream above its limit (1,000) with `503 unavailable` and `Retry-After`; a value near the limit means agents hold many streams open. Per process: sum it across api instances. |
| `angelia_api_auth_failures_total` | counter | `reason` | API requests whose authentication this process refused ([ADR 0030](../adr/0030-api-tokens.md) T10, T11): with `401`, or with `429` once the client is throttled (next row). `reason` is `missing` (no `Authorization` header), `malformed` (not one `Bearer` token, or a token that fails the `ang_` format or its checksum), `unknown` (no token has this id, or the secret does not match), `revoked` or `expired` (the secret matched, but the token is revoked or past its `expires_at`: something still uses an old token). Each request counts once; an open event stream that its re-check closes does not count. Every reason starts at 0. A steady rate of `unknown` means someone is guessing; the access log record of each such request carries `auth_failure`, and the token id for `revoked` and `expired`. |
| `angelia_auth_throttled_total` | counter | `surface` | Failed authentications that this process answered with `429` because their client had already failed 20 times within a minute ([ADR 0047](../adr/0047-trusted-proxies-and-failed-auth-throttling.md), [Failed authentications](../configuration.md#failed-authentications-and-trusted-proxies)). `surface` is `api` (`/v1`), `mcp` (`/mcp`) or `ui_sign_in` (the admin UI's sign-in callback). Every surface starts at 0. Requests with valid credentials are never throttled. There is no label for the client's address; the first throttled request of each client's window writes an `api audit` record with `action=auth.throttled`. Behind a proxy that is not in `http.trusted_proxies`, all clients count as one. |
| `angelia_ui_logins_total` | counter | `provider`, `result` | Admin UI sign-ins handled by this process ([Admin UI sign-in](../configuration.md#admin-ui-sign-in), ADR 0033). `provider` is `github` or the `name` of a `ui.oidc` provider (anything else counts as `other`). `result` is `success` (a session was created), `not_authorised` (the provider identified the user, but no `ui.access` entry gives a role), `identity_mismatch` (a `github_user` entry matched the login, or an `email` entry the verified address, but it is pinned to another account id: a renamed or re-registered login, or an address moved to another account), `invalid_state` (the sign-in cookie or the callback's `state` is missing, expired or does not match), `cancelled` (the user declined at the provider), `provider_error` (the provider returned an error or could not be reached, or the code exchange, the user lookup or the ID token check failed: wrong nonce, audience, issuer, signature or expiry) or `error` (the store failed). Every pair starts at 0. A rise of `identity_mismatch` or `invalid_state` deserves a look at the logs, which name the login and account id. |
| `angelia_check_lag_seconds` | histogram | none | How late each check started: lease time minus the time the target was due. This is the due-to-check delay of Phase 0 benchmark 1, whose target is P95 below 2 minutes; buckets at 0.5 s to 1 h, with 60, 90, 120, 180, 240 and 300 s around the target. |
| `angelia_source_fetches_total` | counter | `source`, `result` | Source fetches. `source` is the source kind (`pypi`, `npm`, `github-release`, ...), never the name of a [named instance](../private-registries.md#several-registries-of-one-kind): instances of one kind share a series, which keeps the cardinality bounded. `result` is `ok` (new data), `not_modified` (the server answered 304; for `github-release`, the tags probe answered 304 and the releases listing was not needed, or answered 304 too, [ADR 0046](../adr/0046-github-release-change-detection.md)), `rate_limited` (429, or a rate limit with a reset time), `canceled` (shutdown, not a failure of the source) or `error`. |
| `angelia_notes_enrichments_total` | counter | `source`, `result` | Release notes enrichments of new PyPI and npm versions from the GitHub repository the package declares ([ADR 0045](../adr/0045-release-notes-for-pypi-and-npm-from-the-declared-github-repository.md)): one per check that found new versions, not per version. `source` is `pypi` or `npm`. `result` is `matched` (at least one new version matched a release tag), `no_match` (the releases request worked, no tag matched), `no_repository` (the package declares no repository, or GitHub does not know it: a `404`), `not_github` (the declared repository is not on github.com), `private` (a token is configured and the repository is private, so it was not read), `rate_limited` (the `api.github.com` rate limit would have delayed the check past the step's 15 s deadline, or GitHub answered `429`, or `403` with a retry time) or `error` (any other failure). Every pair starts at 0. A first check, a `304`, a check without new versions and a process without the scheduler role count nothing. `matched / (matched + no_match)` is the hit rate of the matching rules. |
| `angelia_netguard_rate_limit_wait_seconds` | histogram | `host` | Time an outgoing attempt waited for the per-host rate limit before it was sent; observed for every attempt (each retry and each redirect hop counts, not each request), zero when it did not wait. `host` is a host of the rate-limit table (the built-in hosts `api.github.com`, `crates.io` and `gitlab.com`, plus the hosts of [`http.host_limits.hosts`](../configuration.md#per-host-rate-limits)), lower case; every other host, including webhook and sink hosts, is `other`. The same rule applies to every `angelia_netguard_*` metric. |
| `angelia_netguard_host_limit_rate` | gauge | `host`, `bucket`, `origin` | Effective rate limit of a host in requests per second, set once at start by every process that sends requests (scheduler, dispatcher). `bucket` is `authenticated` or `anonymous`; `origin` is `builtin` (the built-in limit applies unchanged), `config` (from `http.host_limits.hosts`, also when part of the entry was capped at a built-in budget) or `default` (from `http.host_limits.default`). `host` is a host of the rate-limit table, or `other` for the fallback that applies to every unlisted host. Limits apply per process: see [Per-host rate limits](../configuration.md#per-host-rate-limits). |
| `angelia_netguard_host_limit_burst` | gauge | `host`, `bucket`, `origin` | Effective burst (bucket size) of a host, with the same labels. |
| `angelia_host_demand_rps` | gauge | `host` | Estimated request demand per host in requests per second: the sum over the stored targets of the host of 1 request ÷ the target's check interval (a target without an interval counts with the scheduler default, 1 hour). It is a floor: a check that finds news, or pages through a long listing, sends more than one request. `host` is a host of the rate-limit table, or `other`, which sums every unlisted host (each of them is judged against its own bucket for the warning). Hosts without targets have no series, and so do targets of a source whose host is unknown, such as a plugin. Refreshed by the scheduler at start and every minute. Comparing it with `angelia_netguard_host_limit_rate` is sound only for a listed host whose sources all use one bucket (all with a credential, or all without); for `host="other"` (a sum over unlisted hosts, whose limit applies to each host on its own) and for a host with both kinds of source, rely on the warning log instead. The scheduler logs a warning when a host is above 80% of its limit: see [Per-host rate limits](../configuration.md#per-host-rate-limits). |
| `angelia_netguard_server_pauses_total` | counter | `host`, `reason` | Pauses of a host's bucket set by the server: `reason` is `retry_after` (a `Retry-After` header) or `ratelimit_reset` (an `X-RateLimit-*` or `RateLimit-*` pair with `Remaining` at 0). |
| `angelia_netguard_responses_total` | counter | `host`, `class` | Outgoing attempts by outcome, each retry and redirect hop counted: `class` is `2xx`, `304`, `3xx`, `403`, `4xx` (every other 4xx), `429`, `5xx`, or `error` when the attempt got no response (a transport error or a timeout). |
| `angelia_netguard_deadline_refusals_total` | counter | `host` | Requests refused at once because the host's next rate-limit slot came after the caller's deadline (a check has 3 minutes). It is the direct sign that a host's limit is too low for the demand. |
| `angelia_delivery_attempts_total` | counter | `outcome` | Delivery attempts by outcome: `delivered`, `retry` (failed, due again later) or `dead` (gave up, including a delivery whose earlier attempt never finished and that is given up on without being sent again). Counted by the dispatcher process that made the attempt. |
| `angelia_pruned_rows_total` | counter | `kind` | Rows deleted by the retention job, which runs in the `scheduler` role about a minute after the start and then every hour ([Retention](../configuration.md#retention)). `kind` is `events`, `deliveries` (delivered and dead deliveries, pruned with their event) or `ui_sessions` (admin UI sessions that ended more than 7 days ago). Every kind starts at 0. Per process: with several scheduler replicas, sum it across them. |
| `angelia_deliveries` | gauge | `status` | Delivery rows in the store: `pending`, `in_flight`, `delivered`, `dead`. Read from the store at scrape time (cached for 10 s), so it is the same on every process that shares the database. Delivered and dead rows disappear with their event when history is pruned. |
| `angelia_dlq_size` | gauge | none | The dead-letter size: deliveries that gave up and are still in the store. Same value as `angelia_deliveries{status="dead"}`. |

`angelia_deliveries` and `angelia_dlq_size` appear in a process that has a store; `angelia_host_demand_rps` in a process that runs the scheduler; `angelia_api_event_streams`, `angelia_api_auth_failures_total`, `angelia_auth_throttled_total` and `angelia_ui_logins_total` in every process (0 without the api role); the others in every process that runs the matching role.

## Useful queries

ETag hit rate, per source (share of fetches answered with 304):

```promql
sum by (source) (rate(angelia_source_fetches_total{result="not_modified"}[1h]))
/
sum by (source) (rate(angelia_source_fetches_total{result=~"ok|not_modified"}[1h]))
```

P95 check lag over 5 minutes:

```promql
histogram_quantile(0.95, sum by (le) (rate(angelia_check_lag_seconds_bucket[5m])))
```

Share of requests that waited for a rate limit, per host:

```promql
1 - (
  sum by (host) (rate(angelia_netguard_rate_limit_wait_seconds_bucket{le="0.001"}[5m]))
  / sum by (host) (rate(angelia_netguard_rate_limit_wait_seconds_count[5m]))
)
```

`angelia_deliveries` and `angelia_dlq_size` come from the shared database, so every process reports the same value: aggregate with `max`, never `sum`. If the database cannot be counted, they are missing from the scrape (a warning is logged) and the failure is remembered for 10 s.

403 and 429 from GitHub, the two answers to a used-up rate limit (Phase 0 benchmark 3 counts both; a 403
was part of `4xx` before it got its own class):

```promql
sum by (class) (increase(angelia_netguard_responses_total{host="api.github.com",class=~"403|429"}[24h]))
```

Requests refused because a host's limit is too low for the demand, and the 429 rate, per host:

```promql
sum by (host) (rate(angelia_netguard_deadline_refusals_total[15m]))
sum by (host) (rate(angelia_netguard_responses_total{class="429"}[15m]))
```

Alert ideas: `max(angelia_dlq_size) > 0` for 15 minutes, `histogram_quantile(0.95, ...) > 120`, `angelia_scheduler_due_targets` rising for 30 minutes.

## Cardinality

The label sets are closed: `source` is a registered source kind, `result`, `outcome`, `status`, `bucket`, `origin`, `reason`, `surface`, `class` and `kind` are fixed lists, `host` comes from the rate-limit table plus `other`, so sink and webhook hosts (which can contain secrets) never appear unless the operator lists one in `http.host_limits.hosts`: a listed host is a label value by the operator's choice (ADR 0027 §8). No label carries a package, repository, watch, target, subscription or sink name, and there is no setting to add one: per-package series would grow with the watch list (tens of thousands of series for 10,000 watches). Use the API or the logs to look at one package.

A source kind that has never fetched has no series yet; use `absent()` or `or vector(0)` in alerts accordingly.
