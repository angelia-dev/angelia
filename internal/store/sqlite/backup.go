package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/angelia-dev/angelia/internal/store/migrations"
)

// ErrInUse is returned by [Restore] when another connection, such as a running
// `angelia serve`, has the target database open.
var ErrInUse = errors.New("store: the database is in use")

// HeadVersion returns the latest migration version this binary embeds.
func HeadVersion() (int64, error) {
	entries, err := fs.ReadDir(migrations.SQLite(), ".")
	if err != nil {
		return 0, fmt.Errorf("store: list migrations: %w", err)
	}
	var head int64
	for _, e := range entries {
		num, _, ok := strings.Cut(e.Name(), "_")
		if !ok || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		if v, err := strconv.ParseInt(num, 10, 64); err == nil && v > head {
			head = v
		}
	}
	return head, nil
}

// Backup writes a consistent snapshot of the database file at src to out with
// VACUUM INTO, which runs in one read transaction and so may run while
// `angelia serve` writes (WAL). It refuses an existing out, then opens the
// snapshot read-only and runs PRAGMA integrity_check; a snapshot that fails
// the check is removed. It returns the snapshot's schema version.
// ErrNoDatabase when src does not exist.
func Backup(ctx context.Context, src, out string) (int64, error) {
	if _, err := os.Stat(src); errors.Is(err, os.ErrNotExist) {
		return 0, ErrNoDatabase
	}
	if _, err := os.Lstat(out); err == nil {
		return 0, fmt.Errorf("store: backup: %s already exists; pick a new file", out)
	} else if !errors.Is(err, os.ErrNotExist) {
		return 0, fmt.Errorf("store: backup: %w", err)
	}
	db, err := openDB(src)
	if err != nil {
		return 0, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.ExecContext(ctx, `VACUUM INTO ?`, out)
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(out)
		return 0, fmt.Errorf("store: backup %s: %w", src, err)
	}
	v, err := CheckFile(ctx, out)
	if err != nil {
		_ = os.Remove(out)
		return 0, fmt.Errorf("store: backup: the snapshot fails its check, removed: %w", err)
	}
	return v, nil
}

// CheckFile opens the database file at path read-only, runs PRAGMA
// integrity_check and returns its schema version. A file that is not an
// Angelia database (no migration record) is an error.
func CheckFile(ctx context.Context, path string) (int64, error) {
	if _, err := os.Stat(path); err != nil {
		return 0, fmt.Errorf("store: %w", err)
	}
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath()+"?mode=ro")
	if err != nil {
		return 0, fmt.Errorf("store: open %s: %w", path, err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(ctx, `PRAGMA integrity_check`)
	if err != nil {
		return 0, fmt.Errorf("store: integrity check of %s: %w", path, err)
	}
	var problems []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			_ = rows.Close()
			return 0, fmt.Errorf("store: integrity check of %s: %w", path, err)
		}
		problems = append(problems, s)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, fmt.Errorf("store: integrity check of %s: %w", path, err)
	}
	if len(problems) != 1 || problems[0] != "ok" {
		if len(problems) > 5 {
			problems = append(problems[:5], "…")
		}
		return 0, fmt.Errorf("store: integrity check of %s failed: %s", path, strings.Join(problems, "; "))
	}
	v, err := (&Store{db: db}).SchemaVersion(ctx)
	if err != nil {
		return 0, err
	}
	if v == 0 {
		return 0, fmt.Errorf("store: %s is not an Angelia database (no schema version)", path)
	}
	return v, nil
}

// Restore replaces the database file at dst with the snapshot at from, which
// must pass [CheckFile], have no WAL of its own and a schema version no newer
// than [HeadVersion]. An existing dst is replaced only with force, and never
// while another connection has it open ([ErrInUse]): stop `angelia serve`
// first. The copy is written to a temporary file next to dst and renamed over
// it, after the stale -wal and -shm files of dst are removed. It returns the
// restored schema version; the next `serve` migrates it to the head.
func Restore(ctx context.Context, from, dst string, force bool) (int64, error) {
	if fi, err := os.Stat(from + "-wal"); err == nil && fi.Size() > 0 {
		return 0, fmt.Errorf("store: restore: %s has a WAL file (%s-wal): restore a file made by `angelia backup`", from, from)
	}
	v, err := CheckFile(ctx, from)
	if err != nil {
		return 0, err
	}
	head, err := HeadVersion()
	if err != nil {
		return 0, err
	}
	if v > head {
		return 0, fmt.Errorf("store: restore: %s has schema version %d, newer than this binary's %d: restore it with a newer angelia", from, v, head)
	}
	switch _, err := os.Stat(dst); {
	case err == nil:
		if !force {
			return 0, fmt.Errorf("store: restore: %s already exists; pass --force to replace it", dst)
		}
		if err := checkNotInUse(ctx, dst); err != nil {
			return 0, err
		}
	case !errors.Is(err, os.ErrNotExist):
		return 0, fmt.Errorf("store: restore: %w", err)
	}
	if err := copyAtomic(from, dst); err != nil {
		return 0, fmt.Errorf("store: restore: %w", err)
	}
	return v, nil
}

// checkNotInUse takes an exclusive lock on path without waiting: it fails
// while any other connection, in any process, has the database open.
func checkNotInUse(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath()+
		"?_pragma=busy_timeout(0)&_pragma=locking_mode(EXCLUSIVE)")
	if err != nil {
		return fmt.Errorf("store: open %s: %w", path, err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, `BEGIN EXCLUSIVE; SELECT 1 FROM sqlite_master LIMIT 1; COMMIT`); err != nil {
		return fmt.Errorf("%w: %s is open in another process (%v); stop `angelia serve` before a restore", ErrInUse, path, err)
	}
	return nil
}

// copyAtomic copies from to a temporary file in dst's directory, syncs it,
// removes the -wal and -shm files of dst and renames the copy over dst.
func copyAtomic(from, dst string) (err error) {
	in, err := os.Open(from) //nolint:gosec // G304: the operator's file.
	if err != nil {
		return err //nolint:wrapcheck // the caller prefixes it
	}
	defer func() { _ = in.Close() }()
	tmp, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".restore-*")
	if err != nil {
		return err //nolint:wrapcheck // the caller prefixes it
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()
	_, err = io.Copy(tmp, in)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err //nolint:wrapcheck // the caller prefixes it
	}
	// A stale WAL left next to the new file would be replayed onto it.
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(dst + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err //nolint:wrapcheck // the caller prefixes it
		}
	}
	return os.Rename(tmp.Name(), dst) //nolint:wrapcheck // the caller prefixes it
}
