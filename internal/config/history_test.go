package config

import (
	"strings"
	"testing"
	"time"
)

// history.retention: 90 days when absent, a Go duration, or 0 / off to keep
// the history forever.
func TestHistoryRetention(t *testing.T) {
	cfg, err := load(t, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.History.Retention; got.Duration != 90*24*time.Hour || got.Off() {
		t.Fatalf("default retention = %v", got)
	}
	for in, want := range map[string]time.Duration{
		"2160h": 90 * 24 * time.Hour,
		"720h":  30 * 24 * time.Hour,
		"24h":   24 * time.Hour,
		"0":     0,
		"0s":    0,
		"off":   0,
		"Off":   0,
		`"off"`: 0,
	} {
		cfg, err := load(t, writeFile(t, "history:\n  retention: "+in+"\n"))
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if got := cfg.History.Retention; got.Duration != want || got.Off() != (want == 0) {
			t.Fatalf("%s: retention = %v, want %v", in, got, want)
		}
	}
	if s := (Retention{}).String(); s != "off" {
		t.Fatalf("off String = %q", s)
	}
	if s := (Retention{Duration: 48 * time.Hour}).String(); s != "48h0m0s" {
		t.Fatalf("String = %q", s)
	}
}

func TestHistoryRetentionInvalid(t *testing.T) {
	for in, want := range map[string]string{
		"23h":        "history.retention 23h0m0s: must be at least 24h, or 0 or off",
		"1s":         "must be at least 24h",
		"-24h":       "must not be negative",
		"90d":        `line 2: history.retention "90d": want a duration such as 2160h`,
		"forever":    `history.retention "forever"`,
		"12":         `history.retention "12"`,
		"[1h]":       "line 2: history.retention: want a duration",
		"{days: 90}": "line 2: history.retention: want a duration",
	} {
		_, err := load(t, writeFile(t, "history:\n  retention: "+in+"\n"))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: err = %v, want %q", in, err, want)
		}
	}
	if _, err := load(t, writeFile(t, "history:\n  keep: 1h\n")); err == nil || !strings.Contains(err.Error(), `unknown key "keep"`) {
		t.Fatalf("unknown key: %v", err)
	}
}
