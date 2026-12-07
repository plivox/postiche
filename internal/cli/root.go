package cli

import (
	"fmt"
	"os"

	"github.com/plivox/postiche/internal/config"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

var (
	cfg        *config.Config
	flagConfig string
)

var rootCmd = &cobra.Command{
	Use:           "postiche",
	Version:       version(),
	Short:         "Fake SMTP and IMAP servers for development",
	SilenceErrors: true,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		cmd.SilenceUsage = true

		var err error

		if cfg, err = config.Load(flagConfig, cmd.Flags()); err != nil {
			return err
		}

		logger, err := config.NewLogger(cfg.Log)
		if err != nil {
			return err
		}

		log.Logger = logger

		return nil
	},
}

func init() {
	rootCmd.PersistentFlags().
		StringVarP(&flagConfig, "config", "c", "", "config file (default: "+
			"postiche.yml in ., ~/.config/postiche or /etc/postiche)")
	rootCmd.PersistentFlags().
		String("log-level", "", "log level (debug, info, warn, error)")

	rootCmd.AddCommand(serveCmd, accountCmd, queueCmd, mailCmd)
}

func Execute() {
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
