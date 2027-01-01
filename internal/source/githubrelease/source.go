package githubrelease

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/angelia-dev/angelia/internal/netguard"
	"github.com/angelia-dev/angelia/internal/source"
	"github.com/angelia-dev/angelia/internal/source/internal/apiclient"
	"github.com/angelia-dev/angelia/internal/source/internal/ghapi"
)

// Kind is the registry key of this source.
const Kind = "github-release"

// DefaultBaseURL is the GitHub.com API. For GitHub Enterprise use
// "https://HOST/api/v3".
const DefaultBaseURL = ghapi.DefaultBaseURL

const (
	defaultPageSize = 100
	// maxPages bounds a first fetch of a repository with a huge history.
	maxPages = 10
)

// secret hides a token from fmt, slog and JSON. The alias is kept for
// secret_test.go.
type secret = apiclient.Secret

// Option configures a Source.
type Option func(*Source)

// WithToken sets a fixed API token. A blank token makes List fail.
func WithToken(token string) Option {
	return func(s *Source) { s.tok = apiclient.FixedToken(token) }
}

// WithTokenEnv reads the token from the environment variable name on every
// List call (so a rotated token is picked up). If the variable is unset,
// empty or blank, List fails rather than silently falling back to the 60
// requests per hour anonymous limit.
func WithTokenEnv(name string) Option {
	return func(s *Source) { s.tok = apiclient.EnvToken(name) }
}

// WithPageSize overrides the page size (default 100, GitHub's maximum).
func WithPageSize(n int) Option {
	return func(s *Source) {
		if n > 0 && n <= defaultPageSize {
			s.pageSize = n
		}
	}
}

// WithClock overrides the clock used for the periodic full rescan.
func WithClock(now func() time.Time) Option {
	return func(s *Source) { s.now = now }
}

// Source implements source.Source for GitHub releases. It is safe for
// concurrent use.
type Source struct {
	api      *ghapi.Client
	tok      apiclient.Token
	pageSize int
	now      func() time.Time
}

var _ source.Source = (*Source)(nil)

// New returns a Source that sends requests to baseURL (DefaultBaseURL if
// empty) with hc, normally the netguard client. hc must not be nil. An
// invalid baseURL, or a token with a plain-http non-loopback base URL, does
// not panic: List returns the error.
//
// New works on a shallow copy of hc whose CheckRedirect refuses to follow a
// redirect that would carry the token to another host or to plain http
// (net/http only compares host names, so it would keep the header across
// ports and subdomains).
func New(baseURL string, hc *http.Client, opts ...Option) *Source {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	s := &Source{
		pageSize: defaultPageSize,
		now:      time.Now,
	}
	for _, o := range opts {
		o(s)
	}
	s.api = ghapi.New(Kind, baseURL, hc, s.tok)
	return s
}

// Kind implements source.Source.
func (*Source) Kind() string { return Kind }

// parseRepo splits and checks the "repo" coordinate.
func parseRepo(t source.Target) (owner, name string, err error) {
	return ghapi.ParseRepo(Kind, t)
}

// Validate implements source.Source. It does no I/O.
func (*Source) Validate(t source.Target) error {
	_, _, err := parseRepo(t)
	return err
}

type apiRelease struct {
	ID          int64     `json:"id"`
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	HTMLURL     string    `json:"html_url"`
	Body        *string   `json:"body"` // GitHub-flavoured Markdown, null when empty
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	CreatedAt   time.Time `json:"created_at"`
	PublishedAt time.Time `json:"published_at"`
}

// fullRescanEvery is how often List ignores its cursor and validators and
// walks every page (at most maxPages requests), to catch releases GitHub
// lists below a page that looks known.
const fullRescanEvery = 24 * time.Hour

const (
	// tagsPageSize is the page size of the tags probe (GitHub's maximum).
	// Only page 1 is probed (ADR 0046).
	tagsPageSize = 100
	// slowLane is how long the releases listing may go unread while the
	// tags probe answers 304 (ADR 0046, Q1).
	slowLane = 6 * time.Hour
	// pendingWindow is how long a new tag without a published release keeps
	// the releases listing read on every check (ADR 0046, Q2).
	pendingWindow = 72 * time.Hour
	// maxPending bounds the pending set, and so the cursor, for a repository
	// that pushes many tags without releases. The oldest entries go first.
	maxPending = 100
	// maxPendingName is the longest tag name kept pending, in bytes; a longer
	// one is left to the slow lane, so the cursor stays bounded.
	maxPendingName = 256
)

// cursor is the JSON kept in FetchState.Cursor. A bare decimal number (the
// first format) is read as MaxID with no full scan recorded. A cursor
// without "tags" (written before ADR 0046) has the releases ETag in
// FetchState.ETag.
type cursor struct {
	MaxID  int64 `json:"max_id"`
	FullAt int64 `json:"full_at"` // unix seconds of the last full scan
	// RelETag is the ETag of page 1 of the releases listing; RelAt the unix
	// seconds of the last releases read (a 304 included).
	RelETag string `json:"rel_etag,omitempty"`
	RelAt   int64  `json:"rel_at,omitempty"`
	// Tags are the FNV-1a 64-bit hashes of the names on page 1 of the tags
	// listing, sorted; null until a probe was read, when no tag can be told
	// new.
	Tags []uint64 `json:"tags"`
	// Pending maps a tag that appeared on page 1 of the tags listing and has
	// no published release yet to the unix seconds it was first seen.
	Pending map[string]int64 `json:"pending,omitempty"`
}

func parseCursor(c string) cursor {
	var cur cursor
	if c == "" {
		return cur
	}
	if json.Unmarshal([]byte(c), &cur) != nil {
		cur = cursor{}
		if n, err := strconv.ParseInt(c, 10, 64); err == nil {
			cur.MaxID = n
		}
	}
	return cur
}

func (c cursor) String() string {
	b, _ := json.Marshal(c) // a struct of ints, strings, slices and maps: cannot fail
	return string(b)
}

func hashTag(name string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(name))
	return h.Sum64()
}

// due reports whether at least d has passed since the unix time at, or at is
// in the future (a clock that went back).
func due(now, at int64, d time.Duration) bool {
	return now-at >= int64(d/time.Second) || at > now
}

// List implements source.Source.
//
// Each check first probes page 1 of the tags listing conditionally, and reads
// the releases listing only when a tag changed, a new tag has no published
// release yet, the releases listing went unread for 6 hours, the daily full
// rescan is due, or the probe could not tell (ADR 0046).
func (s *Source) List(ctx context.Context, t source.Target, st source.FetchState) (source.Result, error) {
	if s.api.Err() != nil {
		return source.Result{}, fmt.Errorf("github-release: %w", s.api.Err())
	}
	owner, name, err := parseRepo(t)
	if err != nil {
		return source.Result{}, err
	}
	repoRef := owner + "/" + name
	cur := parseCursor(st.Cursor)
	now := s.now().Unix()
	tagsV := netguard.Validators{ETag: st.ETag, LastModified: st.LastModified}
	if cur.Tags == nil && cur.RelAt == 0 {
		// Written before ADR 0046 (every later state has rel_at):
		// FetchState.ETag is the releases ETag.
		cur.RelETag, tagsV = st.ETag, netguard.Validators{}
	}
	next := cur
	next.Pending = maps.Clone(cur.Pending)
	if next.Pending == nil {
		next.Pending = map[string]int64{}
	}
	state := source.FetchState{ETag: tagsV.ETag, LastModified: tagsV.LastModified}

	// The probe. "read" collects the conditions of ADR 0046 step 3.
	read := tagsV.ETag == "" // no tags ETag yet
	var newTags []string
	probe, err := s.fetchTags(ctx, owner, name, tagsV)
	switch {
	case err != nil:
		if ctx.Err() != nil || stopAfterProbe(err) {
			return source.Result{}, fmt.Errorf("github-release %s: tags: %w", repoRef, err)
		}
		read = true // failed or 404: the releases read decides
	case probe.NotModified:
		state.ETag, state.LastModified = probe.Validators.ETag, probe.Validators.LastModified
	default:
		var tags []struct {
			Name string `json:"name"`
		}
		read = true // a tag was added, removed or moved
		if json.Unmarshal(probe.Body, &tags) != nil {
			break // an unreadable probe is a failed probe: keep its old state
		}
		state.ETag, state.LastModified = probe.Validators.ETag, probe.Validators.LastModified
		next.Tags = make([]uint64, 0, min(len(tags), tagsPageSize))
		names := make(map[string]bool, len(tags))
		for _, tg := range tags[:min(len(tags), tagsPageSize)] {
			h := hashTag(tg.Name)
			names[tg.Name] = true
			// With no previous probe, no tag is new: the first check marks
			// none pending.
			if cur.Tags != nil && tg.Name != "" && len(tg.Name) <= maxPendingName && !slices.Contains(cur.Tags, h) {
				newTags = append(newTags, tg.Name)
			}
			next.Tags = append(next.Tags, h)
		}
		slices.Sort(next.Tags)
		next.Tags = slices.Compact(next.Tags)
		if len(tags) < tagsPageSize {
			// The page is the whole listing: a pending tag missing from it
			// was deleted and stops calling for releases reads.
			maps.DeleteFunc(next.Pending, func(tg string, _ int64) bool { return !names[tg] })
		}
	}
	maps.DeleteFunc(next.Pending, func(_ string, at int64) bool { return due(now, at, pendingWindow) })
	full := due(now, cur.FullAt, fullRescanEvery)
	if len(next.Pending) > 0 || due(now, cur.RelAt, slowLane) || full {
		read = true
	}
	if !read {
		state.Cursor = next.String()
		return source.Result{NotModified: true, State: state}, nil
	}

	rel, err := s.readReleases(ctx, owner, name, cur, full)
	if err != nil {
		return source.Result{}, fmt.Errorf("github-release %s: %w", repoRef, err)
	}
	next.RelAt, next.MaxID, next.RelETag = now, rel.maxID, rel.etag
	if full {
		next.FullAt = now
	}
	for _, tg := range newTags {
		if _, ok := next.Pending[tg]; !ok {
			next.Pending[tg] = now
		}
	}
	maps.DeleteFunc(next.Pending, func(tg string, _ int64) bool { return rel.seen[tg] })
	trimPending(next.Pending)
	state.Cursor = next.String()
	if rel.notModified {
		return source.Result{NotModified: true, State: state}, nil
	}
	return source.Result{Versions: rel.versions, State: state, Partial: !rel.complete}, nil
}

// trimPending drops the oldest entries (then by name) beyond maxPending.
func trimPending(p map[string]int64) {
	if len(p) <= maxPending {
		return
	}
	names := slices.Collect(maps.Keys(p))
	slices.SortFunc(names, func(a, b string) int {
		if c := cmp.Compare(p[b], p[a]); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	for _, n := range names[maxPending:] {
		delete(p, n)
	}
}

// stopAfterProbe reports whether a failed probe ends the check without the
// releases read: GitHub refusing for its rate limit (a 429, a 403 — a
// secondary limit may carry no header — or any status with a reset time) or
// the token (401). The releases read would meet the same answer and only
// spend more of the budget.
func stopAfterProbe(err error) bool {
	var se *netguard.StatusError
	if !errors.As(err, &se) {
		return false
	}
	switch se.StatusCode {
	case http.StatusTooManyRequests, http.StatusForbidden, http.StatusUnauthorized:
		return true
	}
	return !se.RetryAt.IsZero()
}

// releasesRead is the outcome of one read of the releases listing.
type releasesRead struct {
	notModified bool
	etag        string // page 1's ETag
	versions    []source.Version
	maxID       int64
	seen        map[string]bool // tag names of the published releases decoded
	complete    bool            // the last page of the listing was read
}

// readReleases reads the releases listing: page 1 conditionally with the
// cursor's releases ETag, then later pages until one holds only known
// release ids. When full, it ignores the ETag and the known ids and walks
// every page (at most maxPages).
func (s *Source) readReleases(ctx context.Context, owner, name string, cur cursor, full bool) (releasesRead, error) {
	// GitHub sorts by created_at, which is the date of the tagged commit, so
	// a release created later for an old tag can sit below a page that looks
	// known. Once a day, ignore the cursor and the validators and walk
	// everything.
	known := cur.MaxID
	prev := netguard.Validators{ETag: cur.RelETag}
	if full {
		known, prev = 0, netguard.Validators{}
	}
	out := releasesRead{maxID: cur.MaxID, seen: map[string]bool{}}
	for page := 1; page <= maxPages; page++ {
		validators := netguard.Validators{}
		if page == 1 {
			validators = prev
		}
		res, err := s.fetchPage(ctx, owner, name, page, validators)
		if err != nil {
			return releasesRead{}, fmt.Errorf("page %d: %w", page, err)
		}
		if page == 1 {
			// Only page 1 is conditional. If it changed, a release was added,
			// edited or deleted, which shifts the later pages too, so page 2
			// is fetched unless page 1 already ends at known releases.
			out.etag = res.Validators.ETag
			if res.NotModified {
				out.notModified = true
				return out, nil
			}
		}
		var rels []apiRelease
		if err := json.Unmarshal(res.Body, &rels); err != nil {
			return releasesRead{}, fmt.Errorf("page %d: decode: %w", page, err)
		}
		allKnown := true
		for _, r := range rels {
			if r.Draft {
				continue
			}
			if r.ID > known {
				allKnown = false
			}
			out.maxID = max(out.maxID, r.ID)
			if r.TagName == "" || out.seen[r.TagName] {
				continue
			}
			out.seen[r.TagName] = true
			out.versions = append(out.versions, toVersion(r))
		}
		if len(rels) < s.pageSize {
			out.complete = true
			break
		}
		if known > 0 && allKnown {
			break
		}
	}
	return out, nil
}

func toVersion(r apiRelease) source.Version {
	pre := r.Prerelease
	published := r.PublishedAt
	if published.IsZero() {
		published = r.CreatedAt
	}
	md := map[string]any{"id": r.ID}
	if r.Name != "" {
		md["name"] = r.Name
	}
	var notes *source.Notes
	if r.Body != nil {
		// NewNotes cleans and cuts the text and copies the kept prefix, so
		// the decoded body (up to 125,000 characters) is not retained.
		notes = source.NewNotes("markdown", *r.Body)
	}
	return source.Version{
		Raw:         r.TagName,
		PublishedAt: published,
		Prerelease:  &pre,
		URL:         r.HTMLURL,
		NotesURL:    r.HTMLURL, // release notes are rendered on the release page
		Notes:       notes,
		Metadata:    md,
	}
}

func (s *Source) fetchTags(ctx context.Context, owner, name string, v netguard.Validators) (*netguard.Result, error) {
	u := fmt.Sprintf("%s/repos/%s/%s/tags?per_page=%d",
		s.api.Base(), url.PathEscape(owner), url.PathEscape(name), tagsPageSize)
	tok, err := s.tok.Get()
	if err != nil {
		return nil, err
	}
	return s.api.Get(ctx, u, v, tok, "repository not found")
}

func (s *Source) fetchPage(ctx context.Context, owner, name string, page int, v netguard.Validators) (*netguard.Result, error) {
	u := fmt.Sprintf("%s/repos/%s/%s/releases?per_page=%d&page=%d",
		s.api.Base(), url.PathEscape(owner), url.PathEscape(name), s.pageSize, page)
	tok, err := s.tok.Get()
	if err != nil {
		return nil, err
	}
	return s.api.Get(ctx, u, v, tok, "repository not found")
}
