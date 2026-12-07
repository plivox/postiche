package api

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"time"

	gomessage "github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset" // decode non UTF-8 messages
	"github.com/emersion/go-message/mail"
)

// Content is a message decoded for reading.
type Content struct {
	From        []string            `json:"from"`
	To          []string            `json:"to"`
	Cc          []string            `json:"cc"`
	Subject     string              `json:"subject"`
	Date        *time.Time          `json:"date"`
	MessageID   string              `json:"message_id"`
	Text        string              `json:"text"`
	HTML        string              `json:"html"`
	Attachments []Attachment        `json:"attachments"`
	Headers     map[string][]string `json:"headers"`
}

type Attachment struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Size        int    `json:"size"`
}

// parse decodes a message. It returns what it could read of a malformed one.
func parse(raw []byte) *Content {
	c := &Content{
		From:        []string{},
		To:          []string{},
		Cc:          []string{},
		Attachments: []Attachment{},
		Headers:     map[string][]string{},
	}

	r, err := mail.CreateReader(bytes.NewReader(raw))
	if err != nil && !gomessage.IsUnknownCharset(err) {
		return c
	}

	h := r.Header

	fields := h.Fields()
	for fields.Next() {
		value, err := fields.Text()
		if err != nil {
			value = fields.Value()
		}

		c.Headers[fields.Key()] = append(c.Headers[fields.Key()], value)
	}

	c.From = addresses(h, "From")
	c.To = addresses(h, "To")
	c.Cc = addresses(h, "Cc")
	c.Subject, _ = h.Subject()
	c.MessageID, _ = h.MessageID()

	if date, err := h.Date(); err == nil && !date.IsZero() {
		c.Date = &date
	}

	for {
		part, err := r.NextPart()
		if errors.Is(err, io.EOF) {
			break
		} else if err != nil && !gomessage.IsUnknownCharset(err) {
			break
		}

		body, _ := io.ReadAll(part.Body)

		switch ph := part.Header.(type) {
		case *mail.InlineHeader:
			t, _, _ := ph.ContentType()

			switch {
			case t == "text/html" && c.HTML == "":
				c.HTML = string(body)
			case strings.HasPrefix(t, "text/") && c.Text == "":
				c.Text = string(body)
			default:
				c.Attachments = append(c.Attachments,
					Attachment{ContentType: t, Size: len(body)})
			}
		case *mail.AttachmentHeader:
			t, _, _ := ph.ContentType()
			name, _ := ph.Filename()
			c.Attachments = append(c.Attachments,
				Attachment{Filename: name, ContentType: t, Size: len(body)})
		}
	}

	return c
}

func addresses(h mail.Header, key string) []string {
	l := []string{}

	list, err := h.AddressList(key)
	if err != nil {
		if v := h.Get(key); v != "" {
			l = append(l, v)
		}

		return l
	}

	for _, a := range list {
		if a.Name == "" {
			l = append(l, a.Address)
		} else {
			l = append(l, a.Name+" <"+a.Address+">")
		}
	}

	return l
}
