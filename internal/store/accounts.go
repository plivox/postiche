package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const Inbox = "INBOX"

// Account is a mailbox owner. A catch-all account, "*@example.com", gets the
// messages for the addresses of its domain that have no account of their
// own; "*" gets the messages that no other account gets.
type Account struct {
	ID        int64     `json:"id"`
	Address   string    `json:"address"`
	CatchAll  bool      `json:"catch_all"`
	CreatedAt time.Time `json:"created_at"`
}

func newAccount(id int64, address string, createdAt int64) Account {
	return Account{
		ID:        id,
		Address:   address,
		CatchAll:  strings.HasPrefix(address, "*"),
		CreatedAt: fromMillis(createdAt),
	}
}

// accountAddress checks an account address and returns its stored spelling.
func accountAddress(address string) (string, error) {
	if address == "*" {
		return address, nil
	}

	if domain, ok := strings.CutPrefix(address, "*@"); ok {
		if _, err := mail.ParseAddress("x@" + domain); err != nil ||
			domain == "" {
			return "", fmt.Errorf("catch-all %q: %w", address, ErrInvalid)
		}

		return "*@" + strings.ToLower(domain), nil
	}

	addr, err := mail.ParseAddress(address)
	if err != nil || addr.Name != "" || strings.Contains(addr.Address, "*") {
		return "", fmt.Errorf("address %q: %w", address, ErrInvalid)
	}

	return addr.Address, nil
}

// CreateAccount creates an account with an INBOX, and delivers to it the
// queued messages that were waiting for its address, or for the addresses it
// catches. It returns the number of messages delivered.
func (s *Store) CreateAccount(
	ctx context.Context,
	address, password string,
) (*Account, int, error) {
	address, err := accountAddress(address)
	if err != nil {
		return nil, 0, err
	}

	if password == "" {
		return nil, 0, fmt.Errorf("empty password: %w", ErrInvalid)
	}

	hash, err := bcrypt.GenerateFromPassword(
		[]byte(password),
		bcrypt.DefaultCost,
	)
	if err != nil {
		return nil, 0, err
	}

	created := now()
	account := new(newAccount(0, address, created))

	var delivered int

	err = s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`INSERT INTO accounts (address, password_hash, created_at)
			VALUES (?, ?, ?)`,
			account.Address, string(hash), created)
		if isUniqueViolation(err) {
			return fmt.Errorf("account %s: %w", account.Address, ErrExists)
		} else if err != nil {
			return err
		}

		if account.ID, err = res.LastInsertId(); err != nil {
			return err
		}

		inbox, err := createMailboxTx(ctx, tx, account.ID, Inbox)
		if err != nil {
			return err
		}

		delivered, err = deliverPendingTx(ctx, tx, account.Address, inbox)

		return err
	})
	if err != nil {
		return nil, 0, err
	}

	return account, delivered, nil
}

func (s *Store) Accounts(ctx context.Context) ([]Account, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, address, created_at FROM accounts ORDER BY address`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	accounts := []Account{}

	for rows.Next() {
		var (
			id        int64
			address   string
			createdAt int64
		)

		if err := rows.Scan(&id, &address, &createdAt); err != nil {
			return nil, err
		}

		accounts = append(accounts, newAccount(id, address, createdAt))
	}

	return accounts, rows.Err()
}

func (s *Store) Account(ctx context.Context, address string) (*Account, error) {
	a, _, err := s.account(ctx, address)

	return a, err
}

func (s *Store) account(
	ctx context.Context,
	address string,
) (*Account, string, error) {
	return s.queryAccount(ctx, address, `WHERE address = ?`, address)
}

// resolveAccount returns the account that gets the messages for address:
// its own, else the catch-all of its domain, else "*".
func (s *Store) resolveAccount(
	ctx context.Context,
	address string,
) (*Account, string, error) {
	catchAll := catchAllOf(address)

	return s.queryAccount(ctx, address, `WHERE address IN (?, ?, '*')
		ORDER BY CASE WHEN address = ? THEN 0 WHEN address = ? THEN 1
		ELSE 2 END LIMIT 1`, address, catchAll, address, catchAll)
}

func catchAllOf(address string) string {
	return "*@" + address[strings.LastIndex(address, "@")+1:]
}

// queryAccount returns the first account that matches the where clause, and
// its password hash.
func (s *Store) queryAccount(
	ctx context.Context,
	address, where string,
	args ...any,
) (*Account, string, error) {
	var (
		id        int64
		stored    string
		hash      string
		createdAt int64
	)

	err := s.db.QueryRowContext(ctx,
		`SELECT id, address, password_hash, created_at FROM accounts `+where,
		args...).
		Scan(&id, &stored, &hash, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", fmt.Errorf("account %s: %w", address, ErrNotFound)
	} else if err != nil {
		return nil, "", err
	}

	a := newAccount(id, stored, createdAt)

	return &a, hash, nil
}

// Authenticate returns the account that gets the messages for address, as
// for the delivery, if the password matches: an address without an account
// logs in to its catch-all with the catch-all's password.
func (s *Store) Authenticate(
	ctx context.Context,
	address, password string,
) (*Account, error) {
	a, hash, err := s.resolveAccount(ctx, address)
	if err != nil {
		return nil, err
	}

	err = bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
	if err != nil {
		return nil, fmt.Errorf("account %s: wrong password", address)
	}

	return a, nil
}

// DeleteAccount deletes an account and its mailboxes. The queue keeps the
// messages it received.
func (s *Store) DeleteAccount(ctx context.Context, address string) error {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM accounts WHERE address = ?`, address)
	if err != nil {
		return err
	}

	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("account %s: %w", address, ErrNotFound)
	}

	return nil
}

// EnsureAccount creates an account, as CreateAccount, or sets the password
// of the account if it exists. It reports whether it created the account,
// changed its password, and how many queued messages it delivered.
func (s *Store) EnsureAccount(
	ctx context.Context,
	address, password string,
) (account *Account, created, changed bool, delivered int, err error) {
	address, err = accountAddress(address)
	if err != nil {
		return nil, false, false, 0, err
	}

	account, hash, err := s.account(ctx, address)
	if errors.Is(err, ErrNotFound) {
		account, delivered, err = s.CreateAccount(ctx, address, password)

		return account, err == nil, false, delivered, err
	} else if err != nil {
		return nil, false, false, 0, err
	}

	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil {
		return account, false, false, 0, nil
	}

	if password == "" {
		return nil, false, false, 0, fmt.Errorf(
			"empty password: %w",
			ErrInvalid,
		)
	}

	newHash, err := bcrypt.GenerateFromPassword(
		[]byte(password),
		bcrypt.DefaultCost,
	)
	if err != nil {
		return nil, false, false, 0, err
	}

	_, err = s.db.ExecContext(ctx,
		`UPDATE accounts SET password_hash = ? WHERE id = ?`,
		string(newHash), account.ID)

	return account, false, err == nil, 0, err
}
