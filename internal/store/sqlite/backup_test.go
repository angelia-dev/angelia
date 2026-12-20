package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// countRows counts the rows of table in the database file at path, read-only.
func countRows(t *testing.T, path, table string) int {
	t.Helper()
	db, err := sql.Open("sqlite", fileURI(path)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var n int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM `+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// AC 306: a backup taken while another connection writes is a consistent
// snapshot that passes PRAGMA integrity_check. Each writer statement adds
// two rows, so a torn snapshot would hold an odd count.
func TestBackupWhileWriting(t *testing.T) {
	s, path := openTest(t)
	ctx := t.Context()
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE pairs (n INTEGER)`); err != nil {
		t.Fatal(err)
	}
	wctx, stop := context.WithCancel(ctx)
	var wg sync.WaitGroup
	started := make(chan struct{})
	wg.Go(func() {
		first := true
		for wctx.Err() == nil {
			if _, err := s.db.ExecContext(wctx, `INSERT INTO pairs VALUES (1), (2)`); err == nil && first {
				first = false
				close(started)
			}
		}
	})
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	out := filepath.Join(t.TempDir(), "snap.db")
	v, err := Backup(ctx, path, out)
	stop()
	wg.Wait()
	if err != nil {
		t.Fatalf("Backup: %v", err)
	}
	head, _ := HeadVersion()
	if v != head || head == 0 {
		t.Fatalf("snapshot version %d, head %d", v, head)
	}
	if n := countRows(t, out, "pairs"); n == 0 || n%2 != 0 {
		t.Fatalf("torn or empty snapshot: %d rows", n)
	}
	// The snapshot holds the stored secrets: never world-readable.
	if fi, err := os.Stat(out); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("snapshot mode: %v %v, want 0600", fi.Mode(), err)
	}
	if _, err := CheckFile(ctx, out); err != nil {
		t.Fatal(err)
	}
	// An existing --out is refused and left as it is.
	if _, err := Backup(ctx, path, out); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("second backup over %s: %v", out, err)
	}
	missing := filepath.Join(t.TempDir(), "missing.db")
	if _, err := Backup(ctx, missing, out+"2"); !errors.Is(err, ErrNoDatabase) {
		t.Fatalf("missing source: %v", err)
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a backup of a missing source created it: %v", err)
	}
	// A relative --out that looks like a URI is a plain file name.
	t.Chdir(t.TempDir())
	if _, err := Backup(ctx, path, "file:rel.db?mode=memory"); err != nil {
		t.Fatalf("relative URI-like --out: %v", err)
	}
	if _, err := CheckFile(ctx, filepath.Join(".", "file:rel.db?mode=memory")); err != nil {
		t.Fatal(err)
	}
}

func TestRestore(t *testing.T) {
	s, path := openTest(t)
	ctx := t.Context()
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE marker (n INTEGER); INSERT INTO marker VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(t.TempDir(), "snap.db")
	if _, err := Backup(ctx, path, snap); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO marker VALUES (2)`); err != nil {
		t.Fatal(err)
	}

	// No --force: an existing database is refused.
	if _, err := Restore(ctx, snap, path, false); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("restore without force: %v", err)
	}
	// Open by "serve": refused even with --force.
	if _, err := Restore(ctx, snap, path, true); !errors.Is(err, ErrInUse) {
		t.Fatalf("restore over an open database: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	// The restored file keeps the old file's mode.
	const dstMode = 0o640
	if err := os.Chmod(path, dstMode); err != nil {
		t.Fatal(err)
	}
	// A stale WAL next to the target must not survive the restore.
	if err := os.WriteFile(path+"-wal", []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, snap, path, true); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if _, err := os.Stat(path + "-wal"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale -wal left: %v", err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != dstMode {
		t.Fatalf("restored mode %v (%v), want the old file's %v", fi.Mode(), err, dstMode)
	}
	if n := countRows(t, path, "marker"); n != 1 {
		t.Fatalf("restored %d marker rows, want the snapshot's 1", n)
	}
	// The restored file opens as a store.
	st, err := Open(ctx, path, discard())
	if err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	// Into a new path: no --force needed.
	fresh := filepath.Join(t.TempDir(), "new.db")
	if _, err := Restore(ctx, snap, fresh, false); err != nil {
		t.Fatalf("restore to a new path: %v", err)
	}
}

func TestRestoreRefusesBadSources(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	dst := filepath.Join(dir, "dst.db")

	garbage := filepath.Join(dir, "garbage.db")
	if err := os.WriteFile(garbage, []byte(strings.Repeat("not a database ", 400)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, garbage, dst, false); err == nil {
		t.Fatal("a garbage file was restored")
	}

	plain := filepath.Join(dir, "plain.db")
	db, err := sql.Open("sqlite", "file:"+plain)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `CREATE TABLE t (x)`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if _, err := Restore(ctx, plain, dst, false); err == nil || !strings.Contains(err.Error(), "not an Angelia database") {
		t.Fatalf("a non-Angelia database: %v", err)
	}

	// A snapshot from a newer binary (a schema version past the head).
	s, path := openTest(t)
	_ = s.Close()
	newer := filepath.Join(dir, "newer.db")
	if _, err := Backup(ctx, path, newer); err != nil {
		t.Fatal(err)
	}
	db, err = sql.Open("sqlite", "file:"+newer)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO `+migrationsTable+` (version_id, is_applied) VALUES (99999, 1)`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if _, err := Restore(ctx, newer, dst, false); err == nil || !strings.Contains(err.Error(), "newer than this binary") {
		t.Fatalf("a newer schema: %v", err)
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused restore wrote %s", dst)
	}
}
