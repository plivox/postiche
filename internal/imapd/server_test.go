package imapd

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/plivox/postiche/internal/config"
	"github.com/plivox/postiche/internal/store"
)

const raw = "From: alice@example.com\r\nTo: bob@example.com\r\n" +
	"Subject: Hello\r\n\r\nHello Bob\r\n"

func start(t *testing.T) (*store.Store, string) {
	t.Helper()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	addr := l.Addr().String()
	l.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)

	go func() { done <- Run(ctx, config.IMAPConfig{Address: addr}, st) }()

	t.Cleanup(func() {
		cancel()

		if err := <-done; err != nil {
			t.Errorf("run: %v", err)
		}

		st.Close()
	})

	_, _, err = st.CreateAccount(context.Background(), "bob@example.com", "pw")
	if err != nil {
		t.Fatal(err)
	}

	return st, addr
}

func dial(
	t *testing.T,
	addr string,
	options *imapclient.Options,
) *imapclient.Client {
	t.Helper()

	var (
		c   *imapclient.Client
		err error
	)

	for range 50 {
		if c, err = imapclient.DialInsecure(addr, options); err == nil {
			break
		}

		time.Sleep(20 * time.Millisecond)
	}

	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { c.Close() })

	return c
}

func receive(t *testing.T, st *store.Store) {
	t.Helper()

	_, err := st.Receive(context.Background(), store.Envelope{
		From: "alice@example.com",
		To:   []string{"bob@example.com"},
		Raw:  []byte(raw),
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestReadMailbox(t *testing.T) {
	st, addr := start(t)
	receive(t, st)

	c := dial(t, addr, nil)

	if err := c.Login("bob@example.com", "wrong").Wait(); err == nil {
		t.Fatal("wrong password accepted")
	}

	if err := c.Login("bob@example.com", "pw").Wait(); err != nil {
		t.Fatal(err)
	}

	mb, err := c.Select("INBOX", nil).Wait()
	if err != nil {
		t.Fatal(err)
	}

	if mb.NumMessages != 1 {
		t.Fatalf("INBOX has %d messages, want 1", mb.NumMessages)
	}

	section := &imap.FetchItemBodySection{}

	msgs, err := c.Fetch(imap.SeqSetNum(1), &imap.FetchOptions{
		Envelope:    true,
		BodySection: []*imap.FetchItemBodySection{section},
	}).Collect()
	if err != nil {
		t.Fatal(err)
	}

	if len(msgs) != 1 || msgs[0].Envelope.Subject != "Hello" ||
		!strings.Contains(
			string(msgs[0].FindBodySection(section)),
			"Hello Bob",
		) {
		t.Fatalf("fetch: %+v", msgs)
	}

	// Reading the body marked it as seen.
	unseen, err := c.Search(&imap.SearchCriteria{
		NotFlag: []imap.Flag{imap.FlagSeen},
	}, nil).Wait()
	if err != nil || len(unseen.AllSeqNums()) != 0 {
		t.Fatalf("search unseen: %v, %v", unseen, err)
	}

	found, err := c.UIDSearch(&imap.SearchCriteria{
		Body: []string{"bob"},
	}, nil).Wait()
	if err != nil || len(found.AllUIDs()) != 1 {
		t.Fatalf("search body: %v, %v", found, err)
	}

	if err := c.Create("Archive", nil).Wait(); err != nil {
		t.Fatal(err)
	}

	if _, err := c.Move(imap.SeqSetNum(1), "Archive").Wait(); err != nil {
		t.Fatal(err)
	}

	status, err := c.Status("Archive", &imap.StatusOptions{
		NumMessages: true,
	}).Wait()
	if err != nil || *status.NumMessages != 1 {
		t.Fatalf("status: %+v, %v", status, err)
	}

	if _, err := c.Select("Archive", nil).Wait(); err != nil {
		t.Fatal(err)
	}

	if _, err := c.Store(imap.SeqSetNum(1), &imap.StoreFlags{
		Op:     imap.StoreFlagsAdd,
		Flags:  []imap.Flag{imap.FlagDeleted},
		Silent: true,
	}, nil).Collect(); err != nil {
		t.Fatal(err)
	}

	expunged, err := c.Expunge().Collect()
	if err != nil || len(expunged) != 1 {
		t.Fatalf("expunge: %v, %v", expunged, err)
	}
}

func TestIdleSeesNewMail(t *testing.T) {
	st, addr := start(t)

	exists := make(chan uint32, 10)
	c := dial(t, addr, &imapclient.Options{
		UnilateralDataHandler: &imapclient.UnilateralDataHandler{
			Mailbox: func(data *imapclient.UnilateralDataMailbox) {
				if data.NumMessages != nil {
					exists <- *data.NumMessages
				}
			},
		},
	})

	if err := c.Login("bob@example.com", "pw").Wait(); err != nil {
		t.Fatal(err)
	}

	if _, err := c.Select("INBOX", nil).Wait(); err != nil {
		t.Fatal(err)
	}

	idle, err := c.Idle()
	if err != nil {
		t.Fatal(err)
	}

	receive(t, st)

	select {
	case n := <-exists:
		if n != 1 {
			t.Errorf("EXISTS %d, want 1", n)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no EXISTS update")
	}

	if err := idle.Close(); err != nil {
		t.Fatal(err)
	}

	if err := idle.Wait(); err != nil {
		t.Fatal(err)
	}
}
