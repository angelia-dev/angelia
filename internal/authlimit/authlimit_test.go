package authlimit

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type counts struct {
	mu sync.Mutex
	n  map[string]int
}

func (c *counts) AuthThrottled(surface string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.n == nil {
		c.n = map[string]int{}
	}
	c.n[surface]++
}

func request(peer string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/v1/watches", nil)
	r.RemoteAddr = peer
	return r
}

func newGuard() (*Guard, *clock, *counts, *bytes.Buffer) {
	c := &clock{t: time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)}
	m, log := &counts{}, &bytes.Buffer{}
	g := New(Options{Metrics: m, Logger: slog.New(slog.NewJSONHandler(log, nil)), Now: c.now})
	return g, c, m, log
}

func TestGuardWindow(t *testing.T) {
	g, c, m, log := newGuard()
	peer := request("203.0.113.5:4000")
	for i := range MaxFailures {
		if _, throttled := g.Failed(peer, SurfaceAPI); throttled {
			t.Fatalf("failure %d is throttled", i+1)
		}
		c.add(time.Second)
	}
	if log.Len() != 0 || len(m.n) != 0 {
		t.Fatalf("recorded before the limit: %s %v", log, m.n)
	}
	// 20 s into the window, on any surface and from any port.
	for range 5 {
		if after, throttled := g.Failed(request("203.0.113.5:4001"), SurfaceMCP, slog.String("request_id", "r1")); !throttled || after != 40 {
			t.Fatalf("throttled %v, Retry-After %d", throttled, after)
		}
	}
	if m.n[SurfaceMCP] != 5 || m.n[SurfaceAPI] != 0 {
		t.Fatal(m.n)
	}
	// Another client is not affected.
	if _, throttled := g.Failed(request("203.0.113.6:4000"), SurfaceAPI); throttled {
		t.Fatal("another address is throttled")
	}
	// Retry-After rounds up, and is never 0.
	c.add(39*time.Second + 500*time.Millisecond)
	if after, throttled := g.Failed(peer, SurfaceAPI); !throttled || after != 1 {
		t.Fatalf("throttled %v, Retry-After %d", throttled, after)
	}

	// One audit record for the window, without the address.
	lines := strings.Split(strings.TrimSpace(log.String()), "\n")
	var rec map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &rec); err != nil || len(lines) != 1 {
		t.Fatalf("%d records: %s", len(lines), log)
	}
	if rec["msg"] != "api audit" || rec["audit"] != true || rec["action"] != "auth.throttled" || rec["surface"] != SurfaceMCP || rec["request_id"] != "r1" {
		t.Fatal(rec)
	}
	if strings.Contains(log.String(), "203.0.113") {
		t.Fatalf("the record holds the address: %s", log)
	}

	// The window ends: failures are counted afresh, and logged again.
	c.add(500 * time.Millisecond)
	for i := range MaxFailures {
		if _, throttled := g.Failed(peer, SurfaceAPI); throttled {
			t.Fatalf("failure %d of the second window is throttled", i+1)
		}
	}
	if after, throttled := g.Failed(peer, SurfaceAPI); !throttled || after != 60 {
		t.Fatalf("throttled %v, Retry-After %d", throttled, after)
	}
	if n := strings.Count(log.String(), "\n"); n != 2 {
		t.Fatalf("%d records after two windows", n)
	}
}

func TestGuardClients(t *testing.T) {
	exhausted := func(g *Guard, peer string) bool {
		for range MaxFailures {
			g.Failed(request(peer), SurfaceAPI)
		}
		_, throttled := g.Failed(request(peer), SurfaceAPI)
		return throttled
	}
	g, _, _, _ := newGuard()
	if !exhausted(g, "[2001:db8:0:1::1]:1") {
		t.Fatal("not throttled")
	}
	if _, throttled := g.Failed(request("[2001:db8:0:1:ffff::2]:1"), SurfaceAPI); !throttled {
		t.Error("an address of the same /64 is another client")
	}
	if _, throttled := g.Failed(request("[2001:db8:0:2::1]:1"), SurfaceAPI); throttled {
		t.Error("another /64 is the same client")
	}
	if exhausted(g, "in-process") {
		t.Error("a request without an address is throttled")
	}
	if exhausted(nil, "203.0.113.5:1") {
		t.Error("a nil Guard throttles")
	}
}

// The tracked clients are bounded: the oldest window goes first, and ended
// windows are dropped.
func TestLimiterBounded(t *testing.T) {
	l := newLimiter(100)
	now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	key := func(i int) netip.Prefix {
		return netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 0, byte(i >> 8), byte(i)}), 32) //nolint:gosec // i is small
	}
	for i := range 1000 {
		l.fail(key(i), now.Add(time.Duration(i)*time.Millisecond))
		if len(l.clients) > 100 || l.windows.Len() != len(l.clients) {
			t.Fatalf("%d clients, %d windows", len(l.clients), l.windows.Len())
		}
	}
	if n, _ := l.fail(key(999), now.Add(time.Second)); n != 2 {
		t.Errorf("the newest client was dropped: %d", n)
	}
	if n, _ := l.fail(key(0), now.Add(time.Second)); n != 1 {
		t.Errorf("the oldest client was kept: %d", n)
	}
	l.fail(key(0), now.Add(time.Hour))
	if len(l.clients) != 1 || l.windows.Len() != 1 {
		t.Errorf("%d clients, %d windows after an hour", len(l.clients), l.windows.Len())
	}
}

func TestGuardConcurrent(t *testing.T) {
	g, _, m, log := newGuard()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 50 {
				g.Failed(request("203.0.113.5:4000"), SurfaceAPI)
			}
		})
	}
	wg.Wait()
	if m.n[SurfaceAPI] != 8*50-MaxFailures || strings.Count(log.String(), "\n") != 1 {
		t.Fatalf("%v throttled, log %s", m.n, log)
	}
}
