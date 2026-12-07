package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

var accountCmd = &cobra.Command{
	Use:   "account",
	Short: "Manage the accounts",
	Long: `Manage the accounts that receive the messages.

An account gets the messages sent to its address, and logs in to IMAP with
its address and password. A catch-all account gets the messages of the
addresses that have no account: "*@example.com" for a domain, "*" for every
address.`,
}

var flagPassword string

var accountListCmd = &cobra.Command{
	Use:   "list",
	Short: "List the accounts",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		accounts, err := newClient().Accounts(cmd.Context())
		if err != nil {
			return err
		}

		w := cmd.OutOrStdout()

		if flagJSON {
			return printJSON(w, accounts)
		}

		if len(accounts) == 0 {
			fmt.Fprintln(
				w,
				"No accounts. Create one with: postiche account add",
			)

			return nil
		}

		t := newTable(w)
		fmt.Fprintln(t, "ADDRESS\tCREATED")

		for _, a := range accounts {
			fmt.Fprintf(t, "%s\t%s\n", a.Address, formatTime(a.CreatedAt))
		}

		return t.Flush()
	},
}

var accountAddCmd = &cobra.Command{
	Use:   "add <address>",
	Short: "Create an account",
	Long: `Create an account with an INBOX, and deliver to it the queued messages
that were waiting for its address.

The password is asked for, unless given with --password or on stdin.`,
	Example: `  postiche account add bob@example.com
  postiche account add '*@example.com' --password secret
  echo secret | postiche account add '*'`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		password := flagPassword

		if password == "" {
			var err error
			if password, err = readPassword(cmd); err != nil {
				return err
			}
		}

		a, err := newClient().CreateAccount(cmd.Context(), args[0], password)
		if err != nil {
			return err
		}

		w := cmd.OutOrStdout()

		if flagJSON {
			return printJSON(w, a)
		}

		fmt.Fprintf(w, "Account %s created", a.Address)

		switch a.Delivered {
		case 0:
			fmt.Fprintln(w, ".")
		case 1:
			fmt.Fprintln(w, ", with 1 queued message.")
		default:
			fmt.Fprintf(w, ", with %d queued messages.\n", a.Delivered)
		}

		return nil
	},
}

// readPassword asks for the password on a terminal, or reads the first line
// of stdin.
func readPassword(cmd *cobra.Command) (string, error) {
	fd := int(os.Stdin.Fd())

	if cmd.InOrStdin() == os.Stdin && term.IsTerminal(fd) {
		fmt.Fprint(cmd.ErrOrStderr(), "Password: ")

		b, err := term.ReadPassword(fd)

		fmt.Fprintln(cmd.ErrOrStderr())

		if err != nil {
			return "", err
		}

		return string(b), nil
	}

	line, err := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}

	if line = strings.TrimRight(line, "\r\n"); line == "" {
		return "", errors.New("no password: use --password or stdin")
	}

	return line, nil
}

var accountShowCmd = &cobra.Command{
	Use:   "show <address>",
	Short: "Show an account and its mailboxes",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		a, err := newClient().Account(cmd.Context(), args[0])
		if err != nil {
			return err
		}

		w := cmd.OutOrStdout()

		if flagJSON {
			return printJSON(w, a)
		}

		catchAll := "no"
		if a.CatchAll {
			catchAll = "yes"
		}

		t := newTable(w)
		fmt.Fprintf(t, "Address:\t%s\n", a.Address)
		fmt.Fprintf(t, "Catch-all:\t%s\n", catchAll)
		fmt.Fprintf(t, "Created:\t%s\n", formatTime(a.CreatedAt))
		fmt.Fprintln(t)
		fmt.Fprintln(t, "MAILBOX\tMESSAGES\tUNSEEN\tSIZE")

		for _, mb := range a.Mailboxes {
			fmt.Fprintf(t, "%s\t%d\t%d\t%s\n", mb.Name, mb.Messages, mb.Unseen,
				formatSize(mb.Size))
		}

		return t.Flush()
	},
}

var accountRmCmd = &cobra.Command{
	Use:     "rm <address>...",
	Aliases: []string{"delete"},
	Short:   "Delete accounts and their mailboxes",
	Long: `Delete accounts and their mailboxes. The queue keeps the messages they
received.`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c := newClient()

		for _, address := range args {
			if err := c.DeleteAccount(cmd.Context(), address); err != nil {
				return err
			}

			fmt.Fprintf(cmd.OutOrStdout(), "Account %s deleted.\n", address)
		}

		return nil
	},
}

func init() {
	addClientFlags(accountCmd)

	accountAddCmd.Flags().StringVarP(&flagPassword, "password", "p", "",
		"password (asked for if not set)")

	accountCmd.AddCommand(accountListCmd, accountAddCmd, accountShowCmd,
		accountRmCmd)
}
