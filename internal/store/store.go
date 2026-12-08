// Package store keeps the accounts, mailboxes and messages in SQLite.
//
// Every message received over SMTP is kept in the queue (the messages table,
// with source "smtp"), with one row per recipient in the recipients table.
// A recipient that matches an account is delivered to its INBOX at once;
// the others wait until an account with their address is created.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	_ "modernc.org/sqlite" // SQLite driver, without cgo
)

var (
	ErrNotFound = errors.New("not found")
	ErrExists   = errors.New("already exists")
	ErrInvalid  = errors.New("invalid")
)

const schema = `
CREATE TABLE IF NOT EXISTS accounts (
	id            INTEGER PRIMARY KEY,
	address       TEXT NOT NULL UNIQUE COLLATE NOCASE,
	password_hash TEXT NOT NULL,
	created_at    INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS mailboxes (
	id           INTEGER PRIMARY KEY,
	account_id   INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
	name         TEXT NOT NULL,
	uid_validity INTEGER NOT NULL,
	uid_next     INTEGER NOT NULL DEFAULT 1,
	subscribed   INTEGER NOT NULL DEFAULT 1,
	UNIQUE (account_id, name)
);

CREATE TABLE IF NOT EXISTS messages (
	id          INTEGER PRIMARY KEY,
	source      TEXT NOT NULL,
	received_at INTEGER NOT NULL,
	remote      TEXT NOT NULL DEFAULT '',
	mail_from   TEXT NOT NULL DEFAULT '',
	header_from TEXT NOT NULL DEFAULT '',
	subject     TEXT NOT NULL DEFAULT '',
	size        INTEGER NOT NULL,
	raw         BLOB NOT NULL
);

CREATE TABLE IF NOT EXISTS recipients (
	message_id   INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
	address      TEXT NOT NULL COLLATE NOCASE,
	delivered_at INTEGER,
	delivered_to TEXT,
	PRIMARY KEY (message_id, address)
);

CREATE INDEX IF NOT EXISTS recipients_pending
	ON recipients (address) WHERE delivered_at IS NULL;

CREATE TABLE IF NOT EXISTS mailbox_messages (
	mailbox_id    INTEGER NOT NULL REFERENCES mailboxes(id) ON DELETE CASCADE,
	uid           INTEGER NOT NULL,
	message_id    INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
	flags         TEXT NOT NULL DEFAULT '',
	internal_date INTEGER NOT NULL,
	PRIMARY KEY (mailbox_id, uid)
);

CREATE INDEX IF NOT EXISTS mailbox_messages_message
	ON mailbox_messages (message_id);
`

// schemaVersion is stored in PRAGMA user_version. Raise it, and add the
// migration to migrate, when the schema changes.
const schemaVersion = 1

type Store struct {
	db *sql.DB
}

// Open opens, and creates if needed, the database at path. ":memory:" keeps
// everything in memory.
func Open(path string) (*Store, error) {
	pragmas := url.Values{}
	pragmas.Add("_pragma", "foreign_keys(1)")
	pragmas.Add("_pragma", "busy_timeout(5000)")

	if path != ":memory:" {
		pragmas.Add("_pragma", "journal_mode(WAL)")
	}

	db, err := sql.Open("sqlite", "file:"+path+"?"+pragmas.Encode())
	if err != nil {
		return nil, err
	}

	// One connection: writes are serialized, and ":memory:" is one database.
	db.SetMaxOpenConns(1)

	if err := migrate(db); err != nil {
		db.Close()

		return nil, fmt.Errorf("open store %s: %w", path, err)
	}

	return &Store{db: db}, nil
}

func migrate(db *sql.DB) error {
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}

	if version > schemaVersion {
		return fmt.Errorf("schema version %d is newer than this postiche (%d)",
			version, schemaVersion)
	}

	if _, err := db.Exec(schema); err != nil {
		return err
	}

	// Databases created before the version was recorded.
	if version == 0 {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(
			'recipients') WHERE name = 'delivered_to'`).Scan(&n); err != nil {
			return err
		}

		if n == 0 {
			if _, err := db.Exec(
				`ALTER TABLE recipients ADD COLUMN delivered_to TEXT`,
			); err != nil {
				return err
			}
		}
	}

	_, err := db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, schemaVersion))

	return err
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) tx(ctx context.Context, f func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}

	if err := f(tx); err != nil {
		_ = tx.Rollback()

		return err
	}

	return tx.Commit()
}

func now() int64 {
	return time.Now().UnixMilli()
}

func fromMillis(ms int64) time.Time {
	return time.UnixMilli(ms).UTC()
}

func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint")
}
