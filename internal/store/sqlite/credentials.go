package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/angelia-dev/angelia/internal/store"
)

// The credentials of a database file, for `angelia restore` (issue #324).
// Neither function creates or migrates the file: the next `serve` does.

// credentialPage is the page size of the reads below.
const credentialPage = 500

// Credentials counts the credentials of a database that still work.
type Credentials struct {
	Tokens   int // API tokens neither revoked nor expired
	Sessions int // UI sessions neither revoked, expired nor idle
}

// ActiveCredentials counts the API tokens and UI sessions of the database
// file at path that are active at now; a session last seen at or before
// idleSince is idle. A file older than these tables holds none.
func ActiveCredentials(ctx context.Context, path string, now, idleSince time.Time) (Credentials, error) {
	var c Credentials
	s, err := openExisting(path)
	if err != nil {
		return c, err
	}
	defer func() { _ = s.Close() }()

	ok, err := s.hasTable(ctx, "api_token")
	for after := ""; ok && err == nil; {
		var page []store.APIToken
		page, err = s.ListAPITokens(ctx, after, credentialPage, false)
		for _, t := range page {
			after = t.ID
			if t.ExpiresAt == nil || t.ExpiresAt.After(now) {
				c.Tokens++
			}
		}
		ok = len(page) == credentialPage
	}
	if err != nil {
		return c, err
	}

	ok, err = s.hasTable(ctx, "ui_session")
	for after := ""; ok && err == nil; {
		var page []store.UISession
		page, err = s.ListUISessions(ctx, store.UISessionQuery{AfterID: after, Limit: credentialPage, Now: now, IdleSince: idleSince})
		for _, u := range page {
			after = u.ID
		}
		c.Sessions += len(page)
		ok = len(page) == credentialPage
	}
	return c, err
}

// RevokeAllUISessions revokes, at at and by by, every UI session of the
// database file at path that is not revoked yet, the expired and idle ones
// included: a longer idle timeout would bring an idle one back. API tokens
// are not touched.
func RevokeAllUISessions(ctx context.Context, path string, at time.Time, by string) error {
	s, err := openExisting(path)
	if err != nil {
		return err
	}
	defer func() { _ = s.Close() }()

	ok, err := s.hasTable(ctx, "ui_session")
	for after := ""; ok && err == nil; {
		var page []store.UISession
		page, err = s.ListUISessions(ctx, store.UISessionQuery{AfterID: after, Limit: credentialPage, IncludeEnded: true})
		for _, u := range page {
			after = u.ID
			if u.RevokedAt != nil {
				continue
			}
			if _, err := s.RevokeUISession(ctx, u.ID, at, by); err != nil {
				return err
			}
		}
		ok = len(page) == credentialPage
	}
	return err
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
