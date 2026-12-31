package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/angelia-dev/angelia/internal/apitoken"
	"github.com/angelia-dev/angelia/internal/store"
)

// AC 306: backup while the store is open (as under serve), then an offline
// restore that brings back the snapshot's rows.
func TestBackupRestoreCLI(t *testing.T) {
	db := filepath.Join(t.TempDir(), "angelia.db")
	cfg := tokenInstance(t, "sqlite://"+db)
	st := migrateDSN(t, "sqlite://"+db)
	now := time.Now().UTC().Truncate(time.Millisecond)
	addToken := func(name string) {
		t.Helper()
		id, tok := apitoken.Generate(now)
		if err := st.CreateAPIToken(t.Context(), store.APIToken{
			ID: id, Name: name, Scope: store.TokenScopeAdmin, Hash: apitoken.Hash(tok), CreatedAt: now, CreatedBy: apitoken.CreatedByLocal,
		}); err != nil {
			t.Fatal(err)
		}
	}
	addToken("before")

	snap := filepath.Join(t.TempDir(), "snap.db")
	_, errOut, err := runCLI(t, "backup", "--config", cfg, "--out", snap)
	if err != nil {
		t.Fatalf("backup: %v (%s)", err, errOut)
	}
	if !strings.Contains(errOut, "integrity check ok") {
		t.Fatalf("backup stderr: %s", errOut)
	}
	if _, _, err := runCLI(t, "backup", "--config", cfg, "--out", snap); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("backup over an existing file: %v", err)
	}
	addToken("after")

	// The store is still open: refused, without and with --force.
	if _, _, err := runCLI(t, "restore", "--config", cfg, "--from", snap); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("restore without --force: %v", err)
	}
	if _, _, err := runCLI(t, "restore", "--config", cfg, "--from", snap, "--force"); err == nil || !strings.Contains(err.Error(), "stop `angelia serve`") {
		t.Fatalf("restore while open: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if _, errOut, err := runCLI(t, "restore", "--config", cfg, "--from", snap, "--force"); err != nil {
		t.Fatalf("restore: %v (%s)", err, errOut)
	}
	st = migrateDSN(t, "sqlite://"+db)
	toks, err := st.ListAPITokens(t.Context(), "", 10, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(toks) != 1 || toks[0].Name != "before" {
		t.Fatalf("restored tokens: %+v", toks)
	}
}

func TestBackupRestoreErrors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.db")
	cfg := tokenInstance(t, "sqlite://"+missing)
	out := filepath.Join(t.TempDir(), "snap.db")
	if _, _, err := runCLI(t, "backup", "--config", cfg, "--out", out); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("backup of a missing database: %v", err)
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("backup created the database")
	}
	if _, _, err := runCLI(t, "backup", "--config", cfg); err == nil || !strings.Contains(err.Error(), `"out" not set`) {
		t.Fatalf("backup without --out: %v", err)
	}
	if _, _, err := runCLI(t, "restore", "--config", cfg); err == nil || !strings.Contains(err.Error(), `"from" not set`) {
		t.Fatalf("restore without --from: %v", err)
	}

	// Postgres: not supported, with a pointer to pg_dump / pg_restore. Nothing
	// connects, so no database is needed.
	pg := tokenInstance(t, "postgres://angelia@db.invalid/angelia")
	for cmd, tool := range map[string]string{"backup": "pg_dump", "restore": "pg_restore"} {
		flag := map[string]string{"backup": "--out", "restore": "--from"}[cmd]
		_, _, err := runCLI(t, cmd, "--config", pg, flag, out)
		if err == nil || !strings.Contains(err.Error(), tool) || !strings.Contains(err.Error(), "docs/operations/backup.md") {
			t.Fatalf("%s on Postgres: %v", cmd, err)
		}
	}
}

// AC 324: restore reports the active tokens and UI sessions it brought back
// and warns; --revoke-sessions ends the sessions and leaves the tokens.
func TestRestoreReportsCredentials(t *testing.T) {
	db := filepath.Join(t.TempDir(), "angelia.db")
	cfg := tokenInstance(t, "sqlite://"+db)
	st := migrateDSN(t, "sqlite://"+db)
	now := time.Now().UTC().Truncate(time.Millisecond)
	id, tok := apitoken.Generate(now)
	if err := st.CreateAPIToken(t.Context(), store.APIToken{
		ID: id, Name: "admin", Scope: store.TokenScopeAdmin, Hash: apitoken.Hash(tok), CreatedAt: now, CreatedBy: apitoken.CreatedByLocal,
	}); err != nil {
		t.Fatal(err)
	}
	for _, sid := range []string{"a", "b"} {
		if err := st.CreateUISession(t.Context(), store.UISession{
			ID: sid, Hash: apitoken.Hash(sid), Provider: "github", Subject: "1", Login: "u",
			CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
	}
	snap := filepath.Join(t.TempDir(), "snap.db")
	if _, errOut, err := runCLI(t, "backup", "--config", cfg, "--out", snap); err != nil {
		t.Fatalf("backup: %v (%s)", err, errOut)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	restore := func(args ...string) string {
		t.Helper()
		_, errOut, err := runCLI(t, append([]string{"restore", "--config", cfg, "--from", snap, "--force"}, args...)...)
		if err != nil {
			t.Fatalf("restore: %v (%s)", err, errOut)
		}
		return errOut
	}
	check := func(out string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Errorf("output lacks %q:\n%s", w, out)
			}
		}
	}
	check(restore(),
		"active API tokens: 1, active UI sessions: 2",
		"warning: tokens and sessions revoked after the snapshot was taken are active again",
		"angelia token list", "angelia token revoke", "--revoke-sessions")
	out := restore("--revoke-sessions")
	check(out, "ended every UI session", "(2 were active)",
		"active API tokens: 1, active UI sessions: 0",
		"warning: tokens revoked after the snapshot was taken are active again")

	st = migrateDSN(t, "sqlite://"+db)
	defer func() { _ = st.Close() }()
	if s, err := st.UISessionByID(t.Context(), "a"); err != nil || s.RevokedAt == nil {
		t.Fatalf("session: %+v, %v", s, err)
	}
	if n, err := st.CountActiveAdminTokens(t.Context(), time.Now()); err != nil || n != 1 {
		t.Fatalf("admin tokens: %d, %v", n, err)
	}
}
