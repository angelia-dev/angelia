package main

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/angelia-dev/angelia/internal/config"
	"github.com/angelia-dev/angelia/internal/store/open"
	"github.com/angelia-dev/angelia/internal/store/sqlite"
)

// `angelia backup` and `angelia restore` (story #306): a SQLite snapshot and
// its offline restore. See docs/operations/backup.md.

func newBackupCmd() *cobra.Command {
	var out string
	cmd := &cobra.Command{
		Use:   "backup --out FILE",
		Short: "Write a consistent snapshot of the SQLite database (online)",
		Long: `Write a consistent snapshot of the instance's SQLite database to a new file,
with VACUUM INTO. It may run while angelia serve runs. The database comes from
database.dsn of the instance configuration (--config or ANGELIA_CONFIG). An
existing file is never overwritten. The snapshot is then opened and checked
with PRAGMA integrity_check.

The secrets key is not in the database: back up secrets.key_file separately.
On Postgres, use pg_dump instead (docs/operations/backup.md).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, err := sqliteDBPath(cmd, "backup", "pg_dump")
			if err != nil {
				return err
			}
			v, err := sqlite.Backup(cmd.Context(), path, out)
			if errors.Is(err, sqlite.ErrNoDatabase) {
				return fmt.Errorf("backup: %w: %s (check database.dsn)", open.ErrNoDatabase, path)
			}
			if err != nil {
				return fmt.Errorf("backup: %w", err)
			}
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "wrote %s (schema version %d, integrity check ok)\n", out, v)
			return nil
		},
	}
	cmd.Flags().StringVar(&out, "out", "", "the snapshot file to create (must not exist)")
	_ = cmd.MarkFlagRequired("out")
	return cmd
}

func newRestoreCmd() *cobra.Command {
	var from string
	var force bool
	cmd := &cobra.Command{
		Use:   "restore --from FILE [--force]",
		Short: "Replace the SQLite database with a snapshot (offline: stop serve first)",
		Long: `Replace the instance's SQLite database (database.dsn) with a snapshot made by
angelia backup. Stop angelia serve first: the command refuses a database that
another process has open. The snapshot must pass PRAGMA integrity_check and
have a schema version no newer than this binary's; the next serve migrates it.
An existing database is replaced only with --force. The copy is written next
to the database and renamed over it; the old -wal and -shm files are removed.

Restore the secrets key that matched the snapshot too (secrets.key_file, or
secrets.previous_key_files). On Postgres, use pg_restore instead.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, err := sqliteDBPath(cmd, "restore", "pg_restore")
			if err != nil {
				return err
			}
			v, err := sqlite.Restore(cmd.Context(), from, path, force)
			if err != nil {
				return fmt.Errorf("restore: %w", err)
			}
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "restored %s from %s (schema version %d)\n", path, from, v)
			return nil
		},
	}
	cmd.Flags().StringVar(&from, "from", "", "the snapshot to restore, made by angelia backup")
	cmd.Flags().BoolVar(&force, "force", false, "replace an existing database")
	_ = cmd.MarkFlagRequired("from")
	return cmd
}

// sqliteDBPath returns the SQLite file of the configured database.dsn. On
// Postgres it fails with a pointer to the Postgres tool.
func sqliteDBPath(cmd *cobra.Command, what, pgTool string) (string, error) {
	cfg, err := loadConfig(cmd)
	if err != nil {
		return "", err
	}
	e, err := open.EngineOf(cfg.Database.DSN)
	if err != nil {
		return "", fmt.Errorf("%s: %w", what, err)
	}
	if e == open.Postgres {
		return "", fmt.Errorf("%s: database.dsn is Postgres, which angelia %s does not support; use %s (see docs/operations/backup.md)", what, what, pgTool)
	}
	path, err := config.Database{DSN: cfg.Database.DSN}.SQLitePath()
	if err != nil {
		return "", fmt.Errorf("%s: %w", what, err)
	}
	return path, nil
}
