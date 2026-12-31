# ADR 0046: The `github-release` source probes the tags listing conditionally and reads the releases listing only when a tag changed, a new tag has no release yet, or 6 hours have passed

- **Status:** Accepted (2026-12-20, maintainer, with the recommended answers to Q1–Q4; step 1 measured on 2026-12-31,
  [results](../../bench/results/etag-probe-2026-12-31.md): the tags probe stands, and the slow lane costs about 0.07 charged request per hourly check; the benchmark re-run is
  still to come)
- **Date:** 2026-12-20
- **Story:** angelia-dev/angelia#228

## Context

Benchmark 3 (#64, [results](https://github.com/angelia-dev/angelia/issues/64#issuecomment-6749905953))
watched 2,000 real repositories for 6.5 hours on one token. The budget held (no 403 or 429, 3,779
charged requests in the busiest hour), but only **60.35%** of the 11,076 checks after the first
cycle got a 304. In the same window GitHub answered 4,497 2xx and 13 5xx, so a check cost about
**0.41 charged requests** on average. The maintainer judged #64 by the budget and opened #228 to
raise the hit rate (2026-11-09).

How the source works today ([githubrelease](../../internal/source/githubrelease/doc.go)): each check
sends `GET /repos/{o}/{r}/releases?per_page=100&page=1` with the stored ETag. A 304 ends the check
and costs nothing (GitHub does not charge an authenticated 304,
[bench/README.md](../../bench/README.md#budget-math)). A 200 is decoded, and later pages are read
until one holds only known release ids. Once every 24 hours the validators and the cursor are
ignored and every page is read (at most 10), because GitHub sorts by `created_at`, the date of the
tagged commit.

**The likely cause** is that the listing's ETag covers the whole page as served. That page holds up
to 100 releases with counters that move without a release: each asset's `download_count`,
`reactions`, `mentions_count`, nested `author` and `uploader` objects. The evidence collected for
this ADR ([bench/results/etag-evidence-2026-12-20.md](../../bench/results/etag-evidence-2026-12-20.md))
shows that:

- the ETag is stable when nothing changes (on our own repository, four 304s in 9 minutes on the
  releases listing, and one each on `releases/latest` and `tags`), so the source's ETag handling is
  not at fault;
- the releases page is large (231 KB for 8 releases with 15 assets) and full of counters, while
  the tags page (3.4 KB) carries only `name`, `commit`, `node_id` and the archive URLs;
- `releases/latest` and `tags` both answer 304 on an unchanged repository, and also send
  `Last-Modified`;
- with a token that has push access, drafts are listed first, above older published releases;
- tags can exist without a published release (our own `v0.3.0-rc.*` are drafts).

The cause is **not confirmed on third-party repositories yet**: the agent sandbox could not reach
them, and the attempt to move a `download_count` on our own repository did not change it within
8 minutes. The probe described in the evidence file runs on the benchmark machine first (step 1 of
the decision).

What matters for correctness, from earlier decisions:

- The known set never shrinks ([ADR 0010](0010-diff-engine-known-set-and-baseline.md)), so a
  deleted release changes nothing downstream.
- Notes are a snapshot taken when a version is first seen
  ([ADR 0036](0036-release-notes-on-source-version.md)), and so is the prerelease flag in practice.
  Editing a release later does not emit anything.
- So the only correctness requirement is: **see every new published release (including
  prereleases) within about one check interval**, plus the 24-hour bound that already exists for a
  release created for an old tag. Drafts are never versions.

The [Source contract](../architecture.md#33-source-plugins-detect) gives each source an opaque
`FetchState{ETag, LastModified, Cursor}` and lets `List` return `NotModified` when it can prove
nothing changed. Any option below fits it: no interface change and no core change.

## Decision

1. **Measure first, on the benchmark machine.** Before the implementation PR, run the probe of the
   [evidence file](../../bench/results/etag-evidence-2026-12-20.md#the-probe-to-run-on-the-benchmark-machine)
   on 100 repositories (25 per bucket): round-2 304 rate per endpoint (`releases?per_page=100`,
   `releases?per_page=10`, `releases/latest`, `tags?per_page=100`) and the JSON paths that changed in
   listings that answered 200 without a new release. Record the figures on #228 and keep a few body
   pairs as fixtures. Add a round 3, 6 hours after round 1: `releases?per_page=100` with the
   round-1 ETag, which gives the slow lane's 200 rate after 6 hours. If `releases?per_page=10`
   reaches a round-2 304 rate of 90% or more there, use option B below instead (it opens no new kind
   of gap: it narrows page 1 from 100 to 10 releases; the daily rescan still bounds the rest);
   otherwise go on with this decision.

2. **Probe: the tags listing, conditionally.** Each check first sends
   `GET /repos/{o}/{r}/tags?per_page=100` (page 1) with the stored tags ETag. It is kept in
   `FetchState.ETag`, and `FetchState.LastModified` holds the tags listing's `Last-Modified`; the
   releases listing's ETag moves into the cursor.

3. **Read the releases listing** (page 1 conditionally with its own ETag, then pages as today)
   when any of these holds, and only then:
   - the tags probe answered 200 (a tag was added, removed or moved);
   - the cursor holds a **pending tag**: a tag that appeared on page 1 of the tags listing since the
     previous probe and has no published release yet, first seen less than 72 hours ago (this
     covers CI that pushes the tag and creates the release minutes later, and a draft created on an
     existing tag and published later; publishing a draft whose tag does not exist yet creates the
     tag, which the probe sees). A pending tag leaves the set when it is **seen**: a published
     release with that `tag_name` is on a releases page decoded by this source. A releases 304
     decodes nothing, so the tag stays pending (each check then sends one conditional releases
     read, free when it answers 304). It also leaves the set at 72 hours;
   - the releases listing was last read 6 hours ago or more (**the slow lane**: it bounds the
     delay for what the probe cannot see, such as a new tag that sorts below page 1 of a
     repository with more than 100 tags, which is typical of maintenance lines like
     `kubernetes v1.29.x`, or a draft on an existing tag published more than 72 hours after it);
   - the daily full rescan is due (unchanged: every page, no validators);
   - there is no tags ETag yet, or the tags probe failed or answered 404.

   An empty tags list is not a condition: a repository without tags has no published release, so
   its releases listing is read only on the daily full rescan.

4. **`NotModified`** is returned only when the tags probe answered 304 and none of the conditions
   of step 3 holds, or when the releases listing was read and answered 304. A 304 on the tags probe
   with a pending tag reads the releases listing, which is usually a 304 too when only CI lag is in
   play.

5. **Cursor.** The cursor JSON gains `rel_etag` (the releases page-1 ETag), `rel_at` (unix time of
   the last releases read), `tags` (a 64-bit hash of each name on page 1 of the tags listing, to find
   new names; at most 100 entries) and `pending` (tag name to first-seen unix time). Old cursors
   still parse: with no `tags` field, the stored `FetchState.ETag` is the releases ETag and moves to
   `rel_etag`; the first check sends the tags probe without validators and the releases read with
   `rel_etag`, records both, and marks no tag pending.

6. **Metric for the re-run.** Benchmark 3 is judged on **charged requests per check** after the
   first cycle: the window's charged responses (every class but 304) divided by its checks (ok +
   not_modified + error). Target: **≤ 0.10** (the equivalent of a 90% hit rate at one request per
   check). Today's figure is about 0.41. The report also gives the ETag hit rate (as information,
   now "checks that cost nothing") and **sent requests per check**, which must stay under 1.5 so
   that angelia's own limiter for api.github.com (4,990/h, every request counted, 304 included)
   keeps 2,000 repositories at one hour well inside its budget. The harness adds the two per-check
   figures to `report.md` and `report.json`.

## Consequences

### Positive

- The probe's body has no counters, so a repository without new tags answers 304 however popular
  its downloads are. Expected cost: about 2 charged requests per tag change, plus the slow lane: one
  conditional releases read every 6 hours. Its 200 rate after 6 hours is at least the 1-hour figure
  (0.41), so it costs 0.07 to about 0.17 per check at one hour, plus pending windows. Step 1
  measures the 6-hour rate; the re-run gives the figure.
- The probe body is small (a few KB against hundreds), which also cuts decode work and bandwidth.
- No contract change: `FetchState` stays opaque, the cursor format is internal and backward
  compatible, and the core sees the same `Result`.
- The same pattern applies to the PyPI and npm release-notes lookups of
  [ADR 0045](0045-release-notes-for-pypi-and-npm-from-the-declared-github-repository.md) if they ever
  need it.

### Negative

- **A new correctness gap, bounded at 6 hours** instead of one interval: a release whose tag sorts
  below page 1 of the tags listing (repositories with more than 100 tags; GitHub's tags listing has
  no creation order, see [githubtag](../../internal/source/githubtag/doc.go)), and a draft created on
  an existing tag and published more than 72 hours after that tag was pushed. Today both are seen at
  the next check.
- **It does not raise how many repositories one instance can watch.** angelia's limiter for
  api.github.com counts every request sent, 304 included, so at one hour it allows about 5,000
  checks today and about 4,000 with this decision (1.1 to 1.3 sent per check). What the decision
  buys is GitHub budget left for the rest of the token's users (the notes lookups of ADR 0045, the
  operator's other tools) and headroom against the 403/429 that #64 guards against. See Q4.
- More requests sent: 1 per check plus a releases read when step 3 says so, about 1.1 to 1.3 per
  check; each repository that tags without releasing (some monorepos, nightly tags) pays a releases
  read on every check for 72 hours after each tag, never more than today's cost plus one probe
  (free when it answers 304).
- GitHub's listings answer `Vary: Authorization`: changing the source's token costs one charged 200
  per repository (both ETags start over).
- More state in the cursor (up to about 1 KB per target in `fetch_state_json`) and a more involved
  `List`: the tests need recorded tags and releases fixtures for every branch of step 3.
- The bench ETag hit rate changes meaning (a probe 304 counts as not modified), hence the move to
  charged requests per check.

### Decided with the maintainer (2026-12-20)

- **Q1, the slow lane: 6 hours.** The cost figures above are estimates, to be replaced by step 1's
  6-hour figure. If the ≤ 0.10 target is missed with 6 hours, keep 6 hours and set the target to the
  measured figure.
- **Q2, the pending window: 72 hours** (covers a draft reviewed over a weekend).
- **Q3, option B** replaces the tags probe if step 1 measures ≥ 90% round-2 304s for
  `releases?per_page=10`.
- **Q4, angelia's own limiter:** netguard keeps counting 304s. Weighting them is a separate story
  (sensitive path), opened only if the re-run needs more than about 4,000 repositories an hour on
  one token.

### Still open

- The cause is not confirmed on third-party repositories (step 1).
- GraphQL (option F) may be worth a separate budget later, once instances watch far more than 2,000
  repositories per token.
- The ≤ 0.10 target is checked against the measured 6-hour figure (Q1).

## Alternatives considered

Each is weighed on correctness (new releases, prereleases, drafts; edits and deletions emit nothing,
see Context), charged requests and the `Source` contract.

- **A. Keep the releases listing as the probe (today).** Correct: sees every new published release
  and prerelease at the next check. Cost about 0.41 charged per check on the benchmark list; the
  budget holds at 2,000 repositories and one hour; GitHub's 5,000 would be reached near 12,000
  repositories, but angelia's own limiter (every request counted, 304 included) stops at about
  5,000 checks an hour first. Kept as the fallback path inside the decision.
- **B. The releases listing with a smaller page (`per_page=10`) as the conditional probe, the full
  listing only on a 200.** Correct as today, except that with a push-access token 10 drafts above
  the newest release would hide it (drafts are listed first; rare). It helps only if the moving
  counters sit mostly on older releases; the newest releases are the most downloaded, so a popular
  repository with assets probably still answers 200. It opens no new kind of gap (it narrows page 1
  from 100 to 10 releases; the daily rescan still bounds the rest). Chosen only if step 1 measures
  ≥ 90%.
- **C. `releases/latest` as the probe.** Its ETag covers one release, but the one with the most
  downloads, and it never returns a prerelease or a draft: a new prerelease would not change it.
  Rejected on correctness.
- **D. Page-1 fingerprint.** On a 200, hash `(id, tag_name, draft, prerelease, published_at)` of
  page 1 and return `NotModified` when it equals the stored hash, skipping decode and diff. Fully
  correct, but the 200 is still charged, so the budget does not move; it would only make the hit
  rate look better. Rejected as the fix; it can be added cheaply inside the releases read if
  profiling ever shows decode cost.
- **E. The releases Atom feed (`https://github.com/{o}/{r}/releases.atom`) as the probe.** Probably
  no counters and includes prereleases, but: it is on `github.com`, not the API (a new host for the
  netguard budget and the SSRF allowlist, which needs the maintainer), it is anonymous (no private
  repositories, GitHub Enterprise needs a session), its rate limits are undocumented, and its ETag
  behaviour could not be checked (the sandbox could not reach it). Rejected for now; it can be
  measured in step 1 if the maintainer wants a comparison.
- **F. GraphQL** (`repository.releases(first: 10, orderBy: CREATED_AT)` with only the needed
  fields). No counters and exactly the fields needed, but no conditional requests: every check costs
  1 point of the separate GraphQL budget (5,000 points per hour), so it scales no better than A
  without 304s; it also needs a token on every call. Rejected.
- **G. The tags listing alone, without the pending set or the slow lane.** Cheapest, but misses a
  release created a few minutes after its tag (the usual CI flow) until the daily rescan: up to
  24 hours. Rejected on correctness; the decision adds the two safety nets to it.
- **H. Repository events** (`GET /repos/{o}/{r}/events`, built for polling with ETags). Stars,
  issues and pushes are events too, so the ETag of a popular repository moves all the time.
  Rejected.

## What the re-run on the benchmark machine needs

- `ANGELIA_BENCH_GITHUB_TOKEN` (public read-only, as before), the committed
  `bench/github/repos.txt`, and a fresh rate-limit window (the harness waits for one).
- Step 1's probe first (about 900 requests: rounds 1 and 2 within an hour, round 3 six hours after
  round 1), then the implementation merged, then
  `caffeinate -i make bench-github` for 24 hours (a 6.5-hour run already showed the steady state; a
  run of at least 7 hours sees each repository's slow lane at least once after the first cycle).
- The report's new figures: charged and sent requests per check after the first cycle, the ETag
  hit rate as information, 403/429 and the busiest hour as before.

## References

- angelia-dev/angelia#228, #64 (results comment), PR #227.
- [bench/results/etag-evidence-2026-12-20.md](../../bench/results/etag-evidence-2026-12-20.md).
- [bench/README.md, benchmark 3 and budget math](../../bench/README.md#benchmark-3-github-on-one-token).
- [architecture.md §3.3](../architecture.md#33-source-plugins-detect), [ADR 0006](0006-source-target-and-fetchstate.md),
  [ADR 0010](0010-diff-engine-known-set-and-baseline.md), [ADR 0036](0036-release-notes-on-source-version.md).
- GitHub docs: [conditional requests](https://docs.github.com/en/rest/using-the-rest-api/best-practices-for-using-the-rest-api#use-conditional-requests-if-appropriate),
  [rate limits](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api),
  [list releases](https://docs.github.com/en/rest/releases/releases#list-releases),
  [list repository tags](https://docs.github.com/en/rest/repos/repos#list-repository-tags).
