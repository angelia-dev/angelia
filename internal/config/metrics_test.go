package config

import (
	"strings"
	"testing"
)

func TestMetricsListenUnsetByDefault(t *testing.T) {
	cfg, err := load(t, "")
	if err != nil || cfg.Metrics.Listen != "" {
		t.Fatalf("cfg.Metrics.Listen=%q err=%v", cfg.Metrics.Listen, err)
	}
}

func TestMetricsListenFromFileAndEnv(t *testing.T) {
	p := writeFile(t, "metrics:\n  listen: 127.0.0.1:9090\n")
	cfg, err := load(t, p)
	if err != nil || cfg.Metrics.Listen != "127.0.0.1:9090" {
		t.Fatalf("file: %q %v", cfg.Metrics.Listen, err)
	}
	cfg, err = load(t, p, "ANGELIA_METRICS_LISTEN=:9191")
	if err != nil || cfg.Metrics.Listen != ":9191" {
		t.Fatalf("env: %q %v", cfg.Metrics.Listen, err)
	}
	// A set but empty variable overrides, like every other one.
	cfg, err = load(t, p, "ANGELIA_METRICS_LISTEN=")
	if err != nil || cfg.Metrics.Listen != "" {
		t.Fatalf("empty env: %q %v", cfg.Metrics.Listen, err)
	}
}

func TestMetricsListenUnknownKey(t *testing.T) {
	p := writeFile(t, "metrics:\n  lisen: :9090\n")
	if _, err := load(t, p); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("got %v", err)
	}
}

func TestMetricsListenValidation(t *testing.T) {
	for _, c := range []struct{ listen, metrics, want string }{
		{":8080", "9090", "must be host:port"},
		{":8080", "localhost", "must be host:port"},
		{":8080", ":0", "invalid port"},
		{":8080", ":65536", "invalid port"},
		{":8080", ":http", "invalid port"},
		{":8080", ":8080", "differ from listen"},
		{":8080", ":08080", "differ from listen"},
		{":8080", "127.0.0.1:8080", "differ from listen"},
		{"127.0.0.1:8080", "0.0.0.0:8080", "differ from listen"},
		{"0.0.0.0:8080", "[::]:8080", "differ from listen"},
		{"[::1]:8080", "[0:0:0:0:0:0:0:1]:8080", "differ from listen"},
		{"Host.example:8080", "host.example:8080", "differ from listen"},
		{":8080", ":9090", ""},
		{"127.0.0.1:8080", "10.0.0.1:8080", ""},
		{"127.0.0.1:8080", "127.0.0.1:9090", ""},
	} {
		_, err := load(t, "", "ANGELIA_LISTEN="+c.listen, "ANGELIA_METRICS_LISTEN="+c.metrics)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("listen %s metrics %s: %v", c.listen, c.metrics, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), "metrics.listen") || !strings.Contains(err.Error(), c.want)):
			t.Errorf("listen %s metrics %s: want %q, got %v", c.listen, c.metrics, c.want, err)
		}
	}
}
