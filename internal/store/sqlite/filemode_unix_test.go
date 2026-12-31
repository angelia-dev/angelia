//go:build unix

package sqlite

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

// setUmask sets the process umask and restores it when the test ends. Call it
// once per test, then syscall.Umask to change it. The tests that use it must
// not run in parallel.
func setUmask(t *testing.T, mask int) {
	t.Helper()
	old := syscall.Umask(mask)
	t.Cleanup(func() { syscall.Umask(old) })
}

func wantMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != want {
		t.Errorf("%s: mode %04o, want %04o", path, got, want)
	}
}

// Issue #323: a new database and its -wal/-shm are 0600 whatever the umask.
func TestOpenCreatesFilesOwnerOnly(t *testing.T) {
	setUmask(t, 0o022)
	for _, mask := range []int{0o000, 0o022, 0o277} {
		syscall.Umask(mask)
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // G302: a directory.
			t.Fatal(err)
		}
		path := filepath.Join(dir, "a.db")
		s, err := Open(t.Context(), path, nil)
		if err != nil {
			t.Fatalf("umask %04o: %v", mask, err)
		}
		for _, p := range []string{path, path + "-wal", path + "-shm"} {
			wantMode(t, p, 0o600)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// A dangling symlink, absolute or relative, also through a second link, is
// followed as SQLite would, and the target it creates is 0600.
func TestOpenThroughDanglingSymlink(t *testing.T) {
	setUmask(t, 0)
	for _, name := range []string{"absolute", "relative", "chain"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			sub := filepath.Join(dir, "sub")
			if err := os.Mkdir(sub, 0o700); err != nil {
				t.Fatal(err)
			}
			target, link := filepath.Join(sub, "target.db"), filepath.Join(dir, "link.db")
			dest := target
			switch name {
			case "relative":
				dest = filepath.Join("sub", "target.db")
			case "chain":
				dest = "second.db"
				if err := os.Symlink(target, filepath.Join(dir, dest)); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(dest, link); err != nil {
				t.Fatal(err)
			}
			s, err := Open(t.Context(), link, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = s.Close() }()
			wantMode(t, target, 0o600)
		})
	}
}

// Only a file createPrivate created is chmodded: an existing target of a
// symlink keeps its mode.
func TestCreatePrivateLeavesExistingTarget(t *testing.T) {
	dir := t.TempDir()
	target, link := filepath.Join(dir, "target.db"), filepath.Join(dir, "link.db")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o640); err != nil { //nolint:gosec // G302: the mode under test.
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := createPrivate(link); err != nil {
		t.Fatal(err)
	}
	wantMode(t, target, 0o640)
}

// An existing database keeps its mode.
func TestOpenKeepsExistingMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.db")
	s, err := Open(t.Context(), path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil { //nolint:gosec // G302: the mode under test.
		t.Fatal(err)
	}
	s, err = Open(t.Context(), path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	wantMode(t, path, 0o644)
}

func TestExposedFiles(t *testing.T) {
	setUmask(t, 0)
	dir := t.TempDir()
	path := filepath.Join(dir, "a.db")
	if got := ExposedFiles(path); len(got) != 0 {
		t.Errorf("missing database: %v", got)
	}
	for p, mode := range map[string]os.FileMode{path: 0o600, path + "-wal": 0o640, path + "-shm": 0o604} {
		if err := os.WriteFile(p, nil, mode); err != nil {
			t.Fatal(err)
		}
	}
	// SQLite puts -wal and -shm next to the target of a symlinked database.
	link := filepath.Join(t.TempDir(), "link.db")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{resolved + "-wal (0640)", resolved + "-shm (0604)"}
	for _, p := range []string{path, link} {
		if got := ExposedFiles(p); !slices.Equal(got, want) {
			t.Errorf("ExposedFiles(%s) = %v, want %v", p, got, want)
		}
	}
}

// Issue #323: the backup snapshot is 0600 whatever the umask.
func TestBackupSnapshotOwnerOnly(t *testing.T) {
	setUmask(t, 0o022)
	for _, mask := range []int{0o000, 0o277} {
		syscall.Umask(0o022)
		src := filepath.Join(t.TempDir(), "a.db")
		s, err := Open(t.Context(), src, nil)
		if err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(t.TempDir(), "snap.db")
		if err := os.Chmod(filepath.Dir(out), 0o700); err != nil { //nolint:gosec // G302: a directory.
			t.Fatal(err)
		}
		syscall.Umask(mask)
		if _, err := Backup(t.Context(), src, out); err != nil {
			t.Fatalf("umask %04o: %v", mask, err)
		}
		wantMode(t, out, 0o600)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
