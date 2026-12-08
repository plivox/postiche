package cli

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"syscall"

	"github.com/plivox/postiche/internal/api"
	"github.com/plivox/postiche/internal/imapd"
	"github.com/plivox/postiche/internal/smtpd"
	"github.com/plivox/postiche/internal/store"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
	"golang.org/x/sync/errgroup"
)

var serveCmd = &cobra.Command{
	Use:     "serve",
	Aliases: []string{"server"},
	Short:   "Start the SMTP, IMAP and API servers",
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx, stop := signal.NotifyContext(
			cmd.Context(),
			os.Interrupt,
			syscall.SIGTERM,
		)
		defer stop()

		if !cfg.SMTP.Enabled && !cfg.IMAP.Enabled && !cfg.API.Enabled {
			return errors.New("smtp, imap and api are all disabled")
		}

		st, err := store.Open(cfg.Store.Path)
		if err != nil {
			return err
		}
		defer st.Close()

		log.Info().Str("path", cfg.Store.Path).Msg("store opened")

		// The first server to fail stops the others.
		g, ctx := errgroup.WithContext(ctx)

		run := func(enabled bool, f func(context.Context) error) {
			if enabled {
				g.Go(func() error { return f(ctx) })
			}
		}

		run(cfg.SMTP.Enabled, func(ctx context.Context) error {
			return smtpd.Run(ctx, cfg.SMTP, st)
		})
		run(cfg.IMAP.Enabled, func(ctx context.Context) error {
			return imapd.Run(ctx, cfg.IMAP, st)
		})
		run(cfg.API.Enabled, func(ctx context.Context) error {
			return api.Run(ctx, cfg.API, st)
		})

		return g.Wait()
	},
}

func init() {
	f := serveCmd.Flags()
	f.String("store", "", "SQLite database (\":memory:\" keeps nothing)")
	f.String("smtp-address", "", "SMTP listen address")
	f.String("smtp-domain", "", "SMTP server domain")
	f.String("imap-address", "", "IMAP listen address")
	f.String("api-address", "", "API listen address")
}
