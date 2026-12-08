package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"mime"
	"net/mail"
	"strings"
	"time"
)

// QueueMessage is a message received over SMTP.
type QueueMessage struct {
	ID         int64       `json:"id"`
	ReceivedAt time.Time   `json:"received_at"`
	Remote     string      `json:"remote"`
	MailFrom   string      `json:"mail_from"`
	From       string      `json:"from"`
	Subject    string      `json:"subject"`
	Size       int64       `json:"size"`
	Status     string      `json:"status"`
	Recipients []Recipient `json:"recipients"`
}

// Recipient is a recipient of a queued message. DeliveredTo is the account
// that got it: the recipient's own, or a catch-all.
type Recipient struct {
	Address     string     `json:"address"`
	DeliveredAt *time.Time `json:"delivered_at"`
	DeliveredTo string     `json:"delivered_to,omitempty"`
}

const (
	StatusPending   = "pending"   // a recipient has no account yet
	StatusDelivered = "delivered" // every recipient has an account
)

// Envelope is what the SMTP server received.
type Envelope struct {
	Remote string
	From   string
	To     []string
	Raw    []byte
}

// Receive queues a message received over SMTP, and delivers it to the
// INBOX of the recipients that have an account.
func (s *Store) Receive(
	ctx context.Context,
	env Envelope,
) (*QueueMessage, error) {
	var id int64

	err := s.tx(ctx, func(tx *sql.Tx) error {
		var err error

		id, err = insertMessageTx(ctx, tx, "smtp", env.Remote, env.From,
			env.Raw)
		if err != nil {
			return err
		}

		date := now()
		seen := map[string]bool{}
		inboxes := map[int64]bool{} // a catch-all gets the message once

		for _, to := range env.To {
			if seen[strings.ToLower(to)] {
				continue
			}

			seen[strings.ToLower(to)] = true

			var deliveredAt, deliveredTo any

			inbox, account, err := inboxTx(ctx, tx, to)
			if err != nil {
				return err
			}

			if inbox != 0 {
				if !inboxes[inbox] {
					_, err := addEntryTx(ctx, tx, inbox, id, "", date)
					if err != nil {
						return err
					}

					inboxes[inbox] = true
				}

				deliveredAt, deliveredTo = date, account
			}

			if _, err := tx.ExecContext(ctx,
				`INSERT OR IGNORE INTO recipients
				(message_id, address, delivered_at, delivered_to)
				VALUES (?, ?, ?, ?)`,
				id, to, deliveredAt, deliveredTo); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return s.QueueMessage(ctx, id)
}

// QueueFilter filters the queue. A zero Limit means 100.
type QueueFilter struct {
	Status string
	Limit  int
}

// Queue lists the messages received over SMTP, the most recent first.
func (s *Store) Queue(
	ctx context.Context,
	filter QueueFilter,
) ([]QueueMessage, error) {
	where := "source = 'smtp'"

	switch filter.Status {
	case "":
	case StatusPending:
		where += " AND " + pendingCond
	case StatusDelivered:
		where += " AND NOT " + pendingCond
	default:
		return nil, fmt.Errorf("status %q: %w", filter.Status, ErrInvalid)
	}

	if filter.Limit <= 0 {
		filter.Limit = 100
	}

	return s.queue(ctx, where+" ORDER BY id DESC LIMIT ?", filter.Limit)
}

func (s *Store) QueueMessage(
	ctx context.Context,
	id int64,
) (*QueueMessage, error) {
	l, err := s.queue(ctx, "source = 'smtp' AND id = ?", id)
	if err != nil {
		return nil, err
	}

	if len(l) == 0 {
		return nil, fmt.Errorf("message %d: %w", id, ErrNotFound)
	}

	return &l[0], nil
}

// QueueRaw returns a queued message as received.
func (s *Store) QueueRaw(ctx context.Context, id int64) ([]byte, error) {
	var raw []byte

	err := s.db.QueryRowContext(ctx,
		`SELECT raw FROM messages WHERE source = 'smtp' AND id = ?`, id).
		Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("message %d: %w", id, ErrNotFound)
	}

	return raw, err
}

// DeleteQueueMessage deletes a message from the queue, and from the
// mailboxes it was delivered to.
func (s *Store) DeleteQueueMessage(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM messages WHERE source = 'smtp' AND id = ?`, id)
	if err != nil {
		return err
	}

	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("message %d: %w", id, ErrNotFound)
	}

	return nil
}

// PurgeQueue deletes every message received over SMTP, delivered or not, and
// returns how many.
func (s *Store) PurgeQueue(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM messages WHERE source = 'smtp'`)
	if err != nil {
		return 0, err
	}

	return res.RowsAffected()
}

const pendingCond = `EXISTS (SELECT 1 FROM recipients r
	WHERE r.message_id = messages.id AND r.delivered_at IS NULL)`

func (s *Store) queue(
	ctx context.Context,
	where string,
	args ...any,
) ([]QueueMessage, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, received_at, remote, mail_from, header_from, subject, size
		FROM messages WHERE `+where, args...)
	if err != nil {
		return nil, err
	}

	messages := []QueueMessage{}
	index := map[int64]int{}

	for rows.Next() {
		var (
			m          QueueMessage
			receivedAt int64
		)

		if err := rows.Scan(&m.ID, &receivedAt, &m.Remote, &m.MailFrom,
			&m.From, &m.Subject, &m.Size); err != nil {
			rows.Close()

			return nil, err
		}

		m.ReceivedAt = fromMillis(receivedAt)
		m.Status = StatusDelivered
		m.Recipients = []Recipient{}
		index[m.ID] = len(messages)
		messages = append(messages, m)
	}

	rows.Close()

	if err := rows.Err(); err != nil || len(messages) == 0 {
		return messages, err
	}

	ids := make([]any, 0, len(messages))
	for _, m := range messages {
		ids = append(ids, m.ID)
	}

	rows, err = s.db.QueryContext(ctx,
		`SELECT message_id, address, delivered_at, delivered_to FROM recipients
		WHERE message_id IN (?`+strings.Repeat(",?", len(ids)-1)+`)
		ORDER BY rowid`, ids...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var (
			id          int64
			r           Recipient
			deliveredAt sql.NullInt64
			deliveredTo sql.NullString
		)

		err := rows.Scan(&id, &r.Address, &deliveredAt, &deliveredTo)
		if err != nil {
			return nil, err
		}

		m := &messages[index[id]]

		if deliveredAt.Valid {
			t := fromMillis(deliveredAt.Int64)
			r.DeliveredAt = &t
			r.DeliveredTo = deliveredTo.String
		} else {
			m.Status = StatusPending
		}

		m.Recipients = append(m.Recipients, r)
	}

	return messages, rows.Err()
}

func insertMessageTx(
	ctx context.Context,
	tx *sql.Tx,
	source, remote, mailFrom string,
	raw []byte,
) (int64, error) {
	var from, subject string

	if msg, err := mail.ReadMessage(bytes.NewReader(raw)); err == nil {
		dec := new(mime.WordDecoder)
		from, _ = dec.DecodeHeader(msg.Header.Get("From"))
		subject, _ = dec.DecodeHeader(msg.Header.Get("Subject"))
	}

	res, err := tx.ExecContext(ctx,
		`INSERT INTO messages
		(source, received_at, remote, mail_from, header_from, subject, size, raw)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		source, now(), remote, mailFrom, from, subject, len(raw), raw)
	if err != nil {
		return 0, err
	}

	return res.LastInsertId()
}

// inboxTx returns the INBOX that gets the messages for address, and the
// address of its account: the account with this address, else the catch-all
// of its domain, else the "*" catch-all. It returns 0 if there is none.
func inboxTx(
	ctx context.Context,
	tx *sql.Tx,
	address string,
) (int64, string, error) {
	var (
		id      int64
		account string
	)

	catchAll := catchAllOf(address)

	err := tx.QueryRowContext(ctx,
		`SELECT m.id, a.address FROM accounts a
		JOIN mailboxes m ON m.account_id = a.id AND m.name = 'INBOX'
		WHERE a.address IN (?, ?, '*')
		ORDER BY CASE WHEN a.address = ? THEN 0 WHEN a.address = ? THEN 1
		ELSE 2 END
		LIMIT 1`, address, catchAll, address, catchAll).Scan(&id, &account)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil
	}

	return id, account, err
}

// deliverPendingTx delivers to a new account the pending messages for the
// addresses it gets.
func deliverPendingTx(
	ctx context.Context,
	tx *sql.Tx,
	account string,
	inbox int64,
) (int, error) {
	cond, arg := "r.address = ?", any(account)

	switch {
	case account == "*":
		cond, arg = "? = '*'", account
	case strings.HasPrefix(account, "*@"):
		domain := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).
			Replace(account[2:])
		cond, arg = `r.address LIKE ? ESCAPE '\'`, "%@"+domain
	}

	rows, err := tx.QueryContext(ctx,
		`SELECT r.message_id, r.address, m.received_at FROM recipients r
		JOIN messages m ON m.id = r.message_id
		WHERE r.delivered_at IS NULL AND `+cond+`
		ORDER BY r.message_id`, arg)
	if err != nil {
		return 0, err
	}

	type pending struct {
		id, date int64
		address  string
	}

	var l []pending

	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.id, &p.address, &p.date); err != nil {
			rows.Close()

			return 0, err
		}

		l = append(l, p)
	}

	rows.Close()

	if err := rows.Err(); err != nil {
		return 0, err
	}

	// A message to several addresses that this account gets goes once.
	delivered := map[int64]bool{}

	for _, p := range l {
		if !delivered[p.id] {
			_, err := addEntryTx(ctx, tx, inbox, p.id, "", p.date)
			if err != nil {
				return 0, err
			}

			delivered[p.id] = true
		}

		if _, err := tx.ExecContext(ctx,
			`UPDATE recipients SET delivered_at = ?, delivered_to = ?
			WHERE message_id = ? AND address = ?`,
			now(), account, p.id, p.address); err != nil {
			return 0, err
		}
	}

	return len(delivered), nil
}
