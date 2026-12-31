# Vendored API contract

These files are copied unchanged from the [spec repository](https://github.com/angelia-dev/spec).
[`SPEC_VERSION`](SPEC_VERSION) names the spec release they come from. `make check-spec`, which CI runs, compares them
with that release byte for byte.

## History

Spec 0.20.0 marks every enum of the OpenAPI document as open or closed (`x-angelia-open-enum`), documents closed objects
as a request rule, and accepts extension attribute names of any length in the envelope schema (spec docs/api.md items 66
and 67). No operation, field or enum value changes.
Before that, `openapi/angelia.v1.yaml` is at commit `7a5eed6` ("feat(openapi): 429 too-many-failed-auth and 409
watch-limit-reached (0.19.0) (#35)", spec 0.19.0) on the spec repository's `main`. Spec 0.19.0 adds the two problem
types and the `429` response of every operation (spec docs/api.md items 64 and 65); the MCP tool contract and the
event schemas are unchanged.
Before that, `openapi/angelia.v1.yaml` is at commit `9b09695` ("feat(openapi): owner labels on sinks and subscriptions (0.18.0) (#32)",
spec 0.18.0) on the spec repository's `main`.
Spec 0.18.0 adds owner `labels` to sinks and subscriptions and the `label` filter to their lists (spec docs/api.md item 63);
the MCP tool contract and the event schemas are unchanged.
Before that, `openapi/angelia.v1.yaml` is at commit `184d0a9`
("feat(openapi): GET /v1/version (0.17.0) (#31)", spec 0.17.0) on the spec repository's `main`. Spec 0.17.0 adds
`getVersion` (`GET /v1/version`, `read`) and the `ServerVersion` schema (spec docs/api.md item 62); the MCP tool
contract and the event schemas are unchanged by 0.17.0, and stay at commit `2e083a7` below.
Before that, `openapi/angelia.v1.yaml`, `schemas/release/v1.json` and `mcp/tools.v1.json` are at commit `2e083a7`
("feat(schemas): open event-type set in v1 (0.16.0) (#29)", spec 0.16.0) on the spec repository's `main`. Spec 0.16.0 makes the event-type set open (spec docs/api.md item 61): the envelope `type` is a pattern, the release types keep their rules as `allOf` entries, `EventRecord.event` references the single v1 envelope, and consumers ignore types they do not know.
Before that, `openapi/angelia.v1.yaml`, `schemas/release/v1.json` and `mcp/tools.v1.json` are at commit `e7c8ada`
("feat(schemas): urls.repository in release events (0.15.0) (#30)", spec 0.15.0) on the spec repository's `main`. Spec 0.15.0 adds the required `urls.repository` key to the release event data (spec docs/api.md item 60), in the event schema, the OpenAPI and MCP examples and the webhook signing vectors.
Before that, `openapi/angelia.v1.yaml`, `schemas/release/v1.json` and `mcp/tools.v1.json` are at commit `f20d2c9`
("feat(openapi): exec sink config naming an operator-defined command (0.14.0) (#28)", spec 0.14.0) on the spec repository's `main`. Spec 0.14.0 adds `ExecSinkConfig` under `SinkConfig.x-angelia-kind-config` (spec docs/api.md item 59); the MCP tool contract and the event schemas are unchanged by 0.14.0.
Before that, `openapi/angelia.v1.yaml`, `schemas/release/v1.json` and `mcp/tools.v1.json` are at commit `5534e1d`
("feat(openapi): mqtt sink config (0.13.0) (#27)", spec 0.13.0) on the spec repository's `main`. Spec 0.13.0 adds `MqttSinkConfig` under `SinkConfig.x-angelia-kind-config` (spec docs/api.md item 58); the MCP tool contract and the event schemas are unchanged by 0.13.0.
Before that, `openapi/angelia.v1.yaml`, `schemas/release/v1.json` and `mcp/tools.v1.json` are at commit `e013106`
("docs(openapi): http-json and http-regex watches (0.12.0) (#26)", spec 0.12.0) on the spec repository's `main`. Spec 0.12.0 documents the `http-json` and `http-regex` watch coordinates and the `admin` scope needed to create or retarget such a watch (spec docs/api.md item 57), in the OpenAPI document and the MCP `add_watch` tool; no schema rule changes.
Before that, `openapi/angelia.v1.yaml`, `schemas/release/v1.json` and `mcp/tools.v1.json` are at commit `87249d1`
("feat(openapi): gitlab-pipeline-trigger sink config (0.11.0) (#24)", spec 0.11.0) on the spec repository's `main`. Spec 0.11.0 adds `GitlabPipelineTriggerSinkConfig` under `SinkConfig.x-angelia-kind-config` (spec docs/api.md item 56); the MCP tool contract and the event schemas are unchanged by 0.11.0.
Before that, `openapi/angelia.v1.yaml`, `schemas/release/v1.json` and `mcp/tools.v1.json` are at commit `8e98902`
("docs(schemas): list maven among the known version schemes (#25)", spec 0.10.2) on the spec repository's
`main`. Spec 0.10.2 changes descriptions only: `maven` becomes a known value of `data.scheme` and of the
watch `scheme` (OpenAPI and MCP). Spec 0.10.1 (commit `a8250b0`, #22) changed descriptions only too: which
sources fill `notes`, and that its text is untrusted. No schema rule changes in either.
Before that, spec 0.10.0 (commit `da75b65`, "feat(openapi): adopt watch-file resources with POST
/v1/adoptions (spec 0.10.0) (#21)"), since spec 0.9.0, added `adoptResources` (`POST /v1/adoptions`,
`admin`) with the schemas
`AdoptionObject`, `AdoptionRequest`, `AdoptedObject` and `AdoptionResult`, and the matching `ManagedBy`
description (spec docs/api.md item 55). The MCP tool contract and the event schemas are unchanged by
0.10.0.
Before that, spec 0.9.0 (commit `dbb439e`, "feat(openapi): API gaps found by the admin UI (spec 0.9.0)
(#20)"), since spec 0.8.0, added `order=desc` and `before` to `listEvents` with
`EventPage.next_before`; the `sink`, `since` and `until` filters of `listDeliveries` and
`Delivery.sink`; `listAccess` (`GET /v1/access`, `admin`); `Me.session_id`; `ETag` on `GET` and `PUT`
of watches, sinks and subscriptions with the optional `If-Match` and `If-None-Match: *` headers and the
`precondition-failed` problem (`412`); the `JsonSchema` type of `Plugin.config_schema`;
`previewTemplate` (`POST /v1/template-previews`, `admin`); and corrects the event stream's text on
`EventSource` (spec docs/api.md decisions 47 to 54). The MCP tool contract and the event schemas are
unchanged by 0.9.0.
Before that, spec 0.8.0 (commit `a5d861a`, "feat(openapi): /v1/me and browser sessions under
/v1/sessions (spec 0.8.0) (#19)") added `getMe` (`GET /v1/me`, `read`), the `admin` operations `listSessions`
and `revokeSession` under `/v1/sessions`, the schemas `Me`, `Session`, `SessionPage`, `SessionUser`,
`UiRole` and `PrincipalId`, the `sessionCookie` security scheme (documentation only: every operation
still declares `bearerAuth`), the `csrf` problem, and widens `TokenActor` to a session principal
(`github:<id>`). The other files are at commit `874e3a8` ("feat(openapi): API tokens under /v1/tokens
(spec 0.7.0) (#18)"), unchanged by 0.8.0: the MCP tool contract and the event schemas (no MCP tool
manages sessions).

## Files and updates

| Here | In the spec repository |
| --- | --- |
| `openapi/angelia.v1.yaml` | `openapi/angelia.v1.yaml` |
| `schemas/release/envelope/v1.json` | `schemas/release/envelope/v1.json` |
| `schemas/release/v1.json` | `schemas/release/v1.json` |
| `mcp/tools.v1.json` | `mcp/tools.v1.json` |

The layout mirrors the spec repository so that the relative `$ref` from the OpenAPI document to
the envelope schema resolves. The spec repository is the source of truth: never edit these files
here. To update, copy the files (and those of `internal/event/testdata/spec`) from a newer spec release, put its tag in
`SPEC_VERSION`, add a line to the history above, run `go generate ./internal/api/ ./internal/apiclient/` and
`npm run gen:api` in `web/`, check with `make check-spec`, and commit the result.

`openapi/embed.go` embeds the document so that the server validates requests and enforces scopes
from the specification itself (`internal/api`). `mcp/embed.go` embeds the MCP tool contract: the MCP
server (`internal/mcp`) serves its input and output schemas, and a golden test requires the server's
`tools/list` to equal it ([ADR 0029](../docs/adr/0029-mcp-server-go-sdk-rest-client.md)). Licence:
Apache-2.0 OR CC-BY-4.0, as in the spec repository.
