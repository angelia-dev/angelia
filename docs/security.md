# Threat model

> **Status: Accepted by the maintainer on 2026-12-20 ([#116](https://github.com/angelia-dev/angelia/issues/116)).**
> Written by an agent from the ADRs, the docs and the code on `main` (commit `d8edd09`, 2026-12-20; the main claims
> were checked again against v0.3.0), updated for backup/restore, history retention, `GET /v1/version` and
> owner labels (#312–#316). Every
> mitigation below links the ADR, doc or code that implements it; where none was found, the row says so and
> points to an open issue or to a [proposed follow-up](#6-proposed-follow-ups). The maintainer owns the result.

This is a STRIDE threat model of Angelia as built today: the single binary (`angelia serve` with the
`api`, `scheduler`, `worker` and `dispatcher` roles; the housekeeping (retention) job runs in the `scheduler`
role), its store, its sources and sinks, the REST API, SSE,
MCP and the admin UI. It complements [architecture.md §8](architecture.md#8-security), which lists the
security properties, and the per-feature threat tables of [ADR 0024 §8](adr/0024-secrets-encrypted-at-rest.md#8-threat-model),
[ADR 0040](adr/0040-ssrf-guard-hostname-allowlist-and-redirects.md#threat-cases-and-the-tests-that-cover-them)
and [ADR 0042](adr/0042-exec-sink.md#threat-cases), which this document does not repeat in full.

## 1. Scope and assumptions

- **Self-hosted, one operator.** One person or team installs Angelia, owns the host (or the container
  platform), `angelia.yaml`, the watch file, the secrets key file and the database. Angelia has no tenants:
  every principal acts on the same configuration.
- **The operator is trusted.** Whoever can edit `angelia.yaml` and restart the process can widen what
  Angelia may do (`http.allow_networks`, `http.allow_private_hosts`, `exec.commands`, `ui.access`). Those
  settings exist only in the instance configuration, never in the watch file or the API
  ([ADR 0040 D105](adr/0040-ssrf-guard-hostname-allowlist-and-redirects.md), [ADR 0042 D100](adr/0042-exec-sink.md)).
- **Principals and roles.** API tokens and UI sessions carry one scope ([ADR 0030 T5](adr/0030-api-tokens.md),
  [admin-ui.md, Roles](admin-ui.md#roles)):

  | Principal | Scope | Trusted to |
  |---|---|---|
  | `read` token, UI `viewer` | `read` | read watches, events, deliveries, sink metadata (never secret values) |
  | `write` token, UI `editor` | `write` | add and change ordinary watches, subscriptions, consumers, replays; **not** sinks, `*_ref` keys, generic HTTP watches or tokens |
  | `admin` token, UI `admin` | `admin` | everything the API offers; treated as trusted ([ADR 0024 §8](adr/0024-secrets-encrypted-at-rest.md#8-threat-model)) |
  | Instance-side CLI (`token create --local`, `secrets rotate`) | n/a | already has the config and the database: as powerful as the operator ([ADR 0030 T4](adr/0030-api-tokens.md)) |

- **Untrusted inputs.** Upstream registries and forges (anyone can publish a package), the networks between
  Angelia and them, sink receivers, API and browser clients without a valid credential, and identity
  providers' answers until verified.
- **Deployment.** Angelia serves plain HTTP; TLS is terminated by a reverse proxy in front of the `api` role
  ([admin-ui.md, Deploy notes](admin-ui.md#deploy-notes)). The only forwarded header Angelia reads
  is `X-Forwarded-For`, and only from `http.trusted_proxies` ([ADR 0047](adr/0047-trusted-proxies-and-failed-auth-throttling.md)). The official
  image is distroless and runs as uid 65532 ([Dockerfile](../Dockerfile)); the documented systemd unit is
  sandboxed ([install.md](install.md#as-a-systemd-service)).
- **Not yet in the binary.** Third-party plugins: `internal/plugin/wasm` is the Phase 0 prototype and is not
  wired into `angelia serve`; only `config check` and the host-limit setup read `plugins_dir`
  ([ADR 0025](adr/0025-plugin-folder-and-grants-file.md), `cmd/angelia/config.go`, `cmd/angelia/hostlimits.go`).
  Its threats are listed in §4.9 for completeness and belong to [#88](https://github.com/angelia-dev/angelia/issues/88).

## 2. Assets

| # | Asset | Where it lives | Why it matters |
|---|---|---|---|
| A1 | Secrets master key | `secrets.key_file` or `ANGELIA_SECRETS_KEY` | decrypts every stored secret ([ADR 0024 §4](adr/0024-secrets-encrypted-at-rest.md#4-key-source)) |
| A2 | Stored secrets (webhook `whsec_`, dispatch and broker tokens, registry passwords, shoutrrr URLs) | `secret` table, AES-256-GCM envelopes | credentials to third-party systems |
| A3 | Environment secrets (`*_env`, `sources.<kind>.token_env`, UI client secrets, Postgres DSN) | process environment, env files, `client_secret_file` | same, and readable by anything that can read the process environment |
| A4 | API tokens and the bootstrap token file | client side; the store keeps SHA-256 hashes only | `admin` tokens control the whole instance |
| A5 | UI session cookies | browser; the store keeps SHA-256 hashes only | same powers as the matching scope |
| A6 | Configuration (watches, sinks, subscriptions, `ui.access`, `exec.commands`) | `angelia.yaml`, watch file, database | decides what is fetched, where events go and what runs |
| A7 | Event log and delivery history | database | integrity of what consumers act on (deploys, upgrades) |
| A8 | The host and its internal network | where Angelia runs | SSRF and command execution targets |
| A9 | Release artifacts (binaries, image) | GitHub releases, GHCR | supply chain of every installation |

## 3. Trust boundaries and data flows

### 3.1 Detect, normalize, deliver

```mermaid
flowchart LR
  subgraph Internet["Untrusted: internet"]
    REG["Registries and forges<br/>(PyPI, npm, GitHub, OCI, http-json/regex URLs)"]
    RCV["Sink receivers<br/>(webhook, GitHub, GitLab, chat, MQTT broker)"]
  end
  subgraph Host["Angelia process (trusted)"]
    SCH["scheduler + sources"]
    POL["normalizer + policy"]
    DSP["dispatcher + sinks"]
    NG{{"netguard<br/>SSRF guard, limiter, body caps"}}
    SEC["secrets resolver"]
    EXE["exec sink"]
  end
  subgraph Data["Operator storage"]
    DB[("SQLite / Postgres")]
    KEY[/"secrets key file"/]
    CFG[/"angelia.yaml + watch file"/]
  end
  CMD["approved command<br/>(same OS user)"]

  CFG --> SCH
  SCH -- "HTTPS GET" --> NG -- "TB1" --> REG
  REG -- "versions, notes (untrusted)" --> SCH
  SCH --> POL --> DB
  DB --> DSP
  KEY --> SEC --> DSP
  DSP -- "signed POST / TCP" --> NG -- "TB2" --> RCV
  DSP -- "stdin JSON (TB3)" --> EXE --> CMD
```

- **TB1** registries → Angelia: every request goes through the netguard client; responses are untrusted.
- **TB2** Angelia → receivers: every request and broker dial goes through netguard; secrets are attached only here.
- **TB3** Angelia → local command: stdin only, clean environment, process-group limits.
- **TB4** (not drawn) Angelia ↔ database: SQLite file on the same host, or Postgres over the network.

### 3.2 Clients, identity providers and plugins

```mermaid
flowchart LR
  subgraph Clients["Untrusted until authenticated"]
    CLI["CLI / angelia apply / CI"]
    AG["MCP clients (agents)"]
    BR["Browser (admin UI)"]
    PROM["Prometheus, probes"]
  end
  subgraph Edge["Operator's edge"]
    RP["reverse proxy (TLS)"]
  end
  subgraph Api["api role"]
    AUTH{{"bearer / session auth<br/>scope check, CSRF"}}
    REST["/v1 REST + SSE"]
    MCP["/mcp"]
    UI["/ui (embedded SPA)"]
    WA["/ui/auth (sign-in)"]
    MET["/metrics /healthz /readyz<br/>(no auth; /metrics on metrics.listen when set)"]
  end
  IDP["GitHub OAuth / OIDC providers"]
  DB[("store")]
  PL["plugins_dir (WASM, prototype,<br/>not loaded by serve)"]

  CLI -- "TB5" --> RP
  AG -- "TB5" --> RP
  BR -- "TB5" --> RP
  RP --> AUTH --> REST --> DB
  AUTH --> MCP -- "in-memory REST calls" --> REST
  RP --> UI
  RP --> WA -- "TB6: code + PKCE via netguard" --> IDP
  WA --> DB
  PROM -- "TB5" --> MET
  PL -. "TB7 (future, #88)" .-> Api
```

- **TB5** clients → `api` role: bearer token or session cookie on every `/v1` and `/mcp` request, except the
  probes and `/metrics`.
- **TB6** Angelia ↔ identity providers: authorization code with PKCE, `state` and (OIDC) `nonce`.
- **TB7** plugins → host: not crossed in production today.

## 4. STRIDE per component

Columns: **Threat**, **Mitigation** (with its source), **Residual risk**, **Status**: *mitigated*, an open
issue, or *follow-up N* (see [§6](#6-proposed-follow-ups)). S, T, R, I, D, E are Spoofing, Tampering,
Repudiation, Information disclosure, Denial of service and Elevation of privilege.

### 4.1 Sources and registry fetches (TB1)

| | Threat | Mitigation | Residual risk | Status |
|---|---|---|---|---|
| S | A network attacker impersonates a registry | TLS with system roots plus `http.ca_file`; no option disables verification (no code sets `InsecureSkipVerify`; the shoutrrr kind refuses `SkipTLSVerify` and `InsecureSkipVerify`, `internal/sink/shoutrrr/services.go`); `http://` only for hosts in `http.allow_http_hosts` ([configuration.md](configuration.md#outgoing-http-and-private-networks)) | a host the operator lists in `allow_http_hosts` is unauthenticated | mitigated |
| T | Downgrade of a fetch by an https→http redirect | refused for every chain built on `netguard.HTTPClient` ([ADR 0040 D109](adr/0040-ssrf-guard-hostname-allowlist-and-redirects.md)) | none known | mitigated |
| T | A compromised registry or maintainer publishes a malicious release, and Angelia relays it faithfully | out of Angelia's control; events carry the upstream data as is; the policy engine's cooldown can delay delivery ([ADR 0012](adr/0012-policy-evaluation-order-and-cooldown.md)) | consumers that auto-deploy act on it; Angelia does not verify artifact signatures | out of scope (§5) |
| T | Release notes hide instructions for agents or markup for chat sinks | `source.NewNotes` strips control characters and HTML comments, fails closed ([ADR 0036 D34](adr/0036-release-notes-on-source-version.md)); MCP tool descriptions say fields are data ([mcp.md](mcp.md#untrusted-data)) | other HTML and Markdown pass through; each consumer escapes for its medium; templates use `text/template`, not `html/template` | mitigated (documented residual) |
| I | A watch or a generic HTTP source reads an internal URL (SSRF) | default-deny of loopback, private, link-local, CGNAT and special ranges on every resolved address, at the URL check and at dial time; redirects re-checked per hop, at most 5 ([ADR 0040](adr/0040-ssrf-guard-hostname-allowlist-and-redirects.md), `internal/netguard/guard.go`, `dial.go`); base URLs of built-in kinds come from the instance config only ([private-registries.md](private-registries.md)); `http-json`/`http-regex` watches need `admin` ([generic-sources.md](generic-sources.md#who-can-create-these-watches)) | `http.allow_networks` opens a whole prefix to every source and sink, including generic watches of an admin; a name in `allow_private_hosts` whose DNS an attacker controls can point at another internal host (not metadata) | mitigated |
| I | A registry credential is sent to another host (redirect, OCI token realm, `Link` header) | host-bound secrets re-checked on every hop ([ADR 0024 §2](adr/0024-secrets-encrypted-at-rest.md#2-who-may-reference-a-secret)); credentialed chains refuse downgrade (`apiclient.GuardRedirects`); OCI tokens go only to the registry endpoint, `Link` must keep its origin ([ADR 0037 D43](adr/0037-oci-source-registry-selection-and-token-auth.md)) | env-based instance tokens (`sources.<kind>.token_env`) are not host-bound in the store sense; they are scoped by the source's `base_url` | mitigated |
| D | A hostile registry returns huge or endless responses | response bodies capped (10 MiB default, 64 MiB for `registry.npmjs.org`, `pypi.org` and `index.crates.io`, 2 MiB for generic sources), client timeouts, at most 1,000 versions per generic fetch (`internal/netguard/client.go`, `limiter.go`, [generic-sources.md](generic-sources.md#limits)) | — | mitigated |
| D | Angelia is used to flood a registry | per-host limiter with configurable budgets ([ADR 0027](adr/0027-configurable-per-host-rate-limits.md)); backoff on errors ([ADR 0009](adr/0009-scheduler-target-leases-and-backoff.md)); a watch interval is at least 5 minutes, in the watch file and through the API ([watch-file.md](watch-file.md)); a cap on the number of watches (`internal/api/watches.go`) | the API creates no watch beyond `api.max_watches` (default 1000, [configuration.md](configuration.md#watch-limit)); the cap is per instance, so one `write` token can use all of it, and it does not limit the watch file | mitigated |

### 4.2 Store (SQLite or Postgres, TB4)

| | Threat | Mitigation | Residual risk | Status |
|---|---|---|---|---|
| I | A copy of the database (backup, replica, stolen file) leaks credentials | secrets sealed with AES-256-GCM under a key kept outside the database; API tokens and session cookies stored as SHA-256 of 256-bit values ([ADR 0024 §3](adr/0024-secrets-encrypted-at-rest.md#3-crypto), [ADR 0030 T2](adr/0030-api-tokens.md), [ADR 0033 §5](adr/0033-admin-web-ui.md)); `angelia backup` writes a `0600` snapshot without the key, and the backup docs say to keep them apart ([operations/backup.md](operations/backup.md)) | sink configs (URLs, `*_env` names), events, identities in `ui_session` and `ui_identity_pin` are plaintext | mitigated |
| I | Other local users read the SQLite file | a new database and its `-wal`/`-shm` are created `0600` whatever the umask; `serve` warns at start when one is readable by group or others ([configuration.md](configuration.md#file-permissions)); backup snapshots are `0600`, and `angelia restore` keeps the old file's mode (`0600` when there is none) ([operations/backup.md](operations/backup.md)) | an existing file keeps its mode until the operator changes it | mitigated |
| T | Someone with database write access edits rows | AAD binds each ciphertext to its row id and name, so swapping or renaming fails ([ADR 0024 §3](adr/0024-secrets-encrypted-at-rest.md#3-crypto)) | they can roll a secret back, delete rows, point an **unbound** sink secret at their host, insert a token hash, or forge events and deliveries ([ADR 0024 §8](adr/0024-secrets-encrypted-at-rest.md#8-threat-model)) | accepted (database write = operator) |
| T | A wiped or restored-empty database re-arms an old bootstrap token file | documented: revoke `bootstrap` or unmount the file ([ADR 0030 T4](adr/0030-api-tokens.md)) | an operator who forgets has a live admin credential on disk | mitigated (documented) |
| I | A snapshot made by `angelia backup` is read by others | created with mode `0600` and never over an existing file; stored secrets stay sealed and the key is not in it ([operations/backup.md](operations/backup.md)) | copies made off the host are the operator's to protect; a snapshot kept beside the key file exposes both | mitigated (documented) |
| E | Restoring an older snapshot brings back API tokens and UI sessions revoked since, and rolls deliveries back | `angelia restore` is offline: it needs access to the host, `serve` stopped and `--force` ([operations/backup.md](operations/backup.md)); API tokens can be listed and revoked again after it ([ADR 0030 T6](adr/0030-api-tokens.md)); `restore` warns and counts the active tokens and sessions, `--revoke-sessions` ends every UI session, and the steps are documented ([operations/backup.md](operations/backup.md#revoked-tokens-and-sessions-come-back)) | revoked tokens (and sessions, without `--revoke-sessions`) become valid again until they are revoked a second time; pending deliveries are re-sent (receivers dedupe on `webhook-id`, [webhooks.md](webhooks.md#replay-and-deduplication)) | mitigated (documented) |
| R | History is gone when someone investigates | events, with their delivered and dead deliveries, are deleted after `history.retention` (90 days by default, `off` keeps them; [configuration.md, Retention](configuration.md#retention)) | by design: export or raise the retention if you need a longer record | accepted (documented) |
| D | Loss of the secrets key | `serve` refuses to start with stored secrets and no key, never falls back to plaintext ([ADR 0024 §4](adr/0024-secrets-encrypted-at-rest.md#4-key-source)) | stored secrets are unrecoverable; the docs say to back up the key separately | accepted |

### 4.3 Secrets and the key (A1–A3)

| | Threat | Mitigation | Residual risk | Status |
|---|---|---|---|---|
| I | Secret values appear in API responses, logs, traces, `last_error` or events | write-only API (`/v1/secrets` never returns values); `secrets.Value` redacts itself under `fmt`, `slog` and JSON; errors name the pointer and secret, not the value; tests assert a canary never appears ([ADR 0024 §7](adr/0024-secrets-encrypted-at-rest.md#7-write-only-everywhere), `internal/secrets/value.go`); spans hold no URL, header or error ([configuration.md, Tracing](configuration.md#tracing)) | — | mitigated |
| I | The key file is readable by other users | `serve` refuses a key file readable by others or writable by group/others, checked on the opened file (`internal/secrets/keyfile_unix.go`) | not checked on Windows; group-readable is accepted with a warning | mitigated |
| I | The key or tokens are read from the process environment | `os.Unsetenv` after reading `ANGELIA_SECRETS_KEY`; on Linux `serve` calls `prctl(PR_SET_DUMPABLE, 0)` so same-user processes cannot read `/proc/<pid>/environ` (`cmd/angelia/harden_linux.go`, `serve.go`); the key file is the documented default | anyone with root, `docker inspect` or the container runtime sees env secrets ([admin-ui.md](admin-ui.md#docker-compose)); macOS has no equivalent | accepted |
| E | A `write` principal redirects a stored secret to their own host | adding or changing any `*_ref` needs `admin`; sinks need `admin`; host binding (`hosts`) limits where a bound secret goes ([ADR 0024 §2](adr/0024-secrets-encrypted-at-rest.md#2-who-may-reference-a-secret)); `*_env` names through the API must be in `api.allowed_env`, never `ANGELIA_*` ([configuration.md](configuration.md)) | an `admin` can send any unbound secret anywhere (admin is trusted) | mitigated |
| E | An API `admin` (token or UI session) captures an instance environment token | `*_env` names through the API must be in `api.allowed_env`, never `ANGELIA_*`; a stored token (`token_ref`) set with `angelia secret set --host` is sent only to that host ([cli.md](cli.md)) | `token_env` has no host binding: an admin can create a `github-dispatch` sink with `api_base_url`, or a `gitlab-pipeline-trigger` sink with `base_url`, pointing at a public https host they control, and receive e.g. `GH_DISPATCH_TOKEN`. API admin therefore holds every credential in `api.allowed_env`. Prefer `token_ref` with `--host` | follow-up 8 |

### 4.4 Dispatcher and network sinks (TB2)

| | Threat | Mitigation | Residual risk | Status |
|---|---|---|---|---|
| S | A third party forges deliveries to a webhook receiver | Standard Webhooks HMAC-SHA256 signature over id, timestamp and exact body; multiple secrets for rotation ([ADR 0023](adr/0023-webhook-sink-standard-webhooks.md), [webhooks.md](webhooks.md#for-receivers)) | unsigned webhooks are allowed (a watch-file warning and one log warning per sink, `internal/watchfile/parse.go`, `internal/sink/webhook/webhook.go`); receivers must require a signature and check the timestamp | mitigated (receiver duty) |
| T | A delivery is replayed to a receiver | `webhook-timestamp` per attempt, `webhook-id` stable for deduplication ([ADR 0023 §1](adr/0023-webhook-sink-standard-webhooks.md)) | depends on the receiver checking both | mitigated (receiver duty) |
| I | A sink is pointed at an internal service or cloud metadata (SSRF) | netguard on every HTTP request and every TCP dial; no direct dial under `internal/sink` (tripwire test `internal/sink/nodial_test.go`); sinks follow no redirect ([ADR 0039](adr/0039-non-http-sinks-dial-through-netguard.md), [ADR 0017 §7](adr/0017-dispatcher-delivery-leases-and-retries.md)); shoutrrr destinations derived and checked ([ADR 0026](adr/0026-shoutrrr-sink-whole-url-secret.md)); sinks need `admin` | the `nodial` scan does not see dials wrapped in a helper outside `internal/sink` ([ADR 0039 §2](adr/0039-non-http-sinks-dial-through-netguard.md)) | mitigated |
| I | Broker credentials sent in cleartext | TLS 1.2+ by default, cleartext MQTT only for hosts in `http.allow_http_hosts` ([ADR 0039 §4–5](adr/0039-non-http-sinks-dial-through-netguard.md)) | a host-bound secret matches by host and port, not scheme | mitigated |
| I | A resolved internal IP leaks to `last_error` | sinks record the URL host only ([ADR 0040](adr/0040-ssrf-guard-hostname-allowlist-and-redirects.md), `TestDeliverSSRF`) | — | mitigated |
| D | A hostile template hangs or bloats the dispatcher | 32 KiB template, 1 s execution deadline, 256 KiB output cap, checked on sample events at load ([ADR 0016](adr/0016-message-templates-text-template-bounded.md), [templates.md](templates.md#limits)) | ADR 0016 is still *Proposed* | mitigated (ADR to accept) |
| D | A slow receiver ties up the dispatcher | per-attempt budget, leases and retries with backoff, dead letters ([ADR 0017](adr/0017-dispatcher-delivery-leases-and-retries.md)) | — | mitigated |

### 4.5 Exec sink (TB3)

Full table in [ADR 0042, Threat cases](adr/0042-exec-sink.md#threat-cases); summary:

| | Threat | Mitigation | Residual risk | Status |
|---|---|---|---|---|
| E | A `write` token or stolen session runs code | commands exist only in `angelia.yaml`; a sink names one; no shell, absolute `argv[0]`, no expansion; kind registered only when a command is defined ([ADR 0042 D100–D101](adr/0042-exec-sink.md)) | — | mitigated |
| T | Release data injects into the command | event data only on stdin, never in `argv` or env ([D102](adr/0042-exec-sink.md)); docs tell hook authors stdin is untrusted ([exec.md](exec.md#security-model)) | a hook that passes stdin fields to a shell is the hook author's bug | mitigated (documented) |
| I | The command reads Angelia's secrets | clean environment, never `ANGELIA_*`; non-dumpable process on Linux | the command runs as the Angelia user and can read the database and key file; nothing on macOS | accepted (documented) |
| D | Runaway or forking command | timeout ≤ 12 s, process-group `SIGTERM`/`SIGKILL`, output capped at 64 KiB, `max_concurrent` ([D103](adr/0042-exec-sink.md)) | a child that calls `setsid` escapes | accepted |
| — | Reviews of changes to the exec sink are not routed to the maintainer | `/internal/sink/exec/` is listed in [CODEOWNERS](../.github/CODEOWNERS) | review is requested, not enforced (see §4.10) | mitigated |

### 4.6 REST API, SSE and MCP (TB5)

| | Threat | Mitigation | Residual risk | Status |
|---|---|---|---|---|
| S | Token guessing or forgery | 256-bit random secret, SHA-256 at rest, constant-time compare with a dummy hash on unknown ids; one `401` for every failure, or one `429` once the client is throttled (`internal/apitoken/auth.go`, [ADR 0030 T10](adr/0030-api-tokens.md), [ADR 0047](adr/0047-trusted-proxies-and-failed-auth-throttling.md)) | — | mitigated |
| S | Token leaked in logs, process lists or CI artefacts | the access log never logs headers, query strings or bodies, and redacts credential-like path segments ([configuration.md, REST API](configuration.md#rest-api)); recognisable `ang_` format and regex for scanners; revocable by id ([ADR 0030 T1](adr/0030-api-tokens.md)) | `--token` on a command line is visible in `ps` (documented); `ang_` is not yet registered with GitHub secret scanning ([ADR 0030](adr/0030-api-tokens.md)) | mitigated |
| S | Tokens sniffed on the wire | Angelia serves plain HTTP; TLS is the reverse proxy's job (documented) | an operator who exposes the listen port directly sends tokens in clear. Angelia sends no `Strict-Transport-Security` header; the reverse proxy or CDN must add it, or a first plain-http visit can be downgraded | accepted (documented) |
| T | Lost update when two clients edit one object | conditional writes with `ETag`/`If-Match` ([admin-ui.md](admin-ui.md)) | — | mitigated |
| R | A principal denies having changed something | `api audit` records with actor id and name for replays, secret writes, token creates and revokes, UI session revokes, adoptions, consumer changes; one access-log record per request ([configuration.md, REST API](configuration.md#rest-api), [ADR 0030 T12](adr/0030-api-tokens.md)) | audit records live only in the process log: not stored, not tamper-evident, and not written for every watch, sink or subscription change; `history.retention` (90 days by default) deletes events and finished deliveries hourly, and ended UI sessions after 7 days, so delivery history is not a long-term record ([configuration.md, Retention](configuration.md#retention)) | follow-up 5 |
| I | Unauthenticated endpoints leak information | only `/healthz`, `/readyz` and `/metrics` skip auth; metrics have closed label sets, never a watch, package, sink or subscription name ([ADR 0019](adr/0019-prometheus-metrics-on-the-listen-address.md)); `--metrics=false`; `metrics.listen` moves `/metrics` to a separate address ([operations/metrics.md](operations/metrics.md#separate-listen-address)) | without `metrics.listen` (the default), `/metrics` is on the listen address: if that is public, anyone reads counts, source kinds, limiter host entries and, from `angelia_build_info{version}` and `go_info`, the build | mitigated (opt-in) |
| I | Build fingerprinting by a `read` principal | `GET /v1/version` needs `read` and returns version, commit, build time and Go version, nothing about config or host (`internal/api/version.go`) | lets a read token match the instance to known CVEs | accepted |
| I | Watch names, coordinates and labels exposed to a `read` principal | by design: `read` sees the configuration except secret values; sinks mask `x-angelia-secret` values ([ADR 0024 §7](adr/0024-secrets-encrypted-at-rest.md#7-write-only-everywhere)) | — | mitigated |
| D | Flood of requests or token guesses | `ReadHeaderTimeout` 5 s, `ReadTimeout` 10 s (`internal/supervisor/supervisor.go`), 1 MiB bodies, at most 1,000 open event streams (`internal/api/server.go`), malformed tokens rejected before any store read; after 20 failed authentications of a client in a minute the next failures get `429`, with a metric and an audit record (`internal/authlimit`, [ADR 0047](adr/0047-trusted-proxies-and-failed-auth-throttling.md)) | the throttle never refuses valid credentials, so it runs after the check: each well-formed guess still costs one store read, and there is no cap on concurrent token lookups (accepted in [ADR 0030 T11](adr/0030-api-tokens.md)). Counts are per process | accepted |
| S | A client forges `X-Forwarded-For` to escape its count or to spend another client's | the header is read only from `http.trusted_proxies` (default: none), from the right, up to the first untrusted address ([ADR 0047](adr/0047-trusted-proxies-and-failed-auth-throttling.md)); a spent count never refuses valid credentials | too wide a prefix lets clients choose their address (`config check` warns on `/0`) | mitigated |
| E | A token used beyond its scope | per-operation scope from the embedded OpenAPI document, tested over every route (`TestScopesFromSpec`, `TestAuthEveryRoute`, [ADR 0030 T5](adr/0030-api-tokens.md)); `admin` gates for sinks, `*_ref`, generic watches and tokens | Owner labels on sinks and subscriptions are a convention for `apply --prune`, not access control. A `write` principal can relabel a subscription into or out of a prune scope; prune refuses an empty scope per kind without `--prune-allow-empty` ([cli.md](cli.md)) | mitigated |
| E | Revoked token keeps working | no cache: the next request fails; an open SSE stream re-checks within 60 s ([ADR 0030 T6](adr/0030-api-tokens.md), `internal/api/stream.go`) | up to 60 s on an open stream | mitigated |
| E | An agent with a token mints more tokens or is steered by injected text | no MCP tool manages tokens ([ADR 0030 T5](adr/0030-api-tokens.md)); MCP calls go through the same REST scope checks; docs advise a `read` token ([mcp.md](mcp.md#untrusted-data)) | prompt injection from release data is the agent host's problem | mitigated (documented) |
| S | A web page drives `/mcp` from a browser (DNS rebinding) | `/mcp` never accepts the session cookie; cross-origin `Origin` gets `403`; the SDK's loopback `Host` check ([mcp.md](mcp.md#streamable-http-mcp), [ADR 0033 §6](adr/0033-admin-web-ui.md)) | — | mitigated |

### 4.7 Admin UI and sessions (TB5)

| | Threat | Mitigation | Residual risk | Status |
|---|---|---|---|---|
| S | Session theft from the browser | `__Host-` cookie, `Secure`, `HttpOnly`, `SameSite=Lax`; 256-bit value stored as a hash; idle timeout and max lifetime; admin revocation, checked against the store on every request ([ADR 0033 §5](adr/0033-admin-web-ui.md), [admin-ui.md, Sessions](admin-ui.md#sessions)) | a loopback `http://` `public_url` drops `Secure` (local development only) | mitigated |
| S | Session fixation | a sign-in issues a new random session and revokes the one the browser held (`internal/webauth/handler.go`) | — | mitigated |
| T | Cross-site request forgery | unsafe methods with a cookie need `Origin` equal to `public_url` and `X-Angelia-CSRF: 1` (`internal/api/auth.go` `CSRFOK`, [ADR 0033 §6](adr/0033-admin-web-ui.md)); `Authorization` requests ignore the cookie | relies on `public_url` being exactly the origin users open | mitigated |
| T | Cross-site scripting through release data | React escaping, no `dangerouslySetInnerHTML` in `web/src`; CSP `default-src 'self'`, `frame-ancestors 'none'`, `base-uri 'none'` (`internal/webui/webui.go`); template previews shown as plain text ([admin-ui.md](admin-ui.md)) | — | mitigated |
| E | A removed user keeps access | `ui.access` is read at start; after a restart it is checked on every request, so open sessions of a removed user stop working ([admin-ui.md](admin-ui.md#who-can-sign-in-uiaccess)); `serve` warns about tokens whose creator `ui.access` no longer lists ([ADR 0034 §4](adr/0034-generic-oidc-sign-in.md)) | until the restart, open sessions keep the old list; tokens created by a removed user stay valid until revoked | accepted |

### 4.8 Identity providers (TB6)

| | Threat | Mitigation | Residual risk | Status |
|---|---|---|---|---|
| S | Login CSRF or code interception | authorization code with PKCE S256, 256-bit `state` (and OIDC `nonce`) in a 10-minute `__Host-` cookie, compared in constant time ([ADR 0033 §4](adr/0033-admin-web-ui.md), [ADR 0034 §2](adr/0034-generic-oidc-sign-in.md)) | — | mitigated |
| S | Forged ID token | `go-oidc` verifies signature (only asymmetric algorithms; `none` and `HS*` refused), `iss`, `aud`, `exp`, `nbf`; Angelia checks `nonce` and `azp` ([ADR 0034 §1–2](adr/0034-generic-oidc-sign-in.md)) | trust in the provider and its JWKS | mitigated |
| S | Another account takes over a login or email named in `ui.access` | `github_user` and `email` entries are pinned to the first matching subject; email must be verified; `github_id` / `subject` preferred ([admin-ui.md](admin-ui.md#who-can-sign-in-uiaccess), [ADR 0034 §4](adr/0034-generic-oidc-sign-in.md)) | the first sign-in decides the pin; an email entry trusts the provider's `email_verified` | mitigated |
| I | Provider credentials stored or leaked | provider access and refresh tokens dropped after sign-in; client secret only from env or file, inline refused ([ADR 0034](adr/0034-generic-oidc-sign-in.md), [admin-ui.md](admin-ui.md#troubleshooting)) | — | mitigated |
| I | OIDC discovery used for SSRF | discovery and token calls go through netguard, redirects not followed, endpoints must be https ([ADR 0034 §2](adr/0034-generic-oidc-sign-in.md)) | — | mitigated |

### 4.9 Third-party plugins (TB7, not in production)

| | Threat | Mitigation | Residual risk | Status |
|---|---|---|---|---|
| T | Someone swaps a plugin's grants to open hosts or bind tokens | `grants.yaml` opened with `O_NOFOLLOW`; file, folder and `plugins_dir` must not be group/other-writable and must be owned by the effective uid or root ([ADR 0025](adr/0025-plugin-folder-and-grants-file.md)) | parents of `plugins_dir` are not checked | mitigated |
| I | A plugin reaches hosts it should not, or reads credentials | the prototype host sends every hop through netguard and `allowed_hosts`, injects credentials itself and never hands them to the plugin (`internal/plugin/wasm/doc.go`, [ADR 0011](adr/0011-wasm-plugin-host-prototype.md)) | prototype only; ADR 0011 is *Proposed* | [#88](https://github.com/angelia-dev/angelia/issues/88), [#61](https://github.com/angelia-dev/angelia/issues/61) |
| D, E | Module exhausts CPU or memory, or escapes the sandbox | not settled for production (manifest validation, limits, signing) | — | [#88](https://github.com/angelia-dev/angelia/issues/88) |

### 4.10 Build, release and repository

| | Threat | Mitigation | Residual risk | Status |
|---|---|---|---|---|
| T | Tampered binaries or image | keyless cosign signatures, SBOMs, SLSA provenance; tags protected; drafts published by hand ([operations/release.md](operations/release.md)) | users must verify; the docs give the commands | mitigated |
| T | Compromised dependency or action | actions pinned by SHA, Renovate with a 14-day minimum release age, `govulncheck` and CodeQL in CI, read-only default workflow permissions (`.github/workflows/ci.yml`, `renovate.json`) | a malicious release older than 14 days | mitigated |
| E | A sensitive change merges without the maintainer | [CODEOWNERS](../.github/CODEOWNERS) lists the sensitive paths (secrets, netguard, plugin host, auth, webauth, web UI, webhook and exec sinks, migrations, `api/`, CI, release and deploy files); AGENTS.md requires the maintainer for them; `main` takes changes only through pull requests with **CI OK** green (ruleset `protect-main`) | code-owner review is not enforced: agent PRs are opened with the maintainer's account, and GitHub does not let an author approve their own PR; merges rely on the maintainer's go-ahead | accepted |
| S | A test identity provider is used in production | `internal/e2e/fakeidp` is a test-only OIDC provider that approves anyone; `./cmd/angelia` does not import it | never point a real instance at it | accepted |
| — | OpenSSF practices | Scorecard workflow ([operations/release.md](operations/release.md#openssf-scorecard)) | Best Practices badge not done | [#231](https://github.com/angelia-dev/angelia/issues/231) |

## 5. Out of scope

- **A compromised host, root, the container runtime or the operator.** They can read the key, the
  environment and memory ([ADR 0024 §8](adr/0024-secrets-encrypted-at-rest.md#8-threat-model)).
- **A malicious `admin` principal.** Admin is trusted with the whole instance.
- **Upstream integrity.** Angelia reports what registries publish; verifying artifacts (signatures,
  provenance) before acting on a release is the consumer's job.
- **What consumers do with events**: receivers, agents, exec hooks and chat clients must treat event data as
  untrusted and escape it for their medium.
- **TLS termination, network segmentation and firewalling** in front of Angelia.
- **Availability under a sustained network-level DoS**; Angelia bounds its own resources only (§4.6).
- **The reverse proxy and identity providers themselves.**
- **Third-party plugins** until [#88](https://github.com/angelia-dev/angelia/issues/88) ships a production host.
- **The spec repository and documentation site**, which hold no secrets.

## 6. Proposed follow-ups

Gaps found while writing this model, for the maintainer to turn into issues (or to accept as risks):

1. **Protect `/metrics`.** Done: `metrics.listen` serves `/metrics` on a separate address, so the public
   port does not expose it ([ADR 0019 amendment](adr/0019-prometheus-metrics-on-the-listen-address.md),
   #325). It is opt-in: without it, refuse `/metrics` at the reverse proxy.
2. **Trusted-proxy setting, then failed-auth throttling.** Done (#326, [ADR 0047](adr/0047-trusted-proxies-and-failed-auth-throttling.md)):
   `http.trusted_proxies`, and `429` for a client's further failed authentications. The global cap on
   concurrent token lookups of [ADR 0030 T11](adr/0030-api-tokens.md) (question 7) stays an accepted risk.
3. **Sensitive-path review.** Done: [CODEOWNERS](../.github/CODEOWNERS) replaces the former `graft.yaml`
   list (removed in #320) and fixes its gaps (`internal/api/auth.go`, `internal/apitoken/`, `internal/webauth/`,
   `internal/webui/`, `internal/sink/exec/`). Enforcing code-owner review needs a second reviewer account.
4. **Database file mode.** ✅ Done ([#323](https://github.com/angelia-dev/angelia/issues/323)): the SQLite file
   (and its `-wal`/`-shm`) is created `0600`, `serve` warns at start when it is readable by group or others,
   and the expected mode is documented beside the key-file rules.
5. **Durable audit trail.** Decide whether audit records stay log-only (document shipping logs off the host)
   or go to a store table; and extend them to watch, sink and subscription writes.
6. **Limit watch creation.** Done: `api.max_watches` caps the watches of an instance (default 1000, `0` = no
   cap; [configuration.md](configuration.md#watch-limit)). A per-token cap was not taken: it needs a column on
   watches, and a token's watches outlive it.
7. **Accept the Proposed ADRs this model relies on**: 0009, 0011, 0012, 0016, 0019, 0036, 0037 and 0039
   (cited here), and 0005, 0038 and 0041 are still *Proposed*.
8. **Bind API-referenced env tokens to hosts.** Give each `api.allowed_env` entry a host list (or refuse
   `token_env` through the API when the sink's base URL is not the default), so an env token gets the same
   host binding as `token_ref`. This changes the config format, so it needs the maintainer.
9. ~~**Revoked credentials after a restore.**~~ **Done** ([#324](https://github.com/angelia-dev/angelia/issues/324)):
   `angelia restore` counts the active tokens and sessions and warns, `--revoke-sessions` ends every UI
   session, and [operations/backup.md](operations/backup.md#revoked-tokens-and-sessions-come-back) says how
   to revoke tokens after a restore.
