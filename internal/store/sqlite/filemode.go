package sqlite

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
)

// The database holds token hashes, sessions and sealed secrets, so a new one
// is readable by its owner only (docs/security.md §6 item 4). SQLite gives the
// -wal and -shm files it creates the mode of the database file.

// createPrivate creates an empty database file with mode 0600, whatever the
// umask. An existing file is left as it is.
func createPrivate(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: the operator's file.
	if errors.Is(err, fs.ErrExist) {
		if _, serr := os.Stat(path); !errors.Is(serr, fs.ErrNotExist) {
			return nil // exists, or SQLite will report why it cannot be read
		}
		// A dangling symlink: create its target, which SQLite would.
		f, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0o600) //nolint:gosec // G304: the operator's file.
	}
	if err != nil {
		return fmt.Errorf("store: create %s: %w", path, err)
	}
	// The umask may have removed owner bits.
	err = f.Chmod(0o600)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("store: create %s: %w", path, err)
	}
	return nil
}

// ExposedFiles returns those of the database file at path and its -wal and
// -shm files that group or others can read, each as "path (mode)". It changes
// nothing. A missing file is not listed. On Windows, where these mode bits do
// not describe access, it returns nil.
func ExposedFiles(path string) []string {
	if runtime.GOOS == "windows" {
		return nil
	}
	// SQLite puts -wal and -shm next to the target of a symlink.
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	var out []string
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if fi, err := os.Stat(p); err == nil && fi.Mode().Perm()&0o044 != 0 {
			out = append(out, fmt.Sprintf("%s (%04o)", p, fi.Mode().Perm()))
		}
	}
	return out
}
