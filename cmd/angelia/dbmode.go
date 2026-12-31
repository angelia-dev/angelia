package main

import (
	"context"
	"log/slog"
	"strings"

	"github.com/angelia-dev/angelia/internal/config"
	"github.com/angelia-dev/angelia/internal/store/open"
	"github.com/angelia-dev/angelia/internal/store/sqlite"
)

// warnDatabaseMode logs one warning when the SQLite database, or its -wal or
// -shm file, is readable by group or others (docs/security.md §6 item 4). It
// does not change the files. A DSN it cannot read is left to the store open.
func warnDatabaseMode(ctx context.Context, cfg *config.Config, log *slog.Logger) {
	if e, err := open.EngineOf(cfg.Database.DSN); err != nil || e != open.SQLite {
		return
	}
	path, err := cfg.Database.SQLitePath()
	if err != nil {
		return
	}
	if files := sqlite.ExposedFiles(path); len(files) > 0 {
		log.WarnContext(ctx, "the database is readable by group or others; it holds token hashes, sessions and sealed secrets, so chmod 600 these files",
			"files", strings.Join(files, ", "))
	}
}
