package sqlite_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/angelia-dev/angelia/internal/store"
	"github.com/angelia-dev/angelia/internal/store/sqlite"
)

// AC 324: the active tokens and sessions of a database file are counted, and
// ending the sessions leaves the tokens alone.
func TestActiveCredentials(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "angelia.db")
	st, err := sqlite.Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	past, future := now.Add(-time.Hour), now.Add(time.Hour)
	hash := bytes.Repeat([]byte{1}, 32)
	for id, exp := range map[string]*time.Time{"t1": nil, "t2": &future, "expired": &past, "revoked": nil} {
		if err := st.CreateAPIToken(ctx, store.APIToken{
			ID: id, Name: id, Scope: store.TokenScopeRead, Hash: hash, CreatedAt: past, CreatedBy: "local", ExpiresAt: exp,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.RevokeAPIToken(ctx, "revoked", now, "local"); err != nil {
		t.Fatal(err)
	}
	// More than one page of active sessions, and one of each ended kind.
	add := func(id string, seen, exp time.Time) {
		t.Helper()
		if err := st.CreateUISession(ctx, store.UISession{
			ID: id, Hash: hash, Provider: "github", Subject: "1", Login: "u", CreatedAt: seen, LastSeenAt: seen, ExpiresAt: exp,
		}); err != nil {
			t.Fatal(err)
		}
	}
	const active = 501
	for i := range active {
		add(fmt.Sprintf("s%04d", i), now, future)
	}
	add("expired", now, past)
	add("idle", now.Add(-48*time.Hour), future)
	add("revoked", now, future)
	if _, err := st.RevokeUISession(ctx, "revoked", past, "someone"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	idleSince := now.Add(-12 * time.Hour)
	got, err := sqlite.ActiveCredentials(ctx, path, now, idleSince)
	if err != nil || got != (sqlite.Credentials{Tokens: 2, Sessions: active}) {
		t.Fatalf("ActiveCredentials = %+v, %v", got, err)
	}
	if err := sqlite.RevokeAllUISessions(ctx, path, now, "local"); err != nil {
		t.Fatal(err)
	}
	got, err = sqlite.ActiveCredentials(ctx, path, now, idleSince)
	if err != nil || got != (sqlite.Credentials{Tokens: 2}) {
		t.Fatalf("after revoke: %+v, %v", got, err)
	}
	st, err = sqlite.Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	// Ended sessions that could come back (idle, expired) are revoked too;
	// an earlier revocation is kept.
	for id, by := range map[string]string{"s0000": "local", "idle": "local", "expired": "local", "revoked": "someone"} {
		s, err := st.UISessionByID(ctx, id)
		if err != nil || s.RevokedAt == nil || s.RevokedBy != by {
			t.Fatalf("session %s: %+v, %v", id, s, err)
		}
	}
}

// A snapshot older than the token and session tables holds none, and is not
// migrated; a missing file is not created.
func TestActiveCredentialsOldSchema(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "old.db")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := sqlite.RevokeAllUISessions(ctx, path, now, "local"); err != nil {
		t.Fatal(err)
	}
	if got, err := sqlite.ActiveCredentials(ctx, path, now, now); err != nil || got != (sqlite.Credentials{}) {
		t.Fatalf("ActiveCredentials = %+v, %v", got, err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Size() != 0 {
		t.Fatalf("the file was written: %v, %v", fi, err)
	}
	missing := filepath.Join(t.TempDir(), "missing.db")
	if _, err := sqlite.ActiveCredentials(ctx, missing, now, now); !errors.Is(err, sqlite.ErrNoDatabase) {
		t.Fatalf("missing: %v", err)
	}
	if err := sqlite.RevokeAllUISessions(ctx, missing, now, "local"); !errors.Is(err, sqlite.ErrNoDatabase) {
		t.Fatalf("missing: %v", err)
	}
}
