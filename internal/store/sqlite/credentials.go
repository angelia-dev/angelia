package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"
)

// The credentials of a database file, for `angelia restore` (issue #324).
// Neither function creates or migrates the file: the next `serve` does.

// Credentials counts the credentials of a database that still work.
type Credentials struct {
	Tokens   int64 // API tokens neither revoked nor expired
	Sessions int64 // UI sessions neither revoked, expired nor idle
}

// ActiveCredentials counts the API tokens and UI sessions of the database
// file at path that are active at now. A session last seen at or before
// idleSince is idle, and one created at or before createdSince is past the
// maximum lifetime. A file older than these tables holds none.
func ActiveCredentials(ctx context.Context, path string, now, idleSince, createdSince time.Time) (Credentials, error) {
	var c Credentials
	s, err := openExisting(path)
	if err != nil {
		return c, err
	}
	defer func() { _ = s.Close() }()

	ok, err := s.hasTable(ctx, "api_token")
	if err != nil {
		return c, err
	}
	if ok {
		if c.Tokens, err = s.q.CountUsableAPITokens(ctx, millis(now)); err != nil {
			return c, wrap(err, "count usable api tokens", "")
		}
	}
	ok, err = s.hasTable(ctx, "ui_session")
	if err != nil {
		return c, err
	}
	if ok {
		c.Sessions, err = s.q.CountUsableUISessions(ctx, CountUsableUISessionsParams{
			Now: millis(now), IdleSince: millis(idleSince), CreatedSince: millis(createdSince),
		})
	}
	return c, wrap(err, "count usable ui sessions", "")
}

// RevokeAllUISessions revokes, at at and by by, every UI session of the
// database file at path that is not revoked yet, the expired and idle ones
// included: a longer idle timeout would bring an idle one back. It is one
// statement, so all of them end or none. API tokens are not touched.
func RevokeAllUISessions(ctx context.Context, path string, at time.Time, by string) error {
	s, err := openExisting(path)
	if err != nil {
		return err
	}
	defer func() { _ = s.Close() }()

	ok, err := s.hasTable(ctx, "ui_session")
	if err != nil || !ok {
		return err
	}
	return wrap(s.q.RevokeAllUISessions(ctx, RevokeAllUISessionsParams{RevokedAt: millis(at), RevokedBy: by}), "revoke all ui sessions", "")
}

// openExisting opens the database file at path read-write, without creating
// or migrating it. [ErrNoDatabase] when it does not exist.
func openExisting(path string) (*Store, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoDatabase
	}
	db, err := sql.Open("sqlite", fileURI(path)+"?mode=rw&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	return &Store{db: db, q: New(db)}, nil
}

func (s *Store) hasTable(ctx context.Context, name string) (bool, error) {
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?)`, name).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("store: look up table %s: %w", name, err)
	}
	return ok, nil
}
