# ADR 0032: The example agent lives in its own repository, is written in Go, and lets the model only propose file edits

- **Status:** Accepted for D1–D6 (maintainer 2026-11-16); written down on 2027-01-01
- **Date:** 2027-01-01
- **Story:** angelia-dev/angelia#82

## Context

The PRD's agent builder story ([prd.md](../prd.md)) asks for a published example: an agent that reads release
events without a public endpoint, and opens a migration pull request. [architecture.md §1](../architecture.md)
keeps the decision about what to do with a new version out of the core.

The example handles untrusted input (release names and notes) with a model that can write code, and holds a
token that can push. Its design is therefore also a security decision. The maintainer answered D1–D6 of #82 with
the recommendations of the issue.

The number 0032 was reserved for this record, which is why it is dated after ADR 0048.

## Decision

1. **D1, location.** [`angelia-dev/agent-example`](https://github.com/angelia-dev/agent-example): public,
   Apache-2.0, a template repository. The core gets no LLM SDK and no write token.
2. **D2, runtime.** One Go program, `angelia-agent`. It is an MCP client with
   `github.com/modelcontextprotocol/go-sdk` v1.8.0 ([ADR 0029](0029-mcp-server-go-sdk-rest-client.md)) and calls
   the Claude Messages API with `github.com/anthropics/anthropic-sdk-go/v2`, in a manual tool loop. The model is
   set by `ANGELIA_AGENT_MODEL`. Nothing is added to the `go.mod` of `angelia`. The modules are listed below.
3. **D3, no public endpoint.** `run --once` pulls with a named consumer over `angelia mcp` (stdio) or `/mcp`
   (HTTP), and acknowledges an event only after its pull request exists or after a deliberate skip. It runs from
   cron, a Compose sidecar or a scheduled workflow.
4. **D4, pull request token.** A GitHub App installed on the example repository only, with a token minted for
   each run, so that CI runs on the agent's pull requests. The program only reads `GH_TOKEN`, so a fork can use
   the workflow's `GITHUB_TOKEN`, without CI on the agent's pull requests.
5. **D5, release notes.** `data.notes.body` when the event has it. Otherwise, for `github-release` only, the
   program reads the release body from the GitHub REST API. Notes are cut to 16,384 bytes. Other sources give
   only the URLs. The model cannot fetch a URL.
6. **D6, what the model may do.** It sees two read-only MCP tools, `list_watches` and `latest_version`, and file
   tools confined to one directory, with limits on count and size. It has no shell, no network tool and no
   write tool of Angelia, and no tool shows it a token. The program applies the edits, commits, pushes, opens
   **draft** pull requests and acknowledges events. Workflows, dotfiles and symbolic links are refused.

### Modules of the model client

Packages linked by `anthropic-sdk-go/v2` v2.27.0 (`go list -deps`), checked on 2027-01-01:

| Module | Version | Licence |
| --- | --- | --- |
| `github.com/anthropics/anthropic-sdk-go/v2` | v2.27.0 | Apache-2.0 (#82 said MIT) |
| `github.com/bahlo/generic-list-go` | v0.2.0 | BSD-3-Clause |
| `github.com/buger/jsonparser` | v1.1.2 | MIT |
| `github.com/go-logr/logr` | v1.4.2 | Apache-2.0 |
| `github.com/go-logr/stdr` | v1.2.2 | Apache-2.0 |
| `github.com/invopop/jsonschema` | v0.14.0 | MIT |
| `github.com/pb33f/ordered-map/v2` | v2.3.1 | Apache-2.0 |
| `github.com/standard-webhooks/standard-webhooks/libraries` | v0.0.1 | MIT |
| `github.com/tidwall/gjson`, `match`, `pretty`, `sjson` | v1.18.0, v1.1.1, v1.2.1, v1.2.5 | MIT |
| `go.opentelemetry.io/otel`, `/metric`, `/trace` | v1.33.0 | Apache-2.0 |
| `go.opentelemetry.io/auto/sdk` | v1.1.0 | Apache-2.0 |
| `go.yaml.in/yaml/v4` | v4.0.0-rc.2 | MIT and Apache-2.0 |
| `golang.org/x/sync`, `golang.org/x/text` | v0.21.0, v0.39.0 (GO-2026-5970 is fixed there) | BSD-3-Clause |

All are on the licence list of AGENTS.md. The example repository's `go.mod` is the source of truth for later
versions.

## Consequences

### Positive

- The example can be forked and read on its own, and it uses only public parts of Angelia.
- Text in a release note that tries to steer the model can at most change files of the target directory, in a
  draft pull request that a person reviews.

### Negative

- One more repository with its own CI, dependencies and releases to follow.
- The live demo needs a GitHub App, an API token and a reachable instance, which only the maintainer can set up.

### Open questions

- Whether the example should become a GitHub Action in `angelia-dev/actions`.

## Alternatives considered

- **A nested module in `angelia/examples/`.** A scheduled bot that opens pull requests in the core repository is
  noise, and its workflow needs write permissions there.
- **Claude Agent SDK or `claude-code-action`.** Commercial terms that are not on the licence list, shell and file
  tools by default, and hard to test offline.
- **A long-running SSE consumer.** Needs a host that stays up, for no gain when polling every hour.
- **Give the model a shell or `gh`.** A hostile release note could then push code or leak a token.
- **No file edits, only a version bump by the program.** Safer, but not a migration.

## References

- angelia-dev/angelia#82 and the pull requests of `angelia-dev/agent-example`
- [mcp.md](../mcp.md), [ADR 0030](0030-api-tokens.md), [ADR 0036](0036-release-notes-on-source-version.md)
