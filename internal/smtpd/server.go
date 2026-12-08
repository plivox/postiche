// Package smtpd is a fake SMTP server: it accepts every message and queues it
// in the store.
package smtpd

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"time"

	"github.com/emersion/go-smtp"
	"github.com/plivox/postiche/internal/config"
	"github.com/plivox/postiche/internal/store"
	"github.com/rs/zerolog/log"
)

type backend struct {
	store *store.Store
}

func (b backend) NewSession(c *smtp.Conn) (smtp.Session, error) {
	return &session{
		store:  b.store,
		remote: c.Conn().RemoteAddr().String(),
	}, nil
}

// errorLogger sends the go-smtp errors to zerolog.
type errorLogger struct{}

func (errorLogger) Printf(format string, v ...any) {
	log.Error().Str("server", "smtp").Msgf(format, v...)
}

func (errorLogger) Println(v ...any) {
	log.Error().Str("server", "smtp").Msg(fmt.Sprint(v...))
}

// Run serves SMTP until ctx is done.
func Run(ctx context.Context, cfg config.SMTPConfig, st *store.Store) error {
	s := smtp.NewServer(backend{store: st})
	s.Addr = cfg.Address
	s.Domain = cfg.Domain
	s.ErrorLog = errorLogger{}
	s.ReadTimeout = 10 * time.Second
	s.WriteTimeout = 10 * time.Second
	s.MaxMessageBytes = 10 << 20
	s.MaxRecipients = 50
	s.AllowInsecureAuth = true

	if cfg.TLS.Cert != "" || cfg.TLS.Key != "" {
		cert, err := tls.LoadX509KeyPair(cfg.TLS.Cert, cfg.TLS.Key)
		if err != nil {
			return fmt.Errorf("smtp tls: %w", err)
		}

		s.TLSConfig = &tls.Config{Certificates: []tls.Certificate{cert}}
	}

	errc := make(chan error, 1)

	go func() {
		log.Info().
			Str("server", "smtp").
			Bool("starttls", s.TLSConfig != nil).
			Msgf("listening on %s", cfg.Address)

		errc <- s.ListenAndServe()
	}()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		log.Info().Str("server", "smtp").Msg("shutting down")

		if err := s.Close(); err != nil &&
			!errors.Is(err, smtp.ErrServerClosed) {
			return err
		}

		return nil
	}
}
