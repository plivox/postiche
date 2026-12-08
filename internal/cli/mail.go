package cli

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/plivox/postiche/internal/api"
	"github.com/plivox/postiche/internal/store"
	"github.com/spf13/cobra"
)

var mailCmd = &cobra.Command{
	Use:   "mail",
	Short: "Read the mailboxes of the accounts",
}

var (
	flagMailbox string
	flagUnseen  bool
)

var mailListCmd = &cobra.Command{
	Use:   "list <address>",
	Short: "List the messages of a mailbox",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		entries, err := newClient().Messages(cmd.Context(), args[0],
			flagMailbox, flagUnseen)
		if err != nil {
			return err
		}

		w := cmd.OutOrStdout()

		if flagJSON {
			return printJSON(w, entries)
		}

		if len(entries) == 0 {
			fmt.Fprintf(w, "No messages in %s.\n", flagMailbox)

			return nil
		}

		t := newTable(w)
		fmt.Fprintln(t, "UID\tDATE\tFROM\tSUBJECT\tSIZE\tFLAGS")

		for _, e := range entries {
			fmt.Fprintf(t, "%d\t%s\t%s\t%s\t%s\t%s\n", e.UID,
				formatTime(e.InternalDate), truncate(orDash(e.From), 30),
				truncate(orDash(e.Subject), 40), formatSize(e.Size),
				strings.Join(e.Flags, " "))
		}

		return t.Flush()
	},
}

var mailShowCmd = &cobra.Command{
	Use:   "show <address> <uid>",
	Short: "Show a message",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		uid, err := parseUID(args[1])
		if err != nil {
			return err
		}

		m, err := newClient().Message(cmd.Context(), args[0], flagMailbox, uid)
		if err != nil {
			return err
		}

		if flagJSON {
			return printJSON(cmd.OutOrStdout(), m)
		}

		return printMailboxMessage(cmd, m)
	},
}

var mailRawCmd = &cobra.Command{
	Use:   "raw <address> <uid>",
	Short: "Print a message as received",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		uid, err := parseUID(args[1])
		if err != nil {
			return err
		}

		raw, err := newClient().MessageRaw(cmd.Context(), args[0], flagMailbox,
			uid)
		if err != nil {
			return err
		}

		_, err = cmd.OutOrStdout().Write(raw)

		return err
	},
}

var mailRmCmd = &cobra.Command{
	Use:     "rm <address> <uid>...",
	Aliases: []string{"delete"},
	Short:   "Delete messages from a mailbox",
	Long: `Delete messages from a mailbox. The queue keeps the messages received
over SMTP.`,
	Args: cobra.MinimumNArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		c := newClient()

		for _, arg := range args[1:] {
			uid, err := parseUID(arg)
			if err != nil {
				return err
			}

			err = c.DeleteMessage(cmd.Context(), args[0], flagMailbox, uid)
			if err != nil {
				return err
			}

			fmt.Fprintf(cmd.OutOrStdout(), "Message %d deleted from %s.\n", uid,
				flagMailbox)
		}

		return nil
	},
}

var mailFetchCmd = &cobra.Command{
	Use:   "fetch <address>",
	Short: "Fetch the new messages and mark them as seen",
	Long: `Print the unseen messages of a mailbox and mark them as seen, as a mail
client checking for new mail: the next fetch only prints the messages
received since.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		messages, err := newClient().Fetch(cmd.Context(), args[0], flagMailbox)
		if err != nil {
			return err
		}

		w := cmd.OutOrStdout()

		if flagJSON {
			return printJSON(w, messages)
		}

		if len(messages) == 0 {
			fmt.Fprintln(w, "No new mail.")

			return nil
		}

		for i := range messages {
			if i > 0 {
				fmt.Fprintln(w, "\n"+strings.Repeat("-", 72)+"\n")
			}

			if err := printMailboxMessage(cmd, &messages[i]); err != nil {
				return err
			}
		}

		return nil
	},
}

func printMailboxMessage(cmd *cobra.Command, m *api.Message) error {
	return printMessage(cmd.OutOrStdout(), [][2]string{
		{"UID", strconv.FormatUint(uint64(m.UID), 10)},
		{"Mailbox", flagMailbox},
		{"Flags", orDash(strings.Join(m.Flags, " "))},
		{"Size", formatSize(m.Size)},
	}, m.Content)
}

func parseUID(s string) (uint32, error) {
	uid, err := strconv.ParseUint(s, 10, 32)
	if err != nil || uid == 0 {
		return 0, fmt.Errorf("invalid message uid %q", s)
	}

	return uint32(uid), nil
}

func init() {
	addClientFlags(mailCmd)
	mailCmd.PersistentFlags().StringVarP(&flagMailbox, "mailbox", "m",
		store.Inbox, "mailbox")

	mailListCmd.Flags().BoolVar(&flagUnseen, "unseen", false,
		"only the unseen messages")

	mailCmd.AddCommand(mailListCmd, mailShowCmd, mailRawCmd, mailRmCmd,
		mailFetchCmd)
}
