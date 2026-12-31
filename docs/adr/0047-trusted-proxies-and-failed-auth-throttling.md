# ADR 0047: Failed authentications are throttled per client address with `429`, valid credentials never are; `X-Forwarded-For` is read only from `http.trusted_proxies`

- **Status:** Accepted (2026-12-31, maintainer approved the recommended answers on #326); implementation reviewed in the PR
- **Date:** 2026-12-31
- **Story:** angelia-dev/angelia#326

## Context

[ADR 0030 T11](0030-api-tokens.md) left out a per-client limit on failed authentications. The instance could
not tell clients apart behind a reverse proxy, so one client with a bad token would have locked out everybody
who shares the proxy's address. [security.md §6](../security.md#6-proposed-follow-ups), follow-up 2, asks for a
trusted-proxy setting first, then the throttle.

The throttle is not what protects a token: 256 random bits cannot be guessed at any rate (ADR 0030 T1). It
answers a client that keeps failing with a clear "slow down", and makes that client visible in a metric and in
the log.

The contract is spec 0.19.0: `429 too-many-failed-auth` with `Retry-After` on every operation (spec
`docs/api.md`, item 64).

## Decision

### 1. The client address

- New key `http.trusted_proxies` (env `ANGELIA_HTTP_TRUSTED_PROXIES`, comma-separated, by the loader's rule):
  a list of CIDR prefixes; a bare IP address is a prefix of its full length. Default empty. A host name, a
  zone, a port or an IPv4-mapped IPv6 address fails `config check` and `serve`. A `/0` prefix is accepted with
  a warning, since it lets every client choose its address.
- The client is the **TCP peer**, unless the peer is trusted. Then `X-Forwarded-For` (all header lines joined)
  is read **from the right**, and the client is the first address that is not trusted. Everything to its left
  is the client's own claim and is not read.
- A malformed or empty entry stops the walk at the last good address. When every address is trusted, the
  left-most is the client. The header of an untrusted peer is ignored.
- Addresses are normalised first: IPv4-mapped IPv6 becomes IPv4; zones and ports are dropped.
- `Forwarded` (RFC 7239), `X-Real-IP` and `X-Forwarded-Proto` are not read.

Code: `internal/authlimit/clientip.go` (`Proxies.Client`).

### 2. The throttle

- **20 failures per client and minute.** The window starts at the client's first failure. The next failures
  until its end get `429` with `Retry-After` (the seconds left) instead of the usual refusal. The limits are
  constants, not configuration.
- **Valid credentials are never refused.** The throttle is asked only after a credential was checked and
  refused. By default no proxy is trusted, and then all clients behind a proxy share one address: refusing the
  address would let one bad client lock the others out, which is why T11 had no limiter. For the same reason a
  success does not reset the count.
- **What this therefore does not do.** It does not stop the store lookup that a guess costs: a well-formed
  guess is still one indexed read (ADR 0030 T11), also while it is answered `429`, and a sign-in callback with a
  valid `state` still costs a request to the identity provider. It bounds neither database load nor the request
  rate; that remains the reverse proxy's job.
- **Client key**: the IPv4 address, or the `/64` of an IPv6 address, since one host usually holds a whole `/64`.
- **State** is in memory, per process: several `api` replicas count separately, and a restart starts afresh. At
  most 10,000 clients are tracked. Ended windows are dropped, and at the cap the oldest window makes room for the
  new one. An attacker with more addresses than that can make the throttle forget clients, but cannot make it
  grow, and gains only `401` instead of `429`.

Where it applies, with one count for all three:

| Surface | Counted | Not counted |
|---|---|---|
| `/v1` | a refused token or session cookie (`malformed`, `unknown`, `revoked`, `expired`) | no credentials at all (`missing`): an ordinary `401`, so a browser that loads the UI signed out is not throttled; `403` |
| `/mcp` | a refused token | as `/v1`; the in-memory REST calls of an accepted request |
| UI sign-in callback | a missing, expired or mismatched `state`, a missing code, a code the provider refuses (`bad_verification_code`, `invalid_grant`), an ID token that fails verification | an outage or misconfiguration of the provider (timeout, `5xx`, failed discovery or key fetch, `invalid_client`) and a cancelled request: the usual `502`; neither `state` nor `code` presented; a sign-in the user cancelled; an error the provider returned; a user who is identified but not in `ui.access` (`403`: authenticated, not authorised) |

The callback shows its usual failure page, with status `429`. The admin UI and the CLI's event stream treat
`429 too-many-failed-auth` like the `401` it replaces (signed out; no reconnect), and any other `429` as before. The re-check of an open event stream is not a request and is not counted.

Code: `internal/authlimit/authlimit.go` (`Guard`), one instance shared by `internal/api` and `internal/webauth`.

### 3. Observability

- Metric `angelia_auth_throttled_total{surface}`, with the closed set `api`, `mcp`, `ui_sign_in`. No address label.
  `angelia_api_auth_failures_total` keeps counting every refused request, `401` or `429`.
- One `api audit` record (`action=auth.throttled`, with the surface and, for `/v1` and `/mcp`, the request id) at the
  first throttled request of a client's window, so at most one per client and window. (A client whose window was
  dropped at the cap starts over, so a record always stands for at least 21 failed requests.)
- The record does **not** hold the client's address: Angelia logs no client address anywhere today, and this ADR does
  not change that. The reverse proxy's access log has it.

## Consequences

### Positive

- A client that keeps failing gets a standard signal, and shows up in a metric and an audit record.
- No lockout: neither a shared address nor a spoofed header can stop a client with valid credentials.
- With the default configuration, no forwarded header is trusted.

### Negative

- No protection of the database against a flood of guesses (see above).
- Without `http.trusted_proxies`, clients behind a proxy share one count: one that fails for the first time can get
  `429` instead of `401`.
- A `/0` or too wide a prefix, or a listen port that is reachable around the proxy from a trusted address, lets
  clients choose the address they are counted under.

### Open questions

- Whether the audit record should name the client's address (personal data in the log, but it lets an operator block
  the client without the proxy's log).
- The global cap on concurrent token lookups (ADR 0030, question 7) stays an accepted risk.

## Alternatives considered

- **Refuse every request of the address until the window ends.** It would save the store lookup, but it is the lockout
  of ADR 0030 T11.
- **A boolean "behind a proxy".** It would trust the header from any peer, including one that reaches the port directly.
- **The left-most address of `X-Forwarded-For`.** The client writes it.
- **At the cap, stop tracking new clients** instead of dropping the oldest window: whoever fills the table first would
  switch the throttle off for everybody else for a minute.
- **Counters in the store**, shared by the replicas: a write per failed request, which makes a guess more expensive for
  the instance than the read it costs now.

## References

- Issue angelia-dev/angelia#326; [ADR 0030](0030-api-tokens.md) T10, T11; [ADR 0033](0033-admin-web-ui.md) §4;
  [ADR 0034](0034-generic-oidc-sign-in.md); [security.md §4.6](../security.md#46-rest-api-sse-and-mcp-tb5).
- Spec `docs/api.md`, item 64; `openapi/angelia.v1.yaml` `TooManyRequests`.
- RFC 6585 §4 (`429`).
