package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/plivox/postiche/internal/store"
)

const token = "secret"

type client struct {
	t   *testing.T
	url string
}

func (c *client) do(method, path, body string, out any) int {
	c.t.Helper()

	req, err := http.NewRequest(method, c.url+path, strings.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}

	req.Header.Set("Authorization", "Bearer "+token)

	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()

	data, _ := io.ReadAll(res.Body)

	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			c.t.Fatalf("%s %s: %v: %s", method, path, err, data)
		}
	}

	return res.StatusCode
}

func TestAPI(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	srv := httptest.NewServer(Handler(st, token))
	defer srv.Close()

	c := &client{t: t, url: srv.URL}

	res, err := http.Get(srv.URL + "/api/queue")
	if err != nil {
		t.Fatal(err)
	}

	res.Body.Close()

	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("without token: %d, want 401", res.StatusCode)
	}

	_, err = st.Receive(context.Background(), store.Envelope{
		From: "alice@example.com",
		To:   []string{"bob@example.com"},
		Raw: []byte(
			"Subject: Hi\r\nContent-Type: text/plain\r\n\r\nHello\r\n",
		),
	})
	if err != nil {
		t.Fatal(err)
	}

	var queue []store.QueueMessage
	if c.do("GET", "/api/queue?status=pending", "", &queue) != 200 ||
		len(queue) != 1 {
		t.Fatalf("pending queue: %+v", queue)
	}

	var created struct{ Delivered int }
	if code := c.do(
		"POST",
		"/api/accounts",
		`{"address":"bob@example.com","password":"pw"}`,
		&created,
	); code != 201 ||
		created.Delivered != 1 {
		t.Fatalf("create account: %d %+v", code, created)
	}

	if code := c.do("POST", "/api/accounts",
		`{"address":"bob@example.com","password":"pw"}`, nil); code != 409 {
		t.Errorf("duplicate account: %d, want 409", code)
	}

	var fetched []struct {
		UID     uint32
		Flags   []string
		Content Content
	}
	if c.do(
		"POST",
		"/api/accounts/bob@example.com/fetch",
		"",
		&fetched,
	) != 200 ||
		len(fetched) != 1 ||
		fetched[0].Content.Subject != "Hi" ||
		!strings.Contains(fetched[0].Content.Text, "Hello") {
		t.Fatalf("fetch: %+v", fetched)
	}

	c.do("POST", "/api/accounts/bob@example.com/fetch", "", &fetched)

	if len(fetched) != 0 {
		t.Errorf("second fetch returned %d messages, want 0", len(fetched))
	}

	var entries []store.Entry
	c.do("GET", "/api/accounts/bob@example.com/mailboxes/INBOX/messages", "",
		&entries)

	if len(entries) != 1 || !entries[0].HasFlag(store.FlagSeen) {
		t.Fatalf("messages: %+v", entries)
	}

	path := "/api/accounts/bob@example.com/mailboxes/INBOX/messages/1"
	if code := c.do("DELETE", path, "", nil); code != 204 {
		t.Errorf("delete message: %d", code)
	}

	if code := c.do("GET", path, "", nil); code != 404 {
		t.Errorf("deleted message: %d, want 404", code)
	}

	var purged map[string]int
	if c.do("DELETE", "/api/queue", "", &purged); purged["deleted"] != 1 {
		t.Errorf("purge: %v", purged)
	}
}
