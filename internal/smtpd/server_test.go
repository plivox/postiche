package smtpd

import (
	"context"
	"net"
	"net/smtp"
	"testing"
	"time"

	"github.com/plivox/postiche/internal/config"
	"github.com/plivox/postiche/internal/store"
)

func freeAddr(t *testing.T) string {
	t.Helper()

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	return l.Addr().String()
}

func TestRunQueuesMail(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	addr := freeAddr(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)

	go func() {
		done <- Run(ctx, config.SMTPConfig{Address: addr, Domain: "localhost"}, st)
	}()

	var c *smtp.Client

	for range 50 {
		if c, err = smtp.Dial(addr); err == nil {
			break
		}

		time.Sleep(20 * time.Millisecond)
	}

	if err != nil {
		t.Fatalf("dial: %v", err)
	}

	auth := smtp.PlainAuth("", "anyone", "anything", "127.0.0.1")
	if err := c.Auth(auth); err != nil {
		t.Fatalf("auth: %v", err)
	}

	if err := c.Mail("from@example.com"); err != nil {
		t.Fatalf("mail: %v", err)
	}

	if err := c.Rcpt("to@example.com"); err != nil {
		t.Fatalf("rcpt: %v", err)
	}

	w, err := c.Data()
	if err != nil {
		t.Fatalf("data: %v", err)
	}

	if _, err := w.Write([]byte("Subject: Hello\r\n\r\nBody\r\n")); err != nil {
		t.Fatal(err)
	}

	if err := w.Close(); err != nil {
		t.Fatalf("close data: %v", err)
	}

	if err := c.Quit(); err != nil {
		t.Fatalf("quit: %v", err)
	}

	queue, err := st.Queue(context.Background(), store.QueueFilter{})
	if err != nil {
		t.Fatal(err)
	}

	if len(queue) != 1 || queue[0].Subject != "Hello" ||
		queue[0].MailFrom != "from@example.com" ||
		queue[0].Status != store.StatusPending {
		t.Errorf("queue: %+v", queue)
	}

	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server did not stop")
	}
}
