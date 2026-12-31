package authlimit

import (
	"net/http"
	"net/netip"
	"testing"
)

func TestClient(t *testing.T) {
	trusted := Proxies{
		netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("192.0.2.7/32"),
		netip.MustParsePrefix("fd00::/8"), netip.MustParsePrefix("fe80::/10"),
	}
	for name, tc := range map[string]struct {
		proxies Proxies
		peer    string
		xff     []string
		want    string // "" is the zero Addr
	}{
		"direct":                               {trusted, "203.0.113.5:4000", nil, "203.0.113.5"},
		"direct IPv6":                          {trusted, "[2001:db8::1]:4000", nil, "2001:db8::1"},
		"mapped peer":                          {trusted, "[::ffff:203.0.113.5]:4000", nil, "203.0.113.5"},
		"zone in peer":                         {nil, "[fe80::1%eth0]:4000", nil, "fe80::1"},
		"spoofed, no proxy configured":         {nil, "10.0.0.1:4000", []string{"198.51.100.1"}, "10.0.0.1"},
		"spoofed by an untrusted peer":         {trusted, "203.0.113.5:4000", []string{"198.51.100.1"}, "203.0.113.5"},
		"spoofed as a proxy by untrusted peer": {trusted, "203.0.113.5:4000", []string{"10.0.0.1"}, "203.0.113.5"},
		"one proxy":                            {trusted, "10.0.0.1:4000", []string{"203.0.113.5"}, "203.0.113.5"},
		"single-address prefix":                {trusted, "192.0.2.7:4000", []string{"203.0.113.5"}, "203.0.113.5"},
		"next to the single address":           {trusted, "192.0.2.8:4000", []string{"203.0.113.5"}, "192.0.2.8"},
		"mapped trusted peer":                  {trusted, "[::ffff:10.0.0.1]:4000", []string{"203.0.113.5"}, "203.0.113.5"},
		"trusted peer with a zone":             {trusted, "[fe80::1%eth0]:4000", []string{"203.0.113.5"}, "203.0.113.5"},
		"client prepends a fake":               {trusted, "10.0.0.1:4000", []string{"198.51.100.1, 203.0.113.5"}, "203.0.113.5"},
		"client prepends a proxy":              {trusted, "10.0.0.1:4000", []string{"10.9.9.9, 203.0.113.5"}, "203.0.113.5"},
		"client prepends garbage":              {trusted, "10.0.0.1:4000", []string{"nonsense,,, 203.0.113.5"}, "203.0.113.5"},
		"fake in its own header line":          {trusted, "10.0.0.1:4000", []string{"198.51.100.1", "203.0.113.5"}, "203.0.113.5"},
		"two proxies":                          {trusted, "10.0.0.1:4000", []string{"198.51.100.1, 203.0.113.5, 10.0.0.2"}, "203.0.113.5"},
		"two proxies, two lines":               {trusted, "10.0.0.1:4000", []string{"203.0.113.5", "10.0.0.2"}, "203.0.113.5"},
		"trusted peer, no header":              {trusted, "10.0.0.1:4000", nil, "10.0.0.1"},
		"trusted peer, empty header":           {trusted, "10.0.0.1:4000", []string{""}, "10.0.0.1"},
		"all trusted":                          {trusted, "10.0.0.1:4000", []string{"10.0.0.4, 10.0.0.3", "10.0.0.2"}, "10.0.0.4"},
		"malformed right-most":                 {trusted, "10.0.0.1:4000", []string{"203.0.113.5, unknown"}, "10.0.0.1"},
		"malformed after a proxy":              {trusted, "10.0.0.1:4000", []string{"203.0.113.5, unknown, 10.0.0.2"}, "10.0.0.2"},
		"empty entry":                          {trusted, "10.0.0.1:4000", []string{"203.0.113.5,, 10.0.0.2"}, "10.0.0.2"},
		"trailing comma":                       {trusted, "10.0.0.1:4000", []string{"203.0.113.5,"}, "10.0.0.1"},
		"IPv4 with a port":                     {trusted, "10.0.0.1:4000", []string{"203.0.113.5:1234"}, "203.0.113.5"},
		"IPv6":                                 {trusted, "[fd00::1]:4000", []string{"2001:db8::5"}, "2001:db8::5"},
		"IPv6 in brackets":                     {trusted, "10.0.0.1:4000", []string{"[2001:db8::5]"}, "2001:db8::5"},
		"IPv6 with a port":                     {trusted, "10.0.0.1:4000", []string{"[2001:db8::5]:1234"}, "2001:db8::5"},
		"IPv6 with a zone":                     {trusted, "10.0.0.1:4000", []string{"2001:db8::5%eth0"}, "2001:db8::5"},
		"mapped entry":                         {trusted, "10.0.0.1:4000", []string{"::ffff:203.0.113.5"}, "203.0.113.5"},
		"mapped trusted entry":                 {trusted, "10.0.0.1:4000", []string{"203.0.113.5, ::ffff:10.0.0.2"}, "203.0.113.5"},
		"IPv4 in brackets is malformed":        {trusted, "10.0.0.1:4000", []string{"[203.0.113.5]"}, "10.0.0.1"},
		"in-memory call":                       {trusted, "in-process", []string{"203.0.113.5"}, ""},
		"everything trusted":                   {Proxies{netip.MustParsePrefix("0.0.0.0/0")}, "203.0.113.5:1", []string{"198.51.100.1, 198.51.100.2"}, "198.51.100.1"},
	} {
		t.Run(name, func(t *testing.T) {
			r := &http.Request{RemoteAddr: tc.peer, Header: http.Header{"X-Forwarded-For": tc.xff}}
			var want netip.Addr
			if tc.want != "" {
				want = netip.MustParseAddr(tc.want)
			}
			if got := tc.proxies.Client(r); got != want {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	}
}
