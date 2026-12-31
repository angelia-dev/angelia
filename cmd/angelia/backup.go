package main

import (
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/angelia-dev/angelia/internal/apitoken"
	"github.com/angelia-dev/angelia/internal/config"
	"github.com/angelia-dev/angelia/internal/store/open"
	"github.com/angelia-dev/angelia/internal/store/sqlite"
	"github.com/angelia-dev/angelia/internal/webauth"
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
	var force, revokeSessions bool
	cmd := &cobra.Command{
		Use:   "restore --from FILE [--force] [--revoke-sessions]",
		Short: "Replace the SQLite database with a snapshot (offline: stop serve first)",
		Long: `Replace the instance's SQLite database (database.dsn) with a snapshot made by
angelia backup. Stop angelia serve first: the command refuses a database that
another process has open. The snapshot must pass PRAGMA integrity_check and
have a schema version no newer than this binary's; the next serve migrates it.
An existing database is replaced only with --force. The copy is written next
to the database and renamed over it; the old -wal and -shm files are removed.

Restore the secrets key that matched the snapshot too (secrets.key_file, or
secrets.previous_key_files). On Postgres, use pg_restore instead.

API tokens and UI sessions revoked after the snapshot are active again: the
command prints how many the restored database holds. --revoke-sessions ends
every UI session. Tokens are never touched: check them with angelia token list
and revoke them with angelia token revoke.`,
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
			return reportCredentials(cmd, path, revokeSessions)
		},
	}
	cmd.Flags().StringVar(&from, "from", "", "the snapshot to restore, made by angelia backup")
	cmd.Flags().BoolVar(&force, "force", false, "replace an existing database")
	cmd.Flags().BoolVar(&revokeSessions, "revoke-sessions", false, "end every UI session of the restored database")
	_ = cmd.MarkFlagRequired("from")
	return cmd
}

// reportCredentials prints the API tokens and UI sessions that work in the
// restored database at path, after ending the sessions if asked, and warns
// that revocations made after the snapshot are lost (issue #324).
func reportCredentials(cmd *cobra.Command, path string, revokeSessions bool) error {
	cfg, err := loadConfig(cmd)
	if err != nil {
		return err
	}
	now := time.Now()
	// As the api role judges an idle session.
	idleSince := now.Add(-(cfg.UI.Session.IdleTimeout + webauth.IdleSlack))
	c, err := sqlite.ActiveCredentials(cmd.Context(), path, now, idleSince, now.Add(-cfg.UI.Session.MaxLifetime))
	if err != nil {
		return fmt.Errorf("restore: the database is restored, but its tokens and sessions could not be read: %w", err)
	}
	w := cmd.ErrOrStderr()
	lost := "tokens and sessions"
	if revokeSessions {
		if err := sqlite.RevokeAllUISessions(cmd.Context(), path, now, apitoken.CreatedByLocal); err != nil {
			return fmt.Errorf("restore: the database is restored, but its UI sessions were not all ended: %w", err)
		}
		_, _ = fmt.Fprintf(w, "ended every UI session of the restored database (%d were active)\n", c.Sessions)
		c.Sessions, lost = 0, "tokens"
	}
	_, _ = fmt.Fprintf(w, "active API tokens: %d, active UI sessions: %d\n", c.Tokens, c.Sessions)
	_, _ = fmt.Fprintf(w, "warning: %s revoked after the snapshot was taken are active again\n", lost)
	_, _ = fmt.Fprintln(w, "check the tokens with `angelia token list` and revoke them with `angelia token revoke`")
	if !revokeSessions {
		_, _ = fmt.Fprintln(w, "to end every UI session, run the restore again with --force --revoke-sessions before you start `angelia serve`")
	}
	return nil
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
