//go:build unix

package main

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/angelia-dev/angelia/internal/config"
)

// Issue #323: one WARN naming the database files readable by group or others,
// without changing them.
func TestWarnDatabaseMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "angelia.db")
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	warn := func(dsn string) string {
		var out bytes.Buffer
		cfg := &config.Config{Database: config.Database{DSN: dsn}}
		warnDatabaseMode(context.Background(), cfg, slog.New(slog.NewTextHandler(&out, nil)))
		return out.String()
	}
	if got := warn("sqlite://" + path); got != "" {
		t.Errorf("0600 files: %s", got)
	}
	for _, p := range []string{path, path + "-wal"} {
		if err := os.Chmod(p, 0o644); err != nil { //nolint:gosec // G302: the mode under test.
			t.Fatal(err)
		}
	}
	got := warn("sqlite://" + path)
	if strings.Count(got, "level=WARN") != 1 || !strings.Contains(got, "angelia.db (0644)") ||
		!strings.Contains(got, "angelia.db-wal (0644)") || strings.Contains(got, "-shm (") {
		t.Errorf("warning: %s", got)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o644 {
		t.Errorf("mode changed to %04o", fi.Mode().Perm())
	}
	if got := warn("postgres://localhost/angelia"); got != "" {
		t.Errorf("postgres: %s", got)
	}
}

// serve logs the warning once. The unknown role stops it before it listens.
func TestServeWarnsAboutDatabaseMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "angelia.db")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o640); err != nil { //nolint:gosec // G302: the mode under test.
		t.Fatal(err)
	}
	cfg := tokenInstance(t, "sqlite://"+path)
	_, errOut, err := runCLI(t, "serve", "--config", cfg, "--roles", "bogus")
	if err == nil {
		t.Fatal("serve started with an unknown role")
	}
	if n := strings.Count(errOut, "readable by group or others"); n != 1 {
		t.Errorf("%d warnings: %s", n, errOut)
	}
}
