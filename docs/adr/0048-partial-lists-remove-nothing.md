# ADR 0048: A source says when its list is partial, and a partial list removes nothing

- **Status:** Proposed
- **Date:** 2027-01-01
- **Story:** angelia-dev/angelia#340

## Context

[ADR 0010 §1](0010-diff-engine-known-set-and-baseline.md#decision) marks a known version as removed when a fetch no
longer lists it. It assumes that `Source.List` returns the **complete** list, and its open questions say that
sources which cannot do so need a flag "before removals are trusted". The flag was never added.

Several sources do not return the complete list:

| Source | When the list is partial |
|---|---|
| `github-release` | paging stops at the first page that holds only known releases (every check that reads the listing except the daily full scan), or after 10 pages |
| `gitlab-release` | paging stops at the first page that holds a known release, or after 10 pages |
| `github-tag` | after 10 pages |
| `maven` | more than 10,000 versions in the metadata: the oldest are dropped |

On the production instance, the versions below the first page of `cli/cli` (116) and
`home-assistant/core` (up to 900) were marked removed on an ordinary check, and marked returned by the next
full scan. No event is emitted for either, but the effects are visible:

- removed versions are left out when the greatest known version is computed, so `previous`, `bump` and
  `backport` of a new version can be wrong when the greatest version sits below the first page;
- the versions API and MCP show versions as removed that upstream still lists;
- the log reports removals and returns that never happened.

## Decision

1. **`source.Result` gets `Partial bool`.** It is true when `Versions` may miss versions that upstream still
   lists. A source sets it unless it has read the end of the upstream list. The zero value means "complete",
   which is what every other source returns.
2. **A partial list removes nothing.** `diff.Compute` still adds new versions, reports yank changes and clears
   `removed_at` of versions listed again. It marks no absent version as removed. Only a complete list does.
3. **The four sources above set it** in the cases of the table. `crates`, `npm`, `pypi`, `go-proxy`, `oci`,
   `http-json` and `http-regex` return the complete list or fail, so they do not change.
4. **Nothing is migrated.** A version wrongly marked removed is repaired (`returned`, no event) by the next list
   that holds it, at the latest the next daily full scan, if it is within the page bound.

This completes ADR 0010 §1; the rest of ADR 0010 stands. The plugin wire format does not change: a plugin's
list is taken as complete, as today.

## Consequences

### Positive

- `previous`, `bump` and `backport` no longer depend on how many pages the last check read.
- A removal in the log or the API means that a complete list did not hold the version.

### Negative

- A release deleted upstream is noticed by the daily full scan, not by the next check, for `github-release` and
  `gitlab-release` projects of more than one page.
- A project with more releases than 10 pages hold (1,000 on GitHub) never gives a complete list. Its removals
  are never noticed, and a version beyond the bound that was wrongly marked removed before this change stays so.
  Before, such removals could not be told from the false ones.

### Open questions

- Whether plugins need the flag. It would be an addition to the plugin contract, and the plugin track comes
  after 1.0.

## Alternatives considered

- **`Complete bool`, as ADR 0010 suggested.** Its zero value means "partial", so a source that forgets it would
  silently never report a removal, and every complete source would have to change.
- **Merge the known versions into the list inside each source.** A source would need the known set, which
  `List` does not get, or a cursor that holds up to 1,000 tags.
- **Only remove versions newer than the oldest one listed.** This would notice a deletion on page 1 at once,
  but GitHub sorts by the commit date of the tag, so "older" cannot be told from the list.
- **Read every page on every check.** Up to 10 requests per check for each watch, against the budget of
  [ADR 0046](0046-github-release-change-detection.md).

## References

- angelia-dev/angelia#340
- [ADR 0010](0010-diff-engine-known-set-and-baseline.md), [architecture.md §3](../architecture.md#3-component-view)
- `internal/source/source.go`, `internal/diff/diff.go`
