// Package githubrelease is the "github-release" Source: it lists the
// releases of a GitHub (or GitHub Enterprise) repository.
//
// Target coordinates: {"repo": "owner/name"}. A repository that was renamed is
// still served through GitHub's 301 redirect, which is followed, but the
// stored coordinate goes stale until it is edited.
//
// # Requests and rate limit
//
// Each check first probes page 1 of the tags listing,
// GET {base}/repos/{owner}/{repo}/tags?per_page=100, with the stored tags ETag
// (FetchState.ETag, sent as If-None-Match; FetchState.LastModified holds its
// Last-Modified). The tags listing carries no counters (download counts,
// reactions), so an unchanged repository answers 304 however popular it is.
// A 304 to an authenticated request does not count against GitHub's rate
// limit (anonymous ones are charged), which is what lets one token watch
// thousands of repositories (ADR 0046).
//
// The releases listing, GET {base}/repos/{owner}/{repo}/releases?per_page=100,
// is read (page 1 conditionally with its own ETag, kept in the cursor) only
// when one of these holds:
//
//   - the tags probe answered 200: a tag was added, removed or moved;
//   - a pending tag is waiting: a tag that appeared on page 1 of the tags
//     listing has no published release yet, and was first seen less than
//     72 hours ago (CI that pushes the tag and creates the release minutes
//     later; a draft on an existing tag published later). It leaves the set
//     once a published release with that tag is decoded, or after 72 hours;
//   - the releases listing went unread for 6 hours (the slow lane: it bounds
//     the delay for a tag below page 1 of a repository with more than 100
//     tags, or a draft published more than 72 hours after its tag);
//   - the daily full rescan is due (below);
//   - there is no tags ETag yet, or the probe failed or answered 404.
//
// A probe refused for the rate limit or the token (429, 403, 401, or any
// status with a reset time) is returned as is, without the releases read. List returns NotModified when the probe
// answered 304 and nothing above holds, or when the releases read answered
// 304. Later pages are fetched without validators.
//
// # Pagination and known versions
//
// FetchState.Cursor is JSON:
//
//	{"max_id":N,"full_at":unix,"rel_etag":"…","rel_at":unix,"tags":[hash,…],"pending":{"tag":unix}}
//
// max_id is the highest release id seen and full_at the time of the last full
// scan; rel_etag and rel_at are the releases page-1 ETag and the time of the
// last releases read; tags holds a 64-bit FNV-1a hash of each name on page 1
// of the tags listing (at most 100, about 2 KB of JSON); pending maps a
// pending tag to the time it was first seen (at most 100, the oldest dropped
// first; names over 256 bytes are left to the slow lane). When the probe's
// page holds fewer than 100 tags it is the whole listing, and a pending tag
// missing from it (deleted) leaves the set. A new target's first check marks
// no tag pending: with no previous probe, no tag can be told new. A cursor without
// tags and rel_at, written before ADR 0046 (a bare decimal number is read as
// max_id), has the releases ETag in FetchState.ETag: the first check moves it
// to rel_etag, sends the probe without validators, and marks no tag pending.
//
// Release ids only grow, so a page whose releases all have an id at or below
// max_id holds nothing new and pagination stops after it. The first page is
// always returned in full. A list that stops before the last page, for this
// reason or at maxPages, is marked source.Result.Partial (ADR 0048).
//
// GitHub sorts releases by created_at, which is the date of the tagged commit,
// so a release created later for an old tag can sit below a page that looks
// known. List therefore ignores the cursor and the releases ETag and walks
// every page (at most maxPages, 10 requests) when the last full scan is 24
// hours old or missing.
//
// Edits and deletions emit nothing (the notes and the prerelease flag are a
// snapshot taken when a version is first seen, and the known set never
// shrinks), so the probe not seeing an edit costs nothing.
//
// # Release notes
//
// The list response already carries each release's body (GitHub-flavoured
// Markdown, null when empty), so List decodes it at no cost: no extra
// request, no extra byte, and a 304 stays free. The body becomes
// source.Version.Notes with format "markdown", built by source.NewNotes:
// line endings are normalised, control characters and HTML comments outside
// code fences are removed, and the text is cut to 16384 bytes at a character
// boundary with truncated set. A null, empty or blank body gives nil notes.
// The text is untrusted upstream content. It is a snapshot taken when the
// check first sees the version: editing the release later changes nothing
// (ADR 0036).
//
// # Tokens
//
// The token is read at request time from WithToken or WithTokenEnv; a
// configured but empty token is an error, not an anonymous request. It is sent
// only as an Authorization header, and only over https (or to a loopback
// host). It is held in a redacting type and never appears in an error or a
// log. The injected client is wrapped so that a redirect carrying the token
// to another host (including another port or a subdomain) or to plain http
// fails instead of being followed.
package githubrelease
