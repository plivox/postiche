package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/plivox/postiche/internal/api"
	"github.com/plivox/postiche/internal/config"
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

		if err := ensureAccounts(cmd.Context(), st); err != nil {
			return err
		}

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

var flagAccounts []string

// ensureAccounts creates the accounts of the configuration and of the
// --account flags, or updates their password.
func ensureAccounts(ctx context.Context, st *store.Store) error {
	accounts := cfg.Accounts

	for _, s := range flagAccounts {
		a, err := config.ParseAccount(s)
		if err != nil {
			return err
		}

		accounts = append(accounts, a)
	}

	for _, a := range accounts {
		account, created, changed, delivered, err := st.EnsureAccount(ctx,
			a.Address, a.Password)
		if err != nil {
			return fmt.Errorf("account %s: %w", a.Address, err)
		}

		event := log.Debug()
		msg := "account unchanged"

		switch {
		case created:
			event, msg = log.Info(), "account created"
		case changed:
			event, msg = log.Info(), "account password updated"
		}

		event.Str("address", account.Address).
			Int("delivered", delivered).
			Msg(msg)
	}

	return nil
}

func init() {
	f := serveCmd.Flags()
	f.StringArrayVar(&flagAccounts, "account", nil,
		"create an account, or set its password: address:password "+
			"(repeatable, adds to POSTICHE_ACCOUNTS and accounts:)")
	f.String("store", "", "SQLite database (\":memory:\" keeps nothing)")
	f.String("smtp-address", "", "SMTP listen address")
	f.String("smtp-domain", "", "SMTP server domain")
	f.String("imap-address", "", "IMAP listen address")
	f.String("api-address", "", "API listen address")
}
