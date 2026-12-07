package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Standard flags, stored with this spelling.
const (
	FlagSeen    = `\Seen`
	FlagDeleted = `\Deleted`
)

var systemFlags = []string{
	`\Seen`, `\Answered`, `\Flagged`, `\Deleted`, `\Draft`,
}

type Mailbox struct {
	ID          int64  `json:"-"`
	AccountID   int64  `json:"-"`
	Name        string `json:"name"`
	UIDValidity uint32 `json:"uid_validity"`
	UIDNext     uint32 `json:"uid_next"`
	Subscribed  bool   `json:"subscribed"`
	Messages    uint32 `json:"messages"`
	Unseen      uint32 `json:"unseen"`
	Deleted     uint32 `json:"deleted"`
	Size        int64  `json:"size"`
}

// Entry is a message in a mailbox.
type Entry struct {
	UID          uint32    `json:"uid"`
	MessageID    int64     `json:"message_id"`
	Flags        []string  `json:"flags"`
	InternalDate time.Time `json:"date"`
	Size         int64     `json:"size"`
	From         string    `json:"from"`
	Subject      string    `json:"subject"`
}

func (e *Entry) HasFlag(flag string) bool {
	return slices.Contains(e.Flags, flag)
}

// CanonicalFlag spells the standard flags as in RFC 9051 and leaves the
// keywords as they are.
func CanonicalFlag(flag string) string {
	for _, f := range systemFlags {
		if strings.EqualFold(flag, f) {
			return f
		}
	}

	return flag
}

func encodeFlags(flags []string) string {
	set := make([]string, 0, len(flags))

	for _, f := range flags {
		f = CanonicalFlag(f)
		if f != "" && !slices.Contains(set, f) {
			set = append(set, f)
		}
	}

	slices.Sort(set)

	return strings.Join(set, " ")
}

func decodeFlags(s string) []string {
	if s == "" {
		return []string{}
	}

	return strings.Split(s, " ")
}

// MailboxName returns the stored spelling of a mailbox name: INBOX is case
// insensitive.
func MailboxName(name string) string {
	if strings.EqualFold(name, Inbox) {
		return Inbox
	}

	return name
}

const mailboxColumns = `
	m.id, m.account_id, m.name, m.uid_validity, m.uid_next, m.subscribed,
	COUNT(mm.uid),
	COALESCE(SUM(instr(' ' || mm.flags || ' ', ' \Seen ') = 0), 0),
	COALESCE(SUM(instr(' ' || mm.flags || ' ', ' \Deleted ') > 0), 0),
	COALESCE(SUM(msg.size), 0)
FROM mailboxes m
LEFT JOIN mailbox_messages mm ON mm.mailbox_id = m.id
LEFT JOIN messages msg ON msg.id = mm.message_id`

func scanMailbox(row interface{ Scan(...any) error }) (*Mailbox, error) {
	var m Mailbox

	err := row.Scan(&m.ID, &m.AccountID, &m.Name, &m.UIDValidity, &m.UIDNext,
		&m.Subscribed, &m.Messages, &m.Unseen, &m.Deleted, &m.Size)

	return &m, err
}

func (s *Store) Mailboxes(
	ctx context.Context,
	accountID int64,
) ([]Mailbox, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+mailboxColumns+`
		WHERE m.account_id = ? GROUP BY m.id ORDER BY m.name`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	mailboxes := []Mailbox{}

	for rows.Next() {
		m, err := scanMailbox(rows)
		if err != nil {
			return nil, err
		}

		mailboxes = append(mailboxes, *m)
	}

	return mailboxes, rows.Err()
}

func (s *Store) Mailbox(
	ctx context.Context,
	accountID int64,
	name string,
) (*Mailbox, error) {
	name = MailboxName(name)

	m, err := scanMailbox(s.db.QueryRowContext(ctx, `SELECT `+mailboxColumns+`
		WHERE m.account_id = ? AND m.name = ? GROUP BY m.id`, accountID, name))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("mailbox %s: %w", name, ErrNotFound)
	}

	return m, err
}

func (s *Store) CreateMailbox(
	ctx context.Context,
	accountID int64,
	name string,
) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		_, err := createMailboxTx(ctx, tx, accountID, name)

		return err
	})
}

func createMailboxTx(
	ctx context.Context,
	tx *sql.Tx,
	accountID int64,
	name string,
) (int64, error) {
	name = MailboxName(name)
	if name == "" {
		return 0, fmt.Errorf("empty mailbox name: %w", ErrInvalid)
	}

	// UIDVALIDITY must change when a mailbox is created again with the same
	// name.
	var last int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(uid_validity), 0) FROM mailboxes`).
		Scan(&last); err != nil {
		return 0, err
	}

	uidValidity := max(time.Now().Unix(), last+1) & 0xffffffff

	res, err := tx.ExecContext(ctx,
		`INSERT INTO mailboxes (account_id, name, uid_validity)
		VALUES (?, ?, ?)`, accountID, name, uidValidity)
	if isUniqueViolation(err) {
		return 0, fmt.Errorf("mailbox %s: %w", name, ErrExists)
	} else if err != nil {
		return 0, err
	}

	return res.LastInsertId()
}

func (s *Store) DeleteMailbox(
	ctx context.Context,
	accountID int64,
	name string,
) error {
	name = MailboxName(name)
	if name == Inbox {
		return fmt.Errorf("INBOX cannot be deleted: %w", ErrInvalid)
	}

	return s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`DELETE FROM mailboxes WHERE account_id = ? AND name = ?`,
			accountID, name)
		if err != nil {
			return err
		}

		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("mailbox %s: %w", name, ErrNotFound)
		}

		return deleteOrphansTx(ctx, tx)
	})
}

func (s *Store) RenameMailbox(
	ctx context.Context,
	accountID int64,
	name, newName string,
) error {
	name, newName = MailboxName(name), MailboxName(newName)
	if name == Inbox || newName == Inbox {
		return fmt.Errorf("INBOX cannot be renamed: %w", ErrInvalid)
	}

	res, err := s.db.ExecContext(ctx,
		`UPDATE mailboxes SET name = ? WHERE account_id = ? AND name = ?`,
		newName, accountID, name)
	if isUniqueViolation(err) {
		return fmt.Errorf("mailbox %s: %w", newName, ErrExists)
	} else if err != nil {
		return err
	}

	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("mailbox %s: %w", name, ErrNotFound)
	}

	return nil
}

func (s *Store) SetSubscribed(
	ctx context.Context,
	accountID int64,
	name string,
	subscribed bool,
) error {
	name = MailboxName(name)

	res, err := s.db.ExecContext(ctx,
		`UPDATE mailboxes SET subscribed = ? WHERE account_id = ? AND name = ?`,
		subscribed, accountID, name)
	if err != nil {
		return err
	}

	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("mailbox %s: %w", name, ErrNotFound)
	}

	return nil
}

const entryColumns = `
	mm.uid, mm.message_id, mm.flags, mm.internal_date,
	msg.size, msg.header_from, msg.subject
FROM mailbox_messages mm
JOIN messages msg ON msg.id = mm.message_id`

func scanEntry(row interface{ Scan(...any) error }) (*Entry, error) {
	var (
		e     Entry
		flags string
		date  int64
	)

	err := row.Scan(&e.UID, &e.MessageID, &flags, &date, &e.Size, &e.From,
		&e.Subject)
	e.Flags = decodeFlags(flags)
	e.InternalDate = fromMillis(date)

	return &e, err
}

// Entries lists the messages of a mailbox, by UID.
func (s *Store) Entries(ctx context.Context, mailboxID int64) ([]Entry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+entryColumns+`
		WHERE mm.mailbox_id = ? ORDER BY mm.uid`, mailboxID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	entries := []Entry{}

	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}

		entries = append(entries, *e)
	}

	return entries, rows.Err()
}

func (s *Store) Entry(
	ctx context.Context,
	mailboxID int64,
	uid uint32,
) (*Entry, error) {
	e, err := scanEntry(s.db.QueryRowContext(ctx, `SELECT `+entryColumns+`
		WHERE mm.mailbox_id = ? AND mm.uid = ?`, mailboxID, uid))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("message %d: %w", uid, ErrNotFound)
	}

	return e, err
}

// Raw returns a message as received.
func (s *Store) Raw(ctx context.Context, messageID int64) ([]byte, error) {
	var raw []byte

	err := s.db.QueryRowContext(ctx,
		`SELECT raw FROM messages WHERE id = ?`, messageID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("message %d: %w", messageID, ErrNotFound)
	}

	return raw, err
}

// Append adds a message to a mailbox, as the IMAP APPEND command does.
func (s *Store) Append(
	ctx context.Context,
	mailboxID int64,
	raw []byte,
	flags []string,
	date time.Time,
) (uint32, error) {
	var uid uint32

	if date.IsZero() {
		date = time.Now()
	}

	err := s.tx(ctx, func(tx *sql.Tx) error {
		messageID, err := insertMessageTx(ctx, tx, "imap", "", "", raw)
		if err != nil {
			return err
		}

		uid, err = addEntryTx(ctx, tx, mailboxID, messageID,
			encodeFlags(flags), date.UnixMilli())

		return err
	})

	return uid, err
}

// Copy copies messages to another mailbox. It returns the UIDs of the
// messages copied, and their UIDs in the destination.
func (s *Store) Copy(
	ctx context.Context,
	mailboxID int64,
	uids []uint32,
	destID int64,
) (srcUIDs, destUIDs []uint32, err error) {
	err = s.tx(ctx, func(tx *sql.Tx) error {
		for _, uid := range uids {
			var (
				messageID, date int64
				flags           string
			)

			err := tx.QueryRowContext(ctx,
				`SELECT message_id, flags, internal_date FROM mailbox_messages
				WHERE mailbox_id = ? AND uid = ?`, mailboxID, uid).
				Scan(&messageID, &flags, &date)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			} else if err != nil {
				return err
			}

			destUID, err := addEntryTx(ctx, tx, destID, messageID, flags, date)
			if err != nil {
				return err
			}

			srcUIDs = append(srcUIDs, uid)
			destUIDs = append(destUIDs, destUID)
		}

		return nil
	})

	return srcUIDs, destUIDs, err
}

func (s *Store) SetFlags(
	ctx context.Context,
	mailboxID int64,
	uid uint32,
	flags []string,
) ([]string, error) {
	encoded := encodeFlags(flags)

	_, err := s.db.ExecContext(
		ctx,
		`UPDATE mailbox_messages SET flags = ? WHERE mailbox_id = ? AND uid = ?`,
		encoded,
		mailboxID,
		uid,
	)

	return decodeFlags(encoded), err
}

// Remove removes messages from a mailbox.
func (s *Store) Remove(
	ctx context.Context,
	mailboxID int64,
	uids []uint32,
) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, uid := range uids {
			if _, err := tx.ExecContext(ctx,
				`DELETE FROM mailbox_messages WHERE mailbox_id = ? AND uid = ?`,
				mailboxID, uid); err != nil {
				return err
			}
		}

		return deleteOrphansTx(ctx, tx)
	})
}

func addEntryTx(
	ctx context.Context,
	tx *sql.Tx,
	mailboxID, messageID int64,
	flags string,
	date int64,
) (uint32, error) {
	var uid uint32

	err := tx.QueryRowContext(ctx,
		`UPDATE mailboxes SET uid_next = uid_next + 1 WHERE id = ?
		RETURNING uid_next - 1`, mailboxID).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("mailbox %d: %w", mailboxID, ErrNotFound)
	} else if err != nil {
		return 0, err
	}

	_, err = tx.ExecContext(ctx,
		`INSERT INTO mailbox_messages
		(mailbox_id, uid, message_id, flags, internal_date)
		VALUES (?, ?, ?, ?, ?)`, mailboxID, uid, messageID, flags, date)

	return uid, err
}

// deleteOrphansTx deletes the messages added with IMAP that are no longer in
// any mailbox. Messages received over SMTP stay in the queue.
func deleteOrphansTx(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM messages
		WHERE source = 'imap' AND id NOT IN
		(SELECT message_id FROM mailbox_messages)`)

	return err
}
