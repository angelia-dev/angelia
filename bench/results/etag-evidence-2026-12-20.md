# ETag evidence for the `github-release` source, 2026-12-20

Story: angelia-dev/angelia#228. Context: benchmark 3 (#64) measured a 60.35% ETag hit rate on
`GET /repos/{o}/{r}/releases?per_page=100&page=1` over 11,076 checks of 2,000 real repositories.
This file records what could be checked from an agent sandbox on 2026-12-20 (07:36 to 07:46 UTC),
and what still has to be measured on the benchmark machine. Public data only; no token is recorded.

## What could not be measured here

The sandbox's egress reaches only the project's own repositories. Every request for a third-party
repository (`cli/cli`, `prometheus/prometheus`, `neovim/neovim`, `astral-sh/uv`,
`kubernetes/kubernetes`) got a 403 from the sandbox before reaching GitHub, with or without a token,
and so did the Atom feed (`https://github.com/{o}/{r}/releases.atom`). **The cause of the 60% is
therefore not confirmed with third-party data yet.** The probe in the last section is what the
benchmark machine has to run (AC 1 of #228 says live probing happens there anyway).

## What was measured on `angelia-dev/angelia`

8 releases (6 drafts, 2 published), 15 assets each, a few downloads in total. About 17 requests
reached GitHub (the others were refused before leaving the sandbox).

| Request | Answer | ETag / notes |
|---|---|---|
| `releases?per_page=100&page=1` | 200, 231,085 bytes, no `Last-Modified` | weak `W/"0f58…675d"` |
| same, `If-None-Match` set to that weak ETag, 4 times over 9 minutes | 304 each time | returned in strong form `"0f58…675d"`; `X-RateLimit-Used` did not move on a 304 |
| same, `If-None-Match` set to the **strong** form (what a 304 hands back) | 304 | GitHub accepts both forms, so storing the 304's ETag is fine |
| `releases?per_page=1` | 200 | a different ETag (`W/"ddc2…e0ba"`): the ETag covers the page as served, per `per_page` |
| `releases/latest` | 200, then 304 on `If-None-Match` 6 minutes later | has `Last-Modified`; returns `v0.2.0`, never a prerelease or a draft |
| `tags?per_page=100` | 200, 3,393 bytes, then 304 6 minutes later | has `Last-Modified`; entries are only `name`, `commit`, `node_id`, `tarball_url`, `zipball_url` |

Observations that matter for the ADR:

1. **The ETag is stable when nothing changes.** Four conditional requests over 9 minutes all got a
   304, on all three endpoints. A repository with no activity does give a 304, so the 60% is not an
   ETag-handling bug in the source (weak/strong forms are both accepted).
2. **The releases listing is large and full of counters.** Each release object carries
   `mentions_count`, an `author` object (19 fields), `reactions` once anyone reacts, and an `assets`
   array whose entries carry `download_count`, `updated_at`, `state` and an `uploader` object. The
   tags listing carries no counter at all.
3. **The download experiment did not move the counter.** One asset of `v0.2.0` (`checksums.txt`,
   id 752113698) was downloaded through `GET /repos/{o}/{r}/releases/assets/{id}`
   (`Accept: application/octet-stream`). Eight minutes later its `download_count` was still 3 and
   the listing still answered 304. Either an API download is not counted, or the counter is updated
   with a delay of more than 8 minutes. This neither confirms nor refutes the hypothesis: it has to
   be measured on popular repositories, where the counters move every hour.
4. **With a token that has push access, drafts are listed first.** The 6 drafts (including
   `v0.1.0` and `v0.1.1`, older than the published `v0.2.0`) come before the 2 published releases.
   The benchmark token is public read-only and sees no drafts, but an operator's personal token can.
   A probe that reads only the first N releases misses a new release when N drafts sit above it.
5. **Tags can exist with no published release.** `v0.3.0-rc.1` to `rc.4` are tags whose releases
   are still drafts. Publishing such a draft changes the releases listing, not the tags listing.
6. `Vary` includes `Authorization`, so an ETag is only valid for the same token (or the same
   anonymous client). Cache headers are `private, max-age=60`.

## The probe to run on the benchmark machine

Run before the benchmark re-run, with `ANGELIA_BENCH_GITHUB_TOKEN`, on a stratified sample of
`bench/github/repos.txt` (for example 25 repositories from each of the four buckets, 100 in all):

1. Round 1: for each repository, `GET` with the token and save headers and body for
   `releases?per_page=100&page=1`, `releases?per_page=10`, `releases/latest` and `tags?per_page=100`.
2. Round 2, one hour later (the default interval): the same four requests with `If-None-Match` set
   to the round-1 ETag. Record 304 or 200 per endpoint.
3. For each 200 on the releases listing where the set of `(id, tag_name, draft, prerelease)` is
   unchanged (no new release), diff the two bodies with `jq` and count which paths changed
   (`.[].assets[].download_count`, `.[].reactions`, `.[].mentions_count`, `.[].author`, others).
4. Keep a few such body pairs (public data) as recorded fixtures under
   `internal/source/githubrelease/testdata/` for the implementation's tests.

Cost: 400 requests a round, at most 800 charged if nothing answered 304; well inside one hour of the
token's budget. The figures to report: per bucket and per endpoint, the share of 304 in round 2,
and the changed paths of step 3.
