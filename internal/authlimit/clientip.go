package authlimit

import (
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

// Proxies are the trusted reverse proxies (http.trusted_proxies): the peers
// whose X-Forwarded-For is read. The zero value trusts nobody. Prefixes are
// in IPv4 form for IPv4 addresses, without a zone, as config validates them.
type Proxies []netip.Prefix

// Client returns the address of the client behind r: the TCP peer, or, when
// the peer is a trusted proxy, the first address of X-Forwarded-For, read
// from the right, that is not itself a trusted proxy.
//
// Each proxy appends the address it saw, so everything to the left of the
// first untrusted address is the client's own claim and is never read. A
// malformed entry ends the walk at the last good address; when every address
// is trusted, the left-most one is the client. IPv4-mapped IPv6 addresses
// are returned as IPv4, and zones and ports are dropped. The result is the
// zero Addr when r.RemoteAddr is not an IP address (an in-memory call).
func (p Proxies) Client(r *http.Request) netip.Addr {
	client, ok := parseAddr(r.RemoteAddr)
	if !ok || !p.trusts(client) {
		return client
	}
	rest := strings.Join(r.Header.Values("X-Forwarded-For"), ",")
	for rest != "" {
		i := strings.LastIndexByte(rest, ',')
		a, ok := parseAddr(rest[i+1:])
		if !ok {
			break
		}
		client = a
		if i < 0 || !p.trusts(a) {
			break
		}
		rest = rest[:i]
	}
	return client
}

func (p Proxies) trusts(a netip.Addr) bool {
	return slices.ContainsFunc(p, func(n netip.Prefix) bool { return n.Contains(a) })
}

// parseAddr reads an IP address, with or without a port, brackets, a zone or
// surrounding blanks, and normalises it.
func parseAddr(s string) (netip.Addr, bool) {
	s = strings.Trim(s, " \t")
	a, err := netip.ParseAddr(s)
	if err != nil {
		if inner, ok := strings.CutPrefix(s, "["); ok && strings.HasSuffix(inner, "]") {
			a, err = netip.ParseAddr(strings.TrimSuffix(inner, "]"))
			if err == nil && !a.Is6() {
				return netip.Addr{}, false
			}
		} else {
			var ap netip.AddrPort
			ap, err = netip.ParseAddrPort(s)
			a = ap.Addr()
		}
	}
	if err != nil {
		return netip.Addr{}, false
	}
	return a.WithZone("").Unmap(), true
}
