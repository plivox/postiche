package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func open(t *testing.T) *Store {
	t.Helper()

	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { s.Close() })

	return s
}

const raw = "From: Alice <alice@example.com>\r\nSubject: Hello\r\n\r\nBody\r\n"

func TestDeliveryWaitsForAccount(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	msg, err := s.Receive(ctx, Envelope{
		From: "alice@example.com",
		To:   []string{"bob@example.com", "Bob@example.com"},
		Raw:  []byte(raw),
	})
	if err != nil {
		t.Fatal(err)
	}

	if msg.Status != StatusPending || len(msg.Recipients) != 1 {
		t.Fatalf("got %+v, want 1 pending recipient", msg)
	}

	if msg.Subject != "Hello" || msg.From != "Alice <alice@example.com>" {
		t.Errorf("got subject %q, from %q", msg.Subject, msg.From)
	}

	account, delivered, err := s.CreateAccount(ctx, "BOB@example.com", "pw")
	if err != nil {
		t.Fatal(err)
	}

	if delivered != 1 {
		t.Errorf("delivered %d messages, want 1", delivered)
	}

	if _, _, err := s.CreateAccount(ctx, "bob@example.com", "x"); !errors.Is(
		err,
		ErrExists,
	) {
		t.Errorf("second account: got %v, want ErrExists", err)
	}

	pending, err := s.Queue(ctx, QueueFilter{Status: StatusPending})
	if err != nil || len(pending) != 0 {
		t.Errorf("pending queue: %v, %v", pending, err)
	}

	inbox, err := s.Mailbox(ctx, account.ID, "inbox")
	if err != nil {
		t.Fatal(err)
	}

	if inbox.Messages != 1 || inbox.Unseen != 1 {
		t.Errorf("INBOX has %d messages, %d unseen, want 1, 1",
			inbox.Messages, inbox.Unseen)
	}

	// Delivered at once now that the account exists.
	if _, err := s.Receive(ctx, Envelope{
		To:  []string{"bob@example.com"},
		Raw: []byte(raw),
	}); err != nil {
		t.Fatal(err)
	}

	entries, err := s.Entries(ctx, inbox.ID)
	if err != nil || len(entries) != 2 || entries[1].UID != 2 {
		t.Fatalf("entries: %+v, %v", entries, err)
	}
}

func TestAuthenticate(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	if _, _, err := s.CreateAccount(ctx, "bob@example.com", "pw"); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Authenticate(ctx, "bob@example.com", "pw"); err != nil {
		t.Errorf("right password: %v", err)
	}

	if _, err := s.Authenticate(ctx, "bob@example.com", "no"); err == nil {
		t.Error("wrong password accepted")
	}

	if _, _, err := s.CreateAccount(ctx, "not an address", "pw"); !errors.Is(
		err,
		ErrInvalid,
	) {
		t.Errorf("invalid address: got %v, want ErrInvalid", err)
	}
}

func TestMailboxes(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	account, _, err := s.CreateAccount(ctx, "bob@example.com", "pw")
	if err != nil {
		t.Fatal(err)
	}

	if err := s.CreateMailbox(ctx, account.ID, "Sent"); err != nil {
		t.Fatal(err)
	}

	sent, err := s.Mailbox(ctx, account.ID, "Sent")
	if err != nil {
		t.Fatal(err)
	}

	uid, err := s.Append(ctx, sent.ID, []byte(raw), []string{`\seen`},
		time.Time{})
	if err != nil || uid != 1 {
		t.Fatalf("append: uid %d, %v", uid, err)
	}

	e, err := s.Entry(ctx, sent.ID, uid)
	if err != nil || !e.HasFlag(FlagSeen) {
		t.Fatalf("entry: %+v, %v", e, err)
	}

	inbox, _ := s.Mailbox(ctx, account.ID, Inbox)

	src, dest, err := s.Copy(ctx, sent.ID, []uint32{1, 99}, inbox.ID)
	if err != nil || len(src) != 1 || dest[0] != 1 {
		t.Fatalf("copy: %v %v %v", src, dest, err)
	}

	// The copy keeps the message alive.
	if err := s.Remove(ctx, sent.ID, []uint32{1}); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Raw(ctx, e.MessageID); err != nil {
		t.Errorf("message deleted while still in INBOX: %v", err)
	}

	if err := s.Remove(ctx, inbox.ID, []uint32{1}); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Raw(ctx, e.MessageID); !errors.Is(err, ErrNotFound) {
		t.Errorf("orphan message: got %v, want ErrNotFound", err)
	}

	if err := s.RenameMailbox(ctx, account.ID, "Sent", "Archive"); err != nil {
		t.Fatal(err)
	}

	if err := s.DeleteMailbox(ctx, account.ID, Inbox); err == nil {
		t.Error("INBOX deleted")
	}

	if err := s.DeleteMailbox(ctx, account.ID, "Archive"); err != nil {
		t.Fatal(err)
	}
}

func TestCatchAll(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	receive := func(to ...string) *QueueMessage {
		t.Helper()

		msg, err := s.Receive(ctx, Envelope{To: to, Raw: []byte(raw)})
		if err != nil {
			t.Fatal(err)
		}

		return msg
	}

	inboxCount := func(address string) uint32 {
		t.Helper()

		account, err := s.Account(ctx, address)
		if err != nil {
			t.Fatal(err)
		}

		inbox, err := s.Mailbox(ctx, account.ID, Inbox)
		if err != nil {
			t.Fatal(err)
		}

		return inbox.Messages
	}

	// Waiting for the catch-all: one message to two addresses of the domain,
	// one to another domain.
	receive("a@dev.test", "b@DEV.test")
	receive("c@other.test")

	for _, bad := range []string{"*@", "*@not a domain", "a*@dev.test"} {
		if _, _, err := s.CreateAccount(ctx, bad, "pw"); !errors.Is(
			err,
			ErrInvalid,
		) {
			t.Errorf("CreateAccount(%q): got %v, want ErrInvalid", bad, err)
		}
	}

	account, delivered, err := s.CreateAccount(ctx, "*@Dev.Test", "pw")
	if err != nil {
		t.Fatal(err)
	}

	if account.Address != "*@dev.test" || !account.CatchAll || delivered != 1 {
		t.Fatalf("catch-all: %+v, delivered %d, want 1", account, delivered)
	}

	if _, _, err := s.CreateAccount(ctx, "bob@dev.test", "pw"); err != nil {
		t.Fatal(err)
	}

	if _, delivered, err = s.CreateAccount(ctx, "*", "pw"); err != nil ||
		delivered != 1 {
		t.Fatalf("*: delivered %d, %v, want 1", delivered, err)
	}

	// The account itself first, then the domain, then "*".
	msg := receive("bob@dev.test", "zoe@dev.test", "y@dev.test", "x@else.test")

	want := map[string]string{
		"bob@dev.test": "bob@dev.test",
		"zoe@dev.test": "*@dev.test",
		"y@dev.test":   "*@dev.test",
		"x@else.test":  "*",
	}

	for _, r := range msg.Recipients {
		if r.DeliveredTo != want[r.Address] {
			t.Errorf("%s delivered to %q, want %q", r.Address, r.DeliveredTo,
				want[r.Address])
		}
	}

	if msg.Status != StatusDelivered {
		t.Errorf("status %s, want delivered", msg.Status)
	}

	for address, n := range map[string]uint32{
		"*@dev.test":   2,
		"bob@dev.test": 1,
		"*":            2,
	} {
		if got := inboxCount(address); got != n {
			t.Errorf("%s has %d messages, want %d", address, got, n)
		}
	}
}

func TestMigrateOldDatabase(t *testing.T) {
	path := t.TempDir() + "/old.db"

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}

	// The first schema, without delivered_to nor user_version.
	for _, q := range []string{
		`DROP TABLE recipients`,
		`CREATE TABLE recipients (message_id INTEGER, address TEXT,
			delivered_at INTEGER, PRIMARY KEY (message_id, address))`,
		`PRAGMA user_version = 0`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}

	s.Close()

	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if _, err := s.Receive(context.Background(), Envelope{
		To:  []string{"a@dev.test"},
		Raw: []byte(raw),
	}); err != nil {
		t.Fatalf("receive after migration: %v", err)
	}
}

func TestAuthenticateCatchAll(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	for address, password := range map[string]string{
		"*@dev.test":   "domain",
		"*":            "all",
		"bob@dev.test": "bob",
	} {
		if _, _, err := s.CreateAccount(ctx, address, password); err != nil {
			t.Fatal(err)
		}
	}

	for _, tt := range []struct{ login, password, account string }{
		{"*@dev.test", "domain", "*@dev.test"},
		{"alice@dev.test", "domain", "*@dev.test"},
		{"alice@else.test", "all", "*"},
		{"bob@dev.test", "bob", "bob@dev.test"},
		{"bob@dev.test", "domain", ""}, // bob's own account comes first
		{"alice@dev.test", "all", ""},
	} {
		a, err := s.Authenticate(ctx, tt.login, tt.password)

		switch {
		case tt.account == "" && err == nil:
			t.Errorf("%s/%s: logged in to %s", tt.login, tt.password, a.Address)
		case tt.account != "" && (err != nil || a.Address != tt.account):
			t.Errorf("%s/%s: got %v, %v, want %s", tt.login, tt.password, a,
				err, tt.account)
		}
	}
}

func TestEnsureAccount(t *testing.T) {
	s := open(t)
	ctx := context.Background()

	if _, err := s.Receive(ctx, Envelope{
		To:  []string{"a@dev.test"},
		Raw: []byte(raw),
	}); err != nil {
		t.Fatal(err)
	}

	a, created, changed, delivered, err := s.EnsureAccount(ctx, "*", "one")
	if err != nil || !created || changed || delivered != 1 || a.Address != "*" {
		t.Fatalf("create: %+v %v %v %d %v", a, created, changed, delivered, err)
	}

	_, created, changed, _, err = s.EnsureAccount(ctx, "*", "one")
	if err != nil || created || changed {
		t.Fatalf("same password: %v %v %v", created, changed, err)
	}

	_, created, changed, _, err = s.EnsureAccount(ctx, "*", "two")
	if err != nil || created || !changed {
		t.Fatalf("new password: %v %v %v", created, changed, err)
	}

	if _, err := s.Authenticate(ctx, "x@dev.test", "two"); err != nil {
		t.Errorf("login with the new password: %v", err)
	}

	if _, err := s.Authenticate(ctx, "x@dev.test", "one"); err == nil {
		t.Error("login with the old password")
	}

	if _, _, _, _, err := s.EnsureAccount(
		ctx,
		"not an address",
		"x",
	); !errors.Is(
		err,
		ErrInvalid,
	) {
		t.Errorf("invalid address: %v", err)
	}
}
