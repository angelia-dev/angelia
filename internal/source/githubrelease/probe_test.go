package githubrelease_test

// Tests of ADR 0046: the tags probe, the pending tags, the slow lane and the
// cursor's backward compatibility.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/angelia-dev/angelia/internal/source"
	"github.com/angelia-dev/angelia/internal/source/githubrelease"
)

// probeCursor is the cursor as these tests read it.
type probeCursor struct {
	MaxID   int64            `json:"max_id"`
	FullAt  int64            `json:"full_at"`
	RelETag string           `json:"rel_etag"`
	RelAt   int64            `json:"rel_at"`
	Tags    []uint64         `json:"tags"`
	Pending map[string]int64 `json:"pending"`
}

func readCursor(t *testing.T, st source.FetchState) probeCursor {
	t.Helper()
	var c probeCursor
	if err := json.Unmarshal([]byte(st.Cursor), &c); err != nil {
		t.Fatalf("cursor %q: %v", st.Cursor, err)
	}
	return c
}

// clockSource is a source on f with a clock the test moves.
type clockSource struct {
	*githubrelease.Source
	now time.Time
}

func newClockSource(t *testing.T, f *fakeUpstream, opts ...githubrelease.Option) *clockSource {
	t.Helper()
	cs := &clockSource{now: fixedNow()}
	opts = append([]githubrelease.Option{githubrelease.WithToken(secretToken), githubrelease.WithClock(func() time.Time { return cs.now })}, opts...)
	cs.Source, _ = newSource(t, f, opts...)
	return cs
}

// check runs one List after d, with f's records reset first.
func (cs *clockSource) check(t *testing.T, f *fakeUpstream, d time.Duration, st source.FetchState) source.Result {
	t.Helper()
	cs.now = cs.now.Add(d)
	f.reset()
	res, err := cs.List(t.Context(), valid, st)
	if err != nil {
		t.Fatalf("List at +%v: %v", d, err)
	}
	return res
}

func statuses(rs []reqRecord) []int {
	var out []int
	for _, r := range rs {
		out = append(out, r.Status)
	}
	return out
}

func release(id int, tag string, draft, pre bool) string {
	return fmt.Sprintf(`{"id": %d, "tag_name": %q, "name": %q, "html_url": "https://github.com/example/tool/releases/tag/%s", "draft": %t, "prerelease": %t, "created_at": "2026-10-30T09:00:00Z", "published_at": "2026-10-30T09:05:00Z", "body": "notes"}`,
		id, tag, tag, tag, draft, pre)
}

// The first check reads both listings and stores the tags ETag in
// FetchState.ETag, the releases ETag in the cursor, and no pending tag.
func TestFirstCheckReadsBothListings(t *testing.T) {
	f := newFake(t, "")
	s := newClockSource(t, f)
	res := s.check(t, f, 0, source.FetchState{})
	if res.NotModified || len(res.Versions) != 5 {
		t.Fatalf("first = %+v, want 5 versions", res)
	}
	tr, rr := f.tagRecords(), f.records()
	if len(tr) != 1 || tr[0].IfNoneMatch != "" || tr[0].PerPage != 100 || len(rr) != 1 {
		t.Fatalf("tags %+v, releases %+v; want one unconditional tags probe (per_page=100) and one releases page", tr, rr)
	}
	c := readCursor(t, res.State)
	if !strings.HasPrefix(res.State.ETag, `W/"tags-`) || c.RelETag != `W/"rev0"` || c.RelAt != fixedNow().Unix() || len(c.Tags) != 5 || len(c.Pending) != 0 {
		t.Errorf("state = %+v, cursor %+v", res.State, c)
	}
}

// A 304 on the tags probe, with nothing pending and the slow lane not due,
// ends the check: no releases request.
func TestTagsNotModifiedSkipsReleases(t *testing.T) {
	f := newFake(t, "")
	s := newClockSource(t, f)
	first := s.check(t, f, 0, source.FetchState{})
	second := s.check(t, f, time.Hour, first.State)
	if !second.NotModified || len(second.Versions) != 0 || second.State != first.State {
		t.Fatalf("second = %+v, want NotModified with the same state %+v", second, first.State)
	}
	if rr, tr := f.records(), f.tagRecords(); len(rr) != 0 || len(tr) != 1 || tr[0].IfNoneMatch != first.State.ETag || tr[0].Status != http.StatusNotModified {
		t.Errorf("releases %+v, tags %+v; want the tags probe's 304 alone", rr, tr)
	}
}

// Editing a release (its body, its counters) changes the releases ETag but
// not the tags listing: it is not read until the slow lane (ADR 0036: an
// edit emits nothing anyway).
func TestEditWithoutTagChangeIsNotRead(t *testing.T) {
	f := newFake(t, "")
	s := newClockSource(t, f)
	first := s.check(t, f, 0, source.FetchState{})
	f.replace(2, release(104, "v2.0.0", false, false)) // the body changes
	res := s.check(t, f, time.Hour, first.State)
	if !res.NotModified || len(f.records()) != 0 {
		t.Errorf("after an edit: %+v, releases requests %+v; want NotModified without a releases read", res, f.records())
	}
}

// A new tag with its release (the usual flow, prereleases included) is read
// at the next check.
func TestChangedTagsReadReleases(t *testing.T) {
	f := newFake(t, "")
	s := newClockSource(t, f)
	first := s.check(t, f, 0, source.FetchState{})
	f.addRelease([]byte(release(108, "v3.0.0-beta.1", false, true)), true)
	res := s.check(t, f, time.Hour, first.State)
	if res.NotModified {
		t.Fatal("NotModified after a new tag with its release")
	}
	rr := f.records()
	if len(rr) != 1 || rr[0].IfNoneMatch != `W/"rev0"` || rr[0].Status != http.StatusOK {
		t.Errorf("releases requests %+v, want page 1 sent with the stored releases ETag, answered 200", rr)
	}
	v := versionsByRaw(res.Versions)["v3.0.0-beta.1"]
	if v.Prerelease == nil || !*v.Prerelease {
		t.Errorf("new prerelease = %+v", v)
	}
	c := readCursor(t, res.State)
	if res.State.ETag == first.State.ETag || c.RelETag != `W/"rev1"` || c.MaxID != 108 || len(c.Pending) != 0 || len(c.Tags) != 6 {
		t.Errorf("state %+v cursor %+v", res.State, c)
	}
}

// CI pushes the tag, then creates the release minutes later: the tag is
// pending, each check reads the releases listing (a free 304 meanwhile),
// and the release is seen as soon as it exists.
func TestNewTagWithoutReleaseIsPending(t *testing.T) {
	f := newFake(t, "")
	s := newClockSource(t, f)
	first := s.check(t, f, 0, source.FetchState{})

	f.addTag("v3.0.0", false)
	r1 := s.check(t, f, time.Hour, first.State)
	if !r1.NotModified || !slices.Equal(statuses(f.records()), []int{http.StatusNotModified}) {
		t.Fatalf("tag without release: %+v, releases %v; want NotModified after a releases 304", r1, statuses(f.records()))
	}
	c := readCursor(t, r1.State)
	if at, ok := c.Pending["v3.0.0"]; !ok || at != s.now.Unix() || len(c.Pending) != 1 {
		t.Fatalf("pending = %v, want v3.0.0 first seen now", c.Pending)
	}

	// Still no release: the tags probe answers 304, the pending tag sends a
	// conditional releases read, which answers 304; the tag stays pending.
	r2 := s.check(t, f, 10*time.Minute, r1.State)
	if !r2.NotModified || !slices.Equal(statuses(f.tagRecords()), []int{http.StatusNotModified}) || !slices.Equal(statuses(f.records()), []int{http.StatusNotModified}) {
		t.Fatalf("still pending: %+v, tags %v, releases %v", r2, statuses(f.tagRecords()), statuses(f.records()))
	}
	if c := readCursor(t, r2.State); c.Pending["v3.0.0"] != readCursor(t, r1.State).Pending["v3.0.0"] {
		t.Errorf("pending first-seen time moved: %v", c.Pending)
	}

	// The release is created for the existing tag: the tags listing does
	// not change, the releases read sees it.
	f.addRelease([]byte(release(108, "v3.0.0", false, false)), false)
	r3 := s.check(t, f, 10*time.Minute, r2.State)
	if r3.NotModified || versionsByRaw(r3.Versions)["v3.0.0"].Raw != "v3.0.0" {
		t.Fatalf("release published: %+v", r3)
	}
	if c := readCursor(t, r3.State); len(c.Pending) != 0 {
		t.Errorf("pending = %v after the release was seen", c.Pending)
	}

	// Nothing pending any more: the probe's 304 ends the check.
	s.check(t, f, 10*time.Minute, r3.State)
	if len(f.records()) != 0 {
		t.Errorf("releases requests %+v after the pending tag was seen", f.records())
	}
}

// A draft on a tag is not a release: the tag stays pending until the draft
// is published.
func TestDraftOnNewTagStaysPendingUntilPublished(t *testing.T) {
	f := newFake(t, "")
	s := newClockSource(t, f)
	first := s.check(t, f, 0, source.FetchState{})
	f.addTag("v3.0.0", false)
	f.addRelease([]byte(release(108, "v3.0.0", true, false)), false)
	r1 := s.check(t, f, time.Hour, first.State)
	if r1.NotModified || versionsByRaw(r1.Versions)["v3.0.0"].Raw != "" {
		t.Fatalf("draft: %+v, want a read without the draft", r1)
	}
	if c := readCursor(t, r1.State); len(c.Pending) != 1 {
		t.Fatalf("pending = %v, want the draft's tag", c.Pending)
	}
	f.replace(0, release(108, "v3.0.0", false, false)) // published
	r2 := s.check(t, f, 2*time.Hour, r1.State)
	if versionsByRaw(r2.Versions)["v3.0.0"].Raw != "v3.0.0" {
		t.Fatalf("published draft not seen: %+v", r2)
	}
	if c := readCursor(t, r2.State); len(c.Pending) != 0 {
		t.Errorf("pending = %v", c.Pending)
	}
}

// A pending tag leaves the set 72 hours after it was first seen.
func TestPendingExpiresAfter72Hours(t *testing.T) {
	f := newFake(t, "")
	s := newClockSource(t, f)
	st := s.check(t, f, 0, source.FetchState{}).State
	f.addTag("nightly-2026-11-01", false)
	st = s.check(t, f, time.Hour, st).State // first seen at +1h
	for _, d := range []time.Duration{30 * time.Hour, 41*time.Hour + 59*time.Minute} {
		st = s.check(t, f, d, st).State
		if len(f.records()) == 0 {
			t.Fatalf("pending tag at %v: no releases read", s.now.Sub(fixedNow()))
		}
		if c := readCursor(t, st); len(c.Pending) != 1 {
			t.Fatalf("pending at %v = %v", s.now.Sub(fixedNow()), c.Pending)
		}
	}
	// +73h: 72 hours after first seen. The last read was 1 minute ago and
	// the last full scan less than 24 hours ago, so nothing calls for a read.
	res := s.check(t, f, time.Minute, st)
	if !res.NotModified || len(f.records()) != 0 {
		t.Errorf("after 72 hours: %+v, releases %+v; want the probe alone", res, f.records())
	}
	if c := readCursor(t, res.State); len(c.Pending) != 0 {
		t.Errorf("pending = %v after 72 hours", c.Pending)
	}
}

// The slow lane: the releases listing is read (conditionally) once it went
// unread for 6 hours, even when the tags probe answers 304.
func TestSlowLaneAfterSixHours(t *testing.T) {
	f := newFake(t, "")
	s := newClockSource(t, f)
	first := s.check(t, f, 0, source.FetchState{})
	st := s.check(t, f, 5*time.Hour+59*time.Minute, first.State).State
	if len(f.records()) != 0 {
		t.Fatalf("before 6 hours: releases %+v", f.records())
	}
	res := s.check(t, f, time.Minute, st)
	rr := f.records()
	if !res.NotModified || len(rr) != 1 || rr[0].IfNoneMatch != `W/"rev0"` || rr[0].Status != http.StatusNotModified {
		t.Fatalf("at 6 hours: %+v, releases %+v; want one conditional releases read, a 304", res, rr)
	}
	if c := readCursor(t, res.State); c.RelAt != s.now.Unix() {
		t.Errorf("rel_at = %d, want now %d", c.RelAt, s.now.Unix())
	}
	s.check(t, f, time.Hour, res.State)
	if len(f.records()) != 0 {
		t.Errorf("an hour after the slow lane: releases %+v", f.records())
	}
}

// A release whose tag sorts below page 1 of the tags listing is not seen by
// the probe: the slow lane bounds the delay at 6 hours.
func TestTagBelowPageOneIsSeenBySlowLane(t *testing.T) {
	f := newFake(t, "")
	for i := range 120 {
		f.addTag(fmt.Sprintf("v1.0.%d", 100+i), false)
	}
	s := newClockSource(t, f)
	first := s.check(t, f, 0, source.FetchState{})
	if c := readCursor(t, first.State); len(c.Tags) != 100 {
		t.Fatalf("tags in the cursor = %d, want page 1's 100", len(c.Tags))
	}
	f.mu.Lock()
	f.releases = append([]json.RawMessage{json.RawMessage(release(108, "v0.0.1-lts", false, false))}, f.releases...)
	f.tags = append(f.tags, "v0.0.1-lts")
	f.rev++
	f.mu.Unlock()
	r1 := s.check(t, f, time.Hour, first.State)
	if !r1.NotModified || len(f.records()) != 0 {
		t.Fatalf("tag below page 1: %+v; the probe cannot see it", r1)
	}
	r2 := s.check(t, f, 5*time.Hour, r1.State) // 6 hours after the last read
	if versionsByRaw(r2.Versions)["v0.0.1-lts"].Raw == "" {
		t.Errorf("slow lane: %+v, want v0.0.1-lts", r2)
	}
}

// A deleted release and tag: the releases listing is read and nothing new
// comes out; the known set never shrinks (ADR 0010), so that is all.
func TestDeletedReleaseIsHarmless(t *testing.T) {
	f := newFake(t, "")
	s := newClockSource(t, f)
	first := s.check(t, f, 0, source.FetchState{})
	f.remove(1, "v2.1.0-rc.1")
	res := s.check(t, f, time.Hour, first.State)
	if res.NotModified || len(f.records()) != 1 {
		t.Fatalf("after a deletion: %+v, releases %+v; want one read", res, f.records())
	}
	if _, ok := versionsByRaw(res.Versions)["v2.1.0-rc.1"]; ok || readCursor(t, res.State).MaxID != 105 {
		t.Errorf("versions %v, cursor %s", res.Versions, res.State.Cursor)
	}
}

// The daily full rescan still walks every page without validators.
func TestFullRescanStillDaily(t *testing.T) {
	f := newFake(t, "")
	s := newClockSource(t, f, githubrelease.WithPageSize(2))
	first := s.check(t, f, 0, source.FetchState{})
	res := s.check(t, f, 24*time.Hour, first.State)
	rr := f.records()
	if res.NotModified || !slices.Equal(pages(rr), []int{1, 2, 3, 4}) || rr[0].IfNoneMatch != "" {
		t.Fatalf("full rescan: %+v, releases %+v", res, rr)
	}
	if tr := f.tagRecords(); len(tr) != 1 || tr[0].Status != http.StatusNotModified {
		t.Errorf("tags during the rescan: %+v, want the conditional probe", tr)
	}
	if c := readCursor(t, res.State); c.FullAt != s.now.Unix() {
		t.Errorf("full_at = %d", c.FullAt)
	}
}

// A cursor written before ADR 0046 has the releases ETag in FetchState.ETag:
// the first check sends the probe without validators and the releases read
// with that ETag, records both, and marks no tag pending.
func TestOldCursorMigrates(t *testing.T) {
	for name, cur := range map[string]string{
		"json":    fmt.Sprintf(`{"max_id":105,"full_at":%d}`, fixedNow().Unix()),
		"decimal": "105",
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, "")
			f.addTag("v9.9.9", false) // would be pending if the migration guessed
			s := newClockSource(t, f, githubrelease.WithPageSize(2))
			old := source.FetchState{ETag: `W/"rev0"`, LastModified: "Mon, 26 Oct 2026 09:00:00 GMT", Cursor: cur}
			res := s.check(t, f, time.Hour, old)
			tr, rr := f.tagRecords(), f.records()
			if len(tr) != 1 || tr[0].IfNoneMatch != "" {
				t.Fatalf("tags %+v, want one probe without validators", tr)
			}
			if name == "json" {
				if !res.NotModified || len(rr) != 1 || rr[0].IfNoneMatch != `W/"rev0"` || rr[0].Status != http.StatusNotModified {
					t.Fatalf("%+v, releases %+v; want the releases read with the old ETag, a 304", res, rr)
				}
			} else if len(rr) != 4 || rr[0].IfNoneMatch != "" { // no full scan recorded: the daily rescan
				t.Fatalf("releases %+v, want a full scan", rr)
			}
			c := readCursor(t, res.State)
			if res.State.ETag == `W/"rev0"` || res.State.ETag == "" || c.RelETag != `W/"rev0"` || len(c.Tags) != 6 || len(c.Pending) != 0 || c.MaxID != 105 {
				t.Errorf("state %+v cursor %+v", res.State, c)
			}
			// The next check is a plain probe 304.
			s.check(t, f, time.Hour, res.State)
			if len(f.records()) != 0 {
				t.Errorf("after migration: releases %+v", f.records())
			}
		})
	}
}

// A failed probe (5xx, 404) reads the releases listing and keeps the tags
// state; an unreadable probe body is a failed probe.
func TestFailedProbeReadsReleases(t *testing.T) {
	for name, set := range map[string]func(*fakeUpstream){
		"500":        func(f *fakeUpstream) { f.tagsFail = http.StatusInternalServerError },
		"404":        func(f *fakeUpstream) { f.tagsFail = http.StatusNotFound },
		"unreadable": func(f *fakeUpstream) { f.addTag("v3.0.0", false); f.tagsBody = `{"message":"no"}` },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, "")
			s := newClockSource(t, f)
			first := s.check(t, f, 0, source.FetchState{})
			set(f)
			f.add(t)
			res := s.check(t, f, time.Hour, first.State)
			if res.NotModified || versionsByRaw(res.Versions)["v2.1.0"].Raw == "" {
				t.Fatalf("%+v, want v2.1.0 from the releases read", res)
			}
			c := readCursor(t, res.State)
			if res.State.ETag != first.State.ETag || !slices.Equal(c.Tags, readCursor(t, first.State).Tags) {
				t.Errorf("tags state changed: %+v", res.State)
			}
		})
	}
}

// A probe refused for the rate limit or the token is returned as is: no
// releases request after it. A secondary-limit 403 may carry no header.
func TestRateLimitedProbeStops(t *testing.T) {
	for name, c := range map[string]struct {
		status    int
		noHeaders bool
	}{
		"429":            {http.StatusTooManyRequests, false},
		"429 no headers": {http.StatusTooManyRequests, true},
		"403 no headers": {http.StatusForbidden, true},
		"401":            {http.StatusUnauthorized, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, "")
			s := newClockSource(t, f)
			first := s.check(t, f, 0, source.FetchState{})
			f.tagsFail, f.noHeaders = c.status, c.noHeaders
			f.reset()
			_, err := s.List(t.Context(), valid, first.State)
			if err == nil || !strings.Contains(err.Error(), "tags") || strings.Contains(err.Error(), secretToken) {
				t.Errorf("err = %v", err)
			}
			if len(f.records()) != 0 {
				t.Errorf("releases requests after a %d: %+v", c.status, f.records())
			}
		})
	}
}

// A deleted tag stops forcing releases reads: when the probe's page holds
// fewer than 100 tags it is the whole listing, and a pending tag missing
// from it leaves the set.
func TestDeletedPendingTagLeaves(t *testing.T) {
	f := newFake(t, "")
	s := newClockSource(t, f)
	st := s.check(t, f, 0, source.FetchState{}).State
	f.addTag("v3.0.0", false)
	st = s.check(t, f, time.Hour, st).State
	if c := readCursor(t, st); len(c.Pending) != 1 {
		t.Fatalf("pending = %v", c.Pending)
	}
	f.mu.Lock()
	f.tags = f.tags[1:] // v3.0.0 deleted
	f.mu.Unlock()
	st = s.check(t, f, time.Hour, st).State
	if c := readCursor(t, st); len(c.Pending) != 0 {
		t.Fatalf("pending = %v after the tag was deleted", c.Pending)
	}
	s.check(t, f, time.Hour, st)
	if len(f.records()) != 0 {
		t.Errorf("releases requests %+v after the pending tag was deleted", f.records())
	}
}

// On a full page (100 tags) the listing may go on: a pending tag missing
// from page 1 stays pending.
func TestPendingKeptWhenTagsPageIsFull(t *testing.T) {
	f := newFake(t, "")
	for i := range 120 {
		f.addTag(fmt.Sprintf("v1.0.%d", 100+i), true)
	}
	s := newClockSource(t, f)
	st := s.check(t, f, 0, source.FetchState{}).State
	f.addTag("v3.0.0", false)
	st = s.check(t, f, time.Hour, st).State
	f.addTag("v3.0.1", false)
	f.mu.Lock()
	f.tags = append(slices.DeleteFunc(f.tags, func(n string) bool { return n == "v3.0.0" }), "v3.0.0") // moved below page 1
	f.mu.Unlock()
	st = s.check(t, f, time.Hour, st).State
	if c := readCursor(t, st); c.Pending["v3.0.0"] == 0 || c.Pending["v3.0.1"] == 0 {
		t.Errorf("pending = %v, want both kept", c.Pending)
	}
}

// A tag name over 256 bytes is not kept pending (the slow lane covers it).
func TestLongTagNameNotPending(t *testing.T) {
	f := newFake(t, "")
	s := newClockSource(t, f)
	st := s.check(t, f, 0, source.FetchState{}).State
	f.addTag(strings.Repeat("v", 257), false)
	f.addTag(strings.Repeat("w", 256), false)
	st = s.check(t, f, time.Hour, st).State
	if c := readCursor(t, st); len(c.Pending) != 1 || c.Pending[strings.Repeat("w", 256)] == 0 {
		t.Errorf("pending = %v, want only the 256-byte name", c.Pending)
	}
}

// A releases read that fails after a probe 200 is an error, and the state is
// not advanced: the next check from the old state probes 200 again and still
// emits the release or marks the tag pending.
func TestReleasesFailureAfterProbeKeepsOldState(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusTooManyRequests} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			f := newFake(t, "")
			s := newClockSource(t, f)
			first := s.check(t, f, 0, source.FetchState{})
			f.add(t)
			f.addTag("v3.0.0", false)
			f.relFail = status
			f.reset()
			s.now = s.now.Add(time.Hour)
			if _, err := s.List(t.Context(), valid, first.State); err == nil {
				t.Fatal("releases failure: want an error")
			}
			f.relFail = 0
			res := s.check(t, f, time.Minute, first.State)
			if tr := f.tagRecords(); len(tr) != 1 || tr[0].Status != http.StatusOK {
				t.Fatalf("retry probe %+v, want 200", tr)
			}
			if versionsByRaw(res.Versions)["v2.1.0"].Raw == "" {
				t.Errorf("retry: %+v, want v2.1.0", res)
			}
			if c := readCursor(t, res.State); c.Pending["v3.0.0"] == 0 {
				t.Errorf("pending = %v, want v3.0.0", c.Pending)
			}
		})
	}
}

// A pending tag whose release sits below page 1 of the releases listing (an
// old commit, created_at order) is not decoded by the incremental read: it
// stays pending, and the daily rescan emits it and clears it.
func TestPendingReleaseBelowPageOneFoundByRescan(t *testing.T) {
	f := newFake(t, "")
	s := newClockSource(t, f, githubrelease.WithPageSize(2))
	st := s.check(t, f, 0, source.FetchState{}).State
	f.addTag("v1.0.1", false)
	f.mu.Lock()
	// Created for an old commit: listed after v1.0.0's neighbours, page 3.
	f.releases = slices.Insert(f.releases, 4, json.RawMessage(release(108, "v1.0.1", false, false)))
	f.rev++
	f.mu.Unlock()
	r1 := s.check(t, f, time.Hour, st)
	if _, ok := versionsByRaw(r1.Versions)["v1.0.1"]; ok {
		t.Fatal("found on the incremental read; the fixture should hide it below page 1")
	}
	if c := readCursor(t, r1.State); c.Pending["v1.0.1"] == 0 {
		t.Fatalf("pending = %v, want v1.0.1", c.Pending)
	}
	r2 := s.check(t, f, 23*time.Hour, r1.State) // 24 h after the first full scan
	if versionsByRaw(r2.Versions)["v1.0.1"].Raw == "" {
		t.Errorf("rescan: %+v, want v1.0.1", r2)
	}
	if c := readCursor(t, r2.State); len(c.Pending) != 0 {
		t.Errorf("pending = %v after the rescan", c.Pending)
	}
}

// The recorded tags page decodes, and the pending set is bounded for a
// repository that pushes many tags without releases.
func TestRecordedTagsAndPendingBound(t *testing.T) {
	b, err := os.ReadFile("testdata/tags.json")
	if err != nil {
		t.Fatal(err)
	}
	f := newFake(t, "")
	s := newClockSource(t, f)
	first := s.check(t, f, 0, source.FetchState{})
	f.tagsBody = string(b) // adds v0.9.0-nightly, which has no release
	f.mu.Lock()
	f.tags = append(f.tags, "v0.9.0-nightly") // so the ETag moves
	f.mu.Unlock()
	res := s.check(t, f, time.Hour, first.State)
	if c := readCursor(t, res.State); len(c.Tags) != 6 || len(c.Pending) != 1 || c.Pending["v0.9.0-nightly"] == 0 {
		t.Fatalf("cursor %+v", c)
	}

	f.tagsBody = ""
	for i := range 150 {
		f.addTag(fmt.Sprintf("nightly-%03d", i), false)
	}
	res = s.check(t, f, time.Hour, res.State)
	c := readCursor(t, res.State)
	if len(c.Pending) != 100 || len(c.Tags) != 100 {
		t.Errorf("pending %d, tags %d; want both bounded at 100", len(c.Pending), len(c.Tags))
	}
	if len(res.State.Cursor) > 8<<10 {
		t.Errorf("cursor is %d bytes", len(res.State.Cursor))
	}
}
