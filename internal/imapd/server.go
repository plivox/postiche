// Package imapd is a minimal IMAP server over the store: the accounts log in
// with their password and read the messages delivered to them.
package imapd

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/plivox/postiche/internal/config"
	"github.com/plivox/postiche/internal/store"
	"github.com/rs/zerolog/log"
)

// errorLogger sends the go-imap errors to zerolog.
type errorLogger struct{}

func (errorLogger) Printf(format string, v ...any) {
	log.Error().Str("server", "imap").Msgf(format, v...)
}

// Run serves IMAP until ctx is done.
func Run(ctx context.Context, cfg config.IMAPConfig, st *store.Store) error {
	var tlsConfig *tls.Config

	if cfg.TLS.Cert != "" || cfg.TLS.Key != "" {
		cert, err := tls.LoadX509KeyPair(cfg.TLS.Cert, cfg.TLS.Key)
		if err != nil {
			return fmt.Errorf("imap tls: %w", err)
		}

		tlsConfig = &tls.Config{Certificates: []tls.Certificate{cert}}
	}

	s := imapserver.New(&imapserver.Options{
		NewSession: func(
			c *imapserver.Conn,
		) (imapserver.Session, *imapserver.GreetingData, error) {
			return &session{
				store:  st,
				remote: c.NetConn().RemoteAddr().String(),
			}, nil, nil
		},
		Caps: imap.CapSet{
			imap.CapIMAP4rev1: {},
			imap.CapIMAP4rev2: {},
		},
		Logger:       errorLogger{},
		TLSConfig:    tlsConfig,
		InsecureAuth: true,
	})

	ln, err := net.Listen("tcp", cfg.Address)
	if err != nil {
		return err
	}

	log.Info().
		Str("server", "imap").
		Bool("starttls", tlsConfig != nil).
		Msgf("listening on %s", cfg.Address)

	errc := make(chan error, 1)

	go func() {
		errc <- s.Serve(ln)
	}()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		log.Info().Str("server", "imap").Msg("shutting down")

		if err := s.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			return err
		}

		return nil
	}
}
