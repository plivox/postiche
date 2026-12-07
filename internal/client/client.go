// Package client is a Go client for the Postiche HTTP API.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/plivox/postiche/internal/api"
	"github.com/plivox/postiche/internal/store"
)

type Client struct {
	baseURL string
	token   string
	http    *http.Client
}

// New returns a client for the API at baseURL, e.g. http://127.0.0.1:8025.
// The token may be empty.
func New(baseURL, token string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		http:    &http.Client{Timeout: 30 * time.Second},
	}
}

// Error is an error answered by the API.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string {
	return e.Message
}

// IsNotFound reports whether err is a 404 from the API.
func IsNotFound(err error) bool {
	var e *Error

	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

func (c *Client) request(
	ctx context.Context,
	method, path string,
	body any,
) (*http.Response, error) {
	var r io.Reader

	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}

		r = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, r)
	if err != nil {
		return nil, err
	}

	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}

	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf(
			"cannot reach the Postiche API at %s (is postiche serve running?): %w",
			c.baseURL,
			err,
		)
	}

	if res.StatusCode >= 400 {
		defer res.Body.Close()

		var e struct {
			Error string `json:"error"`
		}

		data, _ := io.ReadAll(res.Body)
		if json.Unmarshal(data, &e) != nil || e.Error == "" {
			e.Error = strings.TrimSpace(res.Status + " " + string(data))
		}

		return nil, &Error{Status: res.StatusCode, Message: e.Error}
	}

	return res, nil
}

// do sends a request and decodes the JSON answer into out, if not nil.
func (c *Client) do(
	ctx context.Context,
	method, path string,
	body, out any,
) error {
	res, err := c.request(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer res.Body.Close()

	if out == nil {
		return nil
	}

	return json.NewDecoder(res.Body).Decode(out)
}

func (c *Client) raw(ctx context.Context, path string) ([]byte, error) {
	res, err := c.request(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()

	return io.ReadAll(res.Body)
}

// Queue

func (c *Client) Queue(
	ctx context.Context,
	filter store.QueueFilter,
) ([]store.QueueMessage, error) {
	q := url.Values{}

	if filter.Status != "" {
		q.Set("status", filter.Status)
	}

	if filter.Limit > 0 {
		q.Set("limit", strconv.Itoa(filter.Limit))
	}

	var l []store.QueueMessage

	err := c.do(ctx, http.MethodGet, "/api/queue?"+q.Encode(), nil, &l)

	return l, err
}

func (c *Client) QueueMessage(
	ctx context.Context,
	id int64,
) (*api.QueueMessage, error) {
	var m api.QueueMessage

	err := c.do(ctx, http.MethodGet, queuePath(id), nil, &m)

	return &m, err
}

func (c *Client) QueueRaw(ctx context.Context, id int64) ([]byte, error) {
	return c.raw(ctx, queuePath(id)+"/raw")
}

func (c *Client) DeleteQueueMessage(ctx context.Context, id int64) error {
	return c.do(ctx, http.MethodDelete, queuePath(id), nil, nil)
}

// PurgeQueue deletes every queued message and returns how many.
func (c *Client) PurgeQueue(ctx context.Context) (int64, error) {
	var res struct {
		Deleted int64 `json:"deleted"`
	}

	err := c.do(ctx, http.MethodDelete, "/api/queue", nil, &res)

	return res.Deleted, err
}

func queuePath(id int64) string {
	return "/api/queue/" + strconv.FormatInt(id, 10)
}

// Accounts

func (c *Client) Accounts(ctx context.Context) ([]store.Account, error) {
	var l []store.Account

	err := c.do(ctx, http.MethodGet, "/api/accounts", nil, &l)

	return l, err
}

func (c *Client) CreateAccount(
	ctx context.Context,
	address, password string,
) (*api.CreatedAccount, error) {
	var a api.CreatedAccount

	err := c.do(ctx, http.MethodPost, "/api/accounts", map[string]string{
		"address":  address,
		"password": password,
	}, &a)

	return &a, err
}

func (c *Client) Account(
	ctx context.Context,
	address string,
) (*api.AccountDetails, error) {
	var a api.AccountDetails

	err := c.do(ctx, http.MethodGet, accountPath(address), nil, &a)

	return &a, err
}

func (c *Client) DeleteAccount(ctx context.Context, address string) error {
	return c.do(ctx, http.MethodDelete, accountPath(address), nil, nil)
}

// Fetch returns the unseen messages of a mailbox and marks them as seen.
func (c *Client) Fetch(
	ctx context.Context,
	address, mailbox string,
) ([]api.Message, error) {
	var l []api.Message

	path := accountPath(address) + "/fetch?mailbox=" + url.QueryEscape(mailbox)
	err := c.do(ctx, http.MethodPost, path, nil, &l)

	return l, err
}

func accountPath(address string) string {
	return "/api/accounts/" + url.PathEscape(address)
}

// Mailboxes

func (c *Client) Messages(
	ctx context.Context,
	address, mailbox string,
	unseen bool,
) ([]store.Entry, error) {
	path := mailboxPath(address, mailbox) + "/messages"
	if unseen {
		path += "?unseen=true"
	}

	var l []store.Entry

	err := c.do(ctx, http.MethodGet, path, nil, &l)

	return l, err
}

func (c *Client) Message(
	ctx context.Context,
	address, mailbox string,
	uid uint32,
) (*api.Message, error) {
	var m api.Message

	err := c.do(ctx, http.MethodGet, messagePath(address, mailbox, uid), nil,
		&m)

	return &m, err
}

func (c *Client) MessageRaw(
	ctx context.Context,
	address, mailbox string,
	uid uint32,
) ([]byte, error) {
	return c.raw(ctx, messagePath(address, mailbox, uid)+"/raw")
}

func (c *Client) DeleteMessage(
	ctx context.Context,
	address, mailbox string,
	uid uint32,
) error {
	return c.do(ctx, http.MethodDelete, messagePath(address, mailbox, uid),
		nil, nil)
}

func mailboxPath(address, mailbox string) string {
	return accountPath(address) + "/mailboxes/" + url.PathEscape(mailbox)
}

func messagePath(address, mailbox string, uid uint32) string {
	return mailboxPath(address, mailbox) + "/messages/" +
		strconv.FormatUint(uint64(uid), 10)
}
