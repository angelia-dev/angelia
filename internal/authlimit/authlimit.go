// Package authlimit throttles failed authentications per client address (ADR
// 0047): the REST API, /mcp and the admin UI's sign-in callback report each
// failure to one Guard, which says whether to answer it with 429 instead of
// the usual refusal.
//
// Only failures are reported, after the credential was checked: a request
// with valid credentials is never refused, whatever its address did before.
// Without http.trusted_proxies every client behind a reverse proxy shares the
// proxy's address, and one bad client must not lock the others out.
package authlimit

import (
	"container/list"
	"log/slog"
	"net/http"
	"net/netip"
	"sync"
	"time"
)

// The limit (issue #326): MaxFailures failed authentications per client and
// Window are answered as usual, the next ones with 429.
const (
	MaxFailures = 20
	Window      = time.Minute
	// maxClients bounds the clients tracked at once, and so the memory (a
	// few MiB). When it is reached, the oldest window is dropped.
	maxClients = 10_000
)

// The surfaces that authenticate, the closed set of the surface label of
// angelia_auth_throttled_total.
const (
	SurfaceAPI    = "api"
	SurfaceMCP    = "mcp"
	SurfaceSignIn = "ui_sign_in"
)

// Surfaces lists the surfaces, in a fixed order.
func Surfaces() []string { return []string{SurfaceAPI, SurfaceMCP, SurfaceSignIn} }

// Metrics counts the throttled requests. metrics.Metrics implements it.
type Metrics interface {
	AuthThrottled(surface string)
}

// Options configures a Guard.
type Options struct {
	// Proxies are the trusted reverse proxies, for the client address.
	Proxies Proxies
	// Metrics counts the throttled requests; nil counts nothing.
	Metrics Metrics
	// Logger receives the audit records; nil discards.
	Logger *slog.Logger
	// Now defaults to the real clock.
	Now func() time.Time
}

// Guard counts the failed authentications of each client. It is safe for
// concurrent use. A nil Guard throttles nothing.
type Guard struct {
	proxies Proxies
	metrics Metrics
	log     *slog.Logger
	now     func() time.Time
	limit   *limiter
}

// New returns a Guard.
func New(o Options) *Guard {
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Guard{proxies: o.Proxies, metrics: o.Metrics, log: o.Logger, now: o.Now, limit: newLimiter(maxClients)}
}

// Failed records that r presented credentials that were refused. throttled
// says to answer it with 429 and Retry-After: retryAfter seconds (at least
// 1), when the client's window ends. Call it once per refused request, and
// not for a request that presented no credentials.
//
// The first throttled request of a client's window writes one audit record,
// with attrs. Like every other record, it does not hold the client's address.
func (g *Guard) Failed(r *http.Request, surface string, attrs ...slog.Attr) (retryAfter int, throttled bool) {
	if g == nil {
		return 0, false
	}
	client := g.proxies.Client(r)
	if !client.IsValid() {
		return 0, false // an in-memory call: the network request it is part of counts
	}
	n, left := g.limit.fail(clientKey(client), g.now())
	if n <= MaxFailures {
		return 0, false
	}
	retryAfter = max(1, int((left+time.Second-1)/time.Second))
	if g.metrics != nil {
		g.metrics.AuthThrottled(surface)
	}
	if n == MaxFailures+1 {
		g.log.LogAttrs(r.Context(), slog.LevelInfo, "api audit", append([]slog.Attr{
			slog.Bool("audit", true), slog.String("action", "auth.throttled"), slog.String("surface", surface),
			slog.Int("failures", MaxFailures), slog.Int("retry_after", retryAfter),
		}, attrs...)...)
	}
	return retryAfter, true
}

// clientKey is what a client is counted under: its IPv4 address, or the /64
// of its IPv6 address, since one host usually holds a whole /64.
func clientKey(a netip.Addr) netip.Prefix {
	bits := 32
	if a.Is6() {
		bits = 64
	}
	p, _ := a.Prefix(bits) // a is valid and bits fits its family
	return p
}

// limiter counts failures per client in fixed windows, each starting at the
// client's first failure.
type limiter struct {
	mu      sync.Mutex
	max     int
	clients map[netip.Prefix]*list.Element
	// windows holds the *window values, oldest first: all windows last the
	// same, so this is also the order in which they end.
	windows *list.List
}

type window struct {
	client netip.Prefix
	start  time.Time
	n      int
}

func newLimiter(maxClients int) *limiter {
	return &limiter{max: maxClients, clients: map[netip.Prefix]*list.Element{}, windows: list.New()}
}

// fail counts one failure of client at now. It returns the failures of the
// client's window, this one included, and how long the window still lasts.
func (l *limiter) fail(client netip.Prefix, now time.Time) (n int, left time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	// Drop the windows that ended; each was added once, so this is
	// constant work per failure on average.
	for e := l.windows.Front(); e != nil && ended(e, now); e = l.windows.Front() {
		l.drop(e)
	}
	e, ok := l.clients[client]
	if ok && ended(e, now) { // behind a window whose caller read the clock later
		l.drop(e)
		ok = false
	}
	if !ok {
		if l.windows.Len() >= l.max {
			l.drop(l.windows.Front())
		}
		e = l.windows.PushBack(&window{client: client, start: now})
		l.clients[client] = e
	}
	w := e.Value.(*window)
	w.n++
	return w.n, w.start.Add(Window).Sub(now)
}

func ended(e *list.Element, now time.Time) bool {
	return now.Sub(e.Value.(*window).start) >= Window
}

func (l *limiter) drop(e *list.Element) {
	l.windows.Remove(e)
	delete(l.clients, e.Value.(*window).client)
}
