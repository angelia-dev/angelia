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

	modernc "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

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
// `angelia serve` writes (WAL). out must not exist: Backup creates it with mode
// 0600, owned by the user running the command, fills it, syncs it and its
// directory, then opens it read-only and runs PRAGMA integrity_check; a
// snapshot that fails the check is removed. It returns the snapshot's schema
// version, or ErrNoDatabase when src does not exist (it never creates src).
func Backup(ctx context.Context, src, out string) (int64, error) {
	if _, err := os.Stat(src); errors.Is(err, os.ErrNotExist) {
		return 0, ErrNoDatabase
	}
	// An absolute path never reads as a file: URI on the URI-enabled connection.
	out, err := filepath.Abs(out)
	if err != nil {
		return 0, fmt.Errorf("store: %w", err)
	}
	// O_EXCL: no race with a file created meanwhile, and the snapshot is never
	// world-readable. VACUUM INTO accepts an empty target file.
	f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: the operator's file.
	if errors.Is(err, os.ErrExist) {
		return 0, fmt.Errorf("store: %s already exists; pick a new file", out)
	}
	if err != nil {
		return 0, fmt.Errorf("store: %w", err)
	}
	// The umask may have removed owner bits.
	err = f.Chmod(0o600)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(out)
		return 0, fmt.Errorf("store: %w", err)
	}
	if err := vacuumInto(ctx, src, out); err != nil {
		_ = os.Remove(out)
		return 0, fmt.Errorf("store: snapshot of %s: %w", src, err)
	}
	v, err := CheckFile(ctx, out)
	if err != nil {
		_ = os.Remove(out)
		return 0, fmt.Errorf("store: the snapshot fails its check, removed: %w", err)
	}
	return v, nil
}

// vacuumInto runs VACUUM INTO out on src, opened with mode=rw so that a
// missing src is never created, then syncs out and its directory: VACUUM INTO
// itself does not fsync.
func vacuumInto(ctx context.Context, src, out string) error {
	db, err := sql.Open("sqlite", fileURI(src)+"?mode=rw&_pragma=busy_timeout("+
		strconv.Itoa(int(BusyTimeout.Milliseconds()))+")")
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	db.SetMaxOpenConns(1)
	_, err = db.ExecContext(ctx, `VACUUM INTO ?`, out)
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("vacuum into %s: %w", out, err)
	}
	if err := syncFile(out); err != nil {
		return err
	}
	return syncDir(filepath.Dir(out))
}

// fileURI returns path as an escaped file: URI without a query.
func fileURI(path string) string {
	return "file:" + (&url.URL{Path: path}).EscapedPath()
}

// syncFile fsyncs the file at path.
func syncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0) //nolint:gosec // G304: the operator's file.
	if err != nil {
		return fmt.Errorf("sync: %w", err)
	}
	err = f.Sync()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("sync %s: %w", path, err)
	}
	return nil
}

// syncDir fsyncs the directory dir, so that a file created or renamed in it
// survives a crash.
func syncDir(dir string) error {
	d, err := os.Open(dir) //nolint:gosec // G304: the operator's directory.
	if err != nil {
		return fmt.Errorf("sync: %w", err)
	}
	err = d.Sync()
	if cerr := d.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("sync %s: %w", dir, err)
	}
	return nil
}

// CheckFile opens the database file at path read-only, runs PRAGMA
// integrity_check and returns its schema version. A file that is not an
// Angelia database (no migration record) is an error.
func CheckFile(ctx context.Context, path string) (int64, error) {
	if _, err := os.Stat(path); err != nil {
		return 0, fmt.Errorf("store: %w", err)
	}
	db, err := sql.Open("sqlite", fileURI(path)+"?mode=ro")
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
// first. The lock probe only proves that nothing has dst open at that moment:
// a `serve` started between the probe and the rename would be overwritten
// under it, so serve must stay stopped for the whole restore. The copy is
// written to a temporary file next to dst, given dst's file mode, and renamed
// over it after the stale -wal and -shm files of dst are removed; run restore
// as the service user so that the new file has the right owner. It returns
// the restored schema version; the next `serve` migrates it to the head.
func Restore(ctx context.Context, from, dst string, force bool) (int64, error) {
	if fi, err := os.Stat(from + "-wal"); err == nil && fi.Size() > 0 {
		return 0, fmt.Errorf("store: %s has a WAL file (%s-wal): restore a file made by `angelia backup`", from, from)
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
		return 0, fmt.Errorf("store: %s has schema version %d, newer than this binary's %d: restore it with a newer angelia", from, v, head)
	}
	var mode fs.FileMode = 0o600
	switch fi, err := os.Stat(dst); {
	case err == nil:
		mode = fi.Mode().Perm()
		if !force {
			return 0, fmt.Errorf("store: %s already exists; pass --force to replace it", dst)
		}
		if err := checkNotInUse(ctx, dst); err != nil {
			return 0, err
		}
	case !errors.Is(err, os.ErrNotExist):
		return 0, fmt.Errorf("store: %w", err)
	}
	if err := copyAtomic(from, dst, mode); err != nil {
		return 0, fmt.Errorf("store: %w", err)
	}
	return v, nil
}

// checkNotInUse takes an exclusive lock on path without waiting: it fails
// with ErrInUse while any other connection, in any process, has the database
// open. It opens with mode=rw, so a missing path is an error, never created.
func checkNotInUse(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", fileURI(path)+
		"?mode=rw&_pragma=busy_timeout(0)&_pragma=locking_mode(EXCLUSIVE)")
	if err != nil {
		return fmt.Errorf("store: open %s: %w", path, err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	_, err = db.ExecContext(ctx, `BEGIN EXCLUSIVE; SELECT 1 FROM sqlite_master LIMIT 1; COMMIT`)
	if err == nil {
		return nil
	}
	var se *modernc.Error
	if errors.As(err, &se) {
		switch se.Code() & 0xff { // the primary code, without the extended bits
		case sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED:
			return fmt.Errorf("%w: %s is open in another process (%w); stop `angelia serve` before a restore", ErrInUse, path, err)
		}
	}
	return fmt.Errorf("store: lock probe of %s: %w", path, err)
}

// copyAtomic copies from to a temporary file with mode in dst's directory,
// syncs it, removes the -wal and -shm files of dst, renames the copy over dst
// and syncs the directory.
func copyAtomic(from, dst string, mode fs.FileMode) (err error) {
	in, err := os.Open(from) //nolint:gosec // G304: the operator's file.
	if err != nil {
		return err //nolint:wrapcheck // the caller prefixes it
	}
	defer func() { _ = in.Close() }()
	dir := filepath.Dir(dst)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(dst)+".restore-*")
	if err != nil {
		return err //nolint:wrapcheck // the caller prefixes it
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()
	err = tmp.Chmod(mode)
	if err == nil {
		_, err = io.Copy(tmp, in)
	}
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
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return err //nolint:wrapcheck // the caller prefixes it
	}
	return syncDir(dir)
}
