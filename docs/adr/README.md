# Architecture decision records

Each ADR records one architectural decision: its context, the decision, its consequences and the
alternatives considered. All ADRs use the same [template](0000-template.md).

| ADR | Title | Status | Story |
|---|---|---|---|
| [0001](0001-go-as-implementation-language.md) | Go is the implementation language (provisional until Phase 0 benchmarks) | Accepted | #43 |
| [0002](0002-one-binary-several-roles.md) | One binary, several roles | Accepted | #43 |
| [0003](0003-sqlite-default-postgres-ha-no-external-queue.md) | SQLite by default, Postgres for HA, no external queue | Accepted | #43 |
| [0004](0004-cloudevents-purl-event-contract.md) | CloudEvents 1.0 and purl as the event contract; event is not delivery; transactional outbox | Accepted | #43 |
| [0005](0005-standard-webhooks-signing.md) | Sign webhook deliveries with Standard Webhooks | Accepted | #43 |
| [0006](0006-source-target-and-fetchstate.md) | Source Target, FetchState and error contract | Accepted | #50 |
| [0007](0007-version-schemes-in-house-with-lexical-fallback.md) | Version schemes are in-house, with a lexical fallback | Accepted | #54 |
| [0008](0008-store-history-rows-and-event-cursor.md) | Store history rows have no foreign key to config; the event cursor is a commit-order sequence | Accepted | #46 |
| [0009](0009-scheduler-target-leases-and-backoff.md) | The scheduler leases targets through the generic lease table and backs off exponentially | Accepted | #47 |
| [0010](0010-diff-engine-known-set-and-baseline.md) | The known set never shrinks and is scheme-neutral; baseline is per watch; changes are classified per scheme | Accepted | #56 |
| [0011](0011-wasm-plugin-host-prototype.md) | WASM source plugins on Extism, with HTTP through a netguard host function (prototype) | Proposed | #59 |
| [0012](0012-policy-evaluation-order-and-cooldown.md) | Policy runs in a fixed order after the diff; cooldown holds versions in a table and re-checks them on every check | Accepted | #57 |
| [0013](0013-go-plugin-subprocess-prototype.md) | Keep WASM for third-party plugins; go-plugin measured as a subprocess alternative (prototype) | Accepted | #60 |
| [0014](0014-subscription-policy-overrides.md) | Subscriptions narrow the watch policy with `bump`, `prerelease` and `cooldown`; a per-subscription cooldown is a held delivery | Accepted | #69 |
| [0015](0015-release-event-outbox-in-house.md) | Release events are built in-house as plain structs; the outbox is the delivery rows; events are immutable in the schema | Accepted | #106 |
| [0016](0016-message-templates-text-template-bounded.md) | Message templates are Go `text/template` over the event JSON, with curated functions, a deadline and a size cap, checked against sample events | Accepted | #114 |
| [0017](0017-dispatcher-delivery-leases-and-retries.md) | The dispatcher leases deliveries through the lease table, retries with full-jitter backoff, and passes sinks one request struct | Accepted | #107 |
| [0018](0018-yank-events-reference-the-original.md) | A yank of an emitted version is a `release.yanked` event that repeats the stored payload and references the original event in the store | Accepted | #112 |
| [0019](0019-prometheus-metrics-on-the-listen-address.md) | Prometheus metrics are served on the listen address, from a private registry, with closed label sets | Accepted | #117 |
| [0020](0020-opentelemetry-traces-link-checks-to-deliveries.md) | Traces are OpenTelemetry over OTLP/HTTP, enabled only by `OTEL_*` variables; a check is one trace and each delivery attempt a linked trace, joined through `delivery.traceparent` | Accepted | #118 |
| [0021](0021-source-canonical-target.md) | Sources canonicalise targets through an optional `Canonicalizer` interface (amends ADR 0006) | Accepted | #134 |
| [0022](0022-rest-api-in-house-spec-driven-validation.md) | The REST API validates and routes from the embedded OpenAPI document with an in-house JSON Schema subset; oapi-codegen generates types and the strict interface only, with a pinned template override | Accepted | #71 |
| [0023](0023-webhook-sink-standard-webhooks.md) | The webhook sink posts structured CloudEvents signed with Standard Webhooks v1, takes its secrets from the core, and dials only through netguard | Accepted | #108 |
| [0024](0024-secrets-encrypted-at-rest.md) | Secret values are named, write-only rows sealed with AES-256-GCM under a key from a file; configuration references them by name | Accepted | #75 |
| [0025](0025-plugin-folder-and-grants-file.md) | Each installed plugin has a folder in `plugins_dir`; the operator's grants live in its `grants.yaml` | Accepted | #184 |
| [0026](0026-shoutrrr-sink-whole-url-secret.md) | The shoutrrr sink takes its whole service URL as a secret; the core checks the HTTP destinations derived from it, and every request goes through netguard | Accepted | #120 |
| [0027](0027-configurable-per-host-rate-limits.md) | Operators can set per-host rate limits in the instance configuration (`http.host_limits`); built-in budgets and server signals still win | Accepted | #217 |
| [0028](0028-postgres-event-cursor-and-write-concurrency.md) | On Postgres, event inserts take a transaction advisory lock so `event.seq` is in commit order; config, API and secret transactions share a second lock; the engine is `pgx` through `database/sql` | Accepted for D14–D22 (maintainer 2026-11-10); agent-decided items reviewed in the PR | #85 |
| [0029](0029-mcp-server-go-sdk-rest-client.md) | The MCP server uses the official Go SDK, lives in `internal/mcp`, and every tool is a REST call made with the caller's token | Accepted for D8–D13 (maintainer 2026-11-10) and MIT-0 for `segmentio/asm` (maintainer 2026-11-13) | #81 |
| [0030](0030-api-tokens.md) | API tokens are `ang_` bearer tokens stored as SHA-256 hashes in an `api_token` table on both engines; the first admin token comes from a bootstrap file or `angelia token create --local` | Accepted | #72 |
| [0031](0031-postgres-concurrent-leasing-skip-locked.md) | On Postgres, lease transactions lock their rows with `FOR UPDATE SKIP LOCKED` instead of an advisory lock; lease times stay host times, checked against the database clock at start | Accepted for D21–D22 (maintainer 2026-11-10); implementation reviewed in the PR | #86 |
| [0032](0032-example-agent-repository.md) | The example agent lives in its own repository, is written in Go, and lets the model only propose file edits | Accepted for D1–D6 (maintainer 2026-11-16) | #82 |
| [0033](0033-admin-web-ui.md) | The admin web UI is a React SPA in `web/`, embedded in the binary; users sign in with GitHub, and their role from `ui.access` is one of the three API scopes | Accepted | #99 |
| [0034](0034-generic-oidc-sign-in.md) | The admin UI signs in with any OpenID Connect provider through `go-oidc`, with PKCE, state and nonce; access entries match a subject or a verified email pinned to its subject | Accepted | #268 |
| [0035](0035-adopt-watch-file-resources.md) | Watch-file resources move to the API in place with `POST /v1/adoptions`; the startup apply skips adopted names with a warning instead of failing | Accepted | #287 |
| [0036](0036-release-notes-on-source-version.md) | `source.Version` carries release notes (`Notes`), filled from the GitHub and GitLab release body, cleaned and capped by `source.NewNotes` (amends ADR 0006) | Accepted | #83 |
| [0037](0037-oci-source-registry-selection-and-token-auth.md) | `oci` source: the image names its registry, the anonymous token flow lives for one list call, tags are all versions except referrers tags | Accepted | #94 |
| [0038](0038-generic-http-sources.md) | `http-json` and `http-regex` take their URL from the watch: https only (or `http.allow_http_hosts`), no userinfo, at most 5 redirects and none downgrading, 2 MiB bodies, an in-house RFC 9535 JSONPath subset; creating or retargeting such a watch through the API needs the `admin` scope | Accepted | #97 |
| [0039](0039-non-http-sinks-dial-through-netguard.md) | Non-HTTP sinks open TCP connections only through `netguard.Client.DialContext` (SSRF guard at dial time, per-host limiter, no proxy); TLS 1.2+ with the instance roots, cleartext only for `http.allow_http_hosts`; `secrets.Destination` learns `mqtt`/`mqtts` | Accepted | #93 |
| [0040](0040-ssrf-guard-hostname-allowlist-and-redirects.md) | The SSRF guard accepts loopback, private and CGNAT addresses for host names in `http.allow_private_hosts`, never link-local or metadata; at most 5 requests per redirect chain, and redirects never go from https to http | Accepted for D105–D109 (maintainer 2026-11-25); implementation reviewed in the PR | #76 |
| [0041](0041-manifest-import.md) | `angelia import` prints a watch file from dependency manifests, offline; names, owner labels and the `requirements.txt` grammar are conventions, not contract changes | Accepted | #98 |
| [0042](0042-exec-sink.md) | The exec sink runs only commands the operator defined in `angelia.yaml` (`exec.commands`), with the event on stdin, a clean environment, a timeout and a killed process group; Linux and macOS only | Accepted | #92 |
| [0043](0043-go-proxy-source.md) | The go-proxy source reads the GOPROXY protocol with `golang.org/x/mod`: case-sensitive module coordinate, dated new versions, private proxies through `registryauth` | Accepted | #95 |
| [0044](0044-maven-source.md) | The maven source reads `maven-metadata.xml` conditionally with `encoding/xml`, keys watches by `package: groupId:artifactId`, dates new versions from a `HEAD` of their POM, and sends `auth` or `token_env` through `registryauth` | Accepted | #96 |
| [0045](0045-release-notes-for-pypi-and-npm-from-the-declared-github-repository.md) | PyPI and npm events get `urls.repository`, a declared changelog and, from the GitHub release of the declared repository, notes: one request per check with new versions, exact tag match, public repositories only when a token is set, off for GitHub Enterprise | Proposed | #84 |
| [0046](0046-github-release-change-detection.md) | The `github-release` source probes the tags listing conditionally and reads the releases listing only when a tag changed, a new tag has no release yet, or 6 hours have passed | Accepted | #228 |
| [0047](0047-trusted-proxies-and-failed-auth-throttling.md) | Failed authentications are throttled per client address with `429`, valid credentials never are; `X-Forwarded-For` is read only from `http.trusted_proxies` | Accepted (maintainer 2026-12-31); implementation reviewed in the PR | #326 |
| [0048](0048-partial-lists-remove-nothing.md) | A source says when its list is partial (`source.Result.Partial`), and a partial list removes no version | Accepted (maintainer 2027-01-01) | #340 |

## Process

- Copy `0000-template.md` to `NNNN-short-title.md` with the next free number, and add a row here.
- A new ADR starts as **Proposed**. The maintainer sets it to **Accepted** when merging the review.
- An accepted ADR is not rewritten. To change a decision, write a new ADR that supersedes it and
  set the old one to **Superseded by ADR NNNN**, linking the new ADR.
- **Deprecated** means the decision no longer applies and nothing replaces it; the ADR is kept for history.
- Phase 0 spikes end with an ADR that records the measurements and the go/no-go.
