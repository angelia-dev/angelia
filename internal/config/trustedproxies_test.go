package config

import (
	"fmt"
	"strings"
	"testing"
)

// ADR 0047: http.trusted_proxies takes CIDR prefixes and single addresses,
// from the file or ANGELIA_HTTP_TRUSTED_PROXIES; a bad entry fails with its
// index.
func TestTrustedProxies(t *testing.T) {
	prefixes := func(c *Config) string { return fmt.Sprint(c.HTTP.TrustedProxyPrefixes()) }
	cfg, err := load(t, "")
	if err != nil || prefixes(cfg) != "[]" {
		t.Fatalf("default: %v %v", cfg, err)
	}
	file := writeFile(t, "http:\n  trusted_proxies: [10.1.2.3/8, 192.0.2.7, 'fd00::/8', '2001:db8::1']\n")
	cfg, err = load(t, file)
	if err != nil || prefixes(cfg) != "[10.0.0.0/8 192.0.2.7/32 fd00::/8 2001:db8::1/128]" || len(cfg.Warnings()) != 0 {
		t.Fatalf("file: %v %v", cfg, err)
	}
	cfg, err = load(t, file, "ANGELIA_HTTP_TRUSTED_PROXIES=172.16.0.0/12, 127.0.0.1")
	if err != nil || prefixes(cfg) != "[172.16.0.0/12 127.0.0.1/32]" {
		t.Fatalf("env: %v %v", cfg, err)
	}
	for _, v := range []string{"proxy.lan", "10.0.0.0/33", "10.0.0.1:80", "[::1]", "fe80::1%eth0", "", "::ffff:10.0.0.1", "::ffff:10.0.0.0/104", "*"} {
		_, err := load(t, writeFile(t, "http:\n  trusted_proxies: [10.0.0.0/8, '"+v+"']\n"))
		if err == nil || !strings.Contains(err.Error(), "http.trusted_proxies[1]") {
			t.Errorf("%q: %v", v, err)
		}
	}
	cfg, err = load(t, writeFile(t, "http:\n  trusted_proxies: [10.0.0.0/8, '::/0']\n"))
	if err != nil || len(cfg.Warnings()) != 1 || !strings.Contains(cfg.Warnings()[0], "http.trusted_proxies[1] ::/0 trusts every address") {
		t.Errorf("/0: %v %v", cfg.Warnings(), err)
	}
}
