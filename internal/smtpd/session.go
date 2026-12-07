package smtpd

import (
	"context"
	"io"

	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"
	"github.com/plivox/postiche/internal/store"
	"github.com/rs/zerolog/log"
)

var _ smtp.AuthSession = (*session)(nil)

// session accepts any sender, recipient and credentials.
type session struct {
	store  *store.Store
	remote string
	from   string
	to     []string
}

func (s *session) AuthMechanisms() []string {
	return []string{sasl.Plain}
}

func (s *session) Auth(string) (sasl.Server, error) {
	return sasl.NewPlainServer(func(_, username, _ string) error {
		log.Info().
			Str("server", "smtp").
			Str("remote", s.remote).
			Str("username", username).
			Msg("auth")

		return nil
	}), nil
}

func (s *session) Mail(from string, _ *smtp.MailOptions) error {
	s.from = from

	return nil
}

func (s *session) Rcpt(to string, _ *smtp.RcptOptions) error {
	s.to = append(s.to, to)

	return nil
}

func (s *session) Data(r io.Reader) error {
	raw, err := io.ReadAll(r)
	if err != nil {
		return err
	}

	msg, err := s.store.Receive(context.Background(), store.Envelope{
		Remote: s.remote,
		From:   s.from,
		To:     s.to,
		Raw:    raw,
	})
	if err != nil {
		log.Error().Err(err).Str("server", "smtp").Msg("cannot queue message")

		return &smtp.SMTPError{
			Code:         451,
			EnhancedCode: smtp.EnhancedCode{4, 3, 0},
			Message:      "Cannot store the message",
		}
	}

	log.Info().
		Str("server", "smtp").
		Str("remote", s.remote).
		Int64("id", msg.ID).
		Str("from", s.from).
		Strs("to", s.to).
		Str("subject", msg.Subject).
		Int64("size", msg.Size).
		Str("status", msg.Status).
		Msg("message queued")

	log.Debug().Str("server", "smtp").Str("data", string(raw)).Msg("message")

	return nil
}

func (s *session) Reset() {
	s.from = ""
	s.to = nil
}

func (s *session) Logout() error {
	return nil
}
